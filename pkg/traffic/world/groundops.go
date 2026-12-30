package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Ground disruptions (weather and real-life operations, step 5;
// docs/traffic-weather.md#ground-disruptions): a runway inspected after a
// rejected take-off (UK CAA CAP 493 S2 Ch1 §30.2: "the runway is to be
// inspected before any other aircraft are allowed to use it") or debris
// reported on it, and birds by a runway. The runway is held meanwhile, as
// HoldRunway holds it (closures.go): no line-up, take-off or landing on
// it, ours on a short final go around, the runway in use kept. The
// inspection vehicle asks to enter and reports vacated in CAP 413's words
// (§4.133, §4.134); the hold ends with its "runway vacated". Opt-in: with
// none set (nil, or mode off) nothing of it, the traffic as before. The
// numbers and the words are traffic's (groundops.go, radio_ground.go).

// GroundOps is the ground disruptions a host or game sets (SetGroundOps,
// PUT /api/ground-ops). Every number set overrides the level's on its own.
type GroundOps struct {
	Mode traffic.GroundMode `json:"mode"`
	// Level: fun, standard ("" too) or simulation (traffic.GroundLevelOf).
	Level traffic.WxLevel `json:"level,omitempty"`
	// Seed: the generated events' seed and the inspections' draws.
	Seed uint64 `json:"seed,omitempty"`
	// AfterReject: a take-off rejected on its roll has its runway inspected
	// (CAP 493 S2 Ch1 §30.2); nil true.
	AfterReject *bool `json:"afterReject,omitempty"`
	// InspectionMin, DebrisExtraMin: minutes on the runway, and more when
	// debris is found; 0 the level's.
	InspectionMin  float64 `json:"inspectionMin,omitempty"`
	DebrisExtraMin float64 `json:"debrisExtraMin,omitempty"`
	// DebrisShare: of the inspections after a rejected take-off, the share
	// finding debris; nil the level's.
	DebrisShare *float64 `json:"debrisShare,omitempty"`
	// DebrisPerHour, BirdsPerHour: generated at each airport (mode random);
	// nil the level's.
	DebrisPerHour *float64 `json:"debrisPerHour,omitempty"`
	BirdsPerHour  *float64 `json:"birdsPerHour,omitempty"`
	// ReturnsPerHour: returns to stand generated at each airport (mode
	// random); nil the level's.
	ReturnsPerHour *float64 `json:"returnsPerHour,omitempty"`
	// BirdsMin: how long a flock's caution stands; 0 the level's.
	// DispersalMin: the runway held for the dispersal from the report; nil
	// the level's, 0 none.
	BirdsMin     float64  `json:"birdsMin,omitempty"`
	DispersalMin *float64 `json:"dispersalMin,omitempty"`
	// Events: the host's own, AtMin minutes after it is set.
	Events []traffic.GroundEvent `json:"events,omitempty"`
}

// normalized is o checked and tidied, nil when it does nothing (nil, mode
// off).
func (o *GroundOps) normalized() (*GroundOps, error) {
	if o == nil {
		return nil, nil
	}
	c := *o
	var err error
	if c.Mode, err = traffic.ParseGroundMode(string(c.Mode)); err != nil {
		return nil, err
	}
	if !c.Mode.Active() {
		return nil, nil
	}
	if c.Level, err = traffic.ParseWxLevel(string(c.Level)); err != nil {
		return nil, err
	}
	neg := func(name string, v float64) error {
		if v < 0 || math.IsNaN(v) {
			return fmt.Errorf("ground ops: %s %v", name, v)
		}
		return nil
	}
	for name, v := range map[string]float64{"inspectionMin": c.InspectionMin, "debrisExtraMin": c.DebrisExtraMin, "birdsMin": c.BirdsMin} {
		if err := neg(name, v); err != nil {
			return nil, err
		}
	}
	for name, p := range map[string]*float64{"debrisShare": c.DebrisShare, "debrisPerHour": c.DebrisPerHour, "birdsPerHour": c.BirdsPerHour, "returnsPerHour": c.ReturnsPerHour, "dispersalMin": c.DispersalMin} {
		if p != nil {
			if err := neg(name, *p); err != nil {
				return nil, err
			}
		}
	}
	if c.DebrisShare != nil && *c.DebrisShare > 1 {
		return nil, fmt.Errorf("ground ops: debrisShare %v: 0 to 1", *c.DebrisShare)
	}
	c.Events = slices.Clone(c.Events)
	for i, e := range c.Events {
		if c.Events[i].Kind, err = traffic.ParseGroundKind(string(e.Kind)); err != nil {
			return nil, err
		}
		c.Events[i].ICAO = strings.ToUpper(strings.TrimSpace(e.ICAO))
		c.Events[i].Runway = strings.ToUpper(strings.TrimSpace(e.Runway))
		c.Events[i].Tail = strings.ToUpper(strings.TrimSpace(e.Tail))
		if c.Events[i].ICAO == "" {
			return nil, fmt.Errorf("ground ops: event %d: an airport", i)
		}
		if err := neg(fmt.Sprintf("event %d atMin", i), e.AtMin); err != nil {
			return nil, err
		}
	}
	return &c, nil
}

// numbers are the level's numbers with c's own over them.
func (c *GroundOps) numbers() traffic.GroundLevel {
	n := traffic.GroundLevelOf(c.Level)
	mins := func(m float64) time.Duration { return time.Duration(m * float64(time.Minute)) }
	if c.InspectionMin > 0 {
		n.Inspection = mins(c.InspectionMin)
	}
	if c.DebrisExtraMin > 0 {
		n.DebrisExtra = mins(c.DebrisExtraMin)
	}
	if c.DebrisShare != nil {
		n.DebrisShare = *c.DebrisShare
	}
	if c.DebrisPerHour != nil {
		n.DebrisPerHour = *c.DebrisPerHour
	}
	if c.BirdsPerHour != nil {
		n.BirdsPerHour = *c.BirdsPerHour
	}
	if c.ReturnsPerHour != nil {
		n.ReturnsPerHour = *c.ReturnsPerHour
	}
	if c.BirdsMin > 0 {
		n.BirdsFor = mins(c.BirdsMin)
	}
	if c.DispersalMin != nil {
		n.Dispersal = mins(*c.DispersalMin)
	}
	return n
}

// afterReject reports a rejected take-off inspected.
func (c *GroundOps) afterReject() bool { return c.AfterReject == nil || *c.AfterReject }

// gndOps is the ground disruptions of a World.
type gndOps struct {
	mu  sync.Mutex
	cfg *GroundOps // nil: none
	// setAt: when the config was set (the events' minutes count from it).
	setAt time.Time
	// due: the events still to come, by their time.
	due []gndDue
	// genHours: by airport, the hours generated (mode random).
	genHours map[string]int
	// insp: the inspections, by "ICAO 06/24"; birds: the flocks the same.
	insp  map[string]*gndInspection
	birds map[string]*gndBirds
	// holds: the runways held for them, how many reasons each ("ICAO
	// 06/24"); own: held by us (not the host's already).
	holds map[string]int
	own   map[string]bool
	// count: the inspections and flocks so far (the seeded draws), by
	// "ICAO 06/24" and "ICAO" .
	count map[string]int
	// told: the crews told of a flock, by "tail ICAO 06/24 n".
	told map[string]bool
	// recent: the inspections ended, the last gndRecentMax.
	recent []GroundInspectionView
	// returns: the returns to stand under way, by call sign
	// (groundreturn.go); recentReturns the last gndRecentMax ended;
	// dropped: those under way when turned off, to taxi on.
	returns       map[string]*gndReturn
	recentReturns []GroundReturnView
	dropped       []*gndReturn
}

const gndRecentMax = 10

// gndMissedBy: a generated event this far in the past when planned is left
// out (its hour planned late).
const gndMissedBy = 5 * time.Second

type gndDue struct {
	ev  traffic.GroundEvent
	at  time.Time
	why string
}

// gndInspection is a runway's inspection.
type gndInspection struct {
	icao, runway, end string // the runway ("06/24") and the end said
	vehicle, hold     string
	reason            string
	phase             string // gndWaiting, gndAsked, gndOn
	since, freeAt     time.Time
	entered, until    time.Time
	debris, found     bool // found on it (drawn or reported); said
}

const (
	gndWaiting = "waiting" // the runway not free yet, or the vehicle on its way
	gndAsked   = "asked"   // the vehicle asked to enter
	gndOn      = "on runway"
)

// gndBirds is a flock by a runway.
type gndBirds struct {
	icao, runway, end, side string
	n                       int
	since, until, dispersal time.Time
	held                    bool
}

func (k *core) gndOps() *gndOps {
	k.gndOnce.Do(func() { k.gnd = &gndOps{} })
	return k.gnd
}

func (cc *controlCenter) gndops() *gndOps {
	if cc == nil || cc.core == nil {
		return nil
	}
	return cc.core.gndOps()
}

// active reports ground disruptions set.
func (x *gndOps) active() bool {
	if x == nil {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.cfg != nil
}

// SetGroundOps sets the ground disruptions (GroundOps); nil or mode off:
// none, the runways held for them released, the traffic as without them.
// A new config keeps the inspections and flocks under way (they end by
// their own times); its events and the generated ones are planned anew.
// An error for a mode, level or kind not known, or a negative number:
// nothing changes then.
func (w *World) SetGroundOps(o *GroundOps) error {
	c, err := o.normalized()
	if err != nil {
		return err
	}
	k := w.st.core
	x := k.gndOps()
	now := w.Now()
	x.mu.Lock()
	x.cfg, x.setAt, x.due, x.genHours = c, now, nil, map[string]int{}
	var release []string
	if c == nil {
		for key := range x.own {
			release = append(release, key)
		}
		x.insp, x.birds, x.holds, x.own, x.told = nil, nil, nil, nil, nil
		for _, k := range sortedKeys(x.returns) {
			x.dropped = append(x.dropped, x.returns[k])
		}
		x.returns = nil
	} else {
		for _, e := range c.Events {
			x.due = append(x.due, gndDue{ev: e, at: now.Add(time.Duration(e.AtMin * float64(time.Minute))), why: "scripted"})
		}
		x.sortDue()
	}
	x.mu.Unlock()
	sort.Strings(release)
	for _, key := range release {
		icao, rwy, _ := strings.Cut(key, " ")
		k.holdForGround(icao, rwy, false)
	}
	if c == nil {
		k.log.printf("ground ops: off")
		return nil
	}
	k.log.printf("ground ops: %s, level %s, %d events", c.Mode, c.Level, len(c.Events))
	return nil
}

// GroundOps is the ground disruptions set (a copy), nil none.
func (w *World) GroundOps() *GroundOps {
	x := w.st.core.gndOps()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return nil
	}
	c := *x.cfg
	return &c
}

func (x *gndOps) sortDue() {
	sort.SliceStable(x.due, func(i, j int) bool { return x.due[i].at.Before(x.due[j].at) })
}

// ReportGround starts a disruption now (the host's, POST
// /api/ground-ops/event): an inspection, debris or birds at e.ICAO; its
// runway "" the one in use. Refused without ground disruptions.
func (w *World) ReportGround(e traffic.GroundEvent) error {
	k, err := traffic.ParseGroundKind(string(e.Kind))
	if err != nil {
		return err
	}
	e.Kind, e.ICAO, e.Runway, e.AtMin = k, strings.ToUpper(strings.TrimSpace(e.ICAO)), strings.ToUpper(strings.TrimSpace(e.Runway)), 0
	e.Tail = strings.ToUpper(strings.TrimSpace(e.Tail))
	if e.ICAO == "" {
		return errors.New("ground ops: an airport")
	}
	x := w.st.core.gndOps()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return errors.New("ground ops: off")
	}
	x.due = append(x.due, gndDue{ev: e, at: w.Now(), why: "reported"})
	x.sortDue()
	return nil
}

// GroundOpsView is GET /api/ground-ops: the settings and what is under way.
type GroundOpsView struct {
	GroundOps
	Inspections []GroundInspectionView `json:"inspections"`
	Birds       []GroundBirdsView      `json:"birds"`
	// Pending: the events still to come; Recent: the inspections ended.
	Pending []GroundPendingView    `json:"pending"`
	Recent  []GroundInspectionView `json:"recent"`
	// Returns: the returns to stand under way; RecentReturns the last
	// ended (returned, or given up).
	Returns       []GroundReturnView `json:"returns"`
	RecentReturns []GroundReturnView `json:"recentReturns"`
}

// GroundInspectionView is an inspection: the runway held until Vacated.
type GroundInspectionView struct {
	ICAO    string `json:"icao"`
	Runway  string `json:"runway"`
	End     string `json:"end"`
	Vehicle string `json:"vehicle"`
	Reason  string `json:"reason"`
	Phase   string `json:"phase"`
	// DebrisFound: debris found on it (said).
	DebrisFound bool      `json:"debrisFound,omitempty"`
	Since       time.Time `json:"since"`
	Entered     time.Time `json:"entered,omitzero"`
	Until       time.Time `json:"until,omitzero"`
	Vacated     time.Time `json:"vacated,omitzero"`
}

// GroundBirdsView is a flock by a runway.
type GroundBirdsView struct {
	ICAO   string    `json:"icao"`
	Runway string    `json:"runway"`
	End    string    `json:"end"`
	Side   string    `json:"side,omitempty"`
	Since  time.Time `json:"since"`
	Until  time.Time `json:"until"`
	// DispersalUntil: the runway held for the dispersal until then.
	DispersalUntil time.Time `json:"dispersalUntil,omitzero"`
}

// GroundPendingView is an event still to come.
type GroundPendingView struct {
	traffic.GroundEvent
	At time.Time `json:"at"`
}

// GroundOpsNow is the view of GET /api/ground-ops.
func (w *World) GroundOpsNow() GroundOpsView {
	x := w.st.core.gndOps()
	x.mu.Lock()
	defer x.mu.Unlock()
	v := GroundOpsView{Inspections: []GroundInspectionView{}, Birds: []GroundBirdsView{}, Pending: []GroundPendingView{}, Recent: slices.Clone(x.recent),
		Returns: []GroundReturnView{}, RecentReturns: slices.Clone(x.recentReturns)}
	if v.Recent == nil {
		v.Recent = []GroundInspectionView{}
	}
	if v.RecentReturns == nil {
		v.RecentReturns = []GroundReturnView{}
	}
	for _, key := range sortedKeys(x.returns) {
		r := x.returns[key]
		v.Returns = append(v.Returns, GroundReturnView{ICAO: r.icao, Tail: r.tail, Reason: r.why, Phase: r.phase, Since: r.since})
	}
	if x.cfg != nil {
		v.GroundOps = *x.cfg
	} else {
		v.Mode = traffic.GroundOff
	}
	for _, key := range sortedKeys(x.insp) {
		v.Inspections = append(v.Inspections, x.insp[key].view())
	}
	for _, key := range sortedKeys(x.birds) {
		b := x.birds[key]
		v.Birds = append(v.Birds, GroundBirdsView{ICAO: b.icao, Runway: b.runway, End: b.end, Side: b.side, Since: b.since, Until: b.until, DispersalUntil: b.dispersal})
	}
	for _, d := range x.due {
		v.Pending = append(v.Pending, GroundPendingView{GroundEvent: d.ev, At: d.at})
	}
	return v
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *gndInspection) view() GroundInspectionView {
	return GroundInspectionView{ICAO: s.icao, Runway: s.runway, End: s.end, Vehicle: s.vehicle, Reason: s.reason, Phase: s.phase,
		DebrisFound: s.found, Since: s.since, Entered: s.entered, Until: s.until}
}

func registerGroundOps(mux *http.ServeMux, w *World) {
	// GET the settings and what is under way, PUT new ones ({"mode": "off"}
	// or null: none).
	mux.HandleFunc("GET /api/ground-ops", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, w.GroundOpsNow())
	})
	mux.HandleFunc("PUT /api/ground-ops", func(rw http.ResponseWriter, r *http.Request) {
		var o *GroundOps
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.SetGroundOps(o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.GroundOpsNow())
	})
	// POST /api/ground-ops/event {"kind": "inspection"|"debris"|"birds",
	// "icao", "runway", "side"} (ReportGround).
	mux.HandleFunc("POST /api/ground-ops/event", func(rw http.ResponseWriter, r *http.Request) {
		var e traffic.GroundEvent
		if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.ReportGround(e); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.GroundOpsNow())
	})
}

// holdForGround holds runway ("06/24") at icao for a ground disruption, or
// releases it, as HoldRunway does (closures.go), without the host's log
// line: logged by the caller.
func (k *core) holdForGround(icao, runway string, held bool) {
	c := k.closures()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held == nil {
		c.held = map[string][]string{}
	}
	list := slices.DeleteFunc(c.held[icao], func(s string) bool { return s == runway })
	if held {
		list = append(list, runway)
	}
	if len(list) == 0 {
		delete(c.held, icao)
	} else {
		c.held[icao] = list
	}
}

// heldNow reports runway ("06/24") held at icao (HoldRunway or ours).
func (k *core) heldNow(icao, runway string) bool {
	c := k.closures()
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Contains(c.held[icao], runway)
}

// acquire holds key's runway for one more reason (x.mu held); it reports
// whether the hold is new.
func (x *gndOps) acquire(k *core, key string) bool {
	if x.holds == nil {
		x.holds, x.own = map[string]int{}, map[string]bool{}
	}
	x.holds[key]++
	if x.holds[key] > 1 {
		return false
	}
	icao, rwy, _ := strings.Cut(key, " ")
	if k.heldNow(icao, rwy) {
		return false // the host's: left as it is, never released by us
	}
	x.own[key] = true
	k.holdForGround(icao, rwy, true)
	return true
}

// release lets key's runway go for one reason (x.mu held); it reports
// whether the hold ended.
func (x *gndOps) release(k *core, key string) bool {
	if x.holds[key] == 0 {
		return false
	}
	x.holds[key]--
	if x.holds[key] > 0 {
		return false
	}
	delete(x.holds, key)
	if !x.own[key] {
		return false
	}
	delete(x.own, key)
	icao, rwy, _ := strings.Cut(key, " ")
	k.holdForGround(icao, rwy, false)
	return true
}

// groundRejected is a take-off rejected on its roll from runway end at
// icao by tail: its runway inspected (CAP 493 S2 Ch1 §30.2: an incident or
// suspected incident with a tyre failure, a structural failure or a
// turbine engine's malfunction; the reject's cause is not known here, so
// every reject on the roll is taken as one). Only with ground disruptions
// and AfterReject.
func (cc *controlCenter) groundRejected(icao, end, tail string) {
	x := cc.gndops()
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil || !x.cfg.afterReject() {
		return
	}
	x.due = append(x.due, gndDue{ev: traffic.GroundEvent{Kind: traffic.GroundInspection, ICAO: strings.ToUpper(icao), Runway: strings.ToUpper(end)},
		at: cc.clock.Now(), why: "rejected take-off " + tail})
	x.sortDue()
}

// groundTick works out the ground disruptions every second: the events
// due started, the random ones generated an hour at a time, each
// inspection taken a step on, the flocks gone. Nothing per frame.
func (cc *controlCenter) groundTick(now time.Time, airports []string) {
	x := cc.gndops()
	if x == nil {
		return
	}
	// Turned off: the returns not handed on yet taxi on (groundreturn.go).
	x.mu.Lock()
	dropped := x.dropped
	x.dropped = nil
	x.mu.Unlock()
	cc.groundReturnsOff(dropped)
	if !x.active() {
		return
	}
	// Ours, and the airports of our flights (as the weather's, wxTick).
	icaos := slices.Clone(airports)
	cc.mu.Lock()
	for _, it := range cc.items {
		if it.ICAO != "" && !it.finished.Load() {
			icaos = append(icaos, it.ICAO)
		}
	}
	cc.mu.Unlock()
	for i := range icaos {
		icaos[i] = strings.ToUpper(icaos[i])
	}
	sort.Strings(icaos)
	icaos = slices.Compact(icaos)
	x.mu.Lock()
	if x.cfg == nil {
		x.mu.Unlock()
		return
	}
	cfg := *x.cfg
	num := cfg.numbers()
	if cfg.Mode == traffic.GroundRandom && (num.DebrisPerHour > 0 || num.BirdsPerHour > 0 || num.ReturnsPerHour > 0) {
		hour := int(now.Sub(x.setAt) / time.Hour)
		for _, icao := range icaos {
			for x.genHours[icao] <= hour {
				h := x.genHours[icao]
				events := append(traffic.GenerateGround(cfg.Seed, icao, h, num.DebrisPerHour, num.BirdsPerHour), traffic.GenerateReturns(cfg.Seed, icao, h, num.ReturnsPerHour)...)
				for _, e := range events {
					at := x.setAt.Add(time.Duration(e.AtMin * float64(time.Minute)))
					// Gone by already (an airport with no traffic of ours
					// until now): not made up for in a burst.
					if at.Before(now.Add(-gndMissedBy)) {
						continue
					}
					x.due = append(x.due, gndDue{ev: e, at: at, why: "random"})
				}
				x.genHours[icao] = h + 1
			}
		}
		x.sortDue()
	}
	var start []gndDue
	for len(x.due) > 0 && !x.due[0].at.After(now) {
		start = append(start, x.due[0])
		x.due = x.due[1:]
	}
	x.mu.Unlock()
	for _, d := range start {
		cc.groundStart(now, cfg, num, d)
	}
	cc.groundInspections(now, num)
	cc.groundBirdsTick(now)
	cc.groundReturnsTick(now)
}

// groundRunway is event e's runway at icao: the runway ("06/24") and the
// end said (the one in use when on it, else the one named, else the
// first); ok false none.
func (cc *controlCenter) groundRunway(g *airport.Graph, name string) (rwy, end string, ok bool) {
	l := g.Layout
	inUse := cc.activeRunway(g, false)
	if name == "" {
		name = inUse
	}
	first, _, _ := strings.Cut(name, "/")
	r, e, ok := l.RunwayEnd(first)
	if !ok {
		return "", "", false
	}
	end = e.Name
	if inUse == r.Primary.Name || inUse == r.Secondary.Name {
		end = inUse
	}
	return r.Name(), end, true
}

// groundStart starts event d.
func (cc *controlCenter) groundStart(now time.Time, cfg GroundOps, num traffic.GroundLevel, d gndDue) {
	e := d.ev
	icao := strings.ToUpper(e.ICAO)
	g, err := cc.graph(icao)
	if err != nil || g == nil {
		cc.log.printf("ground ops %s: %s not started: no layout", icao, e.Kind)
		return
	}
	if _, nobody := cc.uncontrolled(icao); nobody {
		cc.log.printf("ground ops %s: %s not started: no tower", icao, e.Kind)
		return
	}
	if e.Kind == traffic.GroundReturn {
		cc.groundReturn(now, cfg, icao, e.Tail, d.why) // groundreturn.go
		return
	}
	rwy, end, ok := cc.groundRunway(g, e.Runway)
	if !ok {
		cc.log.printf("ground ops %s: %s not started: no runway %q", icao, e.Kind, e.Runway)
		return
	}
	switch e.Kind {
	case traffic.GroundInspection:
		cc.groundInspect(now, cfg, num, icao, rwy, end, d.why, e.Debris)
	case traffic.GroundDebris:
		cc.log.printf("ground ops %s: debris reported on runway %s (%s)", icao, end, d.why)
		cc.groundSay(icao, traffic.DebrisReport(traffic.GroundOpsCar, end), traffic.VehicleAck(traffic.GroundOpsCar, false))
		cc.groundInspect(now, cfg, num, icao, rwy, end, "debris reported", true)
		cc.groundStopTakeoffs(g, icao, rwy, true)
	case traffic.GroundBirds:
		cc.groundBirds(now, cfg, num, g, icao, rwy, end, e.Side, d.why)
	}
}

// groundSay says the vehicle's call and the tower's answer at icao, in
// turn on the tower's frequency; nothing when quiet (the vehicles' radio
// off, a player in the tower). done, when set, runs once both are said
// (at once when quiet).
func (cc *controlCenter) groundSay(icao string, call, answer traffic.Transmission, done ...func()) {
	finish := func() {
		for _, f := range done {
			f()
		}
	}
	if cc.vehicles().quiet(icao, traffic.PosTower) {
		finish()
		return
	}
	_, freq := cc.stationOf(icao, traffic.PosTower)
	call.Frequency, answer.Frequency = freq, freq
	p := cc.pending
	cc.callAt(icao, traffic.PosTower, call.Callsign, prioVehicle, func() {
		cc.radio.Transmit(icao, call)
		cc.callAt(icao, traffic.PosTower, call.Callsign, prioVehicle, func() {
			cc.radio.Transmit(icao, answer)
			p.later(cc.radio.ClearAt(icao, freq), finish)
		})
	})
}

// groundInspect starts an inspection of runway at icao (end the end said),
// or adds debris to one under way: the runway held from now.
func (cc *controlCenter) groundInspect(now time.Time, cfg GroundOps, num traffic.GroundLevel, icao, rwy, end, why string, debris bool) {
	x := cc.gndops()
	key := icao + " " + rwy
	hold := cc.groundHoldPoint(icao, end)
	x.mu.Lock()
	if x.insp == nil {
		x.insp = map[string]*gndInspection{}
	}
	if s := x.insp[key]; s != nil {
		if debris && !s.debris {
			s.debris = true
			cc.log.printf("ground ops %s: runway %s inspection: debris reported too", icao, end)
		}
		x.mu.Unlock()
		return
	}
	if x.count == nil {
		x.count = map[string]int{}
	}
	n := x.count[key]
	x.count[key] = n + 1
	if !debris && strings.HasPrefix(why, "rejected take-off") {
		debris = traffic.GroundDebrisFound(cfg.Seed, icao, rwy, n, num.DebrisShare)
	}
	used := map[string]bool{}
	for _, s := range x.insp {
		if s.icao == icao {
			used[s.vehicle] = true
		}
	}
	vehicle := traffic.GroundInspector
	for i := 2; used[vehicle]; i++ {
		vehicle = fmt.Sprintf("Checker %d", i)
	}
	s := &gndInspection{icao: icao, runway: rwy, end: end, vehicle: vehicle, hold: hold, reason: why, phase: gndWaiting, since: now, debris: debris}
	x.insp[key] = s
	x.acquire(cc.core, key)
	x.mu.Unlock()
	cc.log.printf("ground ops %s: runway %s held for an inspection (%s)", icao, rwy, why)
	cc.groundStopTakeoffs(nil, icao, rwy, false)
}

// groundHoldPoint is the holding point the inspection vehicle enters end
// by, as said: the named entry nearest its threshold ("" none named; the
// data names the entry taxiways, not the holding points).
func (cc *controlCenter) groundHoldPoint(icao, end string) string {
	g, err := cc.graph(icao)
	if err != nil || g == nil {
		return ""
	}
	entries, err := g.RunwayEntries(end)
	if err != nil {
		return ""
	}
	best, at := "", math.Inf(1)
	for _, e := range entries {
		if e.Taxiway != "" && e.FromThreshold < at {
			best, at = e.Taxiway, e.FromThreshold
		}
	}
	return best
}

// groundStopTakeoffs stops the take-offs on runway at icao for a hold: a
// departure cleared and not rolling has its clearance cancelled (CAP 413
// §4.40: "hold position, cancel take-off"); with debris (stopRolling), one
// rolling below traffic.GroundTakeoffCancelKts is told to stop (CAP 413
// §4.40; CAP 493 S2 Ch1 §16.2, §16.4), a faster one goes on. Ours under
// the tower only, not the player's (gates).
func (cc *controlCenter) groundStopTakeoffs(g *airport.Graph, icao, rwy string, stopRolling bool) {
	if g == nil {
		var err error
		if g, err = cc.graph(icao); err != nil || g == nil {
			return
		}
	}
	cc.mu.Lock()
	items := make([]*controlled, 0, len(cc.items))
	for _, it := range cc.items {
		if it.dep != nil && strings.EqualFold(it.ICAO, icao) && !it.finished.Load() {
			items = append(items, it)
		}
	}
	cc.mu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i].Tail < items[j].Tail })
	for _, it := range items {
		if it.gates.Load() {
			continue
		}
		it.mu.Lock()
		state, ground, kts, end := it.view.State, it.view.OnGround, it.view.GroundSpeed, it.view.Runway
		it.mu.Unlock()
		if r, _, ok := g.Layout.RunwayEnd(end); !ok || r.Name() != rwy {
			continue
		}
		cs := it.Tail
		switch {
		case (state == traffic.TaxiLiningUp.String() || state == traffic.TaxiLinedUp.String()) && it.dep.Cleared("takeoff"):
			if err := cc.do(func() error { return it.act("abort", 0) }); err != nil {
				cc.log.printf("%-6s ground ops: take-off clearance not cancelled: %v", cs, err)
				continue
			}
			cc.log.printf("%-6s ground ops: take-off clearance cancelled, runway %s held", cs, rwy)
			it.say(traffic.CancelTakeoff(cs))
		case stopRolling && state == traffic.TaxiDeparting.String() && ground && kts < traffic.GroundTakeoffCancelKts:
			if err := cc.do(func() error { return it.act("abort", 0) }); err != nil {
				cc.log.printf("%-6s ground ops: not stopped (%.0f kt): %v", cs, kts, err)
				continue
			}
			cc.log.printf("%-6s ground ops: stopped at %.0f kt for the debris", cs, kts)
			it.say(traffic.Stop(cs))
		case stopRolling && state == traffic.TaxiDeparting.String() && ground:
			cc.log.printf("%-6s ground ops: rolling at %.0f kt, %.0f kt or more: the take-off goes on", cs, kts, traffic.GroundTakeoffCancelKts)
		}
	}
}

// groundRunwayFree reports none of ours on runway's pavement at icao.
func (cc *controlCenter) groundRunwayFree(l *airport.Layout, icao, rwy string) bool {
	cc.mu.Lock()
	items := make([]*controlled, 0, len(cc.items))
	for _, it := range cc.items {
		if strings.EqualFold(it.ICAO, icao) && !it.finished.Load() {
			items = append(items, it)
		}
	}
	cc.mu.Unlock()
	for _, it := range items {
		it.mu.Lock()
		p, ground := it.view.Position, it.view.OnGround
		it.mu.Unlock()
		if !ground || p == (airport.LatLon{}) {
			continue
		}
		if r, on := l.RunwayAt(p, 0); on && r.Name() == rwy {
			return false
		}
	}
	return true
}

// groundInspections takes each inspection a step on: the runway free for
// traffic.GroundInspectAfter, the vehicle asks and is let on; its time on
// the runway over, it reports the debris it found (and stays the extra
// time) or the runway vacated, and the hold ends.
func (cc *controlCenter) groundInspections(now time.Time, num traffic.GroundLevel) {
	x := cc.gndops()
	x.mu.Lock()
	var list []*gndInspection
	for _, key := range sortedKeys(x.insp) {
		list = append(list, x.insp[key])
	}
	x.mu.Unlock()
	for _, s := range list {
		x.mu.Lock()
		phase := s.phase
		x.mu.Unlock()
		switch phase {
		case gndWaiting:
			g, err := cc.graph(s.icao)
			if err != nil || g == nil {
				continue
			}
			free := cc.groundRunwayFree(g.Layout, s.icao, s.runway)
			x.mu.Lock()
			switch {
			case !free:
				s.freeAt = time.Time{}
			case s.freeAt.IsZero():
				s.freeAt = now
			}
			due := free && now.Sub(s.freeAt) >= traffic.GroundInspectAfter
			if due {
				s.phase = gndAsked
			}
			x.mu.Unlock()
			if !due {
				continue
			}
			cc.log.printf("%-9s ground ops %s: asks to enter runway %s for an inspection", s.vehicle, s.icao, s.end)
			s := s
			cc.groundSay(s.icao, traffic.InspectionRequest(s.vehicle, s.hold, s.end), traffic.InspectionEnter(s.vehicle, s.hold, s.end), func() {
				cc.groundEnter(s, num)
			})
		case gndOn:
			x.mu.Lock()
			due := !now.Before(s.until)
			debrisNow := due && s.debris && !s.found
			if debrisNow {
				s.found = true
				s.until = now.Add(num.DebrisExtra)
			}
			x.mu.Unlock()
			switch {
			case debrisNow:
				cc.log.printf("%-9s ground ops %s: debris found on runway %s, removing (%s more)", s.vehicle, s.icao, s.end, num.DebrisExtra)
				cc.groundSay(s.icao, traffic.DebrisFound(s.vehicle, s.end), traffic.VehicleAck(s.vehicle, false))
			case due:
				cc.groundVacated(now, s)
			}
		}
	}
}

// groundEnter has the vehicle read back and drive onto the runway: its
// time there from now.
func (cc *controlCenter) groundEnter(s *gndInspection, num traffic.GroundLevel) {
	now := cc.clock.Now()
	if !cc.vehicles().quiet(s.icao, traffic.PosTower) {
		rb := traffic.InspectionEnterReadback(s.vehicle, s.hold, s.end)
		_, rb.Frequency = cc.stationOf(s.icao, traffic.PosTower)
		cc.radio.Transmit(s.icao, rb)
	}
	x := cc.gndops()
	x.mu.Lock()
	s.phase, s.entered, s.until = gndOn, now, now.Add(num.Inspection)
	x.mu.Unlock()
	cc.log.printf("%-9s ground ops %s: on runway %s, inspecting (%s)", s.vehicle, s.icao, s.end, num.Inspection)
}

// groundVacated has the vehicle report the runway vacated (CAP 413
// §4.134); the tower's "Checker 1" said, the hold ends.
func (cc *controlCenter) groundVacated(now time.Time, s *gndInspection) {
	x := cc.gndops()
	key := s.icao + " " + s.runway
	x.mu.Lock()
	if x.insp[key] != s {
		x.mu.Unlock()
		return
	}
	s.phase = "vacating"
	x.mu.Unlock()
	cc.log.printf("%-9s ground ops %s: runway %s vacated", s.vehicle, s.icao, s.end)
	cc.groundSay(s.icao, traffic.VehicleRunwayVacated(s.vehicle, s.end), traffic.VehicleAck(s.vehicle, true), func() {
		x.mu.Lock()
		if x.insp[key] != s {
			x.mu.Unlock()
			return
		}
		delete(x.insp, key)
		v := s.view()
		v.Phase, v.Vacated = "vacated", cc.clock.Now()
		x.recent = append(x.recent, v)
		if len(x.recent) > gndRecentMax {
			x.recent = x.recent[len(x.recent)-gndRecentMax:]
		}
		ended := x.release(cc.core, key)
		x.mu.Unlock()
		if ended {
			cc.log.printf("ground ops %s: runway %s inspected, the hold ends", s.icao, s.runway)
		}
	})
}

// groundBirds starts a flock by runway at icao: reported by the operations
// car (CAP 413 §4.140), the tower's "roger"; the crews told before their
// take-off or landing clearance for num.BirdsFor; the runway held
// num.Dispersal from now while they are dispersed (estimate).
func (cc *controlCenter) groundBirds(now time.Time, cfg GroundOps, num traffic.GroundLevel, g *airport.Graph, icao, rwy, end, side, why string) {
	x := cc.gndops()
	key := icao + " " + rwy
	x.mu.Lock()
	if x.count == nil {
		x.count = map[string]int{}
	}
	n := x.count[icao]
	x.count[icao] = n + 1
	if side == "" {
		if r, _, ok := g.Layout.RunwayEnd(end); ok {
			side = traffic.GroundBirdsSide(cfg.Seed, icao, n, r.Primary.Heading)
		}
	}
	if x.birds == nil {
		x.birds = map[string]*gndBirds{}
	}
	old := x.birds[key]
	b := &gndBirds{icao: icao, runway: rwy, end: end, side: side, n: n, since: now, until: now.Add(num.BirdsFor)}
	if old != nil && old.held {
		b.held, b.dispersal = true, old.dispersal // the hold goes on
	}
	if num.Dispersal > 0 {
		b.dispersal = now.Add(num.Dispersal)
		if !b.held {
			b.held = true
			x.acquire(cc.core, key)
		}
	}
	x.birds[key] = b
	x.mu.Unlock()
	cc.log.printf("ground ops %s: large flock of birds %s of runway %s (%s), caution for %s, dispersal %s", icao, side, end, why, num.BirdsFor, num.Dispersal)
	cc.groundSay(icao, traffic.BirdReport(traffic.GroundOpsCar, side, end), traffic.VehicleAck(traffic.GroundOpsCar, false))
	if num.Dispersal > 0 {
		cc.log.printf("ground ops %s: runway %s held for the bird dispersal", icao, rwy)
		cc.groundStopTakeoffs(g, icao, rwy, false)
	}
}

// groundBirdsTick ends the dispersals and the flocks whose time is up.
func (cc *controlCenter) groundBirdsTick(now time.Time) {
	x := cc.gndops()
	x.mu.Lock()
	var logs []string
	for _, key := range sortedKeys(x.birds) {
		b := x.birds[key]
		if b.held && !now.Before(b.dispersal) {
			b.held = false
			if x.release(cc.core, key) {
				logs = append(logs, fmt.Sprintf("ground ops %s: bird dispersal over, runway %s no longer held", b.icao, b.runway))
			}
		}
		if !now.Before(b.until) && !b.held {
			delete(x.birds, key)
			logs = append(logs, fmt.Sprintf("ground ops %s: the birds by runway %s gone", b.icao, b.runway))
		}
	}
	x.mu.Unlock()
	for _, l := range logs {
		cc.log.printf("%s", l)
	}
}

// groundBirdsSaid is the caution of a flock by its runway to it, before
// t, its take-off or landing clearance; once a flock (CAP 493 S2 Ch1,
// "Essential Aerodrome Information" item (8); CAP 413 §4.69). Only with
// ground disruptions, a tower there, not on a staffed tower (the player's
// to say) nor to one the user clears (gates).
func (it *controlled) groundBirdsSaid(t traffic.Transmission) (traffic.Transmission, bool) {
	if t.Pilot || t.Intent != traffic.IntentLanding && t.Intent != traffic.IntentTakeoff {
		return traffic.Transmission{}, false
	}
	x := it.cc.gndops()
	if !x.active() || it.gates.Load() || it.staffedNow(traffic.PosTower) {
		return traffic.Transmission{}, false
	}
	if _, nobody := it.cc.uncontrolled(it.ICAO); nobody {
		return traffic.Transmission{}, false
	}
	end := t.Params[traffic.ParamRunway]
	g, err := it.cc.graph(it.ICAO)
	if err != nil || g == nil || end == "" {
		return traffic.Transmission{}, false
	}
	r, _, ok := g.Layout.RunwayEnd(end)
	if !ok {
		return traffic.Transmission{}, false
	}
	now := it.cc.clock.Now()
	x.mu.Lock()
	defer x.mu.Unlock()
	b := x.birds[strings.ToUpper(it.ICAO)+" "+r.Name()]
	if b == nil || !now.Before(b.until) {
		return traffic.Transmission{}, false
	}
	if x.told == nil {
		x.told = map[string]bool{}
	}
	k := fmt.Sprintf("%s %s %d", it.Tail, b.icao, b.n)
	if x.told[k] {
		return traffic.Transmission{}, false
	}
	x.told[k] = true
	return traffic.BirdCaution(t.Position, it.Tail, b.side, end, b.held && now.Before(b.dispersal)), true
}
