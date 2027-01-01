package world

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// An airport's ATC stations (#722): the scenery's frequencies by default
// (traffic.DefaultStations), an airport's own in the local settings
// (DataDir/stations.json, the GSX way: what is there wins, per position).
// Several stations of a position work sectors (Ground North and South,
// Apron); one controller may work several frequencies, one voice.

// stationStore keeps the stations set per airport.
type stationStore struct {
	mu       sync.Mutex
	file     string
	airports map[string][]traffic.Station
}

// loadStationStore reads file (missing: none set).
func loadStationStore(file string) *stationStore {
	s := &stationStore{file: file, airports: map[string][]traffic.Station{}}
	if b, err := os.ReadFile(file); err == nil {
		if err := json.Unmarshal(b, &s.airports); err != nil {
			fmt.Fprintf(stdout, "⚠️  %s: %v\n", file, err)
		}
	}
	return s
}

// forAirport is icao's stations as set ("" none).
func (s *stationStore) forAirport(icao string) []traffic.Station {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.airports[strings.ToUpper(icao)]
}

// set sets icao's stations (none: the defaults again) and saves.
func (s *stationStore) set(icao string, st []traffic.Station) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	icao = strings.ToUpper(icao)
	if len(st) == 0 {
		delete(s.airports, icao)
	} else {
		s.airports[icao] = st
	}
	b, err := json.MarshalIndent(s.airports, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.file, b, 0o644)
}

// stations are icao's stations: the defaults with the local ones.
func (cc *controlCenter) stations(icao string) []traffic.Station {
	var l *airport.Layout
	if cc.graph != nil {
		if g, err := cc.graph(icao); err == nil {
			l = g.Layout
		}
	}
	var mine []traffic.Station
	if cc.localStations != nil {
		mine = cc.localStations(icao)
	}
	// One of a unit's frequencies in use, by three-hour block (#772).
	block := uint64(0)
	if cc.clock != nil {
		block = uint64(cc.clock.Now().Unix() / (3 * 3600))
	}
	st := traffic.StationsWith(icao, traffic.DefaultStationsAt(l, block), mine)
	if len(mine) == 0 && cc.night() {
		st = traffic.BandBoxed(st)
	}
	return st
}

// uncontrolled is icao as a field without a tower for the radio (#1296):
// its crews announce themselves, unless a player works tower, ground or
// delivery there.
func (cc *controlCenter) uncontrolled(icao string) (traffic.UncontrolledField, bool) {
	if cc.graph == nil || cc.selfAnnounceOff.Load() {
		return traffic.UncontrolledField{}, false
	}
	g, err := cc.graph(icao)
	if err != nil || g.Layout.Controlled() {
		return traffic.UncontrolledField{}, false
	}
	if cc.core != nil {
		for _, pos := range []traffic.Position{traffic.PosTower, traffic.PosGround, traffic.PosDelivery} {
			if _, staffed := cc.core.staffedAt(icao, pos, ""); staffed {
				return traffic.UncontrolledField{}, false
			}
		}
	}
	f := traffic.UncontrolledField{Name: traffic.FieldCallName(g.Layout)}
	if c, ok := g.Layout.SelfAnnounceFrequency(); ok {
		f.Freq = c.String()
	}
	return f, true
}

// noSurveillance: icao has no unit that could identify a departure by
// radar: a field without a tower (uncontrolled) with no approach,
// departure or centre frequency among its stations (TFFJ: AFIS only, AD 2
// TFFJ 2.18 "SAINT BARTH Information", class G, 2.17). Its departures'
// check-in is answered, not identified (traffic.CheckInAnswered).
func (cc *controlCenter) noSurveillance(icao string) bool {
	if _, ok := cc.uncontrolled(icao); !ok {
		return false
	}
	st := cc.stations(icao)
	for _, pos := range []traffic.Position{traffic.PosDeparture, traffic.PosApproach, traffic.PosCenter} {
		if s, ok := traffic.PickStation(st, pos, traffic.Where{}); ok && s.Freq != "" {
			return false
		}
	}
	return true
}

// night: 22:00 to 06:00 sim local time at the user aircraft, when quiet
// airports have the tower work ground and delivery (#722).
func (cc *controlCenter) night() bool {
	if cc.core == nil {
		return false
	}
	h, ok := cc.core.localHour()
	return ok && (h >= nightFrom || h < nightTo)
}

// The night band-boxing hours (sim local).
const (
	nightFrom = 22
	nightTo   = 6
)

// sameStation reports whether position to is worked now by the station,
// on the frequency, that works from: one controller working both (LOWI's
// tower works delivery and ground on 120.10). No hand-over then, and no
// second check-in: the crew is on it already.
func (it *controlled) sameStation(from, to traffic.Position) bool {
	if from == "" || to == "" {
		return false
	}
	// A field without a tower: its positions share the traffic frequency,
	// and its calls (approach's release, the inbound announcement) still
	// come with the move.
	if _, ok := it.cc.uncontrolled(it.ICAO); ok {
		return false
	}
	fs, ff := it.station(from)
	ts, tf := it.station(to)
	return ff != "" && ff == tf && fs == ts
}

// station is the station of position pos working it now (#722): by the
// taxiways it is on, its runway, where it is; name as said and frequency.
// With it.mu held or not: where it is comes from spot.
func (it *controlled) station(pos traffic.Position) (string, string) {
	var w traffic.Where
	if s := it.spot.Load(); s != nil {
		w.Runway = s.runway
		if p := s.pos; p.Lat != 0 || p.Lon != 0 {
			w.At = &p
			if it.graph != nil {
				if n, ok := it.graph.NearestNode(p, 60); ok {
					for _, e := range it.graph.Adj[n] {
						if e.Name != "" {
							w.Taxiways = append(w.Taxiways, e.Name)
						}
					}
				}
			}
		}
	}
	var name, freq string
	if s, ok := traffic.PickStation(it.cc.stations(it.ICAO), pos, w); ok {
		name, freq = s.Name, s.Freq
	} else {
		name, freq = it.cc.stationOf(it.ICAO, pos)
	}
	return name, it.workedOn(pos, name, freq)
}

// workedOn is the frequency it works the station name at pos on: the one it
// was first on with it, freq (the frequency in use now) the first time. A
// unit's frequency in use changes by the three-hour block (#772); the
// aircraft on the old one stay there, not moved without a word (live, LKPR:
// at 12:00 UTC OKCMJ was suddenly on 118.31 instead of 119.01, its
// abbreviated call sign gone).
func (it *controlled) workedOn(pos traffic.Position, name, freq string) string {
	if freq == "" {
		return freq
	}
	k := string(pos) + " " + name
	// The airport's own stations for pos (set by hand, no rotation): as set
	// now, everyone moving with them.
	local := false
	if it.cc.localStations != nil {
		local = slices.ContainsFunc(it.cc.localStations(it.ICAO), func(s traffic.Station) bool { return s.Position == pos })
	}
	it.sayMu.Lock()
	defer it.sayMu.Unlock()
	if local {
		delete(it.freqs, k)
		return freq
	}
	if f, ok := it.freqs[k]; ok {
		return f
	}
	if it.freqs == nil {
		it.freqs = map[string]string{}
	}
	it.freqs[k] = freq
	return freq
}

// registerStations serves the stations (#722).
func registerStations(mux *http.ServeMux, st *state) {
	// GET /api/stations?icao=LKPR — the airport's stations as worked:
	// position, name, frequency, controller (one person on several
	// frequencies shares it), sector; "local": set in the local settings.
	mux.HandleFunc("GET /api/stations", func(w http.ResponseWriter, r *http.Request) {
		icao := strings.ToUpper(r.URL.Query().Get("icao"))
		st.mu.Lock()
		cc := st.control
		st.mu.Unlock()
		out := struct {
			ICAO     string            `json:"icao"`
			Stations []traffic.Station `json:"stations"`
			Local    bool              `json:"local"`
		}{ICAO: icao, Stations: []traffic.Station{}, Local: len(st.stations.forAirport(icao)) > 0}
		if cc != nil {
			out.Stations = append(out.Stations, cc.stations(icao)...)
		}
		writeJSON(w, out)
	})
	// PUT /api/stations?icao=LKPR [stations] — the airport's own stations
	// (each position given replaces its default); DELETE: the defaults.
	mux.HandleFunc("PUT /api/stations", func(w http.ResponseWriter, r *http.Request) {
		var s []traffic.Station
		if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, x := range s {
			if x.Position == "" || x.Freq == "" {
				http.Error(w, "each station needs a position and a freq", http.StatusBadRequest)
				return
			}
		}
		if err := st.stations.set(r.URL.Query().Get("icao"), s); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /api/stations", func(w http.ResponseWriter, r *http.Request) {
		if err := st.stations.set(r.URL.Query().Get("icao"), nil); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
