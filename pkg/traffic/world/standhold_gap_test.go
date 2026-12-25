package world

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// gapArrival puts arrival tail (id) coming as plan says at cc: on its
// approach out seconds from its threshold at ApproachSpeedKts, or landed
// at the start of its way in.
func gapArrival(cc *controlCenter, g *airport.Graph, id int, tail string, state traffic.ArrivalState, plan *traffic.ArrivalPlan, out float64) *controlled {
	arr := &controlled{ID: id, Tail: tail, ICAO: "LKPR", cc: cc, arr: &passArr{state: state, plan: plan}, graph: g, stand: -1}
	arr.view.Model = pairModel
	switch state {
	case traffic.ArrivalApproaching, traffic.ArrivalLanding:
		arr.view.Position = offBy(plan.End.LandingThreshold(), 60, out*traffic.ApproachSpeedKts*1852/3600)
	default:
		arr.view.Position = plan.Route.Points[0]
	}
	cc.mu.Lock()
	cc.items[id] = arr
	cc.mu.Unlock()
	return arr
}

// gapDep is pairDep with its line-up and roll for the tower's take-off
// rule (takeoffNeed).
type gapDep struct{ pairDep }

func (d *gapDep) LineUpAtHold() time.Duration { return 0 }
func (d *gapDep) RollToEnd() time.Duration    { return 0 }

// gapDeparture puts a departure of ours (id 2) for runway rwy waiting on
// stand at cc, its way out along route.
func gapDeparture(cc *controlCenter, g *airport.Graph, rwy string, route []airport.LatLon) *controlled {
	length := 0.0
	for i := 1; i < len(route); i++ {
		length += calc.HaversineMeters(route[i-1].Lat, route[i-1].Lon, route[i].Lat, route[i].Lon)
	}
	dep := &controlled{ID: 2, Tail: "TST2", ICAO: "LKPR", cc: cc, dep: &gapDep{pairDep{route: &airport.Route{Length: length, Points: route}}}, graph: g, spoken: map[string]bool{}}
	dep.view.Model, dep.view.Position, dep.view.Runway = pairModel, route[0], rwy
	cc.mu.Lock()
	cc.items[2] = dep
	cc.mu.Unlock()
	return dep
}

// TestWayInOtherRunwayStream (VECTOR.PRO #148 a, LROP): a stream of
// arrivals landing on another runway, every 90 s for 20 minutes, each with
// its way in through the departure's holding point, does not keep the
// departure on its stand: it is off that holding point, lined up on its
// own runway, before the first of them is even at its exit. Before, they
// were counted as landing on its own runway (the runway separation and
// their runway occupancy), and none was ever far enough ahead: LROP
// BAW619 for 26R held 25 minutes for LOT659 and KLM572 landing 26L. On
// its own runway the same stream still holds it, by the tower's rule.
func TestWayInOtherRunwayStream(t *testing.T) {
	cc, g := pairBed(t)
	cc.takeoffNeed = func(string, string, traffic.RunwayUser) time.Duration { return 90 * time.Second }
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	hold := offBy(lane, 90, 300)
	for i := range 14 {
		plan := inAlong(t, g, hold, true) // landing 24, its way in through the holding point
		plan.Backtrack = false
		gapArrival(cc, g, 10+i, fmt.Sprintf("ARR%d", i+1), traffic.ArrivalApproaching, plan, float64(90*(i+1)))
	}
	for _, tc := range []struct {
		rwy  string
		held bool
	}{{"30", false}, {"24", true}} {
		dep := gapDeparture(cc, g, tc.rwy, []airport.LatLon{stand, lane, hold})
		o, in := dep.holdPointArrival()
		if (o != nil) != tc.held {
			t.Errorf("departing %s, arrivals landing 24 every 90 s: held %v (for %v, %s), want %v", tc.rwy, o != nil, tailOf(o), in.Round(time.Second), tc.held)
		}
	}
}

func tailOf(o *controlled) string {
	if o == nil {
		return ""
	}
	return o.Tail
}

// TestWayInReleaseAfterLastWaitedFor (VECTOR.PRO #148 a, b): of arrivals
// landing on its own runway, one rolling out and one 60 s behind it, each
// with its way in through its holding point, then a gap of 15 minutes:
// the departure goes into that gap, held on its stand for the second (the
// last it waits for), and departHeldUntil is its release after that one,
// not when the first is by. Before, it was held for the first, said
// "until" that one was by, then held for the second.
func TestWayInReleaseAfterLastWaitedFor(t *testing.T) {
	cc, g := pairBed(t)
	cc.takeoffNeed = func(string, string, traffic.RunwayUser) time.Duration { return 90 * time.Second }
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	hold := offBy(lane, 90, 300)
	in := func() *traffic.ArrivalPlan {
		p := inAlong(t, g, hold, true)
		p.Backtrack = false
		return p
	}
	first := gapArrival(cc, g, 10, "ARR1", traffic.ArrivalRollout, in(), 0)
	dep := gapDeparture(cc, g, "24", []airport.LatLon{stand, lane, hold})
	alone, inAlone := dep.holdPointArrival()
	if alone != first {
		t.Fatalf("the first alone: held for %s, want ARR1", tailOf(alone))
	}
	second := gapArrival(cc, g, 11, "ARR2", traffic.ArrivalApproaching, in(), 60)
	gapArrival(cc, g, 12, "ARR3", traffic.ArrivalApproaching, in(), 900)
	dep.request = "taxi"
	if !dep.holdForWayIn("taxi") {
		t.Fatal("not held")
	}
	if dep.view.DepartHeld != second.Tail {
		t.Errorf("departHeld %q, want ARR2, the last it waits for", dep.view.DepartHeld)
	}
	u := dep.view.DepartHeldUntil
	if u == nil || !u.After(cc.clock.Now().Add(inAlone)) {
		t.Errorf("departHeldUntil %v, want after %v (when ARR1 alone lets it go)", u, cc.clock.Now().Add(inAlone))
	}
	if _, rel := dep.holdPointArrival(); rel > 15*time.Minute {
		t.Errorf("let go in %s: not into the gap before ARR3", rel.Round(time.Second))
	}
}

// TestWayInLetGoToBeThereAfter (VECTOR.PRO #148 a): a departure whose
// taxi to its holding point is long is let go while an arrival taxiing in
// still comes to that point: it is there wayInMarginS after the arrival is
// by, as their movers drive. One with a short taxi there is still held.
// Before, both were held till the arrival was by, and a stream of them,
// each by as the next came, held it for good.
func TestWayInLetGoToBeThereAfter(t *testing.T) {
	cc, g := pairBed(t)
	cc.takeoffNeed = func(string, string, traffic.RunwayUser) time.Duration { return 90 * time.Second }
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	hold := offBy(lane, 90, 300)
	// Its way in from the north, through the holding point and on south:
	// across the departure's way out, not along it.
	p := &traffic.ArrivalPlan{VacateIndex: 0, Route: &airport.Route{Points: []airport.LatLon{
		offBy(hold, 0, 400), offBy(hold, 0, 200), hold, offBy(hold, 180, 300)}}}
	_, end, _ := g.Layout.RunwayEnd("24")
	p.End = end
	gapArrival(cc, g, 10, "ARR1", traffic.ArrivalTaxiing, p, 0)
	west := offBy(stand, 270, 700)
	for _, tc := range []struct {
		name  string
		route []airport.LatLon
		held  bool
	}{
		{"short", []airport.LatLon{stand, lane, hold}, true},
		{"long", []airport.LatLon{stand, west, offBy(west, 0, 120), lane, hold}, false},
	} {
		dep := gapDeparture(cc, g, "24", tc.route)
		if o, rel := dep.holdPointArrival(); (o != nil) != tc.held {
			t.Errorf("%s taxi: held %v (in %s), want %v", tc.name, o != nil, rel.Round(time.Second), tc.held)
		}
	}
}

// TestDepartHeldNotStale (VECTOR.PRO #148 c): a departure held for X's
// way in, then held by ground for traffic passing behind its push (Y, an
// arrival): departHeld names Y, not X, nor X's forecast. Before, only the
// way-in hold took departHeld back, and the other holds answered first:
// LROP BAW1291 showed DLH1988 "until about 07:28" to the session's end.
func TestDepartHeldNotStale(t *testing.T) {
	b := newJWBed(t)
	c26, err := b.g.Layout.ParkingIndex("C26")
	if err != nil {
		t.Fatal(err)
	}
	c27, err := b.g.Layout.ParkingIndex("C27")
	if err != nil {
		t.Fatal(err)
	}
	st := b.g.Layout.Parking[c26]
	end := airport.LatLon{Lat: 50.10439, Lon: 14.26463}
	var area []airport.LatLon
	for f := 0.0; f <= 1; f += 0.1 {
		area = append(area, airport.LatLon{Lat: st.Position.Lat + f*(end.Lat-st.Position.Lat), Lon: st.Position.Lon + f*(end.Lon-st.Position.Lon)})
	}
	dep := b.park(1, "CSA1889", "BCS3", c26, 7001, false)
	dep.dep = &passDep{area: airport.Occupied{Points: area, HalfSpan: 17.5}}
	lat, lon := calc.DisplaceByHeading(50.10476, 14.26380, 305, 250)
	n, ok := b.g.NearestNode(airport.LatLon{Lat: lat, Lon: lon}, 250)
	if !ok {
		t.Fatal("no node up H1")
	}
	r, err := b.g.RouteToParking(n, c27, airport.RouteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	arr := b.park(2, "TVS1832", "B738", c27, 7002, true)
	arr.arr = &passArr{state: traffic.ArrivalTaxiing, plan: &traffic.ArrivalPlan{Route: r}}
	arr.view.Position = r.Points[0]
	// As holdForWayIn left it for X.
	old := b.cc.clock.Now().Add(-10 * time.Minute)
	dep.mu.Lock()
	dep.wayInHeld, dep.view.DepartHeld, dep.view.DepartHeldUntil = "DLH1988", "DLH1988", &old
	dep.view.GroundHeld = "landing traffic to pass: DLH1988"
	dep.request, dep.delivered = "pushback", true
	dep.mu.Unlock()
	dep.answer("pushback")
	dep.mu.Lock()
	v := dep.view
	dep.mu.Unlock()
	if v.GroundHeld != groundHeldPassingWhat+"TVS1832" {
		t.Fatalf("groundHeld %q, want held for TVS1832 passing behind", v.GroundHeld)
	}
	if v.DepartHeld != "TVS1832" {
		t.Errorf("departHeld %q, want TVS1832", v.DepartHeld)
	}
	if u := v.DepartHeldUntil; u != nil && !u.After(b.cc.clock.Now()) {
		t.Errorf("departHeldUntil %v, in the past", u)
	}
	// TVS1832 parked and the crew no longer asking for that (answered
	// elsewhere): what was said of it is taken back too.
	arr.arr.(*passArr).state = traffic.ArrivalParked
	dep.mu.Lock()
	dep.request = "taxi"
	dep.mu.Unlock()
	dep.answer("pushback")
	dep.mu.Lock()
	v = dep.view
	dep.mu.Unlock()
	if v.DepartHeld != "" || v.DepartHeldUntil != nil {
		t.Errorf("answered: departHeld %q, departHeldUntil %v", v.DepartHeld, v.DepartHeldUntil)
	}
}

// TestStandHoldSkippedForLandedStoppedBehind (VECTOR.PRO #148 d): a
// departure pushed onto the taxiway, held for an arrival's way in, goes
// once another arrival, landed, stands stopped behind it: kept there, it
// would stand in that one's way for good. Before, only the arrival it was
// held for let it go so (LROP: BAW619 held for LOT659 and KLM572 with
// TVS497 stopped behind it 14 minutes, then a stand-off).
func TestStandHoldSkippedForLandedStoppedBehind(t *testing.T) {
	cc, g := pairBed(t)
	cc.takeoffNeed = func(string, string, traffic.RunwayUser) time.Duration { return 90 * time.Second }
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	hold := offBy(lane, 90, 300)
	plan := inAlong(t, g, hold, true)
	plan.Backtrack = false
	coming := gapArrival(cc, g, 10, "ARR1", traffic.ArrivalApproaching, plan, 60)
	dep := gapDeparture(cc, g, "24", []airport.LatLon{stand, lane, hold})
	dep.dep.(*gapDep).pushed = true
	dep.objectID = 12
	if o, _ := dep.holdPointArrival(); o != coming {
		t.Fatalf("pushed, ARR1 60 s out: held for %q, want ARR1", tailOf(o))
	}
	// Another, landed, taxiing in behind it, its way elsewhere.
	other := &traffic.ArrivalPlan{VacateIndex: 0, Route: &airport.Route{Points: []airport.LatLon{
		offBy(stand, 180, 300), offBy(stand, 180, 200)}}}
	other.End = plan.End
	behind := gapArrival(cc, g, 11, "ARR2", traffic.ArrivalTaxiing, other, 0)
	behind.objectID = 11
	cc.world = traffic.NewTrafficPicture(traffic.PictureOptions{})
	gp := cc.world.Ground("LKPR")
	now := time.Now()
	gp.Report(11, behind.view.Position, 0, traffic.MotionProfileFor(pairModel), now)
	gp.Report(12, stand, 0, traffic.MotionProfileFor(pairModel), now)
	if o, _ := dep.holdPointArrival(); o != coming {
		t.Fatalf("ARR2 not stopped behind it: held for %q, want ARR1", tailOf(o))
	}
	gp.ReportBehind(11, 12)
	if o, _ := dep.holdPointArrival(); o != nil {
		t.Errorf("ARR2 stopped behind it: held for %s", o.Tail)
	}
}

// TestLineUpNotOfferedBesideLineUpBehind (VECTOR.PRO #148 e, EDDM
// AUA1312): told to line up behind an arrival, a departure is not offered
// "lineup" too (refused as "already cleared for that"), its line-up the
// towers keep; with no such clearance it is.
func TestLineUpNotOfferedBesideLineUpBehind(t *testing.T) {
	dep := &controlled{Tail: "AUA1312"}
	none := ""
	dep.takeoffArr.Store(&none)
	dep.lineUpArr.Store(&none)
	dep.wayInArr.Store(&none)
	offer := func() []string { return dep.takeoffOffer([]string{"lineup", "lineupbehind", "takeoff"}) }
	if got := offer(); !slices.Contains(got, "lineup") {
		t.Fatalf("no line-up behind given: offered %v", got)
	}
	dep.behindGiven.Store(true)
	if got := offer(); slices.Contains(got, "lineup") || slices.Contains(got, "lineupbehind") {
		t.Errorf("told to line up behind: offered %v", got)
	}
}
