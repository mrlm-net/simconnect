package traffic

import (
	"github.com/mrlm-net/simconnect/pkg/types"
	"math"
	"time"

	"errors"
	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"strings"
	"testing"
)

// A runway change re-plans a departure (#456): on the stand before the
// push, and taxiing, it ends up holding short of the new runway; lined up
// it is too late.
func TestChangeRunway(t *testing.T) {
	g := lkprGraph(t)
	rwy06, _, _ := g.Layout.RunwayEnd("06")
	holdingFor06 := func(ctl *TaxiController) bool {
		r := ctl.Route()
		return ctl.State() == TaxiHoldingShort && r != nil && r.RunwayEnd == "06"
	}

	// On the stand.
	ctl, _, run, _ := injectedDeparture(t, TaxiRequest{})
	if err := ctl.ChangeRunway("06", "", nil); err != nil {
		t.Fatal(err)
	}
	if !run(TaxiHoldingShort, 60*900) || !holdingFor06(ctl) {
		t.Fatalf("on the stand: %v, route to %q", ctl.State(), ctl.Route().RunwayEnd)
	}
	if ctl.runway.Index != rwy06.Index {
		t.Errorf("runway %d, want 06/24 (%d)", ctl.runway.Index, rwy06.Index)
	}

	// Taxiing: from where it is, without stopping.
	ctl, _, run, _ = injectedDeparture(t, TaxiRequest{})
	if !run(TaxiTaxiing, 60*900) {
		t.Fatalf("never taxied: %v", ctl.State())
	}
	run(TaxiHoldingShort, 60*20) // under way
	speed := ctl.mover.Pose().GroundSpeedKts
	if err := ctl.ChangeRunway("06", "", nil); err != nil {
		t.Fatal(err)
	}
	if got := ctl.mover.Pose().GroundSpeedKts; speed > 3 && got < speed-1 {
		t.Errorf("re-planned at %.1f kt, going on at %.1f kt", speed, got)
	}
	if !run(TaxiHoldingShort, 60*900) || !holdingFor06(ctl) {
		t.Fatalf("taxiing: %v, route to %q", ctl.State(), ctl.Route().RunwayEnd)
	}

	// Lined up: too late.
	ctl, _, run, _ = injectedDeparture(t, TaxiRequest{HoldForRunway: true})
	if !run(TaxiHoldingShort, 60*900) {
		t.Fatal(ctl.State())
	}
	ctl.ClearToLineUp()
	if !run(TaxiLinedUp, 60*300) {
		t.Fatal(ctl.State())
	}
	if err := ctl.ChangeRunway("06", "", nil); !errors.Is(err, ErrTooLate) {
		t.Errorf("lined up: %v, want ErrTooLate", err)
	}
}

// An arrival on its STAR for 06 is re-planned for 24 (#456): it flies the
// new procedure, is taken over on the 24 final and parks; on the injected
// final a change is too late.
func TestArrivalChangeRunway(t *testing.T) {
	g := lkprGraph(t)
	procs := lkprProcedures(t)
	to06, err := procs.Arrival("06", "GOLOP")
	if err != nil {
		t.Fatal(err)
	}
	to24, err := procs.Arrival("24", "GOLOP")
	if err != nil {
		t.Fatal(err)
	}
	ec := &eventClient{}
	inj := NewInjector(ec)
	ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(inj))
	c22, _ := g.Layout.ParkingIndex("C22")
	if err := ctl.Start(ArrivalRequest{Graph: g, Runway: "06", Parking: c22, Model: "FSLTL A320 Air France SL", Tail: "CSA8",
		InjectApproach: true, Procedure: to06, RollThroughChance: -1, AfterLandingDwell: time.Second}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range ctl.Events() {
		}
	}()
	now := time.Now()
	ctl.now = func() time.Time { return now }
	ctl.Handle(assignedMsg(DefaultArrivalRequestBase, 77))
	mon := DefaultArrivalRequestBase + arrReqMonitor
	ctl.Handle(arrivalPositionMsg(mon, 77, to06[1].Position, 6000, 200, 250, false))
	sent := len(ec.waypoints)
	if err := ctl.ChangeRunway("24", to24, nil); err != nil {
		t.Fatal(err)
	}
	p := ctl.Plan()
	if p.End.Name != "24" || len(ec.waypoints) == sent {
		t.Fatalf("plan for %s, waypoints sent again %v", p.End.Name, len(ec.waypoints) > sent)
	}
	// Established on the 24 final: taken over, lands and parks.
	out := math.Mod(p.End.Heading+180, 360)
	lat, lon := calc.DisplaceByHeading(p.End.Threshold.Lat, p.End.Threshold.Lon, out, ProcedureJoinNm*1852-200)
	ctl.Handle(arrivalPositionMsg(mon, 77, airport.LatLon{Lat: lat, Lon: lon}, 2400, p.End.Heading, 160, false))
	if ctl.approach == nil {
		t.Fatal("no takeover on the 24 final")
	}
	if err := ctl.ChangeRunway("06", to06, nil); !errors.Is(err, ErrTooLate) {
		t.Errorf("on the final: %v, want ErrTooLate", err)
	}
	inj.Handle(groundMsg(DefaultInjectRequestBase+1, 77, 1200, 12))
	for i := 0; i < 60*1500 && ctl.State() != ArrivalParked; i++ {
		now = now.Add(time.Second / 60)
		ctl.Handle(arrivalPositionMsg(mon, 77, p.End.Threshold, 0, 0, 0, false))
	}
	if ctl.State() != ArrivalParked {
		t.Fatalf("stuck in %v", ctl.State())
	}
}

// A departure changes its runway entry on the stand and while taxiing; an
// unknown entry is refused.
func TestChangeEntry(t *testing.T) {
	g := lkprGraph(t)
	entries, err := g.RunwayEntries("24")
	if err != nil {
		t.Fatal(err)
	}
	var named string
	for _, e := range entries[1:] {
		if e.Taxiway != "" {
			named = e.Taxiway
			break
		}
	}
	if named == "" {
		t.Fatal("no named intersection on 24")
	}
	ctl, _, run, _ := injectedDeparture(t, TaxiRequest{RollingTakeoffChance: -1})
	go func() {
		for range ctl.Events() {
		}
	}()
	if err := ctl.ChangeEntry(named); err != nil {
		t.Fatalf("on the stand: %v", err)
	}
	if r := ctl.Route(); r == nil || !strings.EqualFold(r.Entry, named) {
		t.Fatalf("route entry %q, want %s", r.Entry, named)
	}
	if !run(TaxiTaxiing, 60*900) {
		t.Fatalf("state %v", ctl.State())
	}
	if err := ctl.ChangeEntry(""); err != nil {
		t.Fatalf("taxiing, back to full length: %v", err)
	}
	if err := ctl.ChangeEntry("NOPE"); err == nil {
		t.Error("unknown entry accepted")
	}
	if !run(TaxiDeparting, 60*1500) {
		t.Fatalf("state %v after the change", ctl.State())
	}
}

// TestChangeEntryWaitingForTaxi: pushed back and waiting for its taxi
// clearance, a departure given an intersection (a crew's request) has its
// route planned at once, so the taxi clearance names it (#621).
func TestChangeEntryWaitingForTaxi(t *testing.T) {
	g := lkprGraph(t)
	entries, err := g.RunwayEntries("24")
	if err != nil {
		t.Fatal(err)
	}
	var named string
	for _, e := range entries[1:] {
		if e.Taxiway != "" {
			named = e.Taxiway
			break
		}
	}
	if named == "" {
		t.Fatal("no named intersection on 24")
	}
	ctl, _, run, _ := injectedDeparture(t, TaxiRequest{HoldForClearances: true, RollingTakeoffChance: -1})
	go func() {
		for range ctl.Events() {
		}
	}()
	if !run(TaxiAwaitingPushback, 60*300) {
		t.Fatalf("state %v", ctl.State())
	}
	ctl.ClearPushback()
	if !run(TaxiAwaitingTaxi, 60*900) {
		t.Fatalf("never waited for the taxi: %v", ctl.State())
	}
	if err := ctl.ChangeEntry(named); err != nil {
		t.Fatal(err)
	}
	if r := ctl.Route(); r == nil || !strings.EqualFold(r.Entry, named) {
		t.Fatalf("route entry %q right after the change, want %s", r.Entry, named)
	}
}

// TestChangeEntryWaitingOnStand: on a stand it leaves without a push,
// waiting for its taxi clearance, a departure given an intersection plans
// the taxi-out from the stand and taxis (live, SPDPS PC12 on N63 failed:
// "not on a taxiway to re-plan from").
func TestChangeEntryWaitingOnStand(t *testing.T) {
	g := lkprGraph(t)
	entries, err := g.RunwayEntries("24")
	if err != nil {
		t.Fatal(err)
	}
	var named string
	for _, e := range entries[1:] {
		if e.Taxiway != "" && e.FromThreshold >= airport.FullLengthMeters {
			named = e.Taxiway
			break
		}
	}
	if named == "" {
		t.Fatal("no named intersection on 24")
	}
	var stand airport.Parking
	for _, p := range g.Layout.Parking {
		if standFacesOut(g, p.Index) && p.Radius >= 15 {
			if r, err := g.RouteToRunway(p.Index, "24", airport.RouteOptions{}); err == nil && leadInAhead(g, p.Index, r.Points[1]) {
				stand = p
				break
			}
		}
	}
	if stand.Radius == 0 {
		t.Fatal("no face-out stand routable to 24")
	}
	ec := &eventClient{}
	inj := NewInjector(ec)
	ctl := NewTaxiController(NewFleet(ec), TaxiWithInjector(inj))
	if err := ctl.Start(TaxiRequest{Graph: g, Parking: stand.Index, Runway: "24", Model: "A320", HoldForClearances: true, RollingTakeoffChance: -1}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ctl.now = func() time.Time { return now }
	ctl.Handle(assignedMsg(DefaultTaxiRequestBase+reqOffSpawn, 77))
	inj.Handle(groundMsg(DefaultInjectRequestBase+1, 77, 1200, 12))
	go func() {
		for range ctl.Events() {
		}
	}()
	mon := DefaultTaxiRequestBase + reqOffMonitor
	run := func(until TaxiState, maxFrames int) bool {
		for i := 0; i < maxFrames && ctl.State() != until && !ctl.State().Terminal(); i++ {
			now = now.Add(time.Second / 60)
			ctl.Handle(positionMsg(mon, 77, stand.Position, 0, 0, true))
		}
		return ctl.State() == until
	}
	if !run(TaxiAwaitingPushback, 60*300) {
		t.Fatalf("state %v", ctl.State())
	}
	ctl.ClearPushback()
	if !run(TaxiAwaitingTaxi, 60*900) {
		t.Fatalf("never waited for the taxi: %v", ctl.State())
	}
	if err := ctl.ChangeEntry(named); err != nil {
		t.Fatal(err)
	}
	if r := ctl.Route(); r == nil || !strings.EqualFold(r.Entry, named) {
		t.Fatalf("route entry %q right after the change, want %s", r.Entry, named)
	}
	ctl.ClearToTaxi()
	if !run(TaxiTaxiing, 60*300) {
		t.Fatalf("never taxied after the change: %v", ctl.State())
	}
}

// A runway change never sends an arrival up (live, BAW572 at 7200 ft
// climbed toward the new STAR's first altitudes).
func TestArrivalChangeRunwayNoClimb(t *testing.T) {
	g := lkprGraph(t)
	procs := lkprProcedures(t)
	to06, err := procs.Arrival("06", "LOMKI")
	if err != nil {
		t.Fatal(err)
	}
	to30, err := procs.Arrival("30", "LOMKI")
	if err != nil {
		t.Fatal("no LOMKI arrival for 30")
	}
	ec := &eventClient{}
	ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(NewInjector(ec)))
	c22, _ := g.Layout.ParkingIndex("C22")
	if err := ctl.Start(ArrivalRequest{Graph: g, Runway: "06", Parking: c22, Model: "A320", Tail: "BAW572",
		InjectApproach: true, Procedure: to06, RollThroughChance: -1}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range ctl.Events() {
		}
	}()
	ctl.Handle(assignedMsg(DefaultArrivalRequestBase, 77))
	mon := DefaultArrivalRequestBase + arrReqMonitor
	at := to06[len(to06)/2].Position
	agl := 6000.0 // about 7200 ft MSL
	ctl.Handle(arrivalPositionMsg(mon, 77, at, agl, 65, 180, false))
	if err := ctl.ChangeRunway("30", to30, nil); err != nil {
		t.Fatal(err)
	}
	ctl.mu.Lock()
	defer ctl.mu.Unlock()
	now := ctl.altitudeNow()
	for i, w := range ctl.proc.Waypoints {
		if alt := mslAltitude(w); alt > now+1 {
			t.Fatalf("waypoint %d at %.0f ft, above the %.0f ft it flies at", i, alt, now)
		}
	}
}

// A runway change near the field: the new STAR is flown from its first
// point, not joined at the nearest one, its final's (live, AUA133 cleared
// for the ILS at once and taken for landing in a minute, its whole STAR
// still to fly).
func TestArrivalChangeRunwayFromItsFirstPoint(t *testing.T) {
	g := lkprGraph(t)
	procs := lkprProcedures(t)
	to06, err := procs.Arrival("06", "LOMKI")
	if err != nil {
		t.Fatal(err)
	}
	to30, err := procs.Arrival("30", "LOMKI")
	if err != nil {
		t.Fatal("no LOMKI arrival for 30")
	}
	ec := &eventClient{}
	ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(NewInjector(ec)))
	c22, _ := g.Layout.ParkingIndex("C22")
	if err := ctl.Start(ArrivalRequest{Graph: g, Runway: "06", Parking: c22, Model: "A320", Tail: "AUA133",
		InjectApproach: true, Procedure: to06, RollThroughChance: -1}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range ctl.Events() {
		}
	}()
	ctl.Handle(assignedMsg(DefaultArrivalRequestBase, 77))
	mon := DefaultArrivalRequestBase + arrReqMonitor
	at := to30[len(to30)-1].Position // by the new final already
	ctl.Handle(arrivalPositionMsg(mon, 77, at, 3000, 65, 180, false))
	if err := ctl.ChangeRunway("30", to30, nil); err != nil {
		t.Fatal(err)
	}
	ctl.Handle(arrivalPositionMsg(mon, 77, at, 3000, 65, 180, false))
	if ctl.TurningFinal() {
		t.Fatal("turning final at once on the new STAR's first point")
	}
	ctl.mu.Lock()
	k := ctl.cornerAhead()
	ctl.mu.Unlock()
	if k != 0 {
		t.Fatalf("flies to corner %d of the new STAR, want its first", k)
	}
}

// TestReachFirstOnlyForItsPoint: after a runway change its first point is
// flown to (reachFirst); a dog-leg put before it lets geometry decide
// again, so the arrival is not held to a point it never reaches (live,
// THY869: its route drawn back to the new STAR's first point long after,
// re-planned from it).
func TestReachFirstOnlyForItsPoint(t *testing.T) {
	c := &ArrivalController{reachFirst: true}
	first := types.SIMCONNECT_DATA_WAYPOINT{Latitude: 49.86, Longitude: 14.89}
	next := types.SIMCONNECT_DATA_WAYPOINT{Latitude: 50.07, Longitude: 14.76}
	c.corners = []types.SIMCONNECT_DATA_WAYPOINT{first, next}
	slower := first
	slower.KtsSpeed = 210
	c.keepReach([]types.SIMCONNECT_DATA_WAYPOINT{slower, next}) // slower only
	if !c.reachFirst {
		t.Fatal("slowed down: no longer flown to its first point")
	}
	apex := types.SIMCONNECT_DATA_WAYPOINT{Latitude: 49.95, Longitude: 15.0}
	c.keepReach([]types.SIMCONNECT_DATA_WAYPOINT{apex, first, next}) // a dog-leg before it
	if c.reachFirst {
		t.Error("a dog-leg's apex first: still held to reach it")
	}
}

// TestChangeEntryRefusedWithNoWayFromHere (VECTOR.PRO #134): pushed back
// and waiting for its taxi where no taxiway leads from (TNCM: WIA1675,
// pushed onto the apron), an intersection the crew asks for is refused and
// the plan it had kept. Before, the change was taken ("crew: intersection
// B given") and the departure failed as it started to taxi: "no route:
// not on a taxiway to re-plan from".
func TestChangeEntryRefusedWithNoWayFromHere(t *testing.T) {
	g := lkprGraph(t)
	entries, err := g.RunwayEntries("24")
	if err != nil {
		t.Fatal(err)
	}
	var named string
	for _, e := range entries[1:] {
		if e.Taxiway != "" {
			named = e.Taxiway
			break
		}
	}
	ctl, _, run, _ := injectedDeparture(t, TaxiRequest{HoldForClearances: true, RollingTakeoffChance: -1})
	go func() {
		for range ctl.Events() {
		}
	}()
	if !run(TaxiAwaitingPushback, 60*300) {
		t.Fatalf("state %v", ctl.State())
	}
	ctl.ClearPushback()
	if !run(TaxiAwaitingTaxi, 60*900) {
		t.Fatalf("never waited for the taxi: %v", ctl.State())
	}
	// Where it stands, no taxiway within reach.
	ctl.mu.Lock()
	off := offsetHeading(ctl.mover.Pose().Position, 0, 3000)
	path, err := NewGroundPath([]airport.LatLon{off, offsetHeading(off, 0, 20)}, ctl.profile())
	if err != nil {
		ctl.mu.Unlock()
		t.Fatal(err)
	}
	ctl.mover = NewGroundMoverFrom(path, ctl.profile(), 0, 0)
	before, entry := ctl.route, ctl.req.Entry
	ctl.mu.Unlock()
	if err := ctl.ChangeEntry(named); err == nil {
		t.Fatalf("intersection %s taken with no way there from where it stands", named)
	}
	ctl.mu.Lock()
	defer ctl.mu.Unlock()
	if ctl.route != before || ctl.req.Entry != entry || ctl.state != TaxiAwaitingTaxi {
		t.Errorf("refused, yet changed: entry %q (was %q), state %v", ctl.req.Entry, entry, ctl.state)
	}
}
