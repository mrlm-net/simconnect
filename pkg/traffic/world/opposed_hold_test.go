package world

import (
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// exitArr is an arrival whose taxi clearance ground can hold
// (SetHoldForClearance) and give (ClearToTaxi).
type exitArr struct {
	passArr
	holdFor bool
	cleared int
}

func (a *exitArr) SetHoldForClearance(on bool) { a.holdFor = on }
func (a *exitArr) ClearToTaxi()                { a.cleared++ }

// movingDep is gapDep in a state the test sets.
type movingDep struct {
	gapDep
	state traffic.TaxiState
}

func (d *movingDep) State() traffic.TaxiState { return d.state }

// opposedBed is VECTOR.PRO #151's geometry on LKPR's ground: a departure
// on its stand at S taxis north 120 m to a lane and east along it 2 km to
// its holding point; an arrival off the runway stops at its exit 150 m
// south of the lane (clear of it), joins the lane 1.4 km east and taxis
// west along it, the other way, to 1 km east, then north to its stand.
// Its only way in (no stand: onlyWayInPast) comes the other way along the
// departure's way out for 400 m, beyond the departure's first 250 m.
type opposedBed struct {
	cc            *controlCenter
	g             *airport.Graph
	stand, lane   airport.LatLon
	route         []airport.LatLon
	join, offLane airport.LatLon
}

func newOpposedBed(t *testing.T) opposedBed {
	cc, g := pairBed(t)
	cc.takeoffNeed = func(string, string, traffic.RunwayUser) time.Duration { return 90 * time.Second }
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	b := opposedBed{cc: cc, g: g, stand: stand, lane: lane, join: offBy(lane, 90, 1400), offLane: offBy(lane, 90, 1000)}
	b.route = []airport.LatLon{stand, lane, offBy(lane, 90, 500), offBy(lane, 90, 1000), b.join, offBy(lane, 90, 2000)}
	return b
}

// plan is the arrival's plan: its way in from the runway past its exit
// stop (route point 2) along the lane the other way.
func (b opposedBed) plan(t *testing.T) *traffic.ArrivalPlan {
	t.Helper()
	_, end, ok := b.g.Layout.RunwayEnd("24")
	if !ok {
		t.Fatal("no runway 24")
	}
	exit := offBy(b.join, 180, 150)
	return &traffic.ArrivalPlan{End: end, VacateIndex: 2, Route: &airport.Route{Points: []airport.LatLon{
		offBy(exit, 180, 200), offBy(exit, 180, 100), exit, b.join, b.offLane, offBy(b.offLane, 0, 150)}}}
}

// arrival puts arrival tail (id) at cc, out seconds from its threshold
// on its approach (0: rolling out).
func (b opposedBed) arrival(t *testing.T, id int, tail string, out float64) (*controlled, *exitArr) {
	t.Helper()
	plan := b.plan(t)
	state := traffic.ArrivalApproaching
	if out <= 0 {
		state = traffic.ArrivalRollout
	}
	ha := &exitArr{passArr: passArr{state: state, plan: plan}}
	arr := &controlled{ID: id, Tail: tail, ICAO: "LKPR", cc: b.cc, arr: ha, graph: b.g, stand: -1, spoken: map[string]bool{}}
	arr.view.Model = pairModel
	if state == traffic.ArrivalApproaching {
		arr.view.Position = offBy(plan.End.LandingThreshold(), 60, out*traffic.ApproachSpeedKts*1852/3600)
		arr.view.Heading = 240
	} else {
		arr.view.Position = plan.Route.Points[0]
	}
	b.cc.mu.Lock()
	b.cc.items[id] = arr
	b.cc.mu.Unlock()
	return arr, ha
}

// departure puts the departure (id 2) on its stand for runway 30 (not the
// arrivals' 24: no runway sequence), asking for its push.
func (b opposedBed) departure() (*controlled, *movingDep) {
	length := 0.0
	for i := 1; i < len(b.route); i++ {
		length += calc.HaversineMeters(b.route[i-1].Lat, b.route[i-1].Lon, b.route[i].Lat, b.route[i].Lon)
	}
	md := &movingDep{gapDep: gapDep{pairDep{route: &airport.Route{Length: length, Points: b.route}}}, state: traffic.TaxiAwaitingPushback}
	dep := &controlled{ID: 2, Tail: "TST2", ICAO: "LKPR", cc: b.cc, dep: md, graph: b.g, spoken: map[string]bool{}, stand: -1}
	dep.view.Model, dep.view.Position, dep.view.Runway = pairModel, b.stand, "30"
	dep.request = "pushback"
	b.cc.mu.Lock()
	b.cc.items[2] = dep
	b.cc.mu.Unlock()
	return dep, md
}

// TestOpposedArrivalHeldAtExit (VECTOR.PRO #151): a departure whose way
// out an arrival's only way in comes the other way along, the arrival due
// there later than the departure's bounded wait (opposedFirstMax), is not
// held on its stand for it: it goes first, and ground holds the arrival at
// its exit (its taxi clearance held, "opposite-direction traffic" said in
// groundHeld) until the departure is past their shared way, then lets it
// taxi in. On v0.219.0 the departure waited on its stand for it.
func TestOpposedArrivalHeldAtExit(t *testing.T) {
	b := newOpposedBed(t)
	arr, ha := b.arrival(t, 10, "ARR1", 240)
	dep, md := b.departure()
	if o, in := dep.holdPointArrival(); o != nil {
		t.Fatalf("held on its stand for %s (%s): the arrival should be held short instead", o.Tail, in.Round(time.Second))
	}
	if !dep.opposedFirst[arr] {
		t.Fatal("the departure does not go first")
	}
	items := b.cc.snapshotItems()
	// On its approach: the order stands, nothing held or said yet.
	b.cc.holdShortForDepartures(items)
	if ha.holdFor || arr.heldShortFor != nil || arr.view.GroundHeld != "" {
		t.Fatalf("held on its approach (hold for clearance %v, groundHeld %q)", ha.holdFor, arr.view.GroundHeld)
	}
	// On its short final (it may still go around): nothing held or said.
	ha.state = traffic.ArrivalLanding
	b.cc.holdShortForDepartures(items)
	if ha.holdFor || arr.heldShortFor != nil || arr.view.GroundHeld != "" {
		t.Fatalf("held on its short final (hold for clearance %v, groundHeld %q)", ha.holdFor, arr.view.GroundHeld)
	}
	// Rolling out: its taxi clearance held.
	ha.state = traffic.ArrivalRollout
	arr.view.Position = b.plan(t).Route.Points[0]
	b.cc.holdShortForDepartures(items)
	if !ha.holdFor || arr.heldShortFor != dep {
		t.Fatalf("arrival not held at its exit (hold for clearance %v, held for %v)", ha.holdFor, arr.heldShortFor)
	}
	if !strings.HasPrefix(arr.view.GroundHeld, groundHeldOpposedWhat+"TST2") {
		t.Errorf("arrival groundHeld %q", arr.view.GroundHeld)
	}
	// Landed and stopped at its exit: told to hold short of the lane.
	ha.state = traffic.ArrivalAwaitingTaxi
	arr.view.Position = b.plan(t).Route.Points[2]
	b.cc.holdShortForDepartures(items)
	if !arr.heldShortSaid || ha.cleared != 0 {
		t.Errorf("at its exit: said %v, cleared %d", arr.heldShortSaid, ha.cleared)
	}
	// The departure taxiing, still before the shared way: still held.
	md.state = traffic.TaxiTaxiing
	dep.view.Position = offBy(b.lane, 90, 300)
	b.cc.holdShortForDepartures(items)
	if ha.cleared != 0 {
		t.Fatal("let go while the departure still comes along its way in")
	}
	// Past where their ways meet: the arrival taxis in, once it has been
	// by heldShortSettle.
	dep.view.Position = offBy(b.lane, 90, 1800)
	b.cc.holdShortForDepartures(items)
	if ha.cleared != 0 {
		t.Fatal("let go at once: not settled")
	}
	arr.heldShortClear = b.cc.clock.Now().Add(-heldShortSettle - time.Second)
	b.cc.holdShortForDepartures(items)
	if ha.cleared != 1 || ha.holdFor || arr.heldShortFor != nil || arr.view.GroundHeld != "" {
		t.Errorf("not let go once the departure was by: cleared %d, hold for clearance %v, held for %v, groundHeld %q", ha.cleared, ha.holdFor, arr.heldShortFor, arr.view.GroundHeld)
	}
}

// TestOpposedStandHoldBounded (VECTOR.PRO #151): an arrival coming the
// other way that is at its exit within the departure's push and the first
// part of its taxi (opposedWindowS), rolling out, still holds it on its
// stand (it is by soon: it goes first); the next one, further out, is held
// short for it instead, the departure's wait so far spent
// (opposedFirstMax). A stream never holds it for good.
func TestOpposedStandHoldBounded(t *testing.T) {
	b := newOpposedBed(t)
	arr, _ := b.arrival(t, 10, "ARR1", 0) // rolling out: by in a minute or two
	dep, _ := b.departure()
	o, in := dep.holdPointArrival()
	if o != arr {
		t.Fatalf("not held for the arrival rolling out (held for %v): it is by within the departure's window", tailOf(o))
	}
	if in > opposedFirstMax {
		t.Errorf("let go in %s, past opposedFirstMax", in.Round(time.Second))
	}
	if dep.opposedFirst[arr] {
		t.Error("goes first for one it waits for")
	}
	// Waited opposedFirstMax already (one after another): the next goes
	// after it.
	dep.opposedFrom = b.cc.clock.Now().Add(-opposedFirstMax - time.Second)
	b.cc.mu.Lock()
	delete(b.cc.items, 10)
	b.cc.mu.Unlock()
	next, _ := b.arrival(t, 11, "ARR2", 240)
	if o, in := dep.holdPointArrival(); o != nil {
		t.Errorf("held for %s (%s) after its window", o.Tail, in.Round(time.Second))
	}
	if !dep.opposedFirst[next] {
		t.Error("does not go before the next one")
	}
}

// TestOpposedNotHoldableKeepsStandHold (VECTOR.PRO #151): an arrival that
// cannot be held at its exit for the departure (its exit stop on the
// departure's way out, as from LROP 26R's exit; or one taxiing in already;
// or a player's) holds the departure on its stand as before.
func TestOpposedNotHoldableKeepsStandHold(t *testing.T) {
	for _, tc := range []string{"stop on its way out", "taxiing", "player's"} {
		b := newOpposedBed(t)
		arr, ha := b.arrival(t, 10, "ARR1", 240)
		switch tc {
		case "stop on its way out":
			p := ha.plan
			p.Route.Points[2] = offBy(b.join, 0, 5) // its exit stop on the lane
		case "taxiing":
			ha.state = traffic.ArrivalTaxiing
			arr.view.Position = b.plan(t).Route.Points[3]
		case "player's":
			arr.gates.Store(true)
		}
		dep, _ := b.departure()
		if o, _ := dep.holdPointArrival(); o != arr {
			t.Errorf("%s: held for %v, want ARR1 (as v0.219.0)", tc, tailOf(o))
		}
		if dep.opposedFirst[arr] {
			t.Errorf("%s: goes first", tc)
		}
		b.cc.holdShortForDepartures(b.cc.snapshotItems())
		if ha.holdFor || arr.heldShortFor != nil {
			t.Errorf("%s: arrival held at its exit", tc)
		}
	}
}

// TestNonOpposedStandHoldUnchanged (VECTOR.PRO #151): an arrival whose way
// in crosses the departure's holding point (not along its way out the other
// way) holds it as before: no order taken (opposedFirst), no arrival held at
// its exit.
func TestNonOpposedStandHoldUnchanged(t *testing.T) {
	cc, g := pairBed(t)
	cc.takeoffNeed = func(string, string, traffic.RunwayUser) time.Duration { return 90 * time.Second }
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	hold := offBy(lane, 90, 300)
	p := &traffic.ArrivalPlan{VacateIndex: 1, Route: &airport.Route{Points: []airport.LatLon{
		offBy(hold, 0, 400), offBy(hold, 0, 200), hold, offBy(hold, 180, 300)}}}
	_, end, _ := g.Layout.RunwayEnd("24")
	p.End = end
	ha := &exitArr{passArr: passArr{state: traffic.ArrivalTaxiing, plan: p}}
	arr := &controlled{ID: 10, Tail: "ARR1", ICAO: "LKPR", cc: cc, arr: ha, graph: g, stand: -1}
	arr.view.Model, arr.view.Position = pairModel, p.Route.Points[0]
	cc.mu.Lock()
	cc.items[10] = arr
	cc.mu.Unlock()
	dep := gapDeparture(cc, g, "24", []airport.LatLon{stand, lane, hold})
	dep.request = "pushback"
	if o, _ := dep.holdPointArrival(); o != arr {
		t.Fatalf("held for %v, want ARR1 (its way in through the holding point)", tailOf(o))
	}
	if dep.opposedFirst[arr] || !dep.opposedFrom.IsZero() {
		t.Error("an opposed order taken for a way in that is not opposed")
	}
	cc.holdShortForDepartures(cc.snapshotItems())
	if ha.holdFor || arr.heldShortFor != nil {
		t.Error("arrival held at its exit")
	}
}

// TestHeldShortBounded (VECTOR.PRO #151): an arrival held at its exit
// heldShortMax for a departure still on its stand (held there by
// something else) taxis in after all, and the departure's order with it is
// taken back: it waits for it. Held short, an arrival never stands there
// for good.
func TestHeldShortBounded(t *testing.T) {
	b := newOpposedBed(t)
	arr, ha := b.arrival(t, 10, "ARR1", 240)
	dep, _ := b.departure()
	if o, _ := dep.holdPointArrival(); o != nil || !dep.opposedFirst[arr] {
		t.Fatalf("held for %v, first %v", tailOf(o), dep.opposedFirst[arr])
	}
	items := b.cc.snapshotItems()
	ha.state = traffic.ArrivalVacating
	arr.view.Position = b.plan(t).Route.Points[1]
	b.cc.holdShortForDepartures(items)
	if arr.heldShortFor != dep || !arr.heldShortFrom.IsZero() {
		t.Fatalf("not held at its exit, or counted before it stands there (%v)", arr.heldShortFrom)
	}
	ha.state = traffic.ArrivalAwaitingTaxi
	arr.view.Position = b.plan(t).Route.Points[2]
	b.cc.holdShortForDepartures(items)
	if arr.heldShortFrom.IsZero() || ha.cleared != 0 {
		t.Fatalf("at its exit: from %v, cleared %d", arr.heldShortFrom, ha.cleared)
	}
	arr.heldShortFrom = b.cc.clock.Now().Add(-heldShortMax - time.Second)
	b.cc.holdShortForDepartures(items)
	if ha.cleared != 1 || arr.heldShortFor != nil || dep.opposedFirst[arr] {
		t.Errorf("held %s for one on its stand: cleared %d, held for %v, departure first %v", heldShortMax, ha.cleared, tailOf(arr.heldShortFor), dep.opposedFirst[arr])
	}
	if o, _ := dep.holdPointArrival(); o != arr {
		t.Errorf("taken back, the departure waits for %v, want ARR1", tailOf(o))
	}
	b.cc.holdShortForDepartures(items)
	if arr.heldShortFor != nil {
		t.Error("held again")
	}
}

// TestOpposedNotHeldForHeldDeparture (VECTOR.PRO #151, the playbot at
// LROP: LOT659 12 minutes at its exit for KLM1020, itself on its stand
// for KLM572): an arrival is not held at its exit for a departure that
// ground holds on its stand for something else; taxiing in un-held, it
// goes first after all, and the departure waits for it.
func TestOpposedNotHeldForHeldDeparture(t *testing.T) {
	// One held for traffic coming by (not held in turn) is on its way: the
	// arrival is held for it (TestOpposedArrivalHeldAtExit).
	b := newOpposedBed(t)
	arr, ha := b.arrival(t, 10, "ARR1", 240)
	dep, _ := b.departure()
	if o, _ := dep.holdPointArrival(); o != nil || !dep.opposedFirst[arr] {
		t.Fatalf("held for %v, first %v", tailOf(o), dep.opposedFirst[arr])
	}
	// Held for another arrival, held at its exit in turn.
	other, _ := b.arrival(t, 11, "ARR9", 600)
	other.heldShortFor = dep
	dep.view.GroundHeld = "landing traffic to pass: ARR9"
	ha.state = traffic.ArrivalRollout // landed: held now, were the departure going
	arr.view.Position = b.plan(t).Route.Points[0]
	items := b.cc.snapshotItems()
	b.cc.holdShortForDepartures(items)
	if ha.holdFor || arr.heldShortFor != nil {
		t.Fatal("held at its exit for a departure held itself")
	}
	ha.state = traffic.ArrivalTaxiing
	arr.view.Position = b.plan(t).Route.Points[3]
	b.cc.holdShortForDepartures(items)
	if first, ok := dep.opposedFirst[arr]; !ok || first {
		t.Fatalf("order after it taxied in un-held: %v %v, want the arrival first", first, ok)
	}
	dep.view.GroundHeld = ""
	if o, _ := dep.holdPointArrival(); o != arr {
		t.Errorf("held for %v, want ARR1 (taxiing in along its way out)", tailOf(o))
	}
}
