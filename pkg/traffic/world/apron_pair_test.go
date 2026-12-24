package world

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

const pairModel = "FSLTL_A320_LYX"

// pairDep is a departure waiting with its way out (pushed: awaiting taxi).
type pairDep struct {
	passDep
	route  *airport.Route
	pushed bool
}

func (d *pairDep) Route() *airport.Route { return d.route }
func (d *pairDep) FacesOut() bool        { return false }

func (d *pairDep) State() traffic.TaxiState {
	if d.pushed {
		return traffic.TaxiAwaitingTaxi
	}
	return d.passDep.State()
}

func offBy(p airport.LatLon, hdg, m float64) airport.LatLon {
	lat, lon := calc.DisplaceByHeading(p.Lat, p.Lon, hdg, m)
	return airport.LatLon{Lat: lat, Lon: lon}
}

func pairBed(t *testing.T) (*controlCenter, *airport.Graph) {
	t.Helper()
	g, err := airport.BuildGraph(lkprLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case f := <-cc.cmds:
				f()
			case <-stop:
				return
			}
		}
	}()
	return cc, g
}

// inAlong is a backtracking arrival's plan with its way in westwards (or
// eastwards) through mid.
func inAlong(t *testing.T, g *airport.Graph, mid airport.LatLon, west bool) *traffic.ArrivalPlan {
	t.Helper()
	_, end, ok := g.Layout.RunwayEnd("24")
	if !ok {
		t.Fatal("no runway 24")
	}
	from, to := 90.0, 270.0
	if !west {
		from, to = to, from
	}
	p := &traffic.ArrivalPlan{Backtrack: true, ClearIndex: 1, VacateIndex: 1, Route: &airport.Route{Points: []airport.LatLon{
		offBy(mid, from, 400), offBy(mid, from, 300), mid, offBy(mid, to, 300)}}}
	p.End = end
	return p
}

// pairOf puts an arrival coming as plan says and a departure waiting on
// stand, its way out to lane and east along it, at cc.
func pairOf(cc *controlCenter, g *airport.Graph, state traffic.ArrivalState, plan *traffic.ArrivalPlan, out float64, stand, lane airport.LatLon) (arr, dep *controlled) {
	arr = &controlled{ID: 1, Tail: "TST1", ICAO: "LKPR", cc: cc, arr: &passArr{state: state, plan: plan}, graph: g, stand: -1}
	arr.view.Model, arr.view.Position = pairModel, offBy(plan.End.LandingThreshold(), 60, out)
	r := &airport.Route{Length: 420, Points: []airport.LatLon{stand, lane, offBy(lane, 90, 300)}}
	dep = &controlled{ID: 2, Tail: "TST2", ICAO: "LKPR", cc: cc, dep: &pairDep{route: r}, graph: g, spoken: map[string]bool{}}
	dep.view.Model, dep.view.Position = pairModel, stand
	cc.mu.Lock()
	cc.items[1], cc.items[2] = arr, dep
	cc.mu.Unlock()
	return arr, dep
}

// TestPairedArrival (#1641): a departure waits for a backtracking arrival
// whose way in meets its own, from the approach until that is parked; not
// one it can be gone before, nor, still on approach, one it stands in the
// way of.
func TestPairedArrival(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	for _, tc := range []struct {
		name      string
		state     traffic.ArrivalState
		out       float64 // metres to the threshold
		mid       airport.LatLon
		west      bool
		backtrack bool
		player    bool
		held      bool
	}{
		{"approaching, opposed", traffic.ArrivalApproaching, 5000, lane, true, true, false, true},
		{"approaching, converging the same way", traffic.ArrivalApproaching, 5000, lane, false, true, false, true},
		{"a player's arrival is waited for too", traffic.ArrivalApproaching, 5000, lane, true, true, true, true},
		{"gone before it is down", traffic.ArrivalApproaching, 100000, lane, true, true, false, false},
		{"in its way where it stands: first", traffic.ArrivalApproaching, 5000, stand, true, true, false, false},
		{"in its way, committed", traffic.ArrivalLanding, 100, stand, true, true, false, true},
		{"rolling out", traffic.ArrivalRollout, 0, lane, true, true, false, true},
		{"onto its stand", traffic.ArrivalParking, 0, offBy(lane, 90, 300), true, true, false, true},
		{"parked", traffic.ArrivalParked, 0, lane, true, true, false, false},
		{"elsewhere", traffic.ArrivalApproaching, 5000, offBy(stand, 0, 1000), true, true, false, false},
		{"no backtrack", traffic.ArrivalApproaching, 5000, lane, true, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := inAlong(t, g, tc.mid, tc.west)
			plan.Backtrack = tc.backtrack
			arr, dep := pairOf(cc, g, tc.state, plan, tc.out, stand, lane)
			arr.gates.Store(tc.player)
			if o, _ := dep.pairedArrival(); (o == arr) != tc.held {
				t.Errorf("held %v, want %v", o == arr, tc.held)
			}
		})
	}
}

// TestPairedHoldEnds (#1641): the wait for one still on approach ends after
// pushLegMaxWait, so a stream of arrivals never holds it for good; for one
// landed it doesn't.
func TestPairedHoldEnds(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	arr, dep := pairOf(cc, g, traffic.ArrivalApproaching, inAlong(t, g, lane, true), 5000, stand, lane)
	dep.request = "pushback"
	dep.spoken["standby backtrack"] = true
	if !dep.holdForBacktrack("pushback") {
		t.Fatal("not held")
	}
	dep.pairHeldFrom = cc.clock.Now().Add(-pushLegMaxWait - time.Minute)
	if dep.holdForBacktrack("pushback") {
		t.Error("still held for one on approach")
	}
	arr.arr.(*passArr).state = traffic.ArrivalRollout
	if !dep.holdForBacktrack("pushback") {
		t.Error("let onto the way of one landed")
	}
}

// TestDepartureStandClearOfWayIn (#1641): a departure's stand is out of a
// backtracking arrival's way in; none such, none is given; a player's is
// not chosen at all (#1096).
func TestDepartureStandClearOfWayIn(t *testing.T) {
	cc, g := pairBed(t)
	req := traffic.StandRequirements{Owner: "TST2", HalfSpan: halfSpanOf(pairModel)}
	if _, ok, _ := cc.clearDepartureStand(g, traffic.NewStandAllocator(nil, g), req, "", pairModel, "24"); ok {
		t.Fatal("chose with no arrival to be clear of")
	}
	// The way in through the stand it would be given.
	usual, err := assignStand(traffic.NewStandAllocator(nil, g), req, "")
	if err != nil {
		t.Fatal(err)
	}
	plan := inAlong(t, g, g.Layout.Parking[usual].Position, true)
	arr := &controlled{ID: 1, Tail: "TST1", ICAO: g.Layout.ICAO, cc: cc, arr: &passArr{state: traffic.ArrivalApproaching, plan: plan}, graph: g, stand: -1}
	arr.view.Model = pairModel
	cc.mu.Lock()
	cc.items[1] = arr
	cc.mu.Unlock()
	in, ok := arr.wayIn()
	if !ok {
		t.Fatal("no way in")
	}
	a := traffic.NewStandAllocator(nil, g)
	got, ok, err := cc.clearDepartureStand(g, a, req, "", pairModel, "24")
	if !ok || err != nil {
		t.Fatalf("no stand: %v %v", ok, err)
	}
	if got == usual || meetsPlace(in, cc.placeOnStand(g, got, pairModel)) {
		t.Errorf("stand %s is in the way in", g.Layout.Parking[got].Label())
	}
	if o, ok := a.Occupant(got); !ok || o.Owner != "TST2" {
		t.Error("not reserved for it")
	}
	full := traffic.NewStandAllocator(nil, g)
	for i := range g.Layout.Parking {
		if i != usual {
			_ = full.Occupy(i, "TST3", 1)
		}
	}
	if i, ok, err := cc.clearDepartureStand(g, full, req, "", pairModel, "24"); !ok || !errors.Is(err, traffic.ErrNoStand) {
		t.Errorf("stand %d (%v, %v) with only one in the way free", i, ok, err)
	}
	if i := cc.standForDeparture(g, SpawnRequest{Kind: "departure", Stand: -1, Gates: true, Model: pairModel, Runway: "24"}); i != -1 {
		t.Errorf("chose stand %d for a player", i)
	}
}

// TestAssignAvoids (#1641): a stand to avoid is never assigned.
func TestAssignAvoids(t *testing.T) {
	_, g := pairBed(t)
	req := traffic.StandRequirements{Owner: "TST2", HalfSpan: halfSpanOf(pairModel)}
	usual, err := traffic.NewStandAllocator(nil, g).Assign(req)
	if err != nil {
		t.Fatal(err)
	}
	req.Avoid = []int{usual}
	if got, err := traffic.NewStandAllocator(nil, g).Assign(req); err != nil || got == usual {
		t.Errorf("stand %d (%v), one to avoid", got, err)
	}
}

// apronArrival has a way clear of the runway's places where narrow says;
// clear of the apron's only to another stand, where other says.
type apronArrival struct {
	arrivalCtl
	endTurn bool
	narrow  bool
	other   bool
	took    []int
}

func (a *apronArrival) Plan() *traffic.ArrivalPlan {
	return &traffic.ArrivalPlan{EndTurn: a.endTurn, Backtrack: true}
}

func (a *apronArrival) State() traffic.ArrivalState { return traffic.ArrivalApproaching }

func (a *apronArrival) WayOffClear(occ []airport.Occupied) bool { return a.narrow && len(occ) == 0 }

func (a *apronArrival) PlanWayOff(parking int, _ []airport.Occupied) func() bool {
	if parking < 0 || !a.other {
		return nil
	}
	return func() bool {
		a.took = append(a.took, parking)
		return true
	}
}

// TestWayInClearOfApron (#1641): the arrival is planned round who stands on
// the apron before it touches down; with no way round it isn't sent round
// for them, and a player's is never moved (#1096).
func TestWayInClearOfApron(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		endTurn, narrow, other, player bool
		moves, apron, round            bool
	}{
		{"another stand", true, true, true, false, true, false, false},
		{"none: the departure first", true, true, false, false, false, true, false},
		{"none, no turn at the end", false, false, false, false, false, true, false},
		{"none clear of the runway's either", true, false, false, false, false, false, true},
		{"a player's", true, true, true, true, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cc, g := pairBed(t)
			was, err := g.Layout.ParkingIndex("C22")
			if err != nil {
				t.Fatal(err)
			}
			a := traffic.NewStandAllocator(nil, g)
			if err := a.Occupy(was, "TST1", halfSpanOf(pairModel)); err != nil {
				t.Fatal(err)
			}
			arr := &apronArrival{endTurn: tc.endTurn, narrow: tc.narrow, other: tc.other}
			it := &controlled{ID: 1, Tail: "TST1", ICAO: "LKPR", cc: cc, arr: arr, graph: g, stands: a, stand: was}
			it.view.Model, it.view.Stand = pairModel, g.Layout.Parking[was].Label()
			it.gates.Store(tc.player)
			dep := &controlled{ID: 2, Tail: "TST2", ICAO: "LKPR", cc: cc, dep: &staleDeparture{state: traffic.TaxiAwaitingTaxi}, graph: g}
			dep.view.Model, dep.view.Position = pairModel, g.Layout.Parking[0].Position
			cc.mu.Lock()
			cc.items[1], cc.items[2] = it, dep
			cc.mu.Unlock()
			items := cc.snapshotItems()
			if tc.player {
				cc.keepWayOffClear(items)
				if it.wayOffPlanning.Load() {
					t.Fatal("searched for a player's")
				}
			}
			if ap := apronPlacesFor(it, items); len(ap.bodies) != 1 {
				t.Fatalf("%d bodies on the apron, want the departure's", len(ap.bodies))
			}
			cc.planWayOff(it, arr, wayOffTaken(it, items))
			if moved := it.stand != was; moved != tc.moves || slices.Contains(arr.took, was) {
				t.Errorf("moved %v (took %v), want %v", moved, arr.took, tc.moves)
			}
			if got := it.apronBlocked.Load(); got != tc.apron {
				t.Errorf("departure first %v, want %v", got, tc.apron)
			}
			if got := it.wayOffBlocked.Load(); got != tc.round {
				t.Errorf("waits for the runway %v, want %v", got, tc.round)
			}
		})
	}
}

// TestPairedArrivalStoppedBehind (VECTOR.PRO #134 b): a departure standing
// in a landed backtracking arrival's way in is held for it, until that
// arrival stands stopped behind it on the ground: then it goes first, and
// stays first. Before, at LOWI BAW406 was held "landing traffic to pass:
// AFR1802" with AFR1802 stopped behind it, both until cancelled.
func TestPairedArrivalStoppedBehind(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	arr, dep := pairOf(cc, g, traffic.ArrivalTaxiing, inAlong(t, g, stand, true), 0, stand, lane)
	arr.objectID, dep.objectID = 11, 12
	arr.view.Position = offBy(stand, 90, 300)
	if o, _ := dep.pairedArrival(); o != arr {
		t.Fatalf("in its way, the arrival taxiing in: not held for it")
	}
	cc.world = traffic.NewTrafficPicture(traffic.PictureOptions{})
	gp := cc.world.Ground("LKPR")
	now := time.Now()
	gp.Report(11, arr.view.Position, 270, traffic.MotionProfileFor(pairModel), now)
	gp.Report(12, stand, 0, traffic.MotionProfileFor(pairModel), now)
	gp.ReportBehind(11, 12)
	if o, _ := dep.pairedArrival(); o != nil {
		t.Errorf("the arrival stopped behind it: held for %s", o.Tail)
	}
	gp.ReportBehind(11, 0)
	if o, _ := dep.pairedArrival(); o != nil {
		t.Errorf("first once: held for %s again", o.Tail)
	}
}

// TestHoldPointOnWayIn (VECTOR.PRO #134, TNCM H): a departure whose
// holding point lies on an arrival's way in is held on its stand (or
// where pushed) while that arrival comes or is landed, named in
// departHeld; not for one whose way in runs elsewhere, nor one still far
// out on its approach. Before, WIA682 was sent to H's holding point with
// WIA212's only way in to H2 passing it.
func TestHoldPointOnWayIn(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	hold := offBy(lane, 90, 300) // the end of the departure's route (pairOf)
	// Its way in through the holding point from the far side, clear of the
	// stand (inAlong: 400 m east to 300 m west of mid, westwards).
	for _, tc := range []struct {
		name  string
		state traffic.ArrivalState
		out   float64
		mid   airport.LatLon
		held  bool
	}{
		{"taxiing in through its holding point", traffic.ArrivalTaxiing, 0, hold, true},
		{"rolling out, its way in through it", traffic.ArrivalRollout, 0, hold, true},
		{"on a short final, its way in through it", traffic.ArrivalApproaching, 3000, hold, true},
		{"far out on its approach", traffic.ArrivalApproaching, 200000, hold, false},
		{"its way in elsewhere", traffic.ArrivalTaxiing, 0, offBy(hold, 0, 1500), false},
		{"parked", traffic.ArrivalParked, 0, hold, false},
		{"its way in past where it stands too", traffic.ArrivalTaxiing, 0, hold, false},
		{"its way in past where it is parked", traffic.ArrivalTaxiing, 0, hold, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := inAlong(t, g, tc.mid, true)
			plan.Backtrack = false
			arr, dep := pairOf(cc, g, tc.state, plan, tc.out, stand, lane)
			if tc.state == traffic.ArrivalTaxiing {
				arr.view.Position = plan.Route.Points[0]
			}
			if strings.HasPrefix(tc.name, "its way in past where it") {
				dep.view.Position = plan.Route.Points[1]
				// Pushed onto that way already: it goes first; still parked
				// there (TNCM H1, its start-up held): passed as parked, it stays.
				dep.dep.(*pairDep).pushed = strings.HasSuffix(tc.name, "stands too")
			}
			dep.request = "taxi"
			if got := dep.holdForWayIn("taxi"); got != tc.held {
				t.Errorf("held %v, want %v", got, tc.held)
			}
			if tc.held && dep.view.DepartHeld != arr.Tail {
				t.Errorf("departHeld %q, want %s", dep.view.DepartHeld, arr.Tail)
			}
			// When the arrival will be by, from the same forecasts: in the
			// future.
			if u := dep.view.DepartHeldUntil; tc.held && (u == nil || u.Before(cc.clock.Now())) {
				t.Errorf("held: departHeldUntil %v", u)
			} else if !tc.held && u != nil {
				t.Errorf("not held: departHeldUntil %v", u)
			}
		})
	}
}

// TestHoldPointOnlyWayIn (VECTOR.PRO #134): a departure is kept off its
// holding point only for an arrival with no way in round it; one whose
// exit leads to its stand another way too is planned round, and the
// departure goes (TFFJ: departures kept on their stands 10 minutes and
// more for arrivals that had another way in).
func TestHoldPointOnlyWayIn(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	hold := offBy(lane, 90, 300)
	plan := inAlong(t, g, hold, false) // the same way as its way out: not met head-on, through its holding point
	plan.Backtrack = false
	exits, err := g.RunwayExits("24")
	if err != nil || len(exits) == 0 {
		t.Fatal("no exit off 24")
	}
	plan.Exit = exits[0]
	arr, dep := pairOf(cc, g, traffic.ArrivalTaxiing, plan, 0, stand, lane)
	arr.view.Position = plan.Route.Points[0]
	c22, _ := g.Layout.ParkingIndex("C22")
	arr.stand = c22 // its exit has a way there clear of the point
	dep.request = "taxi"
	if dep.holdForWayIn("taxi") {
		t.Errorf("a way in round its holding point: held for %s", dep.view.DepartHeld)
	}
}

// faceOutDep is a departure started up on a stand it taxis out of.
type faceOutDep struct{ pairDep }

func (d *faceOutDep) State() traffic.TaxiState { return traffic.TaxiAwaitingTaxi }
func (d *faceOutDep) FacesOut() bool           { return true }

// TestHoldForArrivalOnItsWayOut (VECTOR.PRO #134, TNCM H): a departure
// whose way out to its holding point runs along an arrival's way in the
// other way is not released while the arrival would come along it within
// the departure's own taxi there (a mover's drive of its route): held on
// its stand, one started up on a stand it taxis out of too (passed as
// parked). Before, at TNCM WIA682 taxied out along H as WIA212 came in by
// it and lined up 1-14 m from it. One far out still goes.
func TestHoldForArrivalOnItsWayOut(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	for _, tc := range []struct {
		name    string
		state   traffic.ArrivalState
		out     float64
		started bool
		held    bool
	}{
		{"taxiing in along its way out", traffic.ArrivalTaxiing, 0, false, true},
		{"taxiing in, it started up on its stand", traffic.ArrivalTaxiing, 0, true, true},
		{"far out on its approach", traffic.ArrivalApproaching, 200000, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Its way in westwards along the lane, short of the departure's
			// holding point (300 m east): met on the way only.
			p := &traffic.ArrivalPlan{VacateIndex: 1, Route: &airport.Route{Points: []airport.LatLon{
				offBy(lane, 90, 250), offBy(lane, 90, 150), lane, offBy(lane, 270, 300)}}}
			_, end, _ := g.Layout.RunwayEnd("24")
			p.End = end
			arr, dep := pairOf(cc, g, tc.state, p, tc.out, stand, lane)
			if tc.state == traffic.ArrivalTaxiing {
				arr.view.Position = p.Route.Points[0]
			}
			if tc.started {
				dep.dep = &faceOutDep{*dep.dep.(*pairDep)}
			}
			dep.request = "taxi"
			if got := dep.holdForWayIn("taxi"); got != tc.held {
				t.Errorf("held %v, want %v (departHeld %q)", got, tc.held, dep.view.DepartHeld)
			}
		})
	}
}

// TestHoldForArrivalOnItsWayOutOnlyWayIn (VECTOR.PRO #134): the meeting
// on the way out holds the departure only for an arrival with no way in
// clear of that stretch; one whose exit leads to its stand round it is
// kept apart as the two taxi (LKPR: KLM406 kept on its stand 10 minutes
// for CSA1416, which had other ways in).
func TestHoldForArrivalOnItsWayOutOnlyWayIn(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	p := &traffic.ArrivalPlan{VacateIndex: 1, Route: &airport.Route{Points: []airport.LatLon{
		offBy(lane, 90, 250), offBy(lane, 90, 150), lane, offBy(lane, 270, 300)}}}
	_, end, _ := g.Layout.RunwayEnd("24")
	p.End = end
	exits, err := g.RunwayExits("24")
	if err != nil || len(exits) == 0 {
		t.Fatal("no exit off 24")
	}
	p.Exit = exits[0]
	arr, dep := pairOf(cc, g, traffic.ArrivalTaxiing, p, 0, stand, lane)
	arr.view.Position = p.Route.Points[0]
	c22, _ := g.Layout.ParkingIndex("C22")
	arr.stand = c22 // its exit has a way there clear of the stretch
	dep.request = "taxi"
	if dep.holdForWayIn("taxi") {
		t.Errorf("a way in round the stretch: held for %s", dep.view.DepartHeld)
	}
}

// TestHoldForArrivalParkingAcross (VECTOR.PRO #134, TNCM H): a departure
// is kept while a landed arrival swings onto its stand across the
// departure's way out; not once it is parked. Before, at TNCM WIA682 was
// let go as WIA212 swung onto H2 across its way out of H1, 8 m apart.
func TestHoldForArrivalParkingAcross(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	across := offBy(lane, 90, 100)
	for _, tc := range []struct {
		state traffic.ArrivalState
		held  bool
	}{{traffic.ArrivalParking, true}, {traffic.ArrivalParked, false}} {
		// Across its way out, northwards, clear of its holding point.
		p := &traffic.ArrivalPlan{VacateIndex: 0, Route: &airport.Route{Points: []airport.LatLon{
			offBy(across, 180, 100), across, offBy(across, 0, 100)}}}
		_, end, _ := g.Layout.RunwayEnd("24")
		p.End = end
		arr, dep := pairOf(cc, g, tc.state, p, 0, stand, lane)
		arr.view.Position = p.Route.Points[0]
		dep.request = "taxi"
		if got := dep.holdForWayIn("taxi"); got != tc.held {
			t.Errorf("%v across its way out: held %v, want %v", tc.state, got, tc.held)
		}
	}
}

// TestHoldForArrivalTaxiingToCrossToItsStand (VECTOR.PRO #134, TNCM:
// WIA682 let go as WIA212 taxied the last metres to H2, then swung across
// its way out, 9 m apart): a departure waits for an arrival taxiing in
// whose stand leg crosses its way out when, as their movers drive, the
// arrival is due there before the departure is past; not for one so far
// off the departure is past first.
func TestHoldForArrivalTaxiingToCrossToItsStand(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	across := offBy(lane, 90, 100)
	for _, tc := range []struct {
		name string
		from float64 // metres south of its way out
		held bool
	}{{"the last metres to its stand", 60, true}, {"far off", 3000, false}} {
		p := &traffic.ArrivalPlan{VacateIndex: 0, Route: &airport.Route{Points: []airport.LatLon{
			offBy(across, 180, tc.from), across, offBy(across, 0, 20)}}}
		_, end, _ := g.Layout.RunwayEnd("24")
		p.End = end
		arr, dep := pairOf(cc, g, traffic.ArrivalTaxiing, p, 0, stand, lane)
		dep.dep.(*pairDep).pushed = true
		arr.view.Position = p.Route.Points[0]
		dep.request = "taxi"
		if got := dep.holdForWayIn("taxi"); got != tc.held {
			t.Errorf("%s: held %v, want %v", tc.name, got, tc.held)
		}
	}
}

// TestHoldForArrivalParkingTillItStands (VECTOR.PRO #134, TNCM: WIA682
// let go 0.6 s before WIA212 stood on H2, taxiing out of H1 9 m from it):
// an arrival turning onto its stand across the departure's way out holds
// it till it stands, though what is left of its swing no longer meets it.
func TestHoldForArrivalParkingTillItStands(t *testing.T) {
	cc, g := pairBed(t)
	stand := g.Layout.Parking[0].Position
	lane := offBy(stand, 0, 120)
	across := offBy(lane, 90, 100)
	p := &traffic.ArrivalPlan{VacateIndex: 0, Route: &airport.Route{Points: []airport.LatLon{
		offBy(across, 180, 100), across, offBy(across, 0, 60), offBy(across, 0, 70)}}}
	_, end, _ := g.Layout.RunwayEnd("24")
	p.End = end
	arr, dep := pairOf(cc, g, traffic.ArrivalParking, p, 0, stand, lane)
	dep.dep.(*pairDep).pushed = true
	arr.view.Position = p.Route.Points[3] // the last metres of its swing
	dep.request = "taxi"
	if !dep.holdForWayIn("taxi") {
		t.Error("let go while it still turned onto its stand across its way out")
	}
}
