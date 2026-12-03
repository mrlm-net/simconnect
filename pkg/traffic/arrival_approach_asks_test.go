package traffic

import (
	"errors"
	"math"
	"slices"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
)

// lkprArrivalAt is an LKPR arrival on VLM to runway rw, seen at pos, aglFt
// above the field, flying hdg at 250 kt.
func lkprArrivalAt(t *testing.T, rw string, pos *airport.LatLon, aglFt, hdg float64) (*ArrivalController, []airport.NavPoint) {
	t.Helper()
	g := lkprGraph(t)
	route, err := lkprProcedures(t).Arrival(rw, "VLM")
	if err != nil {
		t.Fatal(err)
	}
	ec := &eventClient{}
	ctl := NewArrivalController(NewFleet(ec), ArrivalWithInjector(NewInjector(ec)))
	c22, _ := g.Layout.ParkingIndex("C22")
	if err := ctl.Start(ArrivalRequest{Graph: g, Runway: rw, Parking: c22, Model: "FSLTL A320 Air France SL", Tail: "OKYDV",
		InjectApproach: true, Procedure: route}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range ctl.Events() {
		}
	}()
	ctl.Handle(assignedMsg(DefaultArrivalRequestBase, 77))
	p := route[0].Position
	if pos != nil {
		p = *pos
	}
	if math.IsNaN(hdg) {
		hdg = calc.BearingDegrees(route[0].Position.Lat, route[0].Position.Lon, route[1].Position.Lat, route[1].Position.Lon)
	}
	ctl.Handle(arrivalPositionMsg(DefaultArrivalRequestBase+arrReqMonitor, 77, p, aglFt, hdg, 250, false))
	return ctl, route
}

// The way to turn on a heading (VECTOR.PRO ask #91): "turn left heading …"
// to a heading 90° right of the aircraft's is flown the long way round, its
// points on the left of where it flies, said left; told no way it takes the
// shorter turn, right; a way that is neither is refused, nothing changed.
func TestArrivalFlyHeadingTurn(t *testing.T) {
	ctl, _ := lkprArrivalAt(t, "24", nil, 9000, math.NaN())
	pos, hdg := ctl.last.Position, ctl.last.Heading
	to := math.Mod(hdg+90, 360)

	before := len(ctl.corners)
	if _, err := ctl.FlyHeadingTurn(to, "up"); !errors.Is(err, ErrTurn) {
		t.Fatalf("turn up: %v, want ErrTurn", err)
	}
	if len(ctl.corners) != before {
		t.Fatal("refused, yet the route changed")
	}

	v, err := ctl.FlyHeadingTurn(to, "Left")
	if err != nil {
		t.Fatal(err)
	}
	if v.Turn != TurnLeft || math.Abs(headingDiff(v.HeadingDeg, to)) > 0.5 {
		t.Errorf("told left: vector %+v, want left on %.0f", v, to)
	}
	// The way round: the points before the heading's leg sweep 270° left,
	// each further round than the one before.
	var arc []airport.LatLon
	for i, w := range ctl.corners {
		if ctl.cornerNames[i] != "" {
			break
		}
		arc = append(arc, airport.LatLon{Lat: w.Latitude, Lon: w.Longitude})
	}
	if len(arc) < 6 {
		t.Fatalf("the long way round: %d points before the leg, want the turn's (6 of 45° and the leg's end)", len(arc))
	}
	if side := headingDiff(hdg, calc.BearingDegrees(pos.Lat, pos.Lon, arc[0].Lat, arc[0].Lon)); side >= 0 {
		t.Errorf("first point of a left turn %.0f° right of the track", side)
	}
	r := turnArcRadiusM(250, MaxBankDeg(*ctl.aircraft()))
	for i, p := range arc[:len(arc)-1] {
		if d := calc.HaversineMeters(pos.Lat, pos.Lon, p.Lat, p.Lon); d > 2.2*r {
			t.Errorf("turn point %d %.0f m from where it turned, its turn's radius %.0f m", i, d, r)
		}
	}
	leg := calc.BearingDegrees(arc[len(arc)-2].Lat, arc[len(arc)-2].Lon, arc[len(arc)-1].Lat, arc[len(arc)-1].Lon)
	if math.Abs(headingDiff(leg, to)) > 2 {
		t.Errorf("out of the turn on %.0f, told %.0f", leg, to)
	}

	// Told no way: the shorter turn, right, its point straight ahead on the heading.
	ctl, _ = lkprArrivalAt(t, "24", nil, 9000, math.NaN())
	v, err = ctl.FlyHeadingTurn(to, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Turn != TurnRight {
		t.Errorf("no way told: turn %q, want right", v.Turn)
	}
	first := ctl.corners[0]
	if b := calc.BearingDegrees(pos.Lat, pos.Lon, first.Latitude, first.Longitude); math.Abs(headingDiff(b, to)) > 1 {
		t.Errorf("no way told: first point on %.0f, want the heading %.0f", b, to)
	}
	// Told the way it turns anyway: the same.
	ctl, _ = lkprArrivalAt(t, "24", nil, 9000, math.NaN())
	if v, err := ctl.FlyHeadingTurn(to, TurnRight); err != nil || v.Turn != TurnRight {
		t.Errorf("told right: %+v %v", v, err)
	}
	first = ctl.corners[0]
	if b := calc.BearingDegrees(pos.Lat, pos.Lon, first.Latitude, first.Longitude); math.Abs(headingDiff(b, to)) > 1 {
		t.Errorf("told right: first point on %.0f, want the heading %.0f", b, to)
	}
}

// turnArc: the points of a turn lie on its circle, each turnArcStepDeg or
// less on, the last where it flies the new heading; none for the way it
// turns anyway.
func TestTurnArc(t *testing.T) {
	pos := airport.LatLon{Lat: 50, Lon: 14}
	const r = 3000.0
	for _, c := range []struct {
		hdg, to float64
		turn    string
		n       int
	}{
		{90, 180, TurnRight, 0}, // the shorter way, told
		{90, 180, "", 0},        // none told
		{90, 180, TurnLeft, 6},  // 270° left
		{90, 0, TurnRight, 6},   // 270° right
		{0, 170, TurnRight, 4},  // nearly a reversal, the shorter way: set
		{0, 10, TurnRight, 0},   // a small turn
		{0, 350, TurnRight, 8},  // 350° right
	} {
		arc := turnArc(pos, c.hdg, c.to, c.turn, r)
		if len(arc) != c.n {
			t.Errorf("%03.0f → %03.0f %q: %d points, want %d", c.hdg, c.to, c.turn, len(arc), c.n)
			continue
		}
		if c.n == 0 {
			continue
		}
		side := 1.0
		if c.turn == TurnLeft {
			side = -1
		}
		centre := offsetHeading(pos, c.hdg+90*side, r)
		for i, p := range arc {
			if d := calc.HaversineMeters(centre.Lat, centre.Lon, p.Lat, p.Lon); math.Abs(d-r) > 30 {
				t.Errorf("%03.0f → %03.0f %s: point %d %.0f m from the centre, radius %.0f", c.hdg, c.to, c.turn, i, d, r)
			}
		}
		// The last: flying the new heading there, the tangent of the circle.
		last := arc[len(arc)-1]
		tangent := localBearing(centre, last) + 90*side
		if math.Abs(headingDiff(tangent, c.to)) > 1 {
			t.Errorf("%03.0f → %03.0f %s: out of the turn on %.0f", c.hdg, c.to, c.turn, tangent)
		}
	}
	if got, err := ParseTurn(" R "); err != nil || got != TurnRight {
		t.Errorf("ParseTurn r: %q %v", got, err)
	}
	if _, err := ParseTurn("up"); !errors.Is(err, ErrTurn) {
		t.Errorf("ParseTurn up: %v", err)
	}
}

// Climb and maintain (VECTOR.PRO ask #91): its points ahead before the final
// at the level cleared, the final's align and join points untouched, the
// way up planned at climbOnFPM; a heading given on the way up keeps the
// level (climbCap); a descent then takes it down; no climb on the final.
func TestArrivalClimbTo(t *testing.T) {
	ctl, _ := lkprArrivalAt(t, "24", nil, 5000, math.NaN())
	field := convert.MetersToFeet(ctl.req.Graph.Layout.Altitude)
	from := 5000 + field
	n := len(ctl.corners)
	align, join := ctl.corners[n-2], ctl.corners[n-1]
	const to = 9000.0
	if err := ctl.ClimbTo(from, to, 250); err != nil {
		t.Fatal(err)
	}
	k := ctl.cornerAhead()
	for i := k; i < len(ctl.corners)-2; i++ {
		if a := ctl.corners[i].Altitude; a != to {
			t.Errorf("corner %d (%s) at %.0f ft, cleared to %.0f", i, ctl.cornerNames[i], a, to)
		}
	}
	if m := len(ctl.corners); ctl.corners[m-2] != align || ctl.corners[m-1] != join {
		t.Error("the final's align and join points changed")
	}
	// The way up: a point where it reaches the level at climbOnFPM.
	wps := ctl.proc.Waypoints
	if wps[0].Altitude != to {
		t.Fatalf("first waypoint at %.0f ft", wps[0].Altitude)
	}
	pos := ctl.last.Position
	want := (to - from) / climbOnFPM * 250 / 60
	if d := calc.HaversineNM(pos.Lat, pos.Lon, wps[0].Latitude, wps[0].Longitude); math.Abs(d-want) > 0.2 {
		t.Errorf("level reached %.1f NM on, want %.1f (climbOnFPM at 250 kt)", d, want)
	}
	if ctl.climbCap() != to {
		t.Errorf("on the way up a re-plan is capped at %.0f ft, want %.0f", ctl.climbCap(), to)
	}
	// A heading on the way up: still climbing to the level, not held where it is.
	if _, err := ctl.FlyHeadingTurn(math.Mod(ctl.last.Heading+30, 360), ""); err != nil {
		t.Fatal(err)
	}
	if a := ctl.proc.Waypoints[0].Altitude; a < to {
		t.Errorf("a heading on the way up levels it at %.0f ft, cleared %.0f", a, to)
	}
	// Told to descend: the climb is over.
	if err := ctl.DescendTo(4000); err != nil {
		t.Fatal(err)
	}
	if ctl.climbFt != 0 {
		t.Errorf("descending: still cleared up to %.0f", ctl.climbFt)
	}
	if err := ctl.ClimbTo(from, 0, 250); err == nil {
		t.Error("climb to no level taken")
	}

	// Expedited through a level: a point there at expeditedFPM first.
	ctl, _ = lkprArrivalAt(t, "24", nil, 5000, math.NaN())
	if err := ctl.ClimbExpedited(from, to, 7000, 250); err != nil {
		t.Fatal(err)
	}
	wps = ctl.proc.Waypoints
	if wps[0].Altitude != 7000 || wps[1].Altitude != to {
		t.Errorf("expedited through 7000: first points at %.0f, %.0f ft", wps[0].Altitude, wps[1].Altitude)
	}

	// On the final: nothing to climb on.
	_, end, _ := ctl.req.Graph.Layout.RunwayEnd("24")
	th := end.LandingThreshold()
	lat, lon := calc.DisplaceByHeading(th.Lat, th.Lon, end.Heading+180, 6*1852)
	ctl, _ = lkprArrivalAt(t, "24", &airport.LatLon{Lat: lat, Lon: lon}, 2000, end.Heading)
	if err := ctl.ClimbTo(2000+field, 4000, 160); !errors.Is(err, ErrNotOnProcedure) {
		t.Errorf("on the final: %v, want ErrNotOnProcedure", err)
	}
}

// Direct to a fix of the final by name (VECTOR.PRO ask #92: CI24 and FF24
// are in ControlView.airFixes, and were refused as "no such fix ahead").
// From the end of its base leg: CI24 is the align point, FF24 the final
// from there, flown on its descent. From VLM, far off the final course:
// FF24 (the FAF) is refused as too sharp a turn onto it; the runway is no
// fix to go direct to.
func TestArrivalDirectToFinalFix(t *testing.T) {
	g := lkprGraph(t)
	_, end, _ := g.Layout.RunwayEnd("24")
	th := end.LandingThreshold()
	along := func(c *ArrivalController, w airport.LatLon) float64 {
		fLat, fLon := calc.DisplaceByHeading(th.Lat, th.Lon, end.Heading+180, 30*1852)
		return calc.AlongTrackMeters(th.Lat, th.Lon, fLat, fLon, w.Lat, w.Lon) / 1852
	}
	route, err := lkprProcedures(t).Arrival("24", "VLM")
	if err != nil {
		t.Fatal(err)
	}
	fixes := map[string]airport.NavPoint{}
	for _, n := range route {
		fixes[n.Ident] = n
	}
	ff, ci, a, b := fixes["FF24"], fixes["CI24"], fixes["PR530"], fixes["PR532"]
	if ff.Ident == "" || ci.Ident == "" || a.Ident == "" || b.Ident == "" {
		t.Fatalf("VLM 24 has no PR530/PR532/CI24/FF24: %+v", route)
	}
	// On its base leg, PR530 to PR532 (on the extended centreline), most
	// of the way there: FF24 under 30° off the final course.
	legHdg := calc.BearingDegrees(a.Position.Lat, a.Position.Lon, b.Position.Lat, b.Position.Lon)
	lat, lon := calc.DisplaceByHeading(a.Position.Lat, a.Position.Lon, legHdg, 0.6*calc.HaversineMeters(a.Position.Lat, a.Position.Lon, b.Position.Lat, b.Position.Lon))
	out := &airport.LatLon{Lat: lat, Lon: lon}

	ctl, _ := lkprArrivalAt(t, "24", out, 6000, legHdg)
	n := len(ctl.corners)
	join := ctl.corners[n-1]
	fix, err := ctl.DirectToFix("ff24")
	if err != nil || fix != "FF24" {
		t.Fatalf("direct FF24 from the centreline: %q %v", fix, err)
	}
	if len(ctl.corners) != 2 {
		t.Fatalf("direct FF24: %d corners, want FF24 and the join point", len(ctl.corners))
	}
	if d := calc.HaversineNM(ff.Position.Lat, ff.Position.Lon, ctl.corners[0].Latitude, ctl.corners[0].Longitude); d > 0.05 {
		t.Errorf("first point %.2f NM from FF24", d)
	}
	if ctl.corners[1] != join {
		t.Error("the join point changed")
	}
	// On the final's descent: between the align and join heights.
	if a := ctl.corners[0].Altitude; a < join.Altitude || a > join.Altitude+(along(ctl, ff.Position)-along(ctl, airport.LatLon{Lat: join.Latitude, Lon: join.Longitude}))*ProcedureDescentFtPerNm+50 {
		t.Errorf("FF24 flown at %.0f ft, join at %.0f", a, join.Altitude)
	}

	ctl, _ = lkprArrivalAt(t, "24", out, 6000, legHdg)
	n = len(ctl.corners)
	align := ctl.corners[n-2]
	if fix, err := ctl.DirectToFix("CI24"); err != nil || fix != "CI24" {
		t.Fatalf("direct CI24 from the centreline: %q %v", fix, err)
	}
	if len(ctl.corners) != 2 || ctl.corners[0] != align {
		t.Errorf("direct CI24: corners %d, want the align (CI24) and join points", len(ctl.corners))
	}

	// From VLM: the FAF more than 30° off the final course.
	ctl, _ = lkprArrivalAt(t, "24", nil, 9000, math.NaN())
	before := len(ctl.corners)
	if _, err := ctl.DirectToFix("FF24"); !errors.Is(err, ErrFinalTurn) {
		t.Errorf("FF24 from VLM: %v, want ErrFinalTurn", err)
	} else {
		t.Logf("FF24 from VLM: %v", err)
	}
	if len(ctl.corners) != before {
		t.Error("refused, yet the route changed")
	}
	if _, err := ctl.DirectToFix("RW24"); !errors.Is(err, ErrFixNotAhead) {
		t.Errorf("RW24: %v, want ErrFixNotAhead", err)
	}
}

// The fixes a direct by name takes (VECTOR.PRO ask #97, EDDM: MAGAT still
// listed after a heading vector, refused "no such fix ahead"): after a
// heading, each one listed is taken (or refused only for its turn onto the
// final), and the fix the vector skipped is no longer listed.
func TestArrivalFixesAheadAfterVector(t *testing.T) {
	vectored := func() *ArrivalController {
		ctl, _ := lkprArrivalAt(t, "24", nil, 9000, math.NaN())
		if _, err := ctl.FlyHeadingTurn(math.Mod(ctl.last.Heading+40, 360), ""); err != nil {
			t.Fatal(err)
		}
		return ctl
	}
	ctl, _ := lkprArrivalAt(t, "24", nil, 9000, math.NaN())
	before := ctl.FixesAhead()
	after := vectored().FixesAhead()
	if len(before) == 0 || len(after) == 0 {
		t.Fatalf("fixes ahead: before %v, after %v", before, after)
	}
	dropped := 0
	for _, n := range before {
		if !slices.Contains(after, n) {
			dropped++
		}
	}
	if dropped == 0 {
		t.Errorf("the vector skipped no fix: before %v, after %v", before, after)
	}
	for _, n := range after {
		if _, err := vectored().DirectToFix(n); err != nil && !errors.Is(err, ErrFinalTurn) {
			t.Errorf("listed %s after the vector, refused: %v", n, err)
		}
	}
	t.Logf("before %v, after the vector %v", before, after)
}
