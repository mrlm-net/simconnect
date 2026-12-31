package world

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The AI traffic's errors (violationops.go): each made at a chance only
// where it cannot meet anyone, seen by what the controller sees (where the
// aircraft is, its level), and put right: by the World's ATC in CAP 413's
// words, or on a station a player works left to the player, the crew
// finding it itself SelfCorrectSec later.

// Rules and their sources, as the events give them.
const (
	ruleIncursion = "CAP 493 S2 Ch1 §10C.2: on the protected area of a runway without a clearance (past its holding point)"
	ruleLevelBust = "CAP 493 S1 Ch6 §10C.1 (1): more than 200 ft from the cleared level"
	ruleWrongTurn = "CAP 413 §2.69 (1): taxi instructions are read back and followed; off the cleared route"
	ruleAirspace  = "CAP 493 S1 Ch2 §2.5, Table 2: in controlled airspace without an ATC clearance"
	ruleReadback  = "CAP 413 §2.71: a readback is to be correct; the controller says NEGATIVE and the correct version"
	ruleMissedRB  = "CAP 413 §2.69: the clearance is to be read back; if not, the pilot is instructed to"
	ruleSpeed     = "CAP 493 S1 Ch2 §3A.1: 250 kt IAS below FL100"
	ruleStopBar   = "CAP 493 S2 Ch1 §11A.4, §11A.5: a lit stop bar is not crossed (deselected only for a clearance)"
	ruleTaxiRoute = "CAP 413 §2.69 (1): the taxi route as cleared"
)

// The AI errors' limits (estimates): a bust only with nobody within
// bustClearNM and bustClearFt of the levels it passes; a wrong turn's
// junction wrongTurnFromM–wrongTurnToM ahead, its way on no longer than
// wrongTurnExtraM; an error not seen in errorGiveUp (a bust in
// bustGiveUp: the climb to a high level takes long) is given up.
const (
	bustClearNM       = 10.0
	bustClearFt       = 1000.0
	wrongTurnFromM    = 150.0
	wrongTurnToM      = 700.0
	wrongTurnMinEdgeM = 30.0
	wrongTurnMaxDeg   = 100.0
	wrongTurnExtraM   = 1500.0
	errorGiveUp       = 15 * time.Minute
	bustGiveUp        = 45 * time.Minute
	// backNM: a bust levels back at its level this far ahead.
	backNM             = 3.0
	infringementWithin = 10 * time.Minute
)

// violationsTick is the violations' second: the AI errors made and seen,
// the radio's slips, the user aircraft's checks.
func (cc *controlCenter) violationsTick(now time.Time, airports []string) {
	if cc.core == nil {
		return
	}
	x := cc.core.violations()
	c := x.config()
	if c == nil {
		return
	}
	items := cc.snapshotItems()
	// Ours by call sign: a departure's controller done once handed on, it
	// flies on (its climb), so kept; one not done wins a call sign.
	ours := map[string]*controlled{}
	for _, it := range items {
		if o := ours[it.Tail]; o == nil || o.finished.Load() {
			ours[it.Tail] = it
		}
	}
	x.mu.Lock()
	x.ours = ours
	slips := x.slips
	x.slips = nil
	x.mu.Unlock()
	air := cc.world.Aircraft()
	cc.noteSlips(now, slips, ours, air)
	for _, it := range ours {
		cc.incursionTick(now, c, it)
		cc.wrongTurnTick(now, c, it)
		cc.staffedBustTick(c, it, air)
	}
	cc.bustsTick(now, c, ours, air)
	cc.infringersTick(now, c, ours, air, airports)
	cc.playerTick(now, c, air, airports)
}

// controllerOf is who catches an error of it at pos: "player" on a
// station a player works (or it is the user's to clear), else "ai".
func (it *controlled) controllerOf(pos traffic.Position) string {
	if it.gates.Load() || it.staffedNow(pos) {
		return "player"
	}
	return "ai"
}

// aircraftOf is it as the picture has it; false when not seen.
func aircraftOf(it *controlled, air []traffic.TrackedAircraft) (traffic.TrackedAircraft, bool) {
	id := it.object()
	for _, a := range air {
		if id != 0 && a.ObjectID == id {
			return a, true
		}
	}
	return traffic.TrackedAircraft{}, false
}

// pastHoldLine reports whether p is past holding point n's line toward
// its runway by more than m (closer to the centreline than the point less
// m, abeam it); false for a node no holding point.
func pastHoldLine(g *airport.Graph, n airport.NodeID, p airport.LatLon, m float64) bool {
	if g == nil || n < 0 || int(n) >= len(g.Nodes) {
		return false
	}
	hs := g.Nodes[n].HoldShort
	if hs == nil || hs.Runway < 0 || hs.Runway >= len(g.Layout.Runways) || hs.Offset <= 0 {
		return false
	}
	r := g.Layout.Runways[hs.Runway]
	a, b := r.Primary.Threshold, r.Secondary.Threshold
	if math.Abs(calc.AlongTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon)-hs.FromPrimary) > 150 {
		return false
	}
	return math.Abs(calc.CrossTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon)) < hs.Offset-m
}

// creeper is a departure's controller that can roll past its holding point
// (traffic.TaxiController.Creep).
type creeper interface {
	Creep(m float64) (float64, error)
}

// incursionTick: a departure holding short of its runway, not cleared, at
// its chance rolls past the line (Creep); one seen past it (its nose past
// the line, held there) is an incursion: the tower says "hold position",
// or on a staffed tower the player is to.
func (cc *controlCenter) incursionTick(now time.Time, c *ViolationOps, it *controlled) {
	if it.dep == nil || it.graph == nil {
		return
	}
	x := cc.core.violations()
	it.mu.Lock()
	v := it.view
	it.mu.Unlock()
	x.mu.Lock()
	e := x.incursions[it.Tail]
	x.mu.Unlock()
	holding := !v.Done && v.State == traffic.TaxiHoldingShort.String() && v.HoldAt != nil
	if e != nil {
		// Lined up (cleared) or gone: over.
		if !holding {
			if e.seen.IsZero() {
				x.mu.Lock()
				delete(x.incursions, it.Tail)
				x.mu.Unlock()
			} else if v.State == traffic.TaxiLiningUp.String() || v.State == traffic.TaxiLinedUp.String() {
				x.corrected(e.event, now, "") // on from there once cleared
			}
			return
		}
		if !e.seen.IsZero() {
			return
		}
	}
	if !holding {
		return
	}
	nose := traffic.NoseGear(v.Position, v.Heading, traffic.MotionProfileFor(v.Model))
	// Seen past the line: only one that made the error (a crew held short
	// by the data a little past it is no incursion).
	if e != nil && pastHoldLine(it.graph, v.HoldAt.Node, nose, traffic.IncursionPastLineM) {
		cc.incursionSeen(now, it, v, nose, e)
		return
	}
	own, ok := ownHold(it.graph, v)
	if e != nil || !ok || own.Node != v.HoldAt.Node || !it.dep.LineUpClearedAt().IsZero() {
		return
	}
	cr, ok := it.dep.(creeper)
	if !ok || !x.chance(traffic.ViolationRunwayIncursion, it.Tail) {
		return
	}
	m := c.errorOf(traffic.ViolationRunwayIncursion).Meters
	if m <= 0 {
		m = traffic.IncursionMeters
	}
	var past float64
	err := cc.do(func() error {
		var err error
		past, err = cr.Creep(m)
		return err
	})
	if err != nil {
		return // no room, traffic on its way: the next second
	}
	x.madeBy(traffic.ViolationRunwayIncursion, it.Tail)
	x.mu.Lock()
	x.incursions[it.Tail] = &aiError{since: now}
	x.mu.Unlock()
	cc.log.printf("%-6s violation: rolls %.0f m past the holding point of %s without a clearance", it.Tail, past, v.HoldAt.Runway)
}

// incursionOpen reports whether tail has rolled past its holding point and
// not been stopped yet (its tower's clearance waits for that); false with
// violations off.
func (cc *controlCenter) incursionOpen(tail string) bool {
	if cc.core == nil {
		return false
	}
	x := cc.core.violations()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return false
	}
	e := x.incursions[tail]
	return e != nil && !e.stopped
}

// incursionSeen records it, seen past its holding point, and has the
// controller stop it.
func (cc *controlCenter) incursionSeen(now time.Time, it *controlled, v ControlView, nose airport.LatLon, e *aiError) {
	x := cc.core.violations()
	who := it.controllerOf(traffic.PosTower)
	id := x.record(ViolationEvent{Kind: traffic.ViolationRunwayIncursion, Callsign: it.Tail, At: now, ICAO: it.ICAO, Position: nose,
		Severity: traffic.SeverityMajor, Rule: ruleIncursion, Controller: who,
		Detail: fmt.Sprintf("past the holding point of runway %s without a clearance", v.HoldAt.Runway)})
	x.mu.Lock()
	e.event, e.seen = id, now
	// A player's tower: theirs to stop and clear; the crew holds there.
	e.stopped = who != "ai"
	x.incursions[it.Tail] = e
	x.mu.Unlock()
	cc.log.printf("%-6s violation: past the holding point of %s (%s)", it.Tail, v.HoldAt.Runway, who)
	if who != "ai" {
		return
	}
	it.call(traffic.PosTower, prioSeparation, func() {
		tx := traffic.IncursionHold(traffic.PosTower, it.Tail)
		it.say(tx)
		x.mu.Lock()
		e.stopped = true
		x.mu.Unlock()
		x.corrected(id, it.cc.clock.Now(), tx.Text)
	})
}

// wrongTurnTick: a departure taxiing, at its chance, takes a wrong turn at
// a junction ahead (a taxiway off its route with a way on from it, no
// runway crossed); one seen off the route it should have taxied gets the
// route on from where it is.
func (cc *controlCenter) wrongTurnTick(now time.Time, c *ViolationOps, it *controlled) {
	if it.dep == nil || it.graph == nil {
		return
	}
	x := cc.core.violations()
	it.mu.Lock()
	v := it.view
	pos := it.atc
	it.mu.Unlock()
	x.mu.Lock()
	wt := x.wrongTurns[it.Tail]
	x.mu.Unlock()
	taxiing := !v.Done && v.OnGround && v.State == traffic.TaxiTaxiing.String()
	if wt != nil {
		if !wt.seen.IsZero() {
			return
		}
		if !taxiing || now.Sub(wt.since) > errorGiveUp {
			x.mu.Lock()
			delete(x.wrongTurns, it.Tail)
			x.mu.Unlock()
			return
		}
		// The nose gear, which follows the taxiway centreline.
		nose := traffic.NoseGear(v.Position, v.Heading, traffic.MotionProfileFor(v.Model))
		if offRoute(wt.route, nose) <= traffic.WrongTurnOffRouteM {
			return
		}
		if pos == "" {
			pos = traffic.PosGround
		}
		who := it.controllerOf(pos)
		id := x.record(ViolationEvent{Kind: traffic.ViolationWrongTurn, Callsign: it.Tail, At: now, ICAO: it.ICAO, Position: v.Position,
			Severity: traffic.SeverityMinor, Rule: ruleWrongTurn, Controller: who, Detail: "off the cleared taxi route"})
		x.mu.Lock()
		wt.event, wt.seen = id, now
		x.mu.Unlock()
		cc.log.printf("%-6s violation: off its taxi route (%s)", it.Tail, who)
		if who != "ai" {
			return // the player's; the crew taxis on along the way it found
		}
		it.call(pos, prioTaxi, func() {
			it.mu.Lock()
			tx := it.rerouteSaid()
			it.mu.Unlock()
			if tx.Text == "" {
				return
			}
			tx = traffic.WrongTurn(pos, it.Tail, tx)
			it.say(tx)
			x.corrected(id, it.cc.clock.Now(), tx.Text)
		})
		return
	}
	if !taxiing || v.AtLimit || v.LimitNode >= 0 || !it.dep.LineUpClearedAt().IsZero() || it.dep.Backtracks() {
		return
	}
	if _, ok := it.dep.(*traffic.TaxiController); !ok {
		return
	}
	r := it.dep.Route()
	if r == nil || len(r.Nodes) < 3 {
		return
	}
	// The chance first (cheap; drawn, it stays due until a junction suits).
	if !x.chance(traffic.ViolationWrongTurn, it.Tail) {
		return
	}
	via, from, ok := wrongTurnVia(it.graph, r, v)
	if !ok {
		return
	}
	if err := cc.do(func() error { return it.dep.TaxiVia(via) }); err != nil {
		cc.log.printf("%-6s violation: wrong turn not taken: %v", it.Tail, err)
		return
	}
	// Planned through its first point and on (not back the way it came):
	// else it is put back on a route from where it is.
	if nr := it.dep.Route(); nr == nil || !onwardThrough(nr, via) {
		_ = cc.do(func() error { return it.dep.ChangeRunway(v.Runway, v.Entry, nil) })
		cc.log.printf("%-6s violation: wrong turn not taken: routed back", it.Tail)
		return
	}
	x.madeBy(traffic.ViolationWrongTurn, it.Tail)
	x.mu.Lock()
	x.wrongTurns[it.Tail] = &wrongTurn{aiError: aiError{since: now}, route: slices.Clone(r.Points[max(from-1, 0):])}
	x.mu.Unlock()
	cc.log.printf("%-6s violation: takes a wrong turn at node %d", it.Tail, r.Nodes[from])
}

// wrongTurnVia is a wrong turn for a departure as v on route r: the via
// points of a way through a taxiway leaving a junction of r
// wrongTurnFromM–wrongTurnToM ahead (named, not r's, wrongTurnMinEdgeM or
// longer, turned off no more than wrongTurnMaxDeg, onto no runway), on to
// the runway from there without turning back or crossing a runway r does
// not, no more than wrongTurnExtraM longer, the junction before any
// holding point ahead; from is r's index of the point the
// aircraft is nearest. false when there is none.
func wrongTurnVia(g *airport.Graph, r *airport.Route, v ControlView) ([]airport.NodeID, int, bool) {
	near, best := 0, math.Inf(1)
	nose := traffic.NoseGear(v.Position, v.Heading, traffic.MotionProfileFor(v.Model))
	for i, p := range r.Points {
		if d := calc.HaversineMeters(p.Lat, p.Lon, nose.Lat, nose.Lon); d < best {
			near, best = i, d
		}
	}
	if best > 60 {
		return nil, 0, false
	}
	onRoute := map[airport.NodeID]bool{}
	for _, n := range r.Nodes {
		onRoute[n] = true
	}
	rest := 0.0
	for i := near + 1; i < len(r.Points); i++ {
		rest += calc.HaversineMeters(r.Points[i-1].Lat, r.Points[i-1].Lon, r.Points[i].Lat, r.Points[i].Lon)
	}
	d := 0.0
	for i := near + 1; i < len(r.Nodes)-2; i++ {
		d += calc.HaversineMeters(r.Points[i-1].Lat, r.Points[i-1].Lon, r.Points[i].Lat, r.Points[i].Lon)
		if d < wrongTurnFromM {
			continue
		}
		// Not past a holding point: the turn before any runway ahead.
		if d > wrongTurnToM || g.Nodes[r.Nodes[i]].HoldShort != nil {
			break
		}
		j, prev := r.Nodes[i], r.Nodes[i-1]
		in := calc.BearingDegrees(g.Nodes[prev].Position.Lat, g.Nodes[prev].Position.Lon, g.Nodes[j].Position.Lat, g.Nodes[j].Position.Lon)
		for _, e := range g.Adj[j] {
			w := g.Nodes[e.To]
			if onRoute[e.To] || e.Name == "" || e.Length < wrongTurnMinEdgeM || e.AlongRunway || w.Kind != airport.NodeTaxiPoint || g.RunwayAt(w.Position, 30) >= 0 {
				continue
			}
			out := calc.BearingDegrees(g.Nodes[j].Position.Lat, g.Nodes[j].Position.Lon, w.Position.Lat, w.Position.Lon)
			if math.Abs(headingDiff(in, out)) > wrongTurnMaxDeg {
				continue
			}
			on, err := g.RouteToRunwayFrom(e.To, j, v.Runway, v.Entry, airport.RouteOptions{})
			// No runway crossed the route did not cross.
			if err != nil || len(on.Nodes) < 2 || on.Nodes[1] == j || d+e.Length+on.Length > rest+wrongTurnExtraM ||
				slices.ContainsFunc(on.RunwayCrossings, func(x string) bool { return !slices.Contains(r.RunwayCrossings, x) }) {
				continue
			}
			return []airport.NodeID{e.To, on.Nodes[1]}, near, true
		}
	}
	return nil, 0, false
}

// onwardThrough reports whether r goes through via in order, not turning
// back at the first.
func onwardThrough(r *airport.Route, via []airport.NodeID) bool {
	at := slices.Index(r.Nodes, via[0])
	return at > 0 && at+1 < len(r.Nodes) && r.Nodes[at+1] == via[1] && r.Nodes[at-1] != via[1]
}

// offRoute is how far p is from the polyline route, metres.
func offRoute(route []airport.LatLon, p airport.LatLon) float64 {
	best := math.Inf(1)
	for i := 1; i < len(route); i++ {
		a, b := route[i-1], route[i]
		l := calc.HaversineMeters(a.Lat, a.Lon, b.Lat, b.Lon)
		along := calc.AlongTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon)
		var d float64
		switch {
		case along <= 0:
			d = calc.HaversineMeters(a.Lat, a.Lon, p.Lat, p.Lon)
		case along >= l:
			d = calc.HaversineMeters(b.Lat, b.Lon, p.Lat, p.Lon)
		default:
			d = math.Abs(calc.CrossTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon))
		}
		best = math.Min(best, d)
	}
	if len(route) == 1 {
		best = calc.HaversineMeters(route[0].Lat, route[0].Lon, p.Lat, p.Lon)
	}
	return best
}

// bustFor is how far past ft a departure climbing to it on (said its
// level) overshoots at its chance: a level bust, only with nobody within
// bustClearNM and bustClearFt of the levels it passes; 0 none. player: a
// player clears it (a staffed departure).
func (cc *controlCenter) bustFor(it *controlled, ft float64, said string, player bool) float64 {
	if cc.core == nil {
		return 0
	}
	x := cc.core.violations()
	c := x.config()
	if c == nil || ft <= 0 {
		return 0
	}
	over := c.errorOf(traffic.ViolationLevelBust).Feet
	if over <= 0 {
		over = traffic.LevelBustOvershootFt
	}
	x.mu.Lock()
	b := x.busts[it.Tail]
	again := b != nil && b.ft == ft && b.seen.IsZero()
	x.mu.Unlock()
	if b != nil {
		if again {
			return over // climbed on again to the same level: the same bust
		}
		return 0
	}
	a, ok := aircraftOf(it, cc.world.Aircraft())
	if !ok {
		return 0
	}
	for _, o := range cc.world.Aircraft() {
		if o.ObjectID == a.ObjectID || o.OnGround {
			continue
		}
		if calc.HaversineNM(a.Position.Lat, a.Position.Lon, o.Position.Lat, o.Position.Lon) < bustClearNM && o.AltFt > ft-bustClearFt && o.AltFt < ft+over+bustClearFt {
			return 0 // someone near the levels it would pass: never forced
		}
	}
	if !x.chance(traffic.ViolationLevelBust, it.Tail) {
		return 0
	}
	x.madeBy(traffic.ViolationLevelBust, it.Tail)
	x.mu.Lock()
	x.busts[it.Tail] = &bustError{aiError: aiError{since: cc.clock.Now()}, ft: ft, said: said, player: player}
	x.mu.Unlock()
	cc.log.printf("%-6s violation: climbs %.0f ft past its cleared %.0f ft", it.Tail, over, ft)
	return over
}

// staffedBustTick: a departure on a staffed departure station, handed
// over and climbing to the level of its clearance (held there for the
// player, crewAsksHigher), at its chance climbs past it: its route's
// points at that level raised by the overshoot. The player is to catch it.
func (cc *controlCenter) staffedBustTick(c *ViolationOps, it *controlled, air []traffic.TrackedAircraft) {
	if it.dep == nil {
		return
	}
	it.mu.Lock()
	ft, capped, state, said := it.clearedFt, it.climbCapped, it.view.State, it.climbSaid
	it.mu.Unlock()
	if !capped || ft <= 0 || state != traffic.TaxiComplete.String() || it.controllerOf(traffic.PosDeparture) != "player" {
		return
	}
	a, ok := aircraftOf(it, air)
	if !ok || a.AltFt < ft-3000 || a.AltFt > ft-500 || a.VSFpm < 300 {
		return
	}
	x := cc.core.violations()
	x.mu.Lock()
	done := x.busts[it.Tail] != nil || x.made[traffic.ViolationLevelBust][it.Tail]
	x.mu.Unlock()
	if done {
		return
	}
	if said == "" {
		said = fmt.Sprintf("%.0f feet", ft)
	}
	over := cc.bustFor(it, ft, said, true)
	if over <= 0 {
		return
	}
	plan := it.dep.ClimbPlan(a.Position)
	route := []traffic.RoutePoint{{Position: a.Position, AltFt: a.AltFt, Kts: a.GroundKts}}
	for _, p := range traffic.ProfileAhead(a.Position, plan) {
		if p.AltFt >= ft-1 {
			p.AltFt = ft + over
		}
		route = append(route, p)
	}
	if err := cc.do(func() error { return it.dep.Reroute(route) }); err != nil {
		x.mu.Lock()
		delete(x.busts, it.Tail)
		x.mu.Unlock()
		cc.log.printf("%-6s violation: level bust not flown: %v", it.Tail, err)
	}
}

// bustsTick: a departure busting its level, seen more than
// traffic.LevelBustFt past it, is told its cleared level and levels back
// there; on a player's station the crew finds it itself.
func (cc *controlCenter) bustsTick(now time.Time, c *ViolationOps, ours map[string]*controlled, air []traffic.TrackedAircraft) {
	x := cc.core.violations()
	x.mu.Lock()
	busts := map[string]*bustError{}
	for cs, b := range x.busts {
		busts[cs] = b
	}
	x.mu.Unlock()
	for cs, b := range busts {
		it := ours[cs]
		a, seen := traffic.TrackedAircraft{}, false
		if it != nil {
			a, seen = aircraftOf(it, air)
		}
		drop := func() {
			x.mu.Lock()
			delete(x.busts, cs)
			x.mu.Unlock()
		}
		switch {
		case !seen || now.Sub(b.since) > bustGiveUp:
			drop()
			continue
		case b.seen.IsZero():
			it.mu.Lock()
			cleared := it.radarFt
			if b.player {
				cleared = it.clearedFt
			}
			it.mu.Unlock()
			if cleared != b.ft {
				drop() // cleared to another level since: no bust
				continue
			}
		}
		b.peak = math.Max(b.peak, a.AltFt)
		if !b.seen.IsZero() {
			if math.Abs(a.AltFt-b.ft) <= traffic.LevelBustFt && b.peak > b.ft+traffic.LevelBustFt && now.Sub(b.seen) > 10*time.Second {
				drop() // back at its level
			}
			continue
		}
		if a.AltFt <= b.ft+traffic.LevelBustFt {
			continue
		}
		pos := traffic.PosDeparture
		who := it.controllerOf(pos)
		id := x.record(ViolationEvent{Kind: traffic.ViolationLevelBust, Callsign: cs, At: now, ICAO: it.ICAO, Position: a.Position, AltFt: a.AltFt,
			Severity: traffic.SeverityMajor, Rule: ruleLevelBust, Controller: who, Value: a.AltFt - b.ft, Limit: traffic.LevelBustFt,
			Detail: fmt.Sprintf("cleared %s, at %.0f ft", b.said, a.AltFt)})
		x.mu.Lock()
		b.event, b.seen = id, now
		x.mu.Unlock()
		cc.log.printf("%-6s violation: %.0f ft past its cleared %.0f ft (%s)", cs, a.AltFt-b.ft, b.ft, who)
		back := func(said string) {
			at, ok := aircraftOf(it, cc.world.Aircraft())
			if !ok {
				return
			}
			route := stopHeld(at, stoppedLevel{atFt: b.ft, climb: true}, it.dep.ClimbPlan(at.Position))
			// Back at the level soon, not by the next fix (the simulator's
			// AI levels off along a leg): a point backNM ahead at it.
			lat, lon := calc.DisplaceByHeading(at.Position.Lat, at.Position.Lon, at.Heading, backNM*1852)
			route = slices.Insert(route, 1, traffic.RoutePoint{Position: airport.LatLon{Lat: lat, Lon: lon}, AltFt: b.ft, Kts: at.GroundKts})
			if err := cc.do(func() error { return it.dep.Reroute(route) }); err != nil {
				cc.log.printf("%-6s violation: not levelled back: %v", cs, err)
				return
			}
			x.corrected(id, cc.clock.Now(), said)
		}
		if who == "ai" {
			it.call(pos, prioSeparation, func() {
				tx := traffic.CheckLevel(pos, cs, b.said)
				it.say(tx)
				back(tx.Text)
			})
			continue
		}
		if d, ok := c.selfCorrect(traffic.ViolationLevelBust); ok {
			cc.pending.later(now.Add(d), func() {
				x.mu.Lock()
				still := x.busts[cs] == b
				x.mu.Unlock()
				if still {
					back("")
				}
			})
		}
	}
}

// holdCall holds back the first call f of VFR arrival it at its chance of
// an infringement: it flies into the zone silent, and calls once the
// tower has seen it there (infringersTick). false: not held, f is the
// caller's to make.
func (cc *controlCenter) holdCall(it *controlled, f func()) bool {
	if cc.core == nil {
		return false
	}
	x := cc.core.violations()
	if x.config() == nil || !x.chance(traffic.ViolationAirspace, it.Tail) {
		return false
	}
	x.madeBy(traffic.ViolationAirspace, it.Tail)
	x.mu.Lock()
	x.infringers[it.Tail] = &infringer{aiError: aiError{since: cc.clock.Now()}, call: f}
	x.mu.Unlock()
	cc.log.printf("%-6s violation: no call before the control zone", it.Tail)
	return true
}

// infringersTick: a VFR arrival silent in the zone InfringementSilentSec
// is called by the tower ("traffic believed to be you…") and makes its
// call then; on a staffed tower the crew calls SelfCorrectSec later. One
// never in the zone calls after infringementWithin, no violation.
func (cc *controlCenter) infringersTick(now time.Time, c *ViolationOps, ours map[string]*controlled, air []traffic.TrackedAircraft, airports []string) {
	x := cc.core.violations()
	x.mu.Lock()
	list := map[string]*infringer{}
	for cs, f := range x.infringers {
		if !f.called {
			list[cs] = f
		}
	}
	x.mu.Unlock()
	for cs, f := range list {
		it := ours[cs]
		call := func() {
			x.mu.Lock()
			done := f.called
			f.called = true
			x.mu.Unlock()
			if !done {
				f.call()
			}
		}
		if it == nil {
			x.mu.Lock()
			delete(x.infringers, cs)
			x.mu.Unlock()
			continue
		}
		a, ok := aircraftOf(it, air)
		if !ok {
			continue
		}
		in := !a.OnGround && slices.Contains(traffic.ControlledClasses, cc.classAt(a, airports))
		if !in {
			if now.Sub(f.since) > infringementWithin {
				call() // never in the zone: its call as ever
			}
			continue
		}
		if f.inZone.IsZero() {
			f.inZone = now
		}
		if now.Sub(f.inZone) < time.Duration(traffic.InfringementSilentSec*float64(time.Second)) || !f.seen.IsZero() {
			continue
		}
		who := it.controllerOf(traffic.PosTower)
		id := x.record(ViolationEvent{Kind: traffic.ViolationAirspace, Callsign: cs, At: now, ICAO: it.ICAO, Position: a.Position, AltFt: a.AltFt,
			Severity: traffic.SeverityMajor, Rule: ruleAirspace, Controller: who, Detail: "VFR in the control zone without a call or a clearance"})
		f.event, f.seen = id, now
		cc.log.printf("%-6s violation: in the control zone without a clearance (%s)", cs, who)
		if who == "ai" {
			name, _ := cc.stationOf(it.ICAO, traffic.PosTower)
			zone := strings.TrimSpace(strings.TrimSuffix(name, " Tower"))
			it.call(traffic.PosTower, prioRunway, func() {
				tx := traffic.ZoneInfringement(traffic.PosTower, cs, zone)
				it.say(tx)
				call()
				x.corrected(id, cc.clock.Now(), tx.Text)
			})
			continue
		}
		if d, ok := c.selfCorrect(traffic.ViolationAirspace); ok {
			cc.pending.later(now.Add(d), func() {
				call()
				x.corrected(id, cc.clock.Now(), "")
			})
		}
	}
}

// violationsRadio sets the radio's readback slips from the violations:
// none when off.
func (cc *controlCenter) violationsRadio() {
	k := cc.core
	if k == nil {
		return
	}
	x := k.violations()
	cfg := x.config()
	if cfg == nil {
		cc.radio.SetSlips(nil)
		return
	}
	share := func(kind traffic.ViolationKind) func(t traffic.Transmission) float64 {
		return func(t traffic.Transmission) float64 {
			x.mu.Lock()
			defer x.mu.Unlock()
			c := x.cfg
			if c == nil || x.ours[t.Callsign] == nil || k.prio.has(t.Callsign) {
				return 0 // ours only, never an emergency
			}
			if c.named(kind, t.Callsign) && !x.made[kind][t.Callsign] {
				return 1
			}
			return c.share(kind)
		}
	}
	cc.radio.SetSlips(&traffic.RadioSlips{Seed: cfg.Seed, Wrong: share(traffic.ViolationReadback), Missed: share(traffic.ViolationMissedReadback),
		Correct: func(t traffic.Transmission) bool {
			x.mu.Lock()
			it := x.ours[t.Callsign]
			x.mu.Unlock()
			if it == nil {
				return true
			}
			if it.gates.Load() {
				return false
			}
			name, _ := cc.stationOf(it.ICAO, t.Position)
			_, staffed := k.staffedAt(it.ICAO, t.Position, name)
			return !staffed
		},
		OnSlip: func(kind traffic.ViolationKind, t, said traffic.Transmission, corrected bool) {
			x.mu.Lock()
			defer x.mu.Unlock()
			if x.made[kind] == nil {
				x.made[kind] = map[string]bool{}
			}
			x.made[kind][t.Callsign] = true
			x.slips = append(x.slips, slipNote{kind: kind, t: t, said: said, corrected: corrected})
		}})
}

// noteSlips makes the radio's slips events.
func (cc *controlCenter) noteSlips(now time.Time, slips []slipNote, ours map[string]*controlled, air []traffic.TrackedAircraft) {
	x := cc.core.violations()
	for _, s := range slips {
		e := ViolationEvent{Kind: s.kind, Callsign: s.t.Callsign, At: now, ICAO: s.t.Airport, Severity: traffic.SeverityMinor, Controller: "ai"}
		if !s.corrected {
			e.Controller = "player"
		}
		if it := ours[s.t.Callsign]; it != nil {
			if a, ok := aircraftOf(it, air); ok {
				e.Position, e.AltFt = a.Position, a.AltFt
			}
		}
		switch s.kind {
		case traffic.ViolationReadback:
			e.Rule, e.Detail = ruleReadback, fmt.Sprintf("%q read back as %q", s.t.Text, s.said.Text)
		default:
			e.Rule, e.Detail = ruleMissedRB, fmt.Sprintf("%q not read back", s.t.Text)
		}
		if s.corrected {
			t := now
			e.Corrected, e.CorrectedAt = true, &t
		}
		x.record(e)
		cc.log.printf("%-6s violation: %s (%s)", s.t.Callsign, s.kind, e.Controller)
	}
}
