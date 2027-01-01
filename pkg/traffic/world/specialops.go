package world

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Special flights (docs/traffic-special.md): VIP movements and military
// movements, opt-in. A VIP movement (a head of state's flight; in the UK
// a "Royal Flight", UK CAA CAP 493 S1 Ch9) is sequenced with priority
// (category C, CAP 493 S1 Ch4 §10C.1), its runway its own a window before
// and after its landing or take-off: the arrivals due in it are planned
// behind it up front (their speed and path, the sequencer), the
// departures due in it held on their stands ("negative. Expect 4 minutes
// delay due special flight", CAP 413 §4.11) or at the runway. A military
// movement is a formation flown as one unit (CAP 493 S1 Ch4 §15A: one
// call sign, one squawk, the leader speaks, its elements cleared to land
// in turn, CAP 413 §10.54) or a fast jet crossing the zone at a level
// planned clear of ours, told to ours as traffic information (CAP 413
// §5.22–§5.25, CAP 493 S1 Ch6 §16.2). With none set (nil, or mode off)
// the traffic is exactly as without them. The rules and words are
// traffic's (special.go, radio_special.go).

// SpecialOps is the special flights a host or game sets (SetSpecialOps,
// PUT /api/special-ops). Every setting overrides the level's on its own.
type SpecialOps struct {
	Mode traffic.SpecialMode `json:"mode"`
	// Level: fun, standard ("" too) or simulation: the runway window and,
	// in mode random, how often.
	Level traffic.WxLevel `json:"level,omitempty"`
	// Seed: the same seed, the same random movements.
	Seed     uint64           `json:"seed,omitempty"`
	VIP      VIPSettings      `json:"vip,omitzero"`
	Military MilitarySettings `json:"military,omitzero"`
}

// VIPSettings are the VIP movements' settings.
type VIPSettings struct {
	// Off: no random VIP movement (a host's still flies).
	Off bool `json:"off,omitempty"`
	// BeforeMin, AfterMin: the runway its own this long before and after
	// its landing or take-off (0: traffic.VIPRunwayWindow's, estimates).
	BeforeMin float64 `json:"beforeMin,omitempty"`
	AfterMin  float64 `json:"afterMin,omitempty"`
	// Reason: said for the delays ("" traffic.SpecialReason).
	Reason string `json:"reason,omitempty"`
	// EveryMin: mode random, the mean time between them (0:
	// traffic.SpecialEvery).
	EveryMin float64 `json:"everyMin,omitempty"`
	// Callsign and Type: a random one's ("" the airport's air force,
	// traffic.SpecialCallsign; traffic.VIPType).
	Callsign string `json:"callsign,omitempty"`
	Type     string `json:"type,omitempty"`
	// Airports: where random ones fly (none: any of ours with a tower).
	Airports []string `json:"airports,omitempty"`
}

// MilitarySettings are the military movements' settings.
type MilitarySettings struct {
	// Off: no random military movement.
	Off bool `json:"off,omitempty"`
	// EveryMin: mode random, the mean time between them (0:
	// traffic.SpecialEvery).
	EveryMin float64 `json:"everyMin,omitempty"`
	// Designator: a random one's air force ("CEF"; "" the airport's).
	Designator string `json:"designator,omitempty"`
	// Formation: the most aircraft in a random formation (0: 4).
	Formation int `json:"formation,omitempty"`
	// LevelFt and Kts: a crossing's level wanted and speed (0: 8000 ft,
	// traffic.FastJetKts; estimates).
	LevelFt float64 `json:"levelFt,omitempty"`
	Kts     float64 `json:"kts,omitempty"`
	// InfoNM: ours this near a crossing are told of it (0: 10 NM,
	// estimate); InfoFt within this vertically (0: 5000 ft, estimate).
	InfoNM float64 `json:"infoNm,omitempty"`
	InfoFt float64 `json:"infoFt,omitempty"`
	// HoldNM: no take-off at the airport while a crossing is this near it
	// (0: 15 NM, estimate).
	HoldNM float64 `json:"holdNm,omitempty"`
	// Airports: where random ones fly (none: any of ours with a tower).
	Airports []string `json:"airports,omitempty"`
}

// VIPMovement asks for a VIP movement (World.VIPMovement, POST
// /api/special/vip).
type VIPMovement struct {
	// Kind: "arrival" (spawned now on a STAR, Star "" one for its runway)
	// or "departure" (its push InMin from now, 0: 10).
	Kind   string `json:"kind"`
	ICAO   string `json:"icao"`
	Runway string `json:"runway,omitempty"` // "" the one in use
	// Callsign ("" the airport's air force, traffic.SpecialCallsign), Type
	// ("" traffic.VIPType), Model (a title; "" traffic.SpecialModel).
	Callsign string  `json:"callsign,omitempty"`
	Type     string  `json:"type,omitempty"`
	Model    string  `json:"model,omitempty"`
	Star     string  `json:"star,omitempty"`
	InMin    float64 `json:"inMin,omitempty"`
	// BeforeMin, AfterMin override the settings' window.
	BeforeMin float64 `json:"beforeMin,omitempty"`
	AfterMin  float64 `json:"afterMin,omitempty"`
}

// MilitaryMovement asks for a military movement (World.MilitaryMovement,
// POST /api/special/military).
type MilitaryMovement struct {
	// Kind: "transit" (a fast jet, or a formation of them, crossing the
	// zone with no simulator object), "arrival" or "departure" (one
	// aircraft of ours, the leader, flying for the formation).
	Kind   string `json:"kind"`
	ICAO   string `json:"icao"`
	Runway string `json:"runway,omitempty"`
	// Callsign ("" the airport's air force, traffic.SpecialCallsign);
	// Formation: its aircraft (0: 1).
	Callsign  string `json:"callsign,omitempty"`
	Formation int    `json:"formation,omitempty"`
	// Type ("" traffic.FastJetStandIn), Model (a title; ""
	// traffic.SpecialModel).
	Type  string `json:"type,omitempty"`
	Model string `json:"model,omitempty"`
	Star  string `json:"star,omitempty"`
	InMin float64
	// A transit's level wanted (feet; 0 the settings'), speed, true track
	// (nil one of the seed's) and how far right of the airport it passes
	// (NM, 0: 3).
	LevelFt  float64  `json:"levelFt,omitempty"`
	Kts      float64  `json:"kts,omitempty"`
	Track    *float64 `json:"track,omitempty"`
	OffsetNM float64  `json:"offsetNm,omitempty"`
}

// SpecialEvent is one special movement and how it went.
type SpecialEvent struct {
	ID int `json:"id"`
	// Kind "vip" or "military"; Movement "arrival", "departure", "transit".
	Kind     string `json:"kind"`
	Movement string `json:"movement"`
	Callsign string `json:"callsign"`
	// Said: its call sign as said (a formation "CEF21 flight").
	Said      string `json:"said"`
	ICAO      string `json:"icao"`
	Runway    string `json:"runway,omitempty"`
	Type      string `json:"type,omitempty"`
	Model     string `json:"model,omitempty"`
	Formation int    `json:"formation,omitempty"`
	// ModelFallback: "" a VIP or military model, "generic" the type's
	// generic model, "type" none installed, "none" no simulator object (a
	// transit).
	ModelFallback string `json:"modelFallback,omitempty"`
	// Priority: its flight priority category (CAP 493 S1 Ch4 §10C.1).
	Priority string `json:"priority,omitempty"`
	// State: "active" (on its way), "ended".
	State string     `json:"state"`
	Start time.Time  `json:"start"`
	End   *time.Time `json:"end,omitempty"`
	// WindowFrom, WindowTo: its runway its own (a VIP's); ZoneFrom, ZoneTo
	// the temporary control zone's time around its ETA or ETD (CAP 493 S1
	// Ch9 §2A.2 (1)).
	WindowFrom time.Time `json:"windowFrom,omitzero"`
	WindowTo   time.Time `json:"windowTo,omitzero"`
	ZoneFrom   time.Time `json:"zoneFrom,omitzero"`
	ZoneTo     time.Time `json:"zoneTo,omitzero"`
	// LevelFt: a transit's level (planned clear of ours); Conflicting the
	// one it would have met at the level asked for.
	LevelFt     float64 `json:"levelFt,omitempty"`
	Conflicting string  `json:"conflicting,omitempty"`
	// Delays: the delays it caused ours; Informed the crews told of it.
	Delays   []SpecialDelayView `json:"delays"`
	Informed []string           `json:"informed,omitempty"`
}

// SpecialDelayView is a delay a special movement caused one of ours:
// Where "approach" (its landing later), "stand" (held on its stand) or
// "runway" (held at the runway).
type SpecialDelayView struct {
	Callsign string  `json:"callsign"`
	Where    string  `json:"where"`
	Sec      float64 `json:"sec"`
}

// specialEventsKept: the most events kept.
const specialEventsKept = 200

// specialHoldMargin: a departure whose take-off estimate is this near the
// start of a VIP's window is held for it too (estimate: the estimate's
// error). specialLineUpLead: from a line-up clearance to airborne
// (estimate). specialDepartureSlack: a VIP departure's window is kept this
// much longer until it rolls, its take-off estimate (push, taxi, the
// runway) running late more than early (estimate).
const (
	specialHoldMargin     = time.Minute
	specialLineUpLead     = 90 * time.Second
	specialDepartureSlack = 2 * time.Minute
)

// Defaults for a military crossing (estimates).
const (
	fastJetLevelFt  = 8000.0
	fastJetInfoNM   = 10.0
	fastJetInfoFt   = 5000.0
	fastJetHoldNM   = 15.0
	fastJetOffsetNM = 3.0
	fastJetHalfNM   = 40.0 // its way starts and ends this far from where it passes the airport
	fastJetMinFt    = 4000.0
	fastJetMaxFt    = 15000.0
	fastJetReplan   = 10 * time.Second
	specialIDBase   = virtualIDBase - 0x0001_0000 // the crossings' map IDs, below the virtual overflights'
)

// normalized is o checked and tidied, nil when it does nothing.
func (o *SpecialOps) normalized() (*SpecialOps, error) {
	if o == nil {
		return nil, nil
	}
	c := *o
	var err error
	if c.Mode, err = traffic.ParseSpecialMode(string(c.Mode)); err != nil {
		return nil, err
	}
	if !c.Mode.Active() {
		return nil, nil
	}
	if c.Level, err = traffic.ParseWxLevel(string(c.Level)); err != nil {
		return nil, err
	}
	for _, v := range []float64{c.VIP.BeforeMin, c.VIP.AfterMin, c.VIP.EveryMin, c.Military.EveryMin, c.Military.LevelFt, c.Military.Kts, c.Military.InfoNM, c.Military.InfoFt, c.Military.HoldNM} {
		if v < 0 || math.IsNaN(v) {
			return nil, fmt.Errorf("special ops: %v below 0", v)
		}
	}
	if c.Military.Formation < 0 || c.Military.Formation > traffic.FormationMax {
		return nil, fmt.Errorf("special ops: formation %d: 0 to %d", c.Military.Formation, traffic.FormationMax)
	}
	c.VIP.Callsign = strings.ToUpper(strings.TrimSpace(c.VIP.Callsign))
	c.Military.Designator = strings.ToUpper(strings.TrimSpace(c.Military.Designator))
	c.VIP.Airports, c.Military.Airports = upperAll(c.VIP.Airports), upperAll(c.Military.Airports)
	return &c, nil
}

func upperAll(in []string) []string {
	out := []string{}
	for _, s := range in {
		if s = strings.ToUpper(strings.TrimSpace(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// window is a VIP's runway window by the settings and the level.
func (c *SpecialOps) window(beforeMin, afterMin float64) (time.Duration, time.Duration) {
	b, a := traffic.VIPRunwayWindow(c.Level)
	if v := cmp.Or(beforeMin, c.VIP.BeforeMin); v > 0 {
		b = time.Duration(v * float64(time.Minute))
	}
	if v := cmp.Or(afterMin, c.VIP.AfterMin); v > 0 {
		a = time.Duration(v * float64(time.Minute))
	}
	return b, a
}

func (c *SpecialOps) reason() string { return cmp.Or(c.VIP.Reason, traffic.SpecialReason) }

// specialOps is the special flights of a World.
type specialOps struct {
	mu     sync.Mutex
	cfg    *SpecialOps // never changed once set: replaced whole
	w      *World
	events []SpecialEvent
	nextID int
	// vips, forms and tracks: under way, by call sign.
	vips   map[string]*vipMove
	forms  map[string]int // a formation's aircraft
	tracks map[string]*fastJet
	// held: departures held on their stands for a VIP, since when and for
	// whom; told: arrivals told their delay.
	held map[string]specialHold
	told map[string]bool
	// The random movements: when the next is due, how many so far.
	nextVIP, nextMil time.Time
	random           int
	nextTrackID      uint32
}

// vipMove is a VIP movement under way.
type vipMove struct {
	ev                      int
	cs, icao, end, movement string
	before, after           time.Duration
	why                     string // the sequence's SpacingWhy of those it moves
	// eta: an arrival's landing (its sequence's) or a departure's take-off
	// estimate; done: when it touched down or rolled.
	eta, done time.Time
}

// window is v's runway window at now (ok false: not known yet).
func (v *vipMove) window(now time.Time) (from, to time.Time, ok bool) {
	switch {
	case !v.done.IsZero():
		return v.done.Add(-v.before), v.done.Add(v.after), true
	case v.eta.IsZero():
		return time.Time{}, time.Time{}, false
	}
	to = v.eta.Add(v.after)
	if v.movement == "departure" {
		to = to.Add(specialDepartureSlack)
	}
	return v.eta.Add(-v.before), to, true
}

// onRunway reports whether runway (its name "06/24" or an end) is v's.
func (v *vipMove) onRunway(icao, runway string) bool {
	return v.icao == icao && (runway == v.end || slices.Contains(strings.Split(runway, "/"), v.end))
}

type specialHold struct {
	since time.Time
	vip   string
}

// fastJet is a military crossing flown with no simulator object.
type fastJet struct {
	ev                  int
	cs, icao            string
	n                   int
	id                  uint32
	pos, end            airport.LatLon
	trk, alt, want, kts float64
	at, replan          time.Time
	informed            map[string]bool
}

func (k *core) special() *specialOps {
	k.specialOnce.Do(func() { k.specialX = &specialOps{} })
	return k.specialX
}

// specialops is the World's special flights (nil in a bare test centre).
func (cc *controlCenter) specialops() *specialOps {
	if cc == nil || cc.core == nil {
		return nil
	}
	return cc.core.special()
}

// config is the special flights in force, nil none.
func (x *specialOps) config() *SpecialOps {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.cfg
}

// SetSpecialOps sets the special flights (SpecialOps); nil or mode off:
// none, the traffic as without them (those under way fly on as ordinary
// traffic). An error for a mode, level or setting not known: nothing
// changes then.
func (w *World) SetSpecialOps(o *SpecialOps) error {
	c, err := o.normalized()
	if err != nil {
		return err
	}
	x := w.st.core.special()
	x.mu.Lock()
	x.cfg, x.w = c, w
	x.nextVIP, x.nextMil = time.Time{}, time.Time{}
	if c == nil {
		x.vips, x.forms, x.tracks, x.held, x.told, x.events = nil, nil, nil, nil, nil, nil
	} else if x.vips == nil {
		x.vips, x.forms, x.tracks, x.held, x.told = map[string]*vipMove{}, map[string]int{}, map[string]*fastJet{}, map[string]specialHold{}, map[string]bool{}
	}
	x.mu.Unlock()
	if c == nil {
		w.st.core.log.printf("special ops: off")
	} else {
		w.st.core.log.printf("special ops: %s, level %s", c.Mode, c.Level)
	}
	return nil
}

// SpecialOps is the special flights set (a copy), nil none.
func (w *World) SpecialOps() *SpecialOps {
	c := w.st.core.special().config()
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// SpecialEvents are the special movements since id (0: all kept), oldest
// first.
func (w *World) SpecialEvents(since int) []SpecialEvent {
	x := w.st.core.special()
	x.mu.Lock()
	defer x.mu.Unlock()
	out := []SpecialEvent{}
	for _, e := range x.events {
		if e.ID > since {
			e.Delays = slices.Clone(e.Delays)
			e.Informed = slices.Clone(e.Informed)
			out = append(out, e)
		}
	}
	return out
}

// SpecialOpsView is GET /api/special-ops: the settings and the movements.
type SpecialOpsView struct {
	SpecialOps
	Events []SpecialEvent `json:"events"`
}

// SpecialOpsNow is the view of GET /api/special-ops.
func (w *World) SpecialOpsNow() SpecialOpsView {
	v := SpecialOpsView{Events: w.SpecialEvents(0)}
	if c := w.SpecialOps(); c != nil {
		v.SpecialOps = *c
	} else {
		v.Mode = traffic.SpecialOff
	}
	return v
}

func registerSpecialOps(mux *http.ServeMux, w *World) {
	// The special flights (specialops.go): GET the settings and the
	// movements, PUT new ones ({"mode": "off"} or null: none); a VIP or a
	// military movement asked for; the movements since an id.
	mux.HandleFunc("GET /api/special-ops", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, w.SpecialOpsNow())
	})
	mux.HandleFunc("PUT /api/special-ops", func(rw http.ResponseWriter, r *http.Request) {
		var o *SpecialOps
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.SetSpecialOps(o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.SpecialOpsNow())
	})
	mux.HandleFunc("POST /api/special/vip", func(rw http.ResponseWriter, r *http.Request) {
		var v VIPMovement
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		e, err := w.VIPMovement(v)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		writeJSON(rw, e)
	})
	mux.HandleFunc("POST /api/special/military", func(rw http.ResponseWriter, r *http.Request) {
		var m MilitaryMovement
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		e, err := w.MilitaryMovement(m)
		if err != nil {
			http.Error(rw, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		writeJSON(rw, e)
	})
	mux.HandleFunc("GET /api/special/events", func(rw http.ResponseWriter, r *http.Request) {
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		writeJSON(rw, w.SpecialEvents(since))
	})
}

// errNoSpecialOps: a movement asked for with none in force.
var errNoSpecialOps = errors.New("special ops: none in force (SetSpecialOps)")

// center is the World's control centre, nil before it is connected.
func (w *World) center() *controlCenter {
	w.st.mu.Lock()
	defer w.st.mu.Unlock()
	return w.st.control
}

// record keeps event e, its id given (x.mu held); its index.
func (x *specialOps) recordLocked(e SpecialEvent) int {
	x.nextID++
	e.ID = x.nextID
	if e.Delays == nil {
		e.Delays = []SpecialDelayView{}
	}
	x.events = append(x.events, e)
	if len(x.events) > specialEventsKept {
		x.events = x.events[len(x.events)-specialEventsKept:]
	}
	return e.ID
}

// event is event id (x.mu held), nil gone.
func (x *specialOps) event(id int) *SpecialEvent {
	for i := len(x.events) - 1; i >= 0; i-- {
		if x.events[i].ID == id {
			return &x.events[i]
		}
	}
	return nil
}

// delay notes a delay of cs's of d at where for event id, the longest kept
// (x.mu held).
func (x *specialOps) delay(id int, cs, where string, d time.Duration) {
	e := x.event(id)
	if e == nil || d <= 0 {
		return
	}
	sec := math.Round(d.Seconds())
	for i := range e.Delays {
		if e.Delays[i].Callsign == cs && e.Delays[i].Where == where {
			e.Delays[i].Sec = math.Max(e.Delays[i].Sec, sec)
			return
		}
	}
	e.Delays = append(e.Delays, SpecialDelayView{Callsign: cs, Where: where, Sec: sec})
}

// ended marks event id ended at at (x.mu held).
func (x *specialOps) ended(id int, at time.Time) {
	if e := x.event(id); e != nil && e.State != "ended" {
		t := at
		e.State, e.End = "ended", &t
	}
}

// spawnFor spawns req for a special movement and returns its runway.
func (w *World) spawnFor(req SpawnRequest) (string, error) {
	b, err := w.Do(http.MethodPost, "/api/control", req)
	if err != nil {
		return "", err
	}
	var v struct {
		Runway   string `json:"runway"`
		Deferred bool   `json:"deferred"`
	}
	_ = json.Unmarshal(b, &v)
	if v.Deferred {
		return "", fmt.Errorf("special ops: %s spawned later (%s)", req.Tail, strings.TrimSpace(string(b)))
	}
	return cmp.Or(v.Runway, req.Runway), nil
}

// VIPMovement starts a VIP movement (VIPMovement): an arrival or a
// departure flagged VIP, sequenced with priority, its runway its own its
// window before and after (the others planned around it); its event. An
// error with no special ops in force, a kind not known, no call sign for
// the airport or a spawn refused.
func (w *World) VIPMovement(v VIPMovement) (SpecialEvent, error) {
	x := w.st.core.special()
	cfg := x.config()
	if cfg == nil {
		return SpecialEvent{}, errNoSpecialOps
	}
	cc := w.center()
	if cc == nil {
		return SpecialEvent{}, errors.New("special ops: not connected")
	}
	kind := strings.ToLower(strings.TrimSpace(v.Kind))
	if kind != "arrival" && kind != "departure" {
		return SpecialEvent{}, fmt.Errorf("special ops: VIP kind %q: arrival or departure", v.Kind)
	}
	icao := strings.ToUpper(strings.TrimSpace(v.ICAO))
	x.mu.Lock()
	n := x.random
	x.random++
	x.mu.Unlock()
	cs := strings.ToUpper(strings.TrimSpace(cmp.Or(v.Callsign, cfg.VIP.Callsign)))
	if cs == "" {
		cs = traffic.SpecialCallsign(icao, true, n)
	}
	if cs == "" {
		return SpecialEvent{}, fmt.Errorf("special ops: no air force known for %s: give a call sign", icao)
	}
	typ := strings.ToUpper(cmp.Or(v.Type, cfg.VIP.Type, traffic.VIPType))
	model, fallback := v.Model, ""
	if model == "" {
		model, fallback = traffic.SpecialModel(cc.modelList(), typ, true)
	}
	before, after := cfg.window(v.BeforeMin, v.AfterMin)
	mv := &vipMove{cs: cs, icao: icao, movement: kind, before: before, after: after, why: traffic.SpecialReason + " " + cs}
	// Flagged before it is spawned: its first sequence has it first.
	x.mu.Lock()
	if x.vips == nil {
		x.mu.Unlock()
		return SpecialEvent{}, errNoSpecialOps
	}
	x.vips[cs] = mv
	x.mu.Unlock()
	req := SpawnRequest{Kind: kind, ICAO: icao, Runway: v.Runway, Stand: -1, Model: model, Tail: cs, Procedure: true, ProcName: v.Star}
	if kind == "arrival" {
		req.InjectApproach = true
	} else {
		req.PushInMin = cmp.Or(v.InMin, 10)
	}
	rwy, err := w.spawnFor(req)
	if err != nil {
		x.mu.Lock()
		delete(x.vips, cs)
		x.mu.Unlock()
		return SpecialEvent{}, err
	}
	now := cc.clock.Now()
	e := SpecialEvent{Kind: "vip", Movement: kind, Callsign: cs, Said: cs, ICAO: icao, Runway: rwy, Type: typ, Model: model, ModelFallback: fallback,
		Priority: traffic.PriorityVIP, State: "active", Start: now}
	x.mu.Lock()
	mv.end = rwy
	mv.ev = x.recordLocked(e)
	e = *x.event(mv.ev)
	x.mu.Unlock()
	if it := cc.byTail(cs); it != nil {
		it.mu.Lock()
		it.view.Special = "vip"
		it.mu.Unlock()
	}
	cc.log.printf("%-6s special ops: VIP %s at %s runway %s, %s (%s), window %s before, %s after", cs, kind, icao, rwy, typ, cmp.Or(fallback, "VIP model"), before, after)
	return e, nil
}

// MilitaryMovement starts a military movement (MilitaryMovement): a
// transit crossing the zone with no simulator object, or an arrival or a
// departure flown by one aircraft of ours for the formation; its event.
func (w *World) MilitaryMovement(m MilitaryMovement) (SpecialEvent, error) {
	x := w.st.core.special()
	cfg := x.config()
	if cfg == nil {
		return SpecialEvent{}, errNoSpecialOps
	}
	cc := w.center()
	if cc == nil {
		return SpecialEvent{}, errors.New("special ops: not connected")
	}
	kind := strings.ToLower(strings.TrimSpace(m.Kind))
	if kind != "transit" && kind != "arrival" && kind != "departure" {
		return SpecialEvent{}, fmt.Errorf("special ops: military kind %q: transit, arrival or departure", m.Kind)
	}
	n := max(m.Formation, 1)
	if n > traffic.FormationMax {
		return SpecialEvent{}, fmt.Errorf("special ops: formation of %d: at most %d", n, traffic.FormationMax)
	}
	icao := strings.ToUpper(strings.TrimSpace(m.ICAO))
	g, err := cc.graph(icao)
	if err != nil {
		return SpecialEvent{}, err
	}
	x.mu.Lock()
	r := x.random
	x.random++
	x.mu.Unlock()
	cs := strings.ToUpper(strings.TrimSpace(m.Callsign))
	if cs == "" {
		if d := cfg.Military.Designator; d != "" {
			cs = fmt.Sprintf("%s%d", d, 11+r%89)
		} else {
			cs = traffic.SpecialCallsign(icao, false, r)
		}
	}
	if cs == "" {
		return SpecialEvent{}, fmt.Errorf("special ops: no air force known for %s: give a call sign", icao)
	}
	now := cc.clock.Now()
	e := SpecialEvent{Kind: "military", Movement: kind, Callsign: cs, Said: traffic.FormationSaid(cs, n), ICAO: icao, Formation: n, State: "active", Start: now}
	if kind == "transit" {
		return w.fastJetCrossing(cc, x, cfg, g.Layout, m, e)
	}
	typ := strings.ToUpper(cmp.Or(m.Type, traffic.FastJetStandIn))
	model, fallback := m.Model, ""
	if model == "" {
		model, fallback = traffic.SpecialModel(cc.modelList(), typ, false)
	}
	x.mu.Lock()
	if x.forms == nil {
		x.mu.Unlock()
		return SpecialEvent{}, errNoSpecialOps
	}
	x.forms[cs] = n
	x.mu.Unlock()
	req := SpawnRequest{Kind: kind, ICAO: icao, Runway: m.Runway, Stand: -1, Model: model, Tail: cs, Procedure: true, ProcName: m.Star}
	if kind == "arrival" {
		req.InjectApproach = true
	} else {
		req.PushInMin = cmp.Or(m.InMin, 5)
	}
	rwy, err := w.spawnFor(req)
	if err != nil {
		x.mu.Lock()
		delete(x.forms, cs)
		x.mu.Unlock()
		return SpecialEvent{}, err
	}
	e.Runway, e.Type, e.Model, e.ModelFallback = rwy, typ, model, fallback
	x.mu.Lock()
	id := x.recordLocked(e)
	e = *x.event(id)
	x.mu.Unlock()
	if it := cc.byTail(cs); it != nil {
		it.mu.Lock()
		it.view.Special, it.view.Formation = "military", n
		e.Said = traffic.FormationSaid(cs, n)
		it.mu.Unlock()
		// The leader's first call, the number of aircraft in it (CAP 493 S1
		// Ch4 §15A.2), and the controller's answer.
		if n > 1 {
			pos := traffic.PosApproach
			if kind == "departure" {
				pos = traffic.PosGround
			}
			station, _ := it.station(pos)
			it.say(traffic.FormationCall(pos, station, cs, n))
			it.say(traffic.FormationAck(pos, cs, n))
		}
	}
	cc.log.printf("%-6s special ops: military %s at %s runway %s, formation of %d, %s (%s)", cs, kind, icao, rwy, n, typ, cmp.Or(fallback, "military model"))
	return e, nil
}

// fastJetCrossing starts a crossing: its way straight across the zone,
// passing OffsetNM right of the airport, from fastJetHalfNM before to
// fastJetHalfNM past it, at the level asked for where that meets nobody
// of ours (their planned ways), else the nearest that does not.
func (w *World) fastJetCrossing(cc *controlCenter, x *specialOps, cfg *SpecialOps, l *airport.Layout, m MilitaryMovement, e SpecialEvent) (SpecialEvent, error) {
	trk := 360 * traffic.SpecialRoll(cfg.Seed, "track "+e.Callsign, 0)
	if m.Track != nil {
		trk = math.Mod(*m.Track+360, 360)
	}
	off := cmp.Or(m.OffsetNM, fastJetOffsetNM)
	kts := cmp.Or(m.Kts, cfg.Military.Kts, traffic.FastJetKts)
	want := cmp.Or(m.LevelFt, cfg.Military.LevelFt, fastJetLevelFt)
	clat, clon := calc.DisplaceByHeading(l.Latitude, l.Longitude, trk+90, off*1852)
	slat, slon := calc.DisplaceByHeading(clat, clon, trk+180, fastJetHalfNM*1852)
	elat, elon := calc.DisplaceByHeading(clat, clon, trk, fastJetHalfNM*1852)
	j := &fastJet{cs: e.Callsign, icao: e.ICAO, n: e.Formation, pos: airport.LatLon{Lat: slat, Lon: slon}, end: airport.LatLon{Lat: elat, Lon: elon},
		trk: trk, kts: kts, informed: map[string]bool{}}
	level, who := cc.fastJetLevel(j, want)
	j.alt, j.want = level, level
	now := cc.clock.Now()
	j.at, j.replan = now, now.Add(fastJetReplan)
	e.ModelFallback, e.LevelFt, e.Conflicting, e.Type = "none", level, who, "fast jet"
	x.mu.Lock()
	if x.tracks == nil {
		x.mu.Unlock()
		return SpecialEvent{}, errNoSpecialOps
	}
	x.nextTrackID++
	j.id = specialIDBase + x.nextTrackID%0xFFFF
	j.ev = x.recordLocked(e)
	e = *x.event(j.ev)
	x.tracks[j.cs] = j
	x.mu.Unlock()
	cc.log.printf("%-6s special ops: military crossing of %s, formation of %d, track %03.0f, %.0f kt, %s (asked %s%s)", j.cs, j.icao, j.n, trk, kts, flLog(level), flLog(want), whoMet(who))
	return e, nil
}

func whoMet(who string) string {
	if who == "" {
		return ""
	}
	return ", it would meet " + who
}

// fastJetWay is j's way ahead at level, a point every 10 NM.
func fastJetWay(j *fastJet, level float64) []traffic.RoutePoint {
	way := []traffic.RoutePoint{{Position: j.pos, AltFt: j.alt, Kts: j.kts}}
	left := calc.HaversineNM(j.pos.Lat, j.pos.Lon, j.end.Lat, j.end.Lon)
	for d := 10.0; ; d += 10 {
		d = math.Min(d, left)
		f := 0.0
		if left > 0 {
			f = d / left
		}
		lat, lon := calc.IntermediatePoint(j.pos.Lat, j.pos.Lon, j.end.Lat, j.end.Lon, f)
		way = append(way, traffic.RoutePoint{Position: airport.LatLon{Lat: lat, Lon: lon}, AltFt: level, Kts: j.kts})
		if d >= left {
			break
		}
	}
	return way
}

// fastJetLevel is the level j crosses at: want where its way meets nobody
// of ours, else the nearest 1000 ft step from it that does not (above
// first), between fastJetMinFt and fastJetMaxFt; the one it would meet
// at want.
func (cc *controlCenter) fastJetLevel(j *fastJet, want float64) (float64, string) {
	if cc.plannedTraffic == nil {
		return want, ""
	}
	others, plans := cc.plannedTraffic(j.cs)
	first := ""
	for i := 0; i <= 2*int((fastJetMaxFt-fastJetMinFt)/1000); i++ {
		step := float64((i+1)/2) * 1000
		if i%2 == 0 {
			step = -step
		}
		l := want - step
		if i == 0 {
			l = want
		}
		if l < fastJetMinFt || l > fastJetMaxFt {
			continue
		}
		save := j.alt
		j.alt = l
		who := meetsAlong(j.cs, fastJetWay(j, l), others, plans)
		j.alt = save
		if who == "" {
			return l, first
		}
		if i == 0 {
			first = who
		}
	}
	return want, first
}

// isVIP reports whether tail is a VIP under way.
func (cc *controlCenter) isVIP(tail string) bool {
	x := cc.specialops()
	if x == nil {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.cfg != nil && x.vips[strings.ToUpper(tail)] != nil
}

// specialSequence is a runway's priorities (prio, with the VIPs at icao),
// its protected landings and closed windows for the sequencer; prio alone
// with none in force.
func (cc *controlCenter) specialSequence(now time.Time, icao, end string, prio map[string]bool) (map[string]bool, map[string]traffic.Protection, []traffic.TimeWindow) {
	x := cc.specialops()
	if x == nil {
		return prio, nil, nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil || len(x.vips) == 0 {
		return prio, nil, nil
	}
	var prot map[string]traffic.Protection
	var closed []traffic.TimeWindow
	for _, v := range x.vips {
		if !v.onRunway(icao, end) {
			continue
		}
		if v.movement == "arrival" {
			if prot == nil {
				prio = maps.Clone(prio) // the caller's left as it was
				if prio == nil {
					prio = map[string]bool{}
				}
			}
			prio[v.cs] = true
			if prot == nil {
				prot = map[string]traffic.Protection{}
			}
			prot[v.cs] = traffic.Protection{Before: v.before, After: v.after, Why: v.why}
			continue
		}
		if from, to, ok := v.window(now); ok {
			closed = append(closed, traffic.TimeWindow{From: from, To: to, Why: v.why})
		}
	}
	return prio, prot, closed
}

// specialBlocks is why no departure but a VIP lines up or takes off on
// runway at icao now ("" none): a VIP's window (its take-off within
// specialLineUpLead would fall in it), or a crossing within HoldNM of the
// airport.
func (x *specialOps) specialBlocks(now time.Time, icao, runway string, at airport.LatLon) (string, string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return "", ""
	}
	for _, v := range x.vips {
		if !v.onRunway(icao, runway) {
			continue
		}
		if from, to, ok := v.window(now); ok && !now.Add(specialLineUpLead).Before(from) && now.Before(to) {
			return v.cs, v.why
		}
	}
	// A crossing within HoldNM, or closing within twice that: a departure
	// rolling now would climb into its way.
	hold := cmp.Or(x.cfg.Military.HoldNM, fastJetHoldNM)
	for _, j := range x.tracks {
		if j.icao != icao {
			continue
		}
		d := calc.HaversineNM(j.pos.Lat, j.pos.Lon, at.Lat, at.Lon)
		lat, lon := calc.DisplaceByHeading(j.pos.Lat, j.pos.Lon, j.trk, j.kts/60*1852)
		closing := calc.HaversineNM(lat, lon, at.Lat, at.Lon) < d
		if d <= hold || closing && d <= 2*hold {
			return j.cs, traffic.CrossingReason + " " + j.cs
		}
	}
	return "", ""
}

// specialFilter is tails cleared to line up or for take-off on runway at
// icao less those held for a special movement (specialBlocks), said
// waiting in c; one cleared already, or a VIP, goes on.
func (t *towers) specialFilter(icao, runway string, tails []string, c *traffic.RunwayClearances, ours map[string]*controlled) []string {
	x := t.cc.specialops()
	if x == nil || x.config() == nil || len(tails) == 0 {
		return tails
	}
	var at airport.LatLon
	if g, err := t.cc.graph(icao); err == nil {
		at = airport.LatLon{Lat: g.Layout.Latitude, Lon: g.Layout.Longitude}
	}
	now := t.cc.clock.Now()
	var keep []string
	for _, tail := range tails {
		if ours[tail] == nil || t.departureCleared(tail) || t.cc.isVIP(tail) || ours[tail].dep == nil {
			keep = append(keep, tail)
			continue
		}
		who, why := x.specialBlocks(now, icao, runway, at)
		if who == "" || who == tail {
			keep = append(keep, tail)
			continue
		}
		if c.Waiting == nil {
			c.Waiting = map[string]string{}
		}
		c.Waiting[tail] = why
		x.mu.Lock()
		if v := x.vips[who]; v != nil {
			x.heldAtRunway(v.ev, tail, now)
		} else if j := x.tracks[who]; j != nil {
			x.heldAtRunway(j.ev, tail, now)
		}
		x.mu.Unlock()
	}
	return keep
}

// specialFilterBehind drops from a conditional line-up's departures those
// held for a special movement.
func (t *towers) specialFilterBehind(icao, runway string, m map[string]string, c *traffic.RunwayClearances, ours map[string]*controlled) {
	if len(m) == 0 {
		return
	}
	tails := make([]string, 0, len(m))
	for tail := range m {
		tails = append(tails, tail)
	}
	slices.Sort(tails)
	keep := t.specialFilter(icao, runway, tails, c, ours)
	for _, tail := range tails {
		if !slices.Contains(keep, tail) {
			delete(m, tail)
		}
	}
}

// heldAtRunway notes tail held at the runway for event id since (x.mu
// held): the delay grows each look.
func (x *specialOps) heldAtRunway(id int, tail string, now time.Time) {
	if x.held == nil {
		return // turned off meanwhile
	}
	key := "runway " + tail
	h, ok := x.held[key]
	if !ok {
		x.held[key] = specialHold{since: now}
		return
	}
	x.delay(id, tail, "runway", now.Sub(h.since))
}

// holdForSpecial is whether ground holds a departure's push or start-up
// (req) for a VIP movement: its take-off, by its own estimate (flowTaxi),
// would come within a VIP's window on its runway. Told "negative. Expect
// 4 minutes delay due special flight" (CAP 413 §4.11) once and asked again
// every flowEvery; its time come, approved as ever. A VIP itself is never
// held.
func (it *controlled) holdForSpecial(req string) bool {
	x := it.cc.specialops()
	if x == nil || x.config() == nil || it.dep == nil || it.cc.isVIP(it.Tail) {
		return false
	}
	taxi := it.flowTaxi(nil)
	it.mu.Lock()
	icao, rwy := strings.ToUpper(it.ICAO), it.view.Runway
	it.mu.Unlock()
	now := it.cc.clock.Now()
	tail := strings.ToUpper(it.Tail)
	x.mu.Lock()
	if x.cfg == nil {
		x.mu.Unlock()
		return false
	}
	etot, vip := now.Add(taxi), ""
	for range len(x.vips) + 1 {
		moved := false
		for _, v := range x.vips {
			if !v.onRunway(icao, rwy) {
				continue
			}
			if from, to, ok := v.window(now); ok && !etot.Before(from.Add(-specialHoldMargin)) && etot.Before(to) {
				etot, vip, moved = to, v.cs, true
			}
		}
		if !moved {
			break
		}
	}
	h, was := x.held[tail]
	if vip == "" {
		if was {
			delete(x.held, tail)
			if v := x.vips[h.vip]; v != nil {
				x.delay(v.ev, tail, "stand", now.Sub(h.since))
			}
		}
		x.mu.Unlock()
		if was {
			it.mu.Lock()
			if strings.HasPrefix(it.view.GroundHeld, traffic.SpecialReason) {
				it.view.GroundHeld = ""
			}
			it.mu.Unlock()
			it.cc.log.printf("%-6s special ops: start-up released, held %s", it.Tail, now.Sub(h.since).Round(time.Second))
		}
		return false
	}
	release := etot.Add(-taxi)
	reason := x.cfg.reason()
	if !was {
		x.held[tail] = specialHold{since: now, vip: vip}
	}
	if v := x.vips[vip]; v != nil && was {
		x.delay(v.ev, tail, "stand", now.Sub(h.since))
	}
	x.mu.Unlock()
	it.mu.Lock()
	it.view.GroundHeld = reason + " " + vip
	it.mu.Unlock()
	if !was {
		mins := pushDelayMin(release.Sub(now), true)
		it.cc.log.printf("%-6s special ops: start-up held %d min for %s (take-off estimate in its window)", it.Tail, mins, vip)
		it.say(traffic.SpecialHeld(it.Tail, mins, reason))
	}
	next := now.Add(flowEvery)
	if release.Before(next) {
		next = release
	}
	it.cc.pending.later(next, func() { it.askGround(req) })
	return true
}

// specialState follows our aircraft's states for the special movements: a
// VIP's touchdown or take-off roll (its window from then).
func (cc *controlCenter) specialState(tail, state string) {
	x := cc.specialops()
	if x == nil {
		return
	}
	now := cc.clock.Now()
	x.mu.Lock()
	defer x.mu.Unlock()
	v := x.vips[strings.ToUpper(tail)]
	if x.cfg == nil || v == nil || !v.done.IsZero() {
		return
	}
	if v.movement == "arrival" && state == traffic.ArrivalRollout.String() || v.movement == "departure" && state == traffic.TaxiDeparting.String() {
		v.done = now
		if e := x.event(v.ev); e != nil {
			e.WindowFrom, e.WindowTo = v.done.Add(-v.before), v.done.Add(v.after)
		}
		cc.log.printf("%-6s special ops: VIP %s at %s, runway its own till %s", v.cs, map[string]string{"arrival": "landed", "departure": "rolling"}[v.movement], now.UTC().Format("15:04:05"), v.done.Add(v.after).UTC().Format("15:04:05"))
	}
}

// specialGone notes one of ours gone (removed, parked, done).
func (cc *controlCenter) specialGone(tail string) {
	x := cc.specialops()
	if x == nil {
		return
	}
	now := cc.clock.Now()
	x.mu.Lock()
	defer x.mu.Unlock()
	cs := strings.ToUpper(tail)
	if v := x.vips[cs]; v != nil && v.done.IsZero() {
		x.ended(v.ev, now)
		delete(x.vips, cs)
	}
	delete(x.held, cs)
}

// formationElements are the words that follow t to a formation: its
// elements cleared to land in turn after the leader's landing clearance
// (CAP 413 §10.54).
func (it *controlled) formationElements(t traffic.Transmission) []traffic.Transmission {
	if t.Pilot || t.Intent != traffic.IntentLanding {
		return nil
	}
	x := it.cc.specialops()
	if x == nil {
		return nil
	}
	x.mu.Lock()
	n := x.forms[strings.ToUpper(t.Callsign)]
	on := x.cfg != nil
	x.mu.Unlock()
	if !on || n < 2 {
		return nil
	}
	var out []traffic.Transmission
	for e := 2; e <= n; e++ {
		el := traffic.FormationElementLanding(t.Callsign, e)
		el.Frequency = t.Frequency
		out = append(out, el)
	}
	return out
}

// specialAircraft are the crossings as the conflict watch sees aircraft:
// other traffic, never steered, ours kept clear of it.
func (cc *controlCenter) specialAircraft(now time.Time) []traffic.TrackedAircraft {
	x := cc.specialops()
	if x == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil || len(x.tracks) == 0 {
		return nil
	}
	out := make([]traffic.TrackedAircraft, 0, len(x.tracks))
	for _, j := range x.tracks {
		out = append(out, traffic.TrackedAircraft{Observation: traffic.Observation{ObjectID: j.id, Tail: j.cs, Title: "military fast jet", Position: j.pos,
			AltFt: j.alt, AGLFt: j.alt, GroundKts: j.kts, Heading: j.trk, VSFpm: j.vs()}, Phase: traffic.PhaseEnroute, Updated: now})
	}
	slices.SortFunc(out, func(a, b traffic.TrackedAircraft) int { return strings.Compare(a.Tail, b.Tail) })
	return out
}

// specialTraffic are the crossings as the map shows traffic (Virtual: no
// simulator object).
func (cc *controlCenter) specialTraffic(now time.Time) []Traffic {
	var out []Traffic
	for _, a := range cc.specialAircraft(now) {
		out = append(out, Traffic{ObjectID: a.ObjectID, Title: a.Title, Tail: a.Tail, State: "crossing", Latitude: a.Position.Lat, Longitude: a.Position.Lon,
			AGL: a.AltFt, Alt: a.AltFt, GroundKts: a.GroundKts, Heading: a.Heading, VerticalFpm: a.VSFpm, Virtual: true})
	}
	return out
}

// vs is j's vertical speed: toward the level it wants.
func (j *fastJet) vs() float64 {
	switch {
	case j.want > j.alt+1:
		return traffic.FastJetVSFpm
	case j.want < j.alt-1:
		return -traffic.FastJetVSFpm
	}
	return 0
}

// specialTick (each second): the VIPs' landing estimates and the delays
// they cause, the arrivals told their delay, the crossings flown on (their
// level planned again where ours would meet them) and their traffic
// information said, and in mode random the movements started.
func (cc *controlCenter) specialTick(now time.Time, airports []string) {
	x := cc.specialops()
	if x == nil {
		return
	}
	x.mu.Lock()
	cfg := x.cfg
	x.mu.Unlock()
	if cfg == nil {
		return
	}
	cc.vipTick(now, x, cfg)
	cc.fastJetTick(now, x, cfg)
	cc.randomSpecial(now, x, cfg, airports)
}

// vipTick follows the VIPs: an arrival's landing from its sequence, a
// departure's take-off estimate; the arrivals it moves (their delay noted,
// and said once, a minute or more); a VIP's window over: its event ended.
func (cc *controlCenter) vipTick(now time.Time, x *specialOps, cfg *SpecialOps) {
	x.mu.Lock()
	vips := make([]vipMove, 0, len(x.vips))
	for _, v := range x.vips {
		vips = append(vips, *v)
	}
	x.mu.Unlock()
	type tell struct {
		it   *controlled
		mins int
	}
	var says []tell
	for _, v := range vips {
		eta := v.eta
		var seq []traffic.SequenceEntry
		if cc.sequencesAt != nil {
			seq = cc.sequencesAt(v.icao)[v.end]
		}
		if v.movement == "arrival" {
			for _, e := range seq {
				if e.Callsign == v.cs {
					eta = e.Landing
				}
			}
		} else if it := cc.byTail(v.cs); it != nil && v.done.IsZero() {
			taxi := it.flowTaxi(nil)
			it.mu.Lock()
			push, onStand := it.pushAt, it.view.State == traffic.TaxiAwaitingPushback.String()
			it.mu.Unlock()
			// On its stand: its push and taxi time; off it, the estimate it
			// had, or a minute from now if later (its window never moves up
			// at once under the arrivals planned before it).
			switch {
			case onStand && push.After(now):
				eta = push.Add(taxi)
			case onStand:
				eta = now.Add(taxi)
			case eta.IsZero() || eta.Before(now.Add(time.Minute)):
				eta = maxTime(eta, now.Add(time.Minute))
			}
		}
		x.mu.Lock()
		mv := x.vips[v.cs]
		if mv == nil {
			x.mu.Unlock()
			continue
		}
		mv.eta = eta
		if from, to, ok := mv.window(now); ok {
			if e := x.event(mv.ev); e != nil {
				e.WindowFrom, e.WindowTo = from, to
				zoneAt := cmp.Or(mv.done, eta)
				e.ZoneFrom, e.ZoneTo = zoneAt.Add(-traffic.VIPZoneBefore), zoneAt.Add(traffic.VIPZoneAfter)
			}
			if !mv.done.IsZero() && now.After(to) {
				x.ended(mv.ev, now)
				delete(x.vips, v.cs)
				cc.log.printf("%-6s special ops: VIP window over at %s", v.cs, v.icao)
			}
		}
		var due []traffic.SequenceEntry
		for _, e := range seq {
			if e.SpacingWhy != v.why || e.Callsign == v.cs {
				continue
			}
			x.delay(mv.ev, e.Callsign, "approach", e.Delay)
			if !x.told[e.Callsign] && e.Delay >= time.Minute {
				due = append(due, e)
			}
		}
		x.mu.Unlock()
		for _, e := range due {
			it := cc.byTail(e.Callsign)
			if it == nil || it.arr == nil {
				continue
			}
			x.mu.Lock()
			told := x.told == nil || x.told[e.Callsign] // nil: turned off meanwhile
			if !told {
				x.told[e.Callsign] = true
			}
			x.mu.Unlock()
			if !told {
				says = append(says, tell{it, int(math.Round(e.Delay.Minutes()))})
			}
		}
	}
	for _, s := range says {
		s.it.mu.Lock()
		pos := s.it.atc
		s.it.mu.Unlock()
		if pos == "" {
			pos = traffic.PosApproach
		}
		if pos != traffic.PosApproach && pos != traffic.PosCenter {
			continue // with the tower already: its landing is next, nothing to tell
		}
		cc.log.printf("%-6s special ops: delayed %d min for a VIP, told", s.it.Tail, s.mins)
		s.it.say(traffic.SpecialDelay(pos, s.it.Tail, s.mins, cfg.reason()))
	}
}

// fastJetTick flies the crossings on, plans their level again where ours
// would meet them, tells ours near one of it, and ends those at the end of
// their way.
func (cc *controlCenter) fastJetTick(now time.Time, x *specialOps, cfg *SpecialOps) {
	x.mu.Lock()
	var jets []*fastJet
	for _, j := range x.tracks {
		jets = append(jets, j)
	}
	x.mu.Unlock()
	if len(jets) == 0 {
		return
	}
	slices.SortFunc(jets, func(a, b *fastJet) int { return strings.Compare(a.cs, b.cs) })
	infoNM := cmp.Or(cfg.Military.InfoNM, fastJetInfoNM)
	infoFt := cmp.Or(cfg.Military.InfoFt, fastJetInfoFt)
	air := cc.world.Aircraft()
	for _, j := range jets {
		x.mu.Lock()
		dt := now.Sub(j.at).Seconds()
		j.at = now
		step := j.kts * dt / 3600
		left := calc.HaversineNM(j.pos.Lat, j.pos.Lon, j.end.Lat, j.end.Lon)
		if left <= step || left < 0.5 {
			delete(x.tracks, j.cs)
			x.ended(j.ev, now)
			x.mu.Unlock()
			cc.log.printf("%-6s special ops: military crossing at the end of its way", j.cs)
			continue
		}
		f := step / left
		lat, lon := calc.IntermediatePoint(j.pos.Lat, j.pos.Lon, j.end.Lat, j.end.Lon, f)
		j.pos = airport.LatLon{Lat: lat, Lon: lon}
		j.trk = calc.BearingDegrees(j.pos.Lat, j.pos.Lon, j.end.Lat, j.end.Lon)
		if dz := traffic.FastJetVSFpm * dt / 60; j.want > j.alt {
			j.alt = math.Min(j.want, j.alt+dz)
		} else if j.want < j.alt {
			j.alt = math.Max(j.want, j.alt-dz)
		}
		replan := !now.Before(j.replan)
		if replan {
			j.replan = now.Add(fastJetReplan)
		}
		jj := *j
		x.mu.Unlock()
		// Ours that would meet it now (a departure since airborne, an
		// arrival since come): its level planned again, smoothly.
		if replan && cc.plannedTraffic != nil {
			others, plans := cc.plannedTraffic(jj.cs)
			if who := meetsAlong(jj.cs, fastJetWay(&jj, jj.want), others, plans); who != "" {
				if l, _ := cc.fastJetLevel(&jj, jj.want); l != jj.want {
					x.mu.Lock()
					j.want = l
					if e := x.event(j.ev); e != nil {
						e.LevelFt = l
					}
					x.mu.Unlock()
					cc.log.printf("%-6s special ops: crossing to %s, %s would meet it at %s", jj.cs, flLog(l), who, flLog(jj.want))
				}
			}
		}
		cc.fastJetInfo(now, x, j, jj, air, infoNM, infoFt)
	}
}

// fastJetInfo tells ours near crossing jj of it once (CAP 413 §5.22–§5.25,
// CAP 493 S1 Ch6 §16.2): within infoNM, closing, and within infoFt.
func (cc *controlCenter) fastJetInfo(now time.Time, x *specialOps, j *fastJet, jj fastJet, air []traffic.TrackedAircraft, infoNM, infoFt float64) {
	for _, a := range air {
		if !a.Ours || a.Grounded() || jj.informed[a.Tail] {
			continue
		}
		nm := calc.HaversineNM(a.Position.Lat, a.Position.Lon, jj.pos.Lat, jj.pos.Lon)
		if nm > infoNM || math.Abs(a.AltFt-jj.alt) > infoFt {
			continue
		}
		// Closing: a minute on, nearer.
		lat, lon := calc.DisplaceByHeading(jj.pos.Lat, jj.pos.Lon, jj.trk, jj.kts/60*1852)
		alat, alon := calc.DisplaceByHeading(a.Position.Lat, a.Position.Lon, a.Heading, a.GroundKts/60*1852)
		if calc.HaversineNM(alat, alon, lat, lon) >= nm {
			continue
		}
		it := cc.byTail(a.Tail)
		if it == nil || it.object() != a.ObjectID {
			continue
		}
		it.mu.Lock()
		pos := it.atc
		it.mu.Unlock()
		if pos == "" || pos == traffic.PosGround || pos == traffic.PosDelivery {
			pos = traffic.PosApproach
		}
		clock, dist, dir := traffic.TrafficRelative(a.Position, a.Heading, jj.pos, jj.trk)
		x.mu.Lock()
		j.informed[a.Tail] = true
		if e := x.event(j.ev); e != nil && !slices.Contains(e.Informed, a.Tail) {
			e.Informed = append(e.Informed, a.Tail)
		}
		x.mu.Unlock()
		cc.log.printf("%-6s special ops: told of crossing %s, %.0f NM, %+.0f ft", a.Tail, jj.cs, nm, jj.alt-a.AltFt)
		it.say(traffic.FastJetTraffic(pos, a.Tail, clock, dist, dir, jj.n, jj.alt-a.AltFt))
	}
}

// randomSpecial starts the movements of mode random: each kind on its own
// clock (its mean time, half to one and a half of it apart, seeded), at
// one of its airports with a tower.
func (cc *controlCenter) randomSpecial(now time.Time, x *specialOps, cfg *SpecialOps, airports []string) {
	if cfg.Mode != traffic.SpecialRandom {
		return
	}
	x.mu.Lock()
	w := x.w
	due := func(next *time.Time, kind string, everyMin float64, off bool) bool {
		every := traffic.SpecialEvery(kind, cfg.Level)
		if everyMin > 0 {
			every = time.Duration(everyMin * float64(time.Minute))
		}
		if off {
			return false
		}
		if next.IsZero() {
			*next = now.Add(time.Duration((0.5 + traffic.SpecialRoll(cfg.Seed, kind+" first", 0)) * float64(every)))
			return false
		}
		if now.Before(*next) {
			return false
		}
		*next = now.Add(time.Duration((0.5 + traffic.SpecialRoll(cfg.Seed, kind+" next", x.random)) * float64(every)))
		return true
	}
	vip := due(&x.nextVIP, "vip", cfg.VIP.EveryMin, cfg.VIP.Off)
	mil := due(&x.nextMil, "military", cfg.Military.EveryMin, cfg.Military.Off)
	n := x.random
	x.mu.Unlock()
	if w == nil || !vip && !mil {
		return
	}
	pick := func(list []string, key string) string {
		var ok []string
		for _, icao := range cc.specialAirports(list, airports) {
			if g, err := cc.graph(icao); err == nil && g.Layout.Controlled() {
				ok = append(ok, icao)
			}
		}
		if len(ok) == 0 {
			return ""
		}
		return ok[int(traffic.SpecialRoll(cfg.Seed, key, n)*float64(len(ok)))%len(ok)]
	}
	if vip {
		if icao := pick(cfg.VIP.Airports, "vip airport"); icao != "" {
			kind := "arrival"
			if traffic.SpecialRoll(cfg.Seed, "vip kind", n) < 0.5 {
				kind = "departure"
			}
			go func() {
				if _, err := w.VIPMovement(VIPMovement{Kind: kind, ICAO: icao}); err != nil {
					cc.log.printf("special ops: random VIP %s at %s: %v", kind, icao, err)
				}
			}()
		}
	}
	if mil {
		if icao := pick(cfg.Military.Airports, "military airport"); icao != "" {
			kind := "transit"
			switch u := traffic.SpecialRoll(cfg.Seed, "military kind", n); {
			case u > 0.85:
				kind = "departure"
			case u > 0.6:
				kind = "arrival"
			}
			most := cmp.Or(cfg.Military.Formation, 4)
			sizes := []int{1, 2, 4}
			size := sizes[int(traffic.SpecialRoll(cfg.Seed, "formation", n)*3)%3]
			go func() {
				if _, err := w.MilitaryMovement(MilitaryMovement{Kind: kind, ICAO: icao, Formation: min(size, most)}); err != nil {
					cc.log.printf("special ops: random military %s at %s: %v", kind, icao, err)
				}
			}()
		}
	}
}

// specialAirports is list, or the scheduled airports and the ones of ours
// flying (none listed).
func (cc *controlCenter) specialAirports(list, scheduled []string) []string {
	if len(list) > 0 {
		return list
	}
	seen := map[string]bool{}
	var out []string
	for _, icao := range scheduled {
		if icao = strings.ToUpper(icao); !seen[icao] {
			seen[icao] = true
			out = append(out, icao)
		}
	}
	for _, it := range cc.snapshotItems() {
		icao := strings.ToUpper(it.ICAO)
		if !seen[icao] {
			seen[icao] = true
			out = append(out, icao)
		}
	}
	slices.Sort(out)
	return out
}
