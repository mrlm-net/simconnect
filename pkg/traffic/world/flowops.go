package world

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Flow operations (docs/traffic-flow.md): departure slots (CTOT) and the
// start-up delays they bring. Each departure has its EOBT (its push time,
// the schedule's STD); a regulated one a CTOT, at random by the level or
// from a regulation or a slot the host sets. Ground works its start-up
// time back from the CTOT (the COBT, the CTOT less the taxi time) and
// holds it on the stand till then ("expect start up at time 35", CAP 413
// §4.10); the tower lines it up no sooner than the window allows (−5 to
// +10 minutes, ATFCM Users Manual 7.3). A slot missed is revised (an SRM)
// or cancelled (an SLC). Opt-in: with none set (nil, or mode off) the
// traffic is exactly as without them. The rules are traffic's (flow.go).

// FlowOps is the flow operations a host or game sets (SetFlowOps, PUT
// /api/flow-ops). Every item set overrides the mode on its own: a slot of
// the host's in mode random, a regulation in either.
type FlowOps struct {
	Mode traffic.FlowMode `json:"mode"`
	// Level: how many departures are regulated, and how long their delays
	// (mode random): fun, standard ("" too) or simulation.
	Level traffic.WxLevel `json:"level,omitempty"`
	// Seed: the random slots' seed: the same seed, the same slots.
	Seed uint64 `json:"seed,omitempty"`
	// Regulations: the host's, each a slot list at its rate.
	Regulations []FlowRegulation `json:"regulations,omitempty"`
	// Flights: by call sign, a slot of the host's or none (Exempt).
	Flights map[string]FlowFlight `json:"flights,omitempty"`
	// TaxiMin: the taxi time a COBT is worked back with, minutes, by
	// runway ("LKPR 24"), airport ("LKPR") or "*"; none: each flight's own
	// estimate (its push or start-up, its taxi route, the line-up).
	TaxiMin map[string]float64 `json:"taxiMin,omitempty"`
	// Missed: what a missed slot gets: "srm" ("" too) a new CTOT, "slc" out
	// of its regulation; mode random, "" is either (traffic.FlowCancelShare).
	Missed string `json:"missed,omitempty"`
}

// FlowRegulation is a regulation: the departures it takes get the slots of
// its list, RatePerHour an hour from From (ATFCM Users Manual 8.1.2.1),
// first come first served by their take-off estimate.
type FlowRegulation struct {
	ID string `json:"id"`
	// Airport: departures from it ("" any of ours); To: to one of these
	// ("" any destination).
	Airport string   `json:"airport,omitempty"`
	To      []string `json:"to,omitempty"`
	// RatePerHour: its slots an hour, above 0.
	RatePerHour int `json:"ratePerHour"`
	// From, Until: the take-off estimates it takes; From zero: from when it
	// is set, Until zero: open.
	From  time.Time `json:"from,omitzero"`
	Until time.Time `json:"until,omitzero"`
	// Reason: shown, never said (traffic.FlowReasonATCCapacity...).
	Reason string `json:"reason,omitempty"`
}

// FlowFlight is a flight's own slot: a CTOT, or Exempt from every
// regulation; Missed overrides FlowOps.Missed for it.
type FlowFlight struct {
	CTOT   time.Time `json:"ctot,omitzero"`
	Exempt bool      `json:"exempt,omitempty"`
	Missed string    `json:"missed,omitempty"`
}

// The missed-slot answers.
const (
	flowMissedSRM = "srm"
	flowMissedSLC = "slc"
)

// A flight's flow states (FlowFlightView.State).
const (
	flowNone      = "unregulated" // no slot
	flowExempt    = "exempt"      // FlowFlight.Exempt
	flowRegulated = "regulated"   // a CTOT, not asked for start-up yet
	flowHeld      = "held"        // on its stand till its start-up time
	flowStarted   = "started"     // start-up approved
	flowCancelled = "cancelled"   // an SLC: no slot any longer
	flowAirborne  = "airborne"
)

// normalized is o checked and tidied, nil when it does nothing.
func (o *FlowOps) normalized() (*FlowOps, error) {
	if o == nil {
		return nil, nil
	}
	c := *o
	var err error
	if c.Mode, err = traffic.ParseFlowMode(string(c.Mode)); err != nil {
		return nil, err
	}
	if !c.Mode.Active() {
		return nil, nil
	}
	if c.Level, err = traffic.ParseWxLevel(string(c.Level)); err != nil {
		return nil, err
	}
	if c.Missed, err = parseFlowMissed(c.Missed); err != nil {
		return nil, err
	}
	c.Regulations = slices.Clone(c.Regulations)
	for i := range c.Regulations {
		r, err := c.Regulations[i].normalized(i)
		if err != nil {
			return nil, err
		}
		c.Regulations[i] = r
	}
	if c.Flights != nil {
		m := map[string]FlowFlight{}
		for cs, f := range c.Flights {
			if f.Missed, err = parseFlowMissed(f.Missed); err != nil {
				return nil, fmt.Errorf("flow ops: flight %s: %w", cs, err)
			}
			m[strings.ToUpper(strings.TrimSpace(cs))] = f
		}
		c.Flights = m
	}
	if c.TaxiMin != nil {
		m := map[string]float64{}
		for k, v := range c.TaxiMin {
			if v <= 0 {
				return nil, fmt.Errorf("flow ops: taxi time %s: %v min", k, v)
			}
			m[strings.Join(strings.Fields(strings.ToUpper(k)), " ")] = v
		}
		c.TaxiMin = m
	}
	return &c, nil
}

func parseFlowMissed(s string) (string, error) {
	switch m := strings.ToLower(strings.TrimSpace(s)); m {
	case "", flowMissedSRM, flowMissedSLC:
		return m, nil
	}
	return "", fmt.Errorf("flow ops: missed %q: srm or slc", s)
}

func (r FlowRegulation) normalized(i int) (FlowRegulation, error) {
	r.ID = strings.TrimSpace(r.ID)
	if r.ID == "" {
		r.ID = fmt.Sprintf("REG%d", i+1)
	}
	if r.RatePerHour <= 0 {
		return r, fmt.Errorf("flow ops: regulation %s: ratePerHour must be above 0", r.ID)
	}
	if !r.Until.IsZero() && !r.From.IsZero() && !r.Until.After(r.From) {
		return r, fmt.Errorf("flow ops: regulation %s: until before from", r.ID)
	}
	r.Airport = strings.ToUpper(strings.TrimSpace(r.Airport))
	to := make([]string, 0, len(r.To))
	for _, t := range r.To {
		if t = strings.ToUpper(strings.TrimSpace(t)); t != "" {
			to = append(to, t)
		}
	}
	r.To = to
	return r, nil
}

// flowOps is the flow operations of a World: the settings and each
// departure's slot.
type flowOps struct {
	mu  sync.Mutex
	cfg *FlowOps
	// flights: by call sign, every departure of ours since they were set;
	// order: their call signs as they came.
	flights map[string]*flowFlight
	order   []string
	// regFrom: by regulation, when its slot list starts (From, or when it
	// was first set).
	regFrom map[string]time.Time
}

// flowFlight is a departure's slot and how it went.
type flowFlight struct {
	cs, icao, to, runway string
	eobt, etot           time.Time
	taxi                 time.Duration
	ctot                 time.Time // zero: none
	reg, reason, source  string    // the regulation; "random", "regulation", "flight"
	state                string
	// told: the start-up time said (to it); revised: a new CTOT to tell;
	// cancelled: a slot cancelled to tell; recalled: the crew has called
	// again at its start-up time.
	told                         time.Time
	revised, cancelled, recalled bool
	revisions, misses            int
	extended                     bool
	startUp, offBlock, tookOff   time.Time
	window                       string // the take-off against the CTOT: in, early, late
}

func (k *core) flowOps() *flowOps {
	k.flowOnce.Do(func() { k.flow = &flowOps{} })
	return k.flow
}

// flowActive reports flow operations in force.
func (cc *controlCenter) flowActive() bool {
	x := cc.flowops()
	if x == nil {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.active()
}

// pushDelayMin is a held push's delay as said, whole minutes up, at least
// one: the traffic's time till it is by, or one minute unknown.
func pushDelayMin(by time.Duration, ok bool) int {
	if !ok || by <= time.Minute {
		return 1
	}
	return int(math.Ceil(by.Minutes()))
}

// flowops is the World's flow operations (nil in a bare test centre).
func (cc *controlCenter) flowops() *flowOps {
	if cc == nil || cc.core == nil {
		return nil
	}
	return cc.core.flowOps()
}

// active reports flow operations in force (x.mu held).
func (x *flowOps) active() bool { return x.cfg != nil }

// SetFlowOps sets the flow operations (FlowOps); nil or mode off: none, the
// traffic as without them (a crew held for its slot asks again and is
// approved). Every departure on its stand not yet started gets its slot
// anew at once (a regulation applied late, "a slot will be issued
// immediately", ATFCM Users Manual 2.2). An error for a mode, level or
// missed answer not known, a regulation without a rate or a taxi time not
// above 0: nothing changes then.
func (w *World) SetFlowOps(o *FlowOps) error {
	c, err := o.normalized()
	if err != nil {
		return err
	}
	x := w.st.core.flowOps()
	x.mu.Lock()
	x.cfg = c
	if c == nil {
		x.flights, x.order, x.regFrom = nil, nil, nil
		x.mu.Unlock()
		w.st.core.log.printf("flow ops: off")
		return nil
	}
	if x.flights == nil {
		x.flights, x.regFrom = map[string]*flowFlight{}, map[string]time.Time{}
	}
	x.mu.Unlock()
	w.st.core.log.printf("flow ops: %s, level %s, %d regulations, %d flights set", c.Mode, c.Level, len(c.Regulations), len(c.Flights))
	if cc := w.st.control; cc != nil {
		cc.flowRegisterAll()
		cc.flowReallocate(true)
	}
	return nil
}

// FlowOps is the flow operations set (a copy), nil none.
func (w *World) FlowOps() *FlowOps {
	x := w.st.core.flowOps()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return nil
	}
	c := *x.cfg
	return &c
}

// SetRegulation adds regulation r to the flow operations in force, or
// replaces the one of its ID (a rate change: the slots given anew, ATFCM
// Users Manual 2.2 "in response to a rate change in a regulation"). An
// error with none in force or a regulation without a rate.
func (w *World) SetRegulation(r FlowRegulation) error {
	x := w.st.core.flowOps()
	x.mu.Lock()
	if x.cfg == nil {
		x.mu.Unlock()
		return fmt.Errorf("flow ops: none in force")
	}
	n, err := r.normalized(len(x.cfg.Regulations))
	if err != nil {
		x.mu.Unlock()
		return err
	}
	c := *x.cfg
	c.Regulations = slices.DeleteFunc(slices.Clone(c.Regulations), func(o FlowRegulation) bool { return o.ID == n.ID })
	c.Regulations = append(c.Regulations, n)
	x.cfg = &c
	delete(x.regFrom, n.ID)
	x.mu.Unlock()
	w.st.core.log.printf("flow ops: regulation %s, %s → %v, %d an hour (%s)", n.ID, orAny(n.Airport), n.To, n.RatePerHour, n.Reason)
	if cc := w.st.control; cc != nil {
		cc.flowReallocate(false)
	}
	return nil
}

// CancelRegulation lifts regulation id: its flights not yet off their
// stands are no longer regulated (an SLC, told when they call), unless
// another regulation takes them. False when none has that ID.
func (w *World) CancelRegulation(id string) bool {
	x := w.st.core.flowOps()
	x.mu.Lock()
	if x.cfg == nil {
		x.mu.Unlock()
		return false
	}
	c := *x.cfg
	n := len(c.Regulations)
	c.Regulations = slices.DeleteFunc(slices.Clone(c.Regulations), func(o FlowRegulation) bool { return o.ID == id })
	if len(c.Regulations) == n {
		x.mu.Unlock()
		return false
	}
	x.cfg = &c
	delete(x.regFrom, id)
	x.mu.Unlock()
	w.st.core.log.printf("flow ops: regulation %s cancelled", id)
	if cc := w.st.control; cc != nil {
		cc.flowReallocate(false)
	}
	return true
}

func orAny(s string) string {
	if s == "" {
		return "any"
	}
	return s
}

// FlowOpsView is GET /api/flow-ops: the settings and every departure's
// slot.
type FlowOpsView struct {
	FlowOps
	Flights []FlowFlightView `json:"flightsNow"`
}

// FlowFlightView is a departure's slot and how it went.
type FlowFlightView struct {
	Callsign string `json:"callsign"`
	Airport  string `json:"airport"`
	To       string `json:"to,omitempty"`
	Runway   string `json:"runway,omitempty"`
	// EOBT: its push time; ETOT: that and its taxi time; CTOT its slot
	// (none unregulated), COBT the CTOT less the taxi time: its start-up.
	EOBT    time.Time `json:"eobt"`
	ETOT    time.Time `json:"etot"`
	TaxiMin float64   `json:"taxiMin"`
	CTOT    time.Time `json:"ctot,omitzero"`
	COBT    time.Time `json:"cobt,omitzero"`
	// Regulation, Reason, Source: what gave the slot ("random",
	// "regulation", "flight").
	Regulation string `json:"regulation,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Source     string `json:"source,omitempty"`
	State      string `json:"state"`
	Revisions  int    `json:"revisions,omitempty"`
	Misses     int    `json:"misses,omitempty"`
	Extended   bool   `json:"extended,omitempty"`
	// StartUpAt, OffBlockAt, TookOffAt: when it was approved, left its
	// stand, took off; Window: the take-off against the CTOT ("in",
	// "early", "late"; "" none).
	StartUpAt  time.Time `json:"startUpAt,omitzero"`
	OffBlockAt time.Time `json:"offBlockAt,omitzero"`
	TookOffAt  time.Time `json:"tookOffAt,omitzero"`
	Window     string    `json:"window,omitempty"`
}

// FlowOpsNow is the view of GET /api/flow-ops.
func (w *World) FlowOpsNow() FlowOpsView {
	x := w.st.core.flowOps()
	x.mu.Lock()
	defer x.mu.Unlock()
	v := FlowOpsView{Flights: []FlowFlightView{}}
	if x.cfg != nil {
		v.FlowOps = *x.cfg
	} else {
		v.Mode = traffic.FlowOff
	}
	for _, cs := range x.order {
		f := x.flights[cs]
		fv := FlowFlightView{Callsign: f.cs, Airport: f.icao, To: f.to, Runway: f.runway, EOBT: f.eobt, ETOT: f.etot, TaxiMin: math.Round(f.taxi.Minutes()*10) / 10,
			CTOT: f.ctot, Regulation: f.reg, Reason: f.reason, Source: f.source, State: f.state, Revisions: f.revisions, Misses: f.misses, Extended: f.extended,
			StartUpAt: f.startUp, OffBlockAt: f.offBlock, TookOffAt: f.tookOff, Window: f.window}
		if !f.ctot.IsZero() {
			fv.COBT = traffic.COBT(f.ctot, f.taxi)
		}
		v.Flights = append(v.Flights, fv)
	}
	return v
}

func registerFlowOps(mux *http.ServeMux, w *World) {
	// The flow operations (flowops.go): GET the settings and the slots, PUT
	// new ones ({"mode": "off"} or null: none); a regulation added or
	// replaced by its ID, or lifted.
	mux.HandleFunc("GET /api/flow-ops", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, w.FlowOpsNow())
	})
	mux.HandleFunc("PUT /api/flow-ops", func(rw http.ResponseWriter, r *http.Request) {
		var o *FlowOps
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.SetFlowOps(o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.FlowOpsNow())
	})
	mux.HandleFunc("PUT /api/flow-ops/regulations", func(rw http.ResponseWriter, r *http.Request) {
		var reg FlowRegulation
		if err := json.NewDecoder(r.Body).Decode(&reg); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.SetRegulation(reg); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.FlowOpsNow())
	})
	mux.HandleFunc("DELETE /api/flow-ops/regulations/{id}", func(rw http.ResponseWriter, r *http.Request) {
		if !w.CancelRegulation(r.PathValue("id")) {
			http.Error(rw, "no such regulation", http.StatusNotFound)
			return
		}
		writeJSON(rw, w.FlowOpsNow())
	})
}

// flowTaxiFallback: a departure's taxi time when it has no route to
// estimate it by (estimate).
const flowTaxiFallback = 10 * time.Minute

// flowTaxi is the taxi time departure it's COBT is worked back with
// (ATFCM Users Manual 8.1.10.1: an aerodrome's default, overridden by the
// flight's): the host's (FlowOps.TaxiMin), or its own estimate, its push
// and start (pushStartS) or its start alone (traffic.FlowStartUpTime),
// the drive along its taxi route as its mover drives it, and the line-up
// (traffic.FlowLineUpTime). The COBT worked back with it is rounded up
// to the minute (traffic.COBT).
func (it *controlled) flowTaxi(cfg *FlowOps) time.Duration {
	it.mu.Lock()
	icao, rwy, model := strings.ToUpper(it.ICAO), strings.ToUpper(it.view.Runway), it.view.Model
	it.mu.Unlock()
	if cfg != nil {
		for _, k := range []string{icao + " " + rwy, icao, "*"} {
			if v, ok := cfg.TaxiMin[k]; ok {
				return time.Duration(v * float64(time.Minute))
			}
		}
	}
	if it.dep == nil {
		return flowTaxiFallback
	}
	r := it.dep.Route()
	if r == nil || len(r.Points) < 2 {
		return flowTaxiFallback
	}
	start := traffic.FlowStartUpTime
	if _, push := it.dep.PushArea(); push {
		start = time.Duration(pushStartS * float64(time.Second))
	}
	d := start + time.Duration(driveTime(r.Points, r.Length, model)*float64(time.Second)) + traffic.FlowLineUpTime
	return d.Round(time.Second)
}

// flowRegisterAll registers every departure of ours still on its stand,
// not yet started, that the flow operations do not know yet (set after
// they came).
func (cc *controlCenter) flowRegisterAll() {
	for _, it := range cc.snapshotItems() {
		if it.dep == nil {
			continue
		}
		it.mu.Lock()
		state, rules := it.view.State, it.view.Rules
		it.mu.Unlock()
		if state != traffic.TaxiAwaitingPushback.String() || rules == "VFR" {
			continue
		}
		cc.flowRegister(it)
	}
}

// flowRegister adds departure it to the flow operations, its slot given
// (allocate); its CTOT as said ("" none). A VFR flight, one already
// known or none in force: nothing.
func (cc *controlCenter) flowRegister(it *controlled) string {
	x := cc.flowops()
	if x == nil {
		return ""
	}
	x.mu.Lock()
	cfg := x.cfg
	known := x.flights[strings.ToUpper(it.Tail)] != nil
	x.mu.Unlock()
	if cfg == nil || known || it.dep == nil || cc.isVIP(it.Tail) {
		return "" // a VIP has no slot (specialops.go)
	}
	taxi := it.flowTaxi(cfg)
	now := cc.clock.Now()
	it.mu.Lock()
	f := &flowFlight{cs: strings.ToUpper(it.Tail), icao: strings.ToUpper(it.ICAO), to: strings.ToUpper(it.other), runway: it.view.Runway, eobt: it.pushAt, taxi: taxi, state: flowNone}
	vfr := it.view.Rules == "VFR"
	it.mu.Unlock()
	if vfr {
		return ""
	}
	if f.eobt.IsZero() || f.eobt.Before(now) {
		f.eobt = now
	}
	f.etot = f.eobt.Add(taxi)
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil || x.flights[f.cs] != nil {
		return ""
	}
	x.prune(now)
	x.flights[f.cs] = f
	x.order = append(x.order, f.cs)
	x.allocate(f, now)
	cc.flowLog(f, "")
	if f.ctot.IsZero() {
		return ""
	}
	if it.stands != nil {
		it.stands.SetOffBlock(it.Tail, traffic.COBT(f.ctot, f.taxi)) // its neighbours' pushes spaced by its own
	}
	return traffic.SlotSaid(f.ctot)
}

// flowKeep: a flight that took off stays in the view this long.
const flowKeep = 3 * time.Hour

// prune drops the flights that took off flowKeep ago (x.mu held).
func (x *flowOps) prune(now time.Time) {
	x.order = slices.DeleteFunc(x.order, func(cs string) bool {
		f := x.flights[cs]
		if f == nil || f.tookOff.IsZero() || now.Sub(f.tookOff) < flowKeep {
			return f == nil
		}
		delete(x.flights, cs)
		return true
	})
}

// flowForget drops departure tail gone before its take-off (removed,
// cancelled, failed): its slot is free for the others. One that took off
// stays in the view.
func (cc *controlCenter) flowForget(tail string) {
	x := cc.flowops()
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	cs := strings.ToUpper(tail)
	if f := x.flights[cs]; f != nil && f.tookOff.IsZero() {
		delete(x.flights, cs)
		x.order = slices.DeleteFunc(x.order, func(s string) bool { return s == cs })
	}
}

// flowLog logs f's slot (x.mu held); what: why it changed ("" new).
func (cc *controlCenter) flowLog(f *flowFlight, what string) {
	if what != "" {
		what = " (" + what + ")"
	}
	if f.ctot.IsZero() {
		cc.log.printf("%-6s flow: EOBT %s, taxi %.0f min, %s%s", f.cs, f.eobt.UTC().Format("1504:05"), f.taxi.Minutes(), f.state, what)
		return
	}
	cc.log.printf("%-6s flow: EOBT %s, taxi %.0f min, CTOT %s (%s %s %s), start up at %s%s", f.cs, f.eobt.UTC().Format("1504:05"), f.taxi.Minutes(),
		traffic.SlotSaid(f.ctot), f.source, f.reg, f.reason, traffic.COBT(f.ctot, f.taxi).UTC().Format("1504"), what)
}

// regFrom is when regulation r's slot list starts (x.mu held).
func (x *flowOps) regStart(r FlowRegulation, now time.Time) time.Time {
	if !r.From.IsZero() {
		return r.From
	}
	if t, ok := x.regFrom[r.ID]; ok {
		return t
	}
	t := now.Truncate(time.Minute)
	x.regFrom[r.ID] = t
	return t
}

// takes reports whether regulation r takes flight f at etot.
func (r FlowRegulation) takes(f *flowFlight, etot, from time.Time) bool {
	if r.Airport != "" && r.Airport != f.icao {
		return false
	}
	if len(r.To) > 0 && !slices.Contains(r.To, f.to) {
		return false
	}
	if !r.Until.IsZero() && !etot.Before(r.Until) {
		return false
	}
	return true
}

// allocate gives f its slot for a take-off no sooner than etot (f.etot):
// the host's own (FlowOps.Flights), a regulation's first free one, or a
// random one (mode random); none otherwise (x.mu held).
func (x *flowOps) allocate(f *flowFlight, now time.Time) {
	f.ctot, f.reg, f.reason, f.source = time.Time{}, "", "", ""
	cfg := x.cfg
	if own, ok := cfg.Flights[f.cs]; ok {
		if own.Exempt {
			f.state = flowExempt
			return
		}
		if !own.CTOT.IsZero() {
			f.ctot, f.source, f.state = own.CTOT.Truncate(time.Minute), "flight", flowRegulated
			return
		}
	}
	x.slotFor(f, f.etot, now)
	if !f.ctot.IsZero() {
		return
	}
	if cfg.Mode == traffic.FlowRandom {
		if reg, delay, reason := traffic.FlowRoll(cfg.Seed, f.cs, cfg.Level); reg {
			f.ctot = f.etot.Add(delay).Truncate(time.Minute).Add(time.Minute)
			f.reason, f.source, f.state = reason, "random", flowRegulated
			return
		}
	}
	f.state = flowNone
}

// slotFor gives f the first free slot at or after etot of the first
// regulation that takes it (x.mu held); none takes it: f as it was.
func (x *flowOps) slotFor(f *flowFlight, etot, now time.Time) {
	for _, r := range x.cfg.Regulations {
		from := x.regStart(r, now)
		if !r.takes(f, etot, from) {
			continue
		}
		var taken []time.Time
		for _, o := range x.flights {
			if o != f && o.reg == r.ID && !o.ctot.IsZero() {
				taken = append(taken, o.ctot)
			}
		}
		s := traffic.NextSlot(from, r.RatePerHour, etot, taken)
		if s.IsZero() || !r.Until.IsZero() && !s.Before(r.Until) {
			continue // no slot left before it ends: not regulated by it
		}
		f.ctot, f.reg, f.reason, f.source, f.state = s, r.ID, r.Reason, "regulation", flowRegulated
		return
	}
}

// flowReallocate gives the flights not yet started their slots anew, in
// the order of their estimates: every one for new flow operations (all),
// for a regulation set, changed or lifted those of a regulation or with no
// slot (a slot of their own or a random one, revised or not, kept). One
// told its start-up time is told the change when it next calls: the new
// slot, or the slot cancelled.
func (cc *controlCenter) flowReallocate(all bool) {
	x := cc.flowops()
	if x == nil {
		return
	}
	now := cc.clock.Now()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return
	}
	var due []*flowFlight
	for _, f := range x.flights {
		if f.startUp.IsZero() && f.tookOff.IsZero() && f.offBlock.IsZero() && f.state != flowCancelled && (all || f.source == "regulation" || f.ctot.IsZero() && f.state != flowExempt) {
			due = append(due, f)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].etot.Equal(due[j].etot) {
			return due[i].etot.Before(due[j].etot)
		}
		return due[i].cs < due[j].cs
	})
	was := map[*flowFlight]time.Time{}
	for _, f := range due {
		was[f] = f.ctot
		f.ctot, f.reg = time.Time{}, "" // free for the others, in order
	}
	for _, f := range due {
		held := f.state == flowHeld
		etot := f.etot
		if e := now.Add(f.taxi); etot.Before(e) {
			etot = e // the earliest it can make now
		}
		f.etot = etot
		x.allocate(f, now)
		if held && f.state == flowRegulated {
			f.state = flowHeld
		}
		switch {
		case f.ctot.Equal(was[f]):
		case !f.told.IsZero() && f.ctot.IsZero():
			f.cancelled, f.state = true, flowCancelled
			cc.flowLog(f, "slot cancelled")
		case !f.told.IsZero():
			f.revised = true
			f.revisions++
			cc.flowLog(f, "slot revised")
		default:
			cc.flowLog(f, "slot given anew")
		}
	}
}

// flowEvery: a crew held for its slot is looked at again this often (a
// new slot, a cancelled one, its start-up time come).
const flowEvery = 15 * time.Second

// holdForSlot is whether ground holds the start-up of a departure asking
// for it (req "pushback", or "start_up" or a light aircraft's "taxi" on a
// stand it taxis out of) for its slot (CAP 493 S1 Ch4 §14.1): told
// "expect start up at time 35" (CAP 413 §4.10) and looked at again every
// flowEvery; at its time the crew calls again, and is approved. A slot it
// can no longer make (ATFCM Users Manual 8.2.2.1 e: start-up denied until
// a revised CTOT is issued) is revised ("slot revised, new slot time
// 1512, expect start up at time 58") or cancelled ("slot cancelled", then
// approved).
func (it *controlled) holdForSlot(req string) bool {
	x := it.cc.flowops()
	if x == nil {
		return false
	}
	now := it.cc.clock.Now()
	x.mu.Lock()
	f := x.flights[strings.ToUpper(it.Tail)]
	if x.cfg == nil || f == nil {
		x.mu.Unlock()
		return false
	}
	var say []traffic.Transmission
	if f.cancelled {
		f.cancelled = false
		say = append(say, traffic.SlotCancelled(it.Tail))
	}
	if f.ctot.IsZero() || f.state != flowRegulated && f.state != flowHeld {
		if f.startUp.IsZero() {
			f.startUp = now // approved as without a slot
		}
		x.mu.Unlock()
		for _, t := range say {
			it.say(t)
		}
		return false
	}
	if traffic.SlotMissed(f.ctot, f.taxi, now) {
		f.misses++
		if x.slotCancels(f) {
			it.cc.flowLog(f, "slot missed: cancelled")
			f.ctot, f.reg, f.state, f.startUp = time.Time{}, "", flowCancelled, now
			x.mu.Unlock()
			it.say(traffic.SlotCancelled(it.Tail))
			return false // approved now, as without a slot
		}
		x.revise(f, now)
		f.revised = true
		it.cc.flowLog(f, "slot missed: revised")
	}
	cobt := traffic.COBT(f.ctot, f.taxi)
	if now.Before(cobt) {
		switch {
		case f.revised:
			f.revised = false
			say = append(say, traffic.SlotRevised(it.Tail, f.ctot, cobt))
			f.told = cobt
		case f.told.IsZero() || !f.told.Equal(cobt):
			say = append(say, traffic.ExpectStartUp(it.Tail, cobt))
			f.told = cobt
		}
		f.state = flowHeld
		held := "slot CTOT " + traffic.SlotSaid(f.ctot) + ", start up at time " + cobt.UTC().Format("04")
		next := now.Add(flowEvery)
		if cobt.Before(next) {
			next = cobt
		}
		x.mu.Unlock()
		it.mu.Lock()
		it.view.GroundHeld = held
		it.mu.Unlock()
		for _, t := range say {
			it.say(t)
		}
		it.cc.pending.later(next, func() { it.askGround(req) })
		return true
	}
	// Its time come: told to wait, the crew calls again first (CAP 413
	// §4.9), then is approved.
	if !f.told.IsZero() && !f.recalled {
		f.recalled = true
		x.mu.Unlock()
		for _, t := range say {
			it.say(t)
		}
		it.say(it.flowRecall(req))
		it.askGround(req)
		return true
	}
	f.state, f.startUp = flowStarted, now
	x.mu.Unlock()
	for _, t := range say {
		it.say(t)
	}
	return false
}

// flowRecall is the crew's call again at its start-up time: the request it
// made, short ("CSA1, request pushback and start up").
func (it *controlled) flowRecall(req string) traffic.Transmission {
	it.mu.Lock()
	both := it.pushAndStart
	it.mu.Unlock()
	switch {
	case req == "start_up":
		return traffic.RequestStartUp("", it.Tail, "", "")
	case req == "taxi":
		return traffic.RequestTaxi(it.Tail)
	case both:
		return traffic.RequestPushbackAndStartUp("", it.Tail, "", "")
	}
	return traffic.RequestPushback("", it.Tail, "", "")
}

// slotCancels reports whether f's missed slot gets an SLC (x.mu held): its
// own Missed, the config's, or in mode random traffic.FlowCancels.
func (x *flowOps) slotCancels(f *flowFlight) bool {
	m := x.cfg.Missed
	if own, ok := x.cfg.Flights[f.cs]; ok && own.Missed != "" {
		m = own.Missed
	}
	switch m {
	case flowMissedSLC:
		return true
	case flowMissedSRM:
		return false
	}
	return x.cfg.Mode == traffic.FlowRandom && traffic.FlowCancels(x.cfg.Seed, f.cs, f.misses)
}

// revise gives f, its slot missed, a new CTOT (an SRM): its regulation's
// next free slot after the earliest it can now make, or that and a delay
// as a random slot's (x.mu held).
func (x *flowOps) revise(f *flowFlight, now time.Time) {
	f.revisions++
	f.etot = now.Add(f.taxi)
	f.ctot = time.Time{}
	if f.reg != "" {
		f.reg = ""
		x.slotFor(f, f.etot, now)
		if !f.ctot.IsZero() {
			return
		}
	}
	f.ctot = f.etot.Add(traffic.FlowRevisedDelay(x.cfg.Seed, f.cs, f.revisions, x.cfg.Level)).Truncate(time.Minute).Add(time.Minute)
	if f.source == "" {
		f.source = "flight"
	}
}

// slotWait is why departure tail is not lined up or cleared for take-off
// for its slot ("" it may go): before its window ("slot CTOT 1435"). Past
// its window it is extended once by traffic.SlotExtension (ATFCM Users
// Manual 8.4.3), then revised (an SRM) and held for the new one.
func (cc *controlCenter) slotWait(tail string) string {
	x := cc.flowops()
	if x == nil {
		return ""
	}
	now := cc.clock.Now()
	x.mu.Lock()
	defer x.mu.Unlock()
	f := x.flights[strings.ToUpper(tail)]
	if x.cfg == nil || f == nil || f.ctot.IsZero() || f.state != flowStarted {
		return ""
	}
	from, to := traffic.SlotWindow(f.ctot)
	if now.After(to) {
		if !f.extended {
			f.extended = true
			f.ctot = f.ctot.Add(traffic.SlotExtension)
			cc.flowLog(f, "slot extended")
		} else {
			f.misses++
			f.revisions++
			f.ctot = now.Add(traffic.SlotEarly).Truncate(time.Minute).Add(time.Minute)
			f.reg = "" // out of its slot list: given one at the runway
			cc.flowLog(f, "slot missed at the runway: revised")
		}
		from, _ = traffic.SlotWindow(f.ctot)
	}
	if now.Before(from) {
		return "slot CTOT " + traffic.SlotSaid(f.ctot)
	}
	return ""
}

// slotFilter is tails cleared to line up or for take-off less those held
// for their slot (slotWait), said waiting in c; one cleared already goes
// on.
func (t *towers) slotFilter(tails []string, c *traffic.RunwayClearances, ours map[string]*controlled) []string {
	var keep []string
	for _, tail := range tails {
		if ours[tail] == nil || t.departureCleared(tail) {
			keep = append(keep, tail)
			continue
		}
		if why := t.cc.slotWait(tail); why != "" {
			if c.Waiting == nil {
				c.Waiting = map[string]string{}
			}
			c.Waiting[tail] = why
			continue
		}
		keep = append(keep, tail)
	}
	return keep
}

// slotFilterBehind drops from a conditional line-up's departures (by call
// sign) those held for their slot (slotWait).
func (t *towers) slotFilterBehind(m map[string]string, c *traffic.RunwayClearances, ours map[string]*controlled) {
	for _, tail := range slices.Sorted(maps.Keys(m)) {
		if ours[tail] == nil || t.departureCleared(tail) {
			continue
		}
		if why := t.cc.slotWait(tail); why != "" {
			delete(m, tail)
			if c.Waiting == nil {
				c.Waiting = map[string]string{}
			}
			c.Waiting[tail] = why
		}
	}
}

// flowState follows a departure's state for its slot: off its stand, and
// its take-off against its CTOT (logged).
func (cc *controlCenter) flowState(tail, state string) {
	x := cc.flowops()
	if x == nil {
		return
	}
	now := cc.clock.Now()
	x.mu.Lock()
	defer x.mu.Unlock()
	f := x.flights[strings.ToUpper(tail)]
	if x.cfg == nil || f == nil {
		return
	}
	switch state {
	case traffic.TaxiPushback.String(), traffic.TaxiTaxiing.String():
		if f.offBlock.IsZero() {
			f.offBlock = now
		}
	case traffic.TaxiDeparting.String():
		if !f.tookOff.IsZero() {
			return
		}
		f.tookOff = now
		if f.state != flowCancelled && f.state != flowExempt {
			f.state = flowAirborne
		}
		if f.ctot.IsZero() {
			cc.log.printf("%-6s flow: took off at %s, no slot", f.cs, now.UTC().Format("15:04:05"))
			return
		}
		f.window = traffic.SlotCompliance(f.ctot, now)
		cc.log.printf("%-6s flow: took off at %s, CTOT %s: %s the window", f.cs, now.UTC().Format("15:04:05"), traffic.SlotSaid(f.ctot), f.window)
	}
}
