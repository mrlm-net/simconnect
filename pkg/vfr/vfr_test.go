package vfr

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
)

// lkpr24 is LKPR's runway 24 from the pkg/airport testdata capture: the
// runway's centre 50.10888°N 14.24980°E, 06's heading 64.998° true, 3711.8
// m by 44.1 m, 358.2 m elevation; 24's threshold half the length along 06's
// heading from the centre.
func lkpr24() Runway {
	lat, lon := calc.DisplaceByHeading(50.10888263583183, 14.24980491399765, 64.99817, 3711.7908/2)
	return Runway{Name: "24", Lat: lat, Lon: lon, HeadingTrue: 64.99817 + 180, LengthM: 3711.7908, WidthM: 44.128372, ElevFt: convert.MetersToFeet(358.2270202636719)}
}

func near(t *testing.T, what string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %.4f, want %.4f ± %g", what, got, want, tol)
	}
}

// at is the point dNorthNM north and dEastNM east of (lat, lon).
func at(lat, lon, dNorthNM, dEastNM float64) (float64, float64) {
	return convert.OffsetToLatLon(lat, lon, convert.NMToMeters(dEastNM), convert.NMToMeters(dNorthNM))
}

// testRoute: A near LKPR, B 10 NM north of A, C 10 NM east of B.
func testRoute() Route {
	aLat, aLon := 50.10, 14.26
	bLat, bLon := at(aLat, aLon, 10, 0)
	cLat, cLon := at(bLat, bLon, 0, 10)
	return Route{Waypoints: []Waypoint{
		{Name: "A", Lat: aLat, Lon: aLon, AltFt: 2500},
		{Name: "B", Lat: bLat, Lon: bLon, AltFt: 3000},
		{Name: "C", Lat: cLat, Lon: cLon},
	}}
}

func pos(lat, lon, gs float64) Position {
	return Position{Lat: lat, Lon: lon, AltFt: 2500, GSKt: gs}
}

func TestGuidanceFirstLegAndBearings(t *testing.T) {
	r := testRoute()
	n := NewNavigator(r)
	lat, lon := at(r.Waypoints[0].Lat, r.Waypoints[0].Lon, -5, 0)
	p := pos(lat, lon, 100)
	p.MagVar = 5
	g := n.Update(p)
	if g.Leg != 0 || g.To.Name != "A" || g.Done || g.Switched {
		t.Fatalf("first update: %+v", g)
	}
	near(t, "bearing true", g.BearingTrue, 0, 0.2)
	near(t, "bearing mag", angleDiff(g.BearingMag, 355), 0, 0.2)
	near(t, "dist", g.DistNM, 5, 0.02)
	near(t, "xtk", g.XTKNM, 0, 1e-6)
	near(t, "ete minutes", g.ETE.Minutes(), 3, 0.02)
}

func TestGuidanceXTKSign(t *testing.T) {
	r := testRoute()
	n := NewNavigator(r)
	a := r.Waypoints[0]
	n.Update(pos(a.Lat, a.Lon, 100)) // at A: leg 1 (A → B) next
	if n.Leg() != 1 {
		t.Fatalf("leg %d, want 1 after A", n.Leg())
	}
	for _, c := range []struct {
		eastNM, want float64
	}{{1, 1}, {-0.5, -0.5}} {
		lat, lon := at(a.Lat, a.Lon, 4, c.eastNM)
		g := n.Update(pos(lat, lon, 100))
		if g.Leg != 1 {
			t.Fatalf("leg %d", g.Leg)
		}
		near(t, "xtk (+ right of a northbound course: east)", g.XTKNM, c.want, 0.01)
		near(t, "course", angleDiff(g.CourseTrue, 0), 0, 0.2)
	}
}

func TestLegSwitchTurnAnticipation(t *testing.T) {
	r := testRoute()
	n := NewNavigator(r)
	a, b := r.Waypoints[0], r.Waypoints[1]
	n.Update(pos(a.Lat, a.Lon, 100))
	// A 90° turn onto B → C at 100 kt, rate one: r = 0.53 NM, lead r·tan 45°.
	lead := TurnRadiusNM(100, 3)
	near(t, "turn radius", lead, 0.5305, 0.001)
	lat, lon := at(b.Lat, b.Lon, -(lead + 0.08), 0)
	if g := n.Update(pos(lat, lon, 100)); g.Leg != 1 || g.Switched {
		t.Fatalf("before the lead: %+v", g)
	}
	lat, lon = at(b.Lat, b.Lon, -(lead - 0.05), 0)
	g := n.Update(pos(lat, lon, 100))
	if g.Leg != 2 || !g.Switched || g.To.Name != "C" || g.From.Name != "B" {
		t.Fatalf("inside the lead: %+v", g)
	}
}

func TestLegSwitchAbeamFarOff(t *testing.T) {
	r := testRoute()
	n := NewNavigator(r)
	a, b := r.Waypoints[0], r.Waypoints[1]
	n.Update(pos(a.Lat, a.Lon, 100))
	// 3 NM west of course, still 1 NM before abeam B: no switch.
	lat, lon := at(b.Lat, b.Lon, -1, -3)
	if g := n.Update(pos(lat, lon, 100)); g.Leg != 1 {
		t.Fatalf("before abeam: %+v", g)
	}
	// Abeam B, 3 NM off: passed.
	lat, lon = at(b.Lat, b.Lon, 0.01, -3)
	if g := n.Update(pos(lat, lon, 100)); g.Leg != 2 || !g.Switched {
		t.Fatalf("abeam: %+v", g)
	}
}

func TestLastWaypointDone(t *testing.T) {
	r := testRoute()
	n := NewNavigator(r)
	c := r.Waypoints[2]
	n.DirectTo(2, pos(c.Lat-0.1, c.Lon, 100))
	lat, lon := at(c.Lat, c.Lon, -2, 0)
	if g := n.Update(pos(lat, lon, 100)); g.Done || g.Leg != 2 {
		t.Fatalf("2 NM out: %+v", g)
	}
	g := n.Update(pos(c.Lat, c.Lon+0.001, 100))
	if !g.Done || !g.Switched || g.To.Name != "C" || !n.Done() {
		t.Fatalf("at C: %+v", g)
	}
	if g := n.Update(pos(c.Lat+0.1, c.Lon, 100)); !g.Done || g.Switched {
		t.Fatalf("after: %+v", g)
	}
	if g := NewNavigator(Route{}).Update(pos(50, 14, 100)); !g.Done {
		t.Fatalf("empty route: %+v", g)
	}
}

// TestNavigatorFliesRoute: a straight-line flyer heading at the active
// waypoint passes all three in order.
func TestNavigatorFliesRoute(t *testing.T) {
	r := testRoute()
	n := NewNavigator(r)
	lat, lon := at(r.Waypoints[0].Lat, r.Waypoints[0].Lon, -3, -1)
	var legs []int
	for i := 0; i < 2000; i++ {
		g := n.Update(pos(lat, lon, 100))
		if g.Switched {
			legs = append(legs, g.Leg)
		}
		if g.Done {
			break
		}
		lat, lon = calc.DisplaceByHeading(lat, lon, g.BearingTrue, convert.NMToMeters(100.0/3600))
	}
	if !n.Done() || len(legs) != 3 || legs[0] != 1 || legs[1] != 2 || legs[2] != 2 {
		t.Fatalf("legs switched %v, done %v", legs, n.Done())
	}
}

func TestPassed(t *testing.T) {
	pLat, pLon := 50.2, 14.3
	pt := airport.LatLon{Lat: pLat, Lon: pLon}
	ll := func(n, e float64) airport.LatLon {
		lat, lon := at(pLat, pLon, n, e)
		return airport.LatLon{Lat: lat, Lon: lon}
	}
	cases := []struct {
		name       string
		prev, cur  airport.LatLon
		radius     float64
		passed     bool
		closest    float64
		closestTol float64
	}{
		{"crosses 0.2 NM east", ll(-1, 0.2), ll(1, 0.2), 0.3, true, 0.2, 0.002},
		{"crosses 0.2 NM east, radius 0.1", ll(-1, 0.2), ll(1, 0.2), 0.1, false, 0.2, 0.002},
		{"stops short", ll(-2, 0), ll(-1, 0), 0.5, false, 1, 0.002},
		{"starts past", ll(1, 0), ll(2, 0), 0.5, false, 1, 0.002},
		{"through the point", ll(0, -1), ll(0, 1), 0.01, true, 0, 0.001},
		{"standing still", ll(0.1, 0), ll(0.1, 0), 0.2, true, 0.1, 0.002},
	}
	for _, c := range cases {
		got, cl := Passed(c.prev, c.cur, pt, c.radius)
		if got != c.passed {
			t.Errorf("%s: passed %v, want %v (closest %.4f)", c.name, got, c.passed, cl)
		}
		near(t, c.name+" closest", cl, c.closest, c.closestTol)
	}
}

func TestRunwayOffsets(t *testing.T) {
	r := lkpr24()
	lat, lon := r.Along(300, 2)
	past, right := r.Offsets(lat, lon)
	near(t, "past", past, 300, 0.05)
	near(t, "right", right, 2, 0.05)
	// Right of a 245° runway is north-west of it.
	lat2, lon2 := r.Along(0, 100)
	if !(lat2 > r.Lat && lon2 < r.Lon) {
		t.Errorf("right of 24 at %.5f %.5f, threshold %.5f %.5f", lat2, lon2, r.Lat, r.Lon)
	}
	// The far end is 06's threshold, near the testdata runway's other end.
	fLat, fLon := r.Along(r.LengthM, 0)
	oLat, oLon := calc.DisplaceByHeading(50.10888263583183, 14.24980491399765, 64.99817, -3711.7908/2)
	near(t, "far end", calc.HaversineMeters(fLat, fLon, oLat, oLon), 0, 5)
}

func TestRunwayFor(t *testing.T) {
	r := lkpr24()
	l := &airport.Layout{Runways: []airport.Runway{{
		Length: r.LengthM, Width: r.WidthM, Altitude: 358.2270202636719, Heading: 65,
		Primary:   airport.RunwayEnd{Name: "06", Heading: 65},
		Secondary: airport.RunwayEnd{Name: "24", Heading: 245, Threshold: airport.LatLon{Lat: r.Lat, Lon: r.Lon}, DisplacedM: 200},
	}}}
	got, ok := RunwayFor(l, "RW24")
	if !ok || got.Name != "24" || got.HeadingTrue != 245 {
		t.Fatalf("RunwayFor: %+v %v", got, ok)
	}
	near(t, "displaced length", got.LengthM, r.LengthM-200, 1e-6)
	near(t, "threshold displaced", calc.HaversineMeters(r.Lat, r.Lon, got.Lat, got.Lon), 200, 1)
	near(t, "elev", got.ElevFt, r.ElevFt, 1e-6)
	if _, ok := RunwayFor(l, "12"); ok {
		t.Error("RunwayFor 12 found")
	}
}

func TestCircuitGeometry(t *testing.T) {
	r := lkpr24()
	for _, side := range []Side{Left, Right} {
		wps := Circuit(r, side, 0, 0)
		if len(wps) != 5 {
			t.Fatalf("%s: %d points", side, len(wps))
		}
		names := []string{"CROSSWIND", "DOWNWIND", "BASE", "FINAL", "24"}
		sign := -1.0
		if side == Right {
			sign = 1
		}
		wantPast := []float64{r.LengthM + 926, r.LengthM + 926, -1852, -1852, 0}
		wantRight := []float64{0, sign * 1852, sign * 1852, 0, 0}
		for i, w := range wps {
			if w.Name != names[i] {
				t.Errorf("%s %d: %q, want %q", side, i, w.Name, names[i])
			}
			past, right := r.Offsets(w.Lat, w.Lon)
			near(t, string(side)+" "+w.Name+" past", past, wantPast[i], 2)
			near(t, string(side)+" "+w.Name+" right", right, wantRight[i], 2)
		}
		circuit := math.Round(r.ElevFt + 1000)
		near(t, "crosswind alt", wps[0].AltFt, circuit, 0.5)
		near(t, "downwind alt", wps[1].AltFt, circuit, 0.5)
		// 3°: 318.5 ft per NM, plus 50 over the threshold.
		near(t, "base alt", wps[2].AltFt, r.ElevFt+50+2*318.5, 2)
		near(t, "final alt", wps[3].AltFt, r.ElevFt+50+318.5, 2)
		near(t, "threshold alt", wps[4].AltFt, r.ElevFt+50, 0.5)
	}
	// A low, tight circuit: base no higher than the circuit.
	wps := CircuitPattern(r, Pattern{Side: Right, HeightFt: 500, WidthNM: 1.5, FinalNM: 1})
	near(t, "low base alt", wps[2].AltFt, math.Round(r.ElevFt+500), 0.5)
	_, right := r.Offsets(wps[1].Lat, wps[1].Lon)
	near(t, "wide downwind", right, 1.5*1852, 2)
}

func TestSpawns(t *testing.T) {
	r := lkpr24()
	s := OnFinal(r, 3, 70)
	past, right := r.Offsets(s.Lat, s.Lon)
	near(t, "final past", past, -3*1852, 2)
	near(t, "final right", right, 0, 0.5)
	near(t, "final alt", s.AltFt, r.ElevFt+50+3*318.5, 3)
	near(t, "final heading", s.HeadingTrue, 245, 0.01)
	if s.OnGround || s.AirspeedKt != 70 {
		t.Errorf("final spawn %+v", s)
	}
	d := OnDownwind(r, Pattern{}, 90)
	past, right = r.Offsets(d.Lat, d.Lon)
	near(t, "downwind past", past, r.LengthM/2, 2)
	near(t, "downwind right (left circuit)", right, -1852, 2)
	near(t, "downwind alt", d.AltFt, r.ElevFt+1000, 0.01)
	near(t, "downwind heading", d.HeadingTrue, 65, 0.01)

	ip := s.InitPosition()
	if ip.OnGround != 0 || ip.Airspeed != 70 || ip.Heading != s.HeadingTrue || ip.Altitude != s.AltFt {
		t.Errorf("InitPosition %+v", ip)
	}
	s.PitchDeg, s.BankDeg, s.AirspeedKt = 3, -10, 0
	ip = s.InitPosition()
	if ip.Pitch != -3 || ip.Bank != 10 || ip.Airspeed != 0xFFFFFFFF {
		t.Errorf("InitPosition attitude/cruise %+v", ip)
	}
}

func TestJSONShapes(t *testing.T) {
	g := NewNavigator(testRoute()).Update(pos(50, 14.26, 100))
	b, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"leg":0`, `"to":{"name":"A"`, `"bearingTrue":`, `"bearingMag":`, `"distNM":`, `"xtkNM":`, `"ete":`, `"done":false`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("guidance JSON lacks %s: %s", k, b)
		}
	}
	var r Route
	if err := json.Unmarshal([]byte(`{"waypoints":[{"name":"X","lat":50,"lon":14,"altFt":2000}]}`), &r); err != nil || r.Waypoints[0].AltFt != 2000 {
		t.Fatalf("route JSON: %+v %v", r, err)
	}
}

// touchdownRun feeds samples at 10 Hz from t0: descending at 400 fpm to
// touch 300 m past the threshold, 2 m right, then on the ground, with the
// ground flag off for the airborne intervals listed (seconds from the
// touch).
func touchdownRun(t *testing.T, d *TouchdownDetector, bounces [][2]float64) (events []Event, touchAt time.Time) {
	t.Helper()
	r := d.Runway
	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	const hz = 10
	speedMS := convert.KnotsToMetersPerSecond(60)
	touch := 3.0 // seconds airborne before the touch
	for i := 0; i < 15*hz; i++ {
		sec := float64(i) / hz
		since := sec - touch
		past := 300 + speedMS*since
		lat, lon := r.Along(past, 2)
		ground := since >= 0
		for _, b := range bounces {
			if since >= b[0] && since < b[1] {
				ground = false
			}
		}
		vs := -400.0
		if ground {
			vs = 0
		}
		agl := math.Max(0, -since*400/60)
		s := Sample{Time: t0.Add(time.Duration(sec * float64(time.Second))), Lat: lat, Lon: lon, OnGround: ground, AGLFt: agl,
			VSFPM: vs, BankDeg: 1.5, PitchDeg: 4, IASKt: 60, GSKt: 60}
		if e := d.Feed(s); e != EventNone {
			events = append(events, e)
			if e == EventTouchdown {
				touchAt = s.Time
			}
		}
	}
	return events, touchAt
}

func TestTouchdownClean(t *testing.T) {
	d := NewTouchdownDetector(lkpr24())
	events, _ := touchdownRun(t, d, nil)
	if len(events) != 2 || events[0] != EventTouchdown || events[1] != EventFinal {
		t.Fatalf("events %v", events)
	}
	td, ok, final := d.Result()
	if !ok || !final || td.Bounced || td.Bounces != 0 {
		t.Fatalf("result %+v %v %v", td, ok, final)
	}
	near(t, "rate", td.RateFPM, 400, 0.5)
	near(t, "centreline", td.CentrelineM, 2, 0.2)
	near(t, "past threshold", td.PastThresholdM, 300, 1)
	near(t, "speed", td.SpeedKt, 60, 0)
	near(t, "bank", td.BankDeg, 1.5, 0)
	near(t, "pitch", td.PitchDeg, 4, 0)
	if !td.OnRunway {
		t.Error("not on the runway")
	}
}

func TestTouchdownBounce(t *testing.T) {
	d := NewTouchdownDetector(lkpr24())
	events, touchAt := touchdownRun(t, d, [][2]float64{{0.5, 1.5}})
	if len(events) != 2 || events[1] != EventFinal {
		t.Fatalf("events %v", events)
	}
	td, _, _ := d.Result()
	if !td.Bounced || td.Bounces != 1 || !td.At.Equal(touchAt) {
		t.Fatalf("bounce: %+v", td)
	}
	near(t, "first touch past", td.PastThresholdM, 300, 1)
}

func TestTouchdownFlickerNotBounce(t *testing.T) {
	d := NewTouchdownDetector(lkpr24())
	touchdownRun(t, d, [][2]float64{{0.5, 0.6}})
	if td, _, _ := d.Result(); td.Bounced {
		t.Fatalf("a 0.1 s flicker counted as a bounce: %+v", td)
	}
}

func TestTouchdownTwoBounces(t *testing.T) {
	d := NewTouchdownDetector(lkpr24())
	touchdownRun(t, d, [][2]float64{{0.5, 1.5}, {2, 3}})
	if td, _, final := d.Result(); td.Bounces != 2 || !final {
		t.Fatalf("two bounces: %+v final %v", td, final)
	}
}

func TestTouchdownNotOnTakeoff(t *testing.T) {
	d := NewTouchdownDetector(lkpr24())
	t0 := time.Now()
	for i := 0; i < 100; i++ {
		if e := d.Feed(Sample{Time: t0.Add(time.Duration(i) * 100 * time.Millisecond), OnGround: i < 50, VSFPM: 500}); e != EventNone {
			t.Fatalf("sample %d: event %v on a take-off", i, e)
		}
	}
	if _, ok, _ := d.Result(); ok {
		t.Fatal("a touchdown on a take-off")
	}
}

func TestTouchdownAGLOnly(t *testing.T) {
	d := NewTouchdownDetector(lkpr24())
	d.ContactAGLFt = 0.5
	r := d.Runway
	t0 := time.Now()
	var got Event
	for i := 0; i < 60; i++ {
		agl := math.Max(0, 10-float64(i)*0.5)
		lat, lon := r.Along(400, -3)
		if e := d.Feed(Sample{Time: t0.Add(time.Duration(i) * 100 * time.Millisecond), Lat: lat, Lon: lon, AGLFt: agl, VSFPM: -300, IASKt: 0, GSKt: 55}); e == EventTouchdown {
			got = e
		}
	}
	td, ok, _ := d.Result()
	if got != EventTouchdown || !ok {
		t.Fatal("no touchdown from AGL")
	}
	near(t, "speed from GS", td.SpeedKt, 55, 0)
	near(t, "centreline left", td.CentrelineM, -3, 0.2)
	d.Reset()
	if _, ok, _ := d.Result(); ok || d.ContactAGLFt != 0.5 {
		t.Fatal("Reset kept the result or lost the settings")
	}
}

func TestTouchdownOffRunway(t *testing.T) {
	d := NewTouchdownDetector(lkpr24())
	r := d.Runway
	t0 := time.Now()
	for i := 0; i < 10; i++ {
		lat, lon := r.Along(-200, 0)
		d.Feed(Sample{Time: t0.Add(time.Duration(i) * 100 * time.Millisecond), Lat: lat, Lon: lon, OnGround: i >= 5, VSFPM: -200})
	}
	td, ok, _ := d.Result()
	if !ok || td.OnRunway || td.PastThresholdM > -199 {
		t.Fatalf("short landing: %+v", td)
	}
}
