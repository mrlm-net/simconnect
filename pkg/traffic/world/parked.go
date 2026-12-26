package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Parked aircraft: the aircraft standing on an airport's stands that
// no flight of ours flies (traffic.ParkedAt), put on the stands when the
// airport's stand allocator is made, so before any flight of ours is given
// one. They are the engine's: a client draws GET /api/parked and decides
// nothing about them. No simulator object is made for them.

// ParkedTuning is the local override of the parked aircraft
// (DataDir/parked.json), the GSX way: a value there wins, one left out
// stays the default (traffic.DefaultParkedOptions). Airports override the
// rest per ICAO.
type ParkedTuning struct {
	// Enabled: parked aircraft at all (Options.Parked when not set).
	Enabled *bool `json:"enabled,omitempty"`
	// Fill: the share of each stand use's stands taken at the fullest hour
	// ("gate", "remote", "cargo", "ga", "military"; each 0–1), by key over
	// the default.
	Fill map[string]float64 `json:"fill,omitempty"`
	// Hours scales Fill by local hour (each 0–1).
	Hours *[24]float64 `json:"hours,omitempty"`
	// Reserve: the share of each stand size never taken (0–1).
	Reserve *float64 `json:"reserve,omitempty"`
	// Seed varies the draw.
	Seed *uint64 `json:"seed,omitempty"`
	// DayStartHour: the local hour an operating day begins (0–23).
	DayStartHour *int `json:"dayStartHour,omitempty"`
	// Airports: per ICAO, over the values above.
	Airports map[string]ParkedTuning `json:"airports,omitempty"`
}

// options are the parked options at icao with t over the defaults, and
// whether parked aircraft are on there (def when t does not say).
func (t ParkedTuning) options(icao string, def bool) (traffic.ParkedOptions, bool) {
	o := traffic.DefaultParkedOptions()
	on := t.over(&o, def)
	if a, ok := t.Airports[strings.ToUpper(icao)]; ok {
		on = a.over(&o, on)
	}
	return o, on
}

// over puts t's values over o; on is Enabled's, or was when not set.
func (t ParkedTuning) over(o *traffic.ParkedOptions, was bool) bool {
	o.Fill = maps.Clone(o.Fill)
	maps.Copy(o.Fill, t.Fill)
	if t.Hours != nil {
		o.Hours = *t.Hours
	}
	if t.Reserve != nil {
		o.Reserve = *t.Reserve
	}
	if t.Seed != nil {
		o.Seed = *t.Seed
	}
	if t.DayStartHour != nil {
		o.DayStartHour = *t.DayStartHour
	}
	if t.Enabled != nil {
		return *t.Enabled
	}
	return was
}

// validate refuses values out of range, every problem at once.
func (t ParkedTuning) validate() error {
	var errs []error
	share := func(name string, v float64) {
		if !(v >= 0 && v <= 1) {
			errs = append(errs, fmt.Errorf("%s %v: 0 to 1", name, v))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(t.Fill)) {
		switch k {
		case traffic.ParkedGate, traffic.ParkedRemote, traffic.ParkedCargo, traffic.ParkedGA, traffic.ParkedMilitary:
		default:
			errs = append(errs, fmt.Errorf("fill %q: gate, remote, cargo, ga or military", k))
		}
		share("fill "+k, t.Fill[k])
	}
	if t.Hours != nil {
		for h, v := range t.Hours {
			share(fmt.Sprintf("hours[%d]", h), v)
		}
	}
	if t.Reserve != nil {
		share("reserve", *t.Reserve)
	}
	if t.DayStartHour != nil && (*t.DayStartHour < 0 || *t.DayStartHour > 23) {
		errs = append(errs, fmt.Errorf("dayStartHour %d: 0 to 23", *t.DayStartHour))
	}
	for _, icao := range slices.Sorted(maps.Keys(t.Airports)) {
		a := t.Airports[icao]
		if len(a.Airports) > 0 {
			errs = append(errs, fmt.Errorf("airports %s: no airports inside an airport", icao))
		}
		if err := a.validate(); err != nil {
			errs = append(errs, fmt.Errorf("airports %s: %w", icao, err))
		}
	}
	return errors.Join(errs...)
}

// parkedStore keeps the local override.
type parkedStore struct {
	mu    sync.Mutex
	file  string
	local ParkedTuning
}

// loadParked reads file (missing: nothing tuned). A file with values out
// of range is left out whole, and said so.
func loadParked(file string) *parkedStore {
	s := &parkedStore{file: file}
	b, err := os.ReadFile(file)
	if err != nil {
		return s
	}
	var t ParkedTuning
	if err := json.Unmarshal(b, &t); err != nil {
		fmt.Fprintf(stdout, "⚠️  %s: %v\n", file, err)
		return s
	}
	if err := t.validate(); err != nil {
		fmt.Fprintf(stdout, "⚠️  %s left out: %v\n", file, err)
		return s
	}
	s.local = t
	return s
}

// get is the local override; none on a nil store.
func (s *parkedStore) get() ParkedTuning {
	if s == nil {
		return ParkedTuning{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.local
}

// set replaces the local override and saves it.
func (s *parkedStore) set(t ParkedTuning) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(s.file, b, 0o644); err != nil {
		return err
	}
	s.local = t
	return nil
}

// park puts the parked aircraft of g's airport at traffic time now on a's
// stands (those free of our flights), as the tuning has them; none when
// it turns them off.
func (cc *controlCenter) park(g *airport.Graph, a *traffic.StandAllocator) {
	var t ParkedTuning
	def := false
	if cc.core != nil {
		t, def = cc.core.parked.get(), cc.core.hooks.Parked
	}
	o, on := t.options(g.Layout.ICAO, def)
	if !on {
		return
	}
	now := traffic.Now()
	if cc.clock != nil {
		now = cc.clock.Now()
	}
	if cc.core != nil {
		if seed := cc.core.sameDay.Load(); seed != nil {
			o.SameDay, o.Seed = true, o.Seed^*seed
		}
	}
	list := traffic.ParkedAt(g, traffic.DefaultScheduleConfig(), o, cc.jetwayStands(g.Layout.ICAO), now)
	placed := a.Park(list)
	if cc.log == nil {
		return
	}
	cc.log.printf("parked: %d aircraft on the stands at %s (%d drawn for %s)", len(placed), g.Layout.ICAO, len(list), now.UTC().Format("2006-01-02 15:04Z"))
}

// logYielded says which parked aircraft gave up their stands for tail.
func (cc *controlCenter) logYielded(g *airport.Graph, a *traffic.StandAllocator, tail string) {
	for _, p := range a.Yielded() {
		if cc.log == nil {
			continue
		}
		cc.log.printf("%-6s stand: parked %s %s towed off %s, no other stand free", tail, p.Airline, p.Type, g.Layout.Parking[p.Stand].Label())
	}
}

// ParkedView is one parked aircraft as GET /api/parked gives it: where it
// stands, its reference point placed on its stand as one of our
// departures standing there is (traffic.StandPointSide at the stand's
// offset and side for its type), facing the stand's heading.
type ParkedView struct {
	traffic.ParkedAircraft
	ICAO     string         `json:"icao"`
	Position airport.LatLon `json:"position"`
	Heading  float64        `json:"heading"` // degrees true
}

// parkedViews are the parked aircraft on g's stands.
func (cc *controlCenter) parkedViews(g *airport.Graph) []ParkedView {
	out := []ParkedView{}
	for _, p := range cc.allocator(g).Parked() {
		stand := g.Layout.Parking[p.Stand]
		nose, side := cc.standPlaceRuled(g, p.Stand, p.Type)
		out = append(out, ParkedView{ParkedAircraft: p, ICAO: g.Layout.ICAO, Position: traffic.StandPointSide(stand, nose, side), Heading: stand.Heading})
	}
	return out
}

// Parked is GET /api/parked?icao=: the parked aircraft at icao's stands.
func (w *World) Parked(icao string) ([]ParkedView, error) {
	var out []ParkedView
	err := w.Get("/api/parked?icao="+icao, &out)
	return out, err
}

// ParkedTuning is the local override of the parked aircraft
// (DataDir/parked.json).
func (w *World) ParkedTuning() ParkedTuning { return w.st.core.parked.get() }

// SetParkedTuning replaces the local override, saves it and parks the
// loaded airports' aircraft again by it.
func (w *World) SetParkedTuning(t ParkedTuning) error {
	_, err := w.Do(http.MethodPost, "/api/parked/tuning", t)
	return err
}

// parkedTuningView is GET /api/parked/tuning: the local override, and the
// options in use at icao (the defaults under it) when one is asked for.
type parkedTuningView struct {
	Local     ParkedTuning           `json:"local"`
	Effective *traffic.ParkedOptions `json:"effective,omitempty"`
	Enabled   *bool                  `json:"enabled,omitempty"`
}

// registerParked serves GET /api/parked?icao=, GET /api/parked/tuning
// (?icao= for the options in use there) and POST /api/parked/tuning.
func registerParked(mux *http.ServeMux, st *state) {
	center := func(w http.ResponseWriter) *controlCenter {
		st.mu.Lock()
		cc := st.control
		st.mu.Unlock()
		if cc == nil {
			http.Error(w, "not connected to the simulator", http.StatusServiceUnavailable)
		}
		return cc
	}
	mux.HandleFunc("GET /api/parked", func(w http.ResponseWriter, r *http.Request) {
		cc := center(w)
		if cc == nil {
			return
		}
		g, err := st.cache.Graph(r.URL.Query().Get("icao"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, cc.parkedViews(g))
	})
	view := func(t ParkedTuning, icao string) parkedTuningView {
		v := parkedTuningView{Local: t}
		if icao != "" {
			o, on := t.options(icao, st.core.hooks.Parked)
			v.Effective, v.Enabled = &o, &on
		}
		return v
	}
	mux.HandleFunc("GET /api/parked/tuning", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, view(st.core.parked.get(), strings.ToUpper(r.URL.Query().Get("icao"))))
	})
	mux.HandleFunc("POST /api/parked/tuning", func(w http.ResponseWriter, r *http.Request) {
		var t ParkedTuning
		if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := t.validate(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := st.core.parked.set(t); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		st.mu.Lock()
		cc := st.control
		st.mu.Unlock()
		if cc != nil {
			cc.repark(st)
		}
		writeJSON(w, view(t, strings.ToUpper(r.URL.Query().Get("icao"))))
	})
}

// repark parks every loaded airport's aircraft again (the tuning changed).
func (cc *controlCenter) repark(st *state) {
	cc.mu.Lock()
	allocs := maps.Clone(cc.stands)
	cc.mu.Unlock()
	for _, icao := range slices.Sorted(maps.Keys(allocs)) {
		g, err := st.cache.Graph(icao)
		if err != nil {
			continue
		}
		allocs[icao].UnparkAll()
		cc.park(g, allocs[icao])
	}
}
