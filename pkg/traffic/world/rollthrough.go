package world

import (
	"slices"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// A departure taxiing up to its runway, the runway next and close
// (TaxiController.RunwayNext), may be cleared for take-off before it gets
// to the holding point and roll through it onto the runway without a stop
// (#1568): a standard way to keep the runway moving. The clearance is
// offered only while every check the tower makes at the holding point
// passes for it — the runway free, the departure interval behind the last
// one (wake), the next arrival far enough out — decided as for one holding
// short there, its taxi to the holding point counted in its line-up time,
// on a copy of the runway's state (as PlayerRunway). "lineupbehind" is
// offered while the next arrival is all it waits for.

// rollThroughLineUp: the line-up counted after the taxi to the holding
// point (the tower's own LineUpTime).
const rollThroughLineUp = 60 * time.Second

// rollThroughOffer drops from a taxiing departure's offered actions a
// take-off or a line-up behind the tower's checks do not pass for now.
func (it *controlled) rollThroughOffer(actions []string) []string {
	return slices.DeleteFunc(actions, func(a string) bool {
		return a == "takeoff" && !it.rollTakeoff.Load() || a == "lineupbehind" && !it.rollBehind.Load()
	})
}

// rollThrough decides, each tower look, the take-off and the line-up
// behind for every departure taxiing up to its runway.
func (t *towers) rollThrough(now time.Time, items []*controlled, layout func(string) *airport.Layout) {
	for _, it := range items {
		takeoff, behind := t.rollThroughChecks(now, it, layout)
		it.rollTakeoff.Store(takeoff)
		it.rollBehind.Store(behind)
	}
}

// rollThroughChecks: the take-off may be given to it now, rolling through
// its holding point; the line-up behind the next arrival may be.
func (t *towers) rollThroughChecks(now time.Time, it *controlled, layout func(string) *airport.Layout) (bool, bool) {
	if it.dep == nil {
		return false, false
	}
	it.mu.Lock()
	v, atc := it.view, it.atc
	it.mu.Unlock()
	// The tower's to clear: on its frequency already, not still on ground's.
	if v.Done || atc != traffic.PosTower || v.State != traffic.TaxiTaxiing.String() || !v.OnGround || !it.dep.RunwayNext() {
		return false, false
	}
	l := layout(it.ICAO)
	if l == nil {
		return false, false
	}
	r, ok := runwayOf(l, v.Runway)
	if !ok {
		return false, false
	}
	// Closed, or held for the user aircraft: not onto it.
	shut := nav.RunwayLimits{Closed: t.cc.core.shut(it.ICAO)}
	if slices.ContainsFunc(strings.Split(r.Name(), "/"), shut.ClosedEnd) || t.cc.core.playerBlocks(it.ICAO, r.Name(), l) {
		return false, false
	}
	k := it.ICAO + " " + r.Name()
	t.mu.Lock()
	rc := t.ctl[k]
	users := append([]traffic.RunwayUser(nil), t.users[k]...)
	t.mu.Unlock()
	if rc == nil {
		rc = traffic.NewRunwayController(traffic.RunwayControllerOptions{}) // nobody on it yet
	} else {
		rc = rc.Clone()
	}
	list := slices.DeleteFunc(users, func(u traffic.RunwayUser) bool { return u.Callsign == v.Tail })
	// As at its holding point, ours to clear, its taxi there and its line-up
	// still to come.
	taxi := time.Duration(v.TaxiRemainingM / (traffic.TaxiSpeedKts * 1852 / 3600) * float64(time.Second))
	u := traffic.RunwayUser{Callsign: v.Tail, Wake: traffic.WakeFor(v.Model), Route: v.Procedure, End: v.Runway,
		Phase: traffic.RunwayHoldingShort, ClimbKts: climbKts(v.Model), LineUpIn: taxi + rollThroughLineUp, RollToEnd: it.dep.RollToEnd()}
	d := rc.Decide(now, append(list, u))
	takeoff := slices.Contains(d.Takeoff, v.Tail)
	if takeoff {
		// A runway crossing this one in use: not through it.
		if x, _ := t.crossingBusy(it.ICAO, r, l.Runways); x != "" {
			takeoff = false
		}
	}
	return takeoff, d.LineUpBehind[v.Tail] != ""
}

// behindOf: departure tail is told to line up behind (lineUpBehind).
func (t *towers) behindOf(tail string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.behind[tail]
	return ok
}

// takeoffArrivals decides, each tower look, for every departure of ours
// holding short of its runway, taxiing up to it or lining up, and not yet
// cleared for take-off, the arrival a take-off (takeoffArrival) or a
// line-up (lineUpArrival) given now would not go ahead of: "takeoff" or
// "lineup" is not offered while there is one (VECTOR.PRO #134 a).
func (t *towers) takeoffArrivals(items []*controlled, layout func(string) *airport.Layout) {
	for _, it := range items {
		takeoff, lineUp := "", ""
		if it.dep != nil {
			if l := layout(it.ICAO); l != nil {
				takeoff, lineUp = t.departureArrival(it, l, "takeoff"), t.departureArrival(it, l, "lineup")
			}
		}
		it.takeoffArr.Store(&takeoff)
		it.lineUpArr.Store(&lineUp)
		t.mu.Lock()
		b, behind := t.behind[it.Tail]
		t.mu.Unlock()
		it.behindGiven.Store(behind)
		taken := false
		if it.dep != nil {
			it.mu.Lock()
			rwy := it.view.Runway
			it.mu.Unlock()
			if l := layout(it.ICAO); l != nil {
				if r, ok := runwayOf(l, rwy); ok {
					taken = t.behindOther(it.Tail, it.ICAO, r.Name()) != ""
				}
			}
		}
		it.behindTaken.Store(taken)
		// The player's on its stand: not sent to a holding point an
		// arrival's way in passes while it would wait there (holdForWayIn
		// for the AI's ground, VECTOR.PRO #134 TNCM H).
		wayIn := ""
		it.mu.Lock()
		st := it.view.State
		it.mu.Unlock()
		if it.dep != nil && it.gates.Load() && (st == traffic.TaxiAwaitingPushback.String() || st == traffic.TaxiAwaitingTaxi.String()) {
			o, in := it.holdPointArrival()
			it.mu.Lock()
			it.view.DepartHeldUntil = nil
			if o != nil {
				wayIn = o.Tail
				until := t.cc.clock.Now().Add(in)
				it.view.DepartHeldUntil = &until
			}
			it.mu.Unlock()
		}
		it.wayInArr.Store(&wayIn)
		it.showArrivalHeld(takeoff, lineUp, b.arrival, wayIn)
	}
}

// showArrivalHeld says (ControlView.DepartHeld) the arrival a departure of
// the player's holding short waits for when neither its line-up nor its
// take-off may be given ahead of it (takeoffArrivals): it waits on that
// arrival, not on the player, and is not charged the wait (game.go,
// inWay), as a clearance the player gave and the engine held (#107).
// Before, the player was charged for a departure kept short by the very
// rule that took "lineup" and "takeoff" off its offer. What it said is
// taken back once the arrival is no longer in its way.
func (it *controlled) showArrivalHeld(takeoff, lineUp, behind, wayIn string) {
	it.mu.Lock()
	defer it.mu.Unlock()
	held := ""
	switch {
	case !it.gates.Load():
	case wayIn != "" && (it.view.State == traffic.TaxiAwaitingPushback.String() || it.view.State == traffic.TaxiAwaitingTaxi.String()):
		held = wayIn // kept on its stand for that one's way in
	case it.view.State != traffic.TaxiHoldingShort.String():
	case behind != "":
		// Told by the player to line up behind it: waiting for that
		// arrival as told, not on the player.
		held = behind
	case takeoff != "" && lineUp != "":
		held = lineUp
	}
	switch {
	case held != "":
		// Over a clearance of the player's held before for another (TNCM:
		// WIA682's line-up held for KLM1573, then kept short for WIA212,
		// charged a wait every 30 s with KLM1573 long gone): who it waits
		// for now.
		it.view.DepartHeld, it.arrHeldShown = held, held
	case held == "" && it.arrHeldShown != "" && it.view.DepartHeld == it.arrHeldShown:
		it.view.DepartHeld, it.arrHeldShown, it.view.DepartHeldUntil = "", "", nil
	}
}

// takeoffArrival is the arrival a take-off given now to it would not be
// airborne ahead of (departureArrival).
func (t *towers) takeoffArrival(it *controlled, l *airport.Layout) string {
	return t.departureArrival(it, l, "takeoff")
}

// departureArrival is the arrival the runway clearance action ("takeoff"
// or "lineup") given now to it, a departure of ours, would not go ahead of
// by the tower's own rule (RunwayController.TakeoffArrival, LineUpArrival)
// at its line-up time now (TaxiController.LineUpLeft; taxiing up to its
// runway, its taxi there and the tower's line-up, as rollThrough counts
// it); "" none, or it in any other state, or cleared for take-off already.
func (t *towers) departureArrival(it *controlled, l *airport.Layout, action string) string {
	it.mu.Lock()
	v := it.view
	it.mu.Unlock()
	if v.Done || it.dep.Cleared("takeoff") || action == "lineup" && it.dep.Cleared("lineup") {
		return ""
	}
	r, ok := runwayOf(l, v.Runway)
	if !ok {
		return ""
	}
	u := traffic.RunwayUser{Callsign: v.Tail, Wake: traffic.WakeFor(v.Model), Route: v.Procedure, End: v.Runway, ClimbKts: climbKts(v.Model), Backtracks: it.dep.Backtracks(), RollToEnd: it.dep.RollToEnd()}
	switch {
	case v.State == traffic.TaxiHoldingShort.String() && (v.HoldingShortOf == "" || v.HoldingShortOf == r.Name()):
		u.Phase, u.LineUpIn = traffic.RunwayHoldingShort, it.dep.LineUpLeft()
	case v.State == traffic.TaxiTaxiing.String() && action == "lineup" && it.dep.RunwayNext():
		taxi := time.Duration(v.TaxiRemainingM / (traffic.TaxiSpeedKts * 1852 / 3600) * float64(time.Second))
		u.Phase, u.LineUpIn = traffic.RunwayHoldingShort, taxi+rollThroughLineUp
	case v.State == traffic.TaxiLiningUp.String() && action == "takeoff":
		u.Phase, u.LiningUp, u.LineUpIn = traffic.RunwayLinedUp, true, it.dep.LineUpLeft()
	default:
		return ""
	}
	k := it.ICAO + " " + r.Name()
	t.mu.Lock()
	rc := t.ctl[k]
	users := slices.Clone(t.users[k])
	t.mu.Unlock()
	if rc == nil {
		return ""
	}
	who := ""
	if action == "lineup" {
		who, _ = rc.LineUpArrival(users, u)
	} else {
		who, _ = rc.TakeoffArrival(users, u)
	}
	return who
}

// takeoffOffer drops "takeoff" and "lineup" from a departure's offered
// actions while that clearance given now would be held for an arrival
// (takeoffArrivals), and "lineup" while the towers keep a "lineupbehind"
// for it.
func (it *controlled) takeoffOffer(actions []string) []string {
	held := func(p *string) bool { return p != nil && *p != "" }
	takeoff, lineUp := held(it.takeoffArr.Load()), held(it.lineUpArr.Load())
	// Told to line up behind an arrival already: not said again (the
	// towers keep that clearance, the departure's controller does not
	// know it; offered again, it was given every second, TNCM WIA682).
	behind := it.behindGiven.Load() || it.behindTaken.Load()
	// Told to line up behind one: its line-up is that clearance, the
	// towers keep it; "lineup" is not offered beside it (VECTOR.PRO #148 e:
	// EDDM AUA1312 offered "lineup" after "lineupbehind", refused "already
	// cleared for that").
	given := it.behindGiven.Load()
	wayIn := held(it.wayInArr.Load())
	return slices.DeleteFunc(actions, func(a string) bool {
		switch a {
		case "pushback", "pushstart", "startup", "taxi", "upto":
			return wayIn
		}
		return a == "takeoff" && takeoff || a == "lineup" && (lineUp || given) || a == "lineupbehind" && behind
	})
}

// takeoffBlocker is the arrival the tower would not let departure it go
// ahead of from its holding point, its line-up lineUpIn from now (its
// taxi there and its line-up), by its own rule (TakeoffArrival); "" none.
func (t *towers) takeoffBlocker(it *controlled, l *airport.Layout, lineUpIn time.Duration) string {
	it.mu.Lock()
	v := it.view
	it.mu.Unlock()
	r, ok := runwayOf(l, v.Runway)
	if !ok {
		return ""
	}
	k := it.ICAO + " " + r.Name()
	t.mu.Lock()
	rc := t.ctl[k]
	users := slices.Clone(t.users[k])
	t.mu.Unlock()
	if rc == nil {
		return ""
	}
	u := traffic.RunwayUser{Callsign: v.Tail, Wake: traffic.WakeFor(v.Model), Route: v.Procedure, End: v.Runway, ClimbKts: climbKts(v.Model),
		Backtracks: it.dep.Backtracks(), Phase: traffic.RunwayHoldingShort, LineUpIn: lineUpIn, RollToEnd: it.dep.RollToEnd()}
	who, _ := rc.TakeoffArrival(users, u)
	return who
}
