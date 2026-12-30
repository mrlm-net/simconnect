package world

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Return to stand (ground disruptions, groundops.go): a departure of ours
// taxiing asks to return to its stand, a technical problem (the reason
// not modelled). It is told to hold position; standing, its departure's
// controller lets it go where it stands (TaxiController.Release) and an
// arrival's takes it on from there (traffic.ArrivalRequest.Ground), the
// same aircraft, call sign and squawk: ground clears it to its stand, or
// another when its own is taken. Its departure ends there: what the
// departure sequence and the conflict watch remember of it is dropped
// (forgetFlight), as an airport's DPI drops it ("after having started
// taxi, the flight returned back to stand", EUROCONTROL ATFCM Users Manual
// §9.2, C-DPI reason RETURNTOSTAND). The words of the request are the
// project's (estimate); the hold and the taxi clearance are the ones in
// use. Only ours under a tower not staffed by a player, not the user's,
// with the local simulator (a remote actuator cannot hand an aircraft on).

// gndReturn is a departure returning to a stand.
type gndReturn struct {
	icao, tail string
	it         *controlled
	why        string
	phase      string // gndRetAsked, gndRetHolding
	since      time.Time
	// heldAt: since when it was told to hold (a standstill awaited).
	heldAt time.Time
}

const (
	gndRetAsked   = "asked"   // asked, the hold not said yet
	gndRetHolding = "holding" // told to hold position: handed on once standing
)

// gndReturnGiveUp: a return not handed on this long after the hold (still
// rolling, a vehicle of its own with it) is given up, the departure on.
const gndReturnGiveUp = 3 * time.Minute

// gndReturnStands: the free stands nearest the aircraft tried when its
// own is taken or has no way back.
const gndReturnStands = 8

// GroundReturnView is a return to stand under way or ended.
type GroundReturnView struct {
	ICAO   string    `json:"icao"`
	Tail   string    `json:"tail"`
	Reason string    `json:"reason"`
	Phase  string    `json:"phase"`
	Since  time.Time `json:"since"`
	// Stand: the stand it taxis to, once handed on; Done when.
	Stand string    `json:"stand,omitempty"`
	Done  time.Time `json:"done,omitzero"`
}

type releaser interface {
	Release() (traffic.GroundHandover, error)
}

// groundReturnCandidates are ours at icao that may return now: departures
// on the ground under the AI's control, pushed back and waiting to taxi
// or taxiing (not holding short), not returning already, on the local
// simulator, by call sign.
func (cc *controlCenter) groundReturnCandidates(icao string) []*controlled {
	x := cc.gndops()
	cc.mu.Lock()
	var out []*controlled
	for _, it := range cc.items {
		if it.dep == nil || !strings.EqualFold(it.ICAO, icao) || it.finished.Load() || it.gates.Load() {
			continue
		}
		if _, ok := it.dep.(releaser); !ok {
			continue
		}
		out = append(out, it)
	}
	cc.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Tail < out[j].Tail })
	ok := out[:0]
	for _, it := range out {
		it.mu.Lock()
		state, ground, atc := it.view.State, it.view.OnGround, it.atc
		it.mu.Unlock()
		if state != traffic.TaxiTaxiing.String() && state != traffic.TaxiAwaitingTaxi.String() || !ground {
			continue
		}
		if it.staffedNow(atc) {
			continue
		}
		x.mu.Lock()
		_, busy := x.returns[it.Tail]
		x.mu.Unlock()
		if !busy {
			ok = append(ok, it)
		}
	}
	return ok
}

// groundReturn starts a return at icao: tail's ("" one drawn of those that
// may). Its way back planned first: none, nothing said.
func (cc *controlCenter) groundReturn(now time.Time, cfg GroundOps, icao, tail, why string) {
	cands := cc.groundReturnCandidates(icao)
	x := cc.gndops()
	var it *controlled
	if tail != "" {
		for _, c := range cands {
			if strings.EqualFold(c.Tail, tail) {
				it = c
			}
		}
	} else if len(cands) > 0 {
		x.mu.Lock()
		if x.count == nil {
			x.count = map[string]int{}
		}
		n := x.count[icao+" return"]
		x.count[icao+" return"] = n + 1
		x.mu.Unlock()
		it = cands[traffic.GroundReturnPick(cfg.Seed, icao, n, len(cands))]
	}
	if it == nil {
		cc.log.printf("ground ops %s: return to stand %s not started: no departure of ours taxiing that may (%s)", icao, orNone(tail), why)
		return
	}
	if _, _, err := cc.returnPlan(it); err != nil {
		cc.log.printf("%-6s ground ops %s: return to stand not started: %v", it.Tail, icao, err)
		return
	}
	r := &gndReturn{icao: icao, tail: it.Tail, it: it, why: why, phase: gndRetAsked, since: now}
	x.mu.Lock()
	if x.returns == nil {
		x.returns = map[string]*gndReturn{}
	}
	x.returns[it.Tail] = r
	x.mu.Unlock()
	it.mu.Lock()
	pos := it.atc
	it.mu.Unlock()
	if pos == "" {
		pos = traffic.PosGround
	}
	cc.log.printf("%-6s ground ops %s: asks to return to stand (%s)", it.Tail, icao, why)
	it.say(traffic.RequestReturnToStand(pos, it.Tail))
	it.call(pos, prioTaxi, func() {
		// Dropped meanwhile (turned off): no hold.
		x.mu.Lock()
		still := x.returns[r.tail] == r
		x.mu.Unlock()
		if !still || it.finished.Load() {
			return
		}
		hold := traffic.HoldPosition(it.Tail)
		hold.Position = pos
		it.say(hold)
		it.mu.Lock()
		taxiing := it.view.State == traffic.TaxiTaxiing.String()
		it.mu.Unlock()
		err := cc.do(func() error {
			if taxiing {
				return it.dep.HoldPosition()
			}
			return nil
		})
		if err != nil && !errors.Is(err, traffic.ErrNotTaxiing) {
			cc.log.printf("%-6s ground ops: hold position: %v", it.Tail, err)
		}
		x.mu.Lock()
		r.phase, r.heldAt = gndRetHolding, cc.clock.Now()
		dropped := x.returns[r.tail] != r
		x.mu.Unlock()
		if dropped {
			cc.groundReturnResume(r) // turned off as it was told: on again
		}
	})
}

// returnPlan is the stand it returns to and its way there from where it
// stands now: its own stand if free and it has a way back, else the
// nearest free one that fits with one.
func (cc *controlCenter) returnPlan(it *controlled) (int, *traffic.ArrivalPlan, error) {
	it.mu.Lock()
	pose := traffic.GroundPose{Position: it.view.Position, Heading: it.view.Heading}
	rwy, modelFull, own := it.view.Runway, it.view.Model, it.stand
	it.mu.Unlock()
	model, _, _ := strings.Cut(modelFull, liverySep)
	g := it.graph
	prof := traffic.ProfileFor(model).Motion
	alloc := cc.allocator(g)
	free := func(s int) bool {
		o, taken := alloc.Occupant(s)
		return !taken || o.Owner == it.Tail
	}
	try := func(s int) (*traffic.ArrivalPlan, error) {
		nose, side := cc.standPlace(g, s, model)
		p, err := traffic.PlanReturn(g, rwy, s, pose, prof, traffic.ArrivalOptions{NoseOffset: nose, StandSide: side, Route: airport.RouteOptions{HalfSpan: prof.SpanMeters / 2}})
		if err != nil {
			return nil, err
		}
		// Not across the runway it was to leave from: near its holding
		// point, on towards it, the way back would enter it.
		for _, n := range p.Route.Nodes[1:] {
			if hs := g.Nodes[n].HoldShort; hs != nil && hs.Runway == p.Runway.Index {
				return nil, fmt.Errorf("the way back to stand %s crosses runway %s", g.Layout.Parking[s].Label(), p.Runway.Name())
			}
		}
		return p, nil
	}
	var first error
	if own >= 0 && own < len(g.Layout.Parking) && free(own) {
		p, err := try(own)
		if err == nil {
			return own, p, nil
		}
		first = err
	}
	var cands []int
	for _, s := range g.Layout.SuitableStands(prof.SpanMeters/2, civilStands...) {
		if s != own && free(s) {
			cands = append(cands, s)
		}
	}
	at := func(s int) float64 {
		p := g.Layout.Parking[s].Position
		return calc.HaversineMeters(p.Lat, p.Lon, pose.Position.Lat, pose.Position.Lon)
	}
	sort.SliceStable(cands, func(i, j int) bool { return at(cands[i]) < at(cands[j]) })
	for i, s := range cands {
		if i >= gndReturnStands {
			break
		}
		p, err := try(s)
		if err == nil {
			return s, p, nil
		}
		if first == nil {
			first = err
		}
	}
	if first == nil {
		first = traffic.ErrNoStand
	}
	return -1, nil, fmt.Errorf("no stand to return to: %w", first)
}

// groundReturnsTick hands on each return told to hold, once it stands.
func (cc *controlCenter) groundReturnsTick(now time.Time) {
	x := cc.gndops()
	x.mu.Lock()
	var list []*gndReturn
	for _, k := range sortedKeys(x.returns) {
		if r := x.returns[k]; r.phase == gndRetHolding {
			list = append(list, r)
		}
	}
	x.mu.Unlock()
	for _, r := range list {
		cc.groundReturnStep(now, r)
	}
}

// groundReturnStep tries to hand r on: standing, its departure released,
// its arrival started from where it stands.
func (cc *controlCenter) groundReturnStep(now time.Time, r *gndReturn) {
	it, x := r.it, cc.gndops()
	end := func(stand string) {
		x.mu.Lock()
		delete(x.returns, r.tail)
		x.recentReturns = append(x.recentReturns, GroundReturnView{ICAO: r.icao, Tail: r.tail, Reason: r.why, Phase: map[bool]string{true: "returned", false: "given up"}[stand != ""], Since: r.since, Stand: stand, Done: now})
		if len(x.recentReturns) > gndRecentMax {
			x.recentReturns = x.recentReturns[len(x.recentReturns)-gndRecentMax:]
		}
		x.mu.Unlock()
	}
	resume := func(why string) {
		cc.log.printf("%-6s ground ops %s: return to stand given up: %s; the departure goes on", r.tail, r.icao, why)
		end("")
		cc.groundReturnResume(r)
	}
	if it.finished.Load() {
		end("")
		return
	}
	it.mu.Lock()
	state, kts := it.view.State, it.view.GroundSpeed
	it.mu.Unlock()
	if state != traffic.TaxiTaxiing.String() && state != traffic.TaxiAwaitingTaxi.String() {
		resume("now " + state)
		return
	}
	if kts > 0.1 {
		if now.Sub(r.heldAt) > gndReturnGiveUp {
			resume("still moving")
		}
		return
	}
	stand, _, err := cc.returnPlan(it)
	if err != nil {
		resume(err.Error())
		return
	}
	var h traffic.GroundHandover
	err = cc.do(func() error {
		var err error
		h, err = it.dep.(releaser).Release()
		return err
	})
	if errors.Is(err, traffic.ErrNotReleasable) {
		if now.Sub(r.heldAt) > gndReturnGiveUp {
			resume(err.Error())
		}
		return
	}
	if err != nil {
		resume(err.Error())
		return
	}
	// Its departure's last events taken (its stand and route given up)
	// before its arrival takes a stand.
	if it.eventsDone != nil {
		select {
		case <-it.eventsDone:
		case <-time.After(2 * time.Second):
		}
	}
	it.mu.Lock()
	pos, freq, squawk, model, rwy := it.atc, it.view.Frequency, it.view.Squawk, it.view.Model, it.view.Runway
	it.mu.Unlock()
	if cc.forgetFlight != nil {
		cc.forgetFlight(r.tail) // out of the departure sequence and the conflict watch
	}
	if cc.forgetTower != nil {
		cc.forgetTower(r.tail)
	}
	cc.forget(it)
	req := SpawnRequest{Kind: "arrival", ICAO: r.icao, Tail: r.tail, Runway: rwy, Stand: stand, Model: model, Squawk: squawk, adopt: h.ObjectID, ground: &h, atc: pos, atcFreq: freq}
	var arr *controlled
	err = cc.do(func() error {
		var err error
		arr, err = cc.spawn(it.graph, req)
		return err
	})
	if err != nil {
		// Its stand taken meanwhile: any it has a way to.
		req.Stand = -1
		err = cc.do(func() error {
			var err error
			arr, err = cc.spawn(it.graph, req)
			return err
		})
	}
	if err != nil {
		// Nobody to drive it: out, not frozen on the taxiway for good.
		cc.log.printf("%-6s ground ops %s: return to stand failed: %v; removed", r.tail, r.icao, err)
		_ = cc.do(func() error { return cc.sim.RemoveObject(h.ObjectID, reqRemoveEnroute) })
		end("")
		return
	}
	arr.mu.Lock()
	label := arr.view.Stand
	arr.mu.Unlock()
	cc.log.printf("%-6s ground ops %s: returning to stand %s (now #%d), its departure ended", r.tail, r.icao, label, arr.ID)
	end(label)
}

// groundReturnsOff resumes the returns not handed on yet (ground
// disruptions turned off): told to continue taxi.
func (cc *controlCenter) groundReturnsOff(list []*gndReturn) {
	for _, r := range list {
		cc.log.printf("%-6s ground ops %s: off, its return to stand dropped", r.tail, r.icao)
		cc.groundReturnResume(r)
	}
}

// groundReturnResume lets r's departure go on: held taxiing by its
// return, "continue taxi" (its taxi clearance stands); waiting to taxi,
// its taxi clearance comes as it would have.
func (cc *controlCenter) groundReturnResume(r *gndReturn) {
	it, x := r.it, cc.gndops()
	x.mu.Lock()
	held := r.phase == gndRetHolding
	x.mu.Unlock()
	if !held || it.finished.Load() {
		return
	}
	it.mu.Lock()
	pos, state := it.atc, it.view.State
	it.mu.Unlock()
	if state != traffic.TaxiTaxiing.String() {
		return
	}
	if err := cc.do(func() error { it.dep.ClearToTaxi(); return nil }); err == nil {
		t := traffic.ContinueTaxi(r.tail)
		if pos != "" {
			t.Position = pos
		}
		it.say(t)
	}
}
