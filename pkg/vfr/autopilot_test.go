//go:build windows

package vfr

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/systems"
)

type call struct {
	name string
	v    float64
	on   bool
	set  bool // Set (on/off), else SetValue
}

type fakeControls struct {
	calls []call
	err   error
}

func (f *fakeControls) SetValue(name string, v float64, _ systems.State) error {
	f.calls = append(f.calls, call{name: name, v: v})
	return f.err
}

func (f *fakeControls) Set(name string, on bool, _ systems.State) error {
	f.calls = append(f.calls, call{name: name, on: on, set: true})
	return f.err
}

func (f *fakeControls) values(name string) []float64 {
	var out []float64
	for _, c := range f.calls {
		if !c.set && c.name == name {
			out = append(out, c.v)
		}
	}
	return out
}

func (f *fakeControls) sets(name string) int {
	n := 0
	for _, c := range f.calls {
		if c.set && c.name == name && c.on {
			n++
		}
	}
	return n
}

// flyer is an aircraft on its autopilot's heading hold: it turns toward
// the bug at up to 3°/s (rate one), its track the heading plus a wind
// drift, at a ground speed.
type flyer struct {
	lat, lon, hdgTrue, driftDeg, gsKt, magVar float64
}

func (a *flyer) position() Position {
	return Position{Lat: a.lat, Lon: a.lon, AltFt: 2500, GSKt: a.gsKt, HeadingTrue: a.hdgTrue,
		TrackTrue: norm360(a.hdgTrue + a.driftDeg), MagVar: a.magVar}
}

func (a *flyer) step(bugMag float64, dt float64) {
	want := calc.MagneticToTrue(bugMag, a.magVar)
	d := angleDiff(want, a.hdgTrue)
	a.hdgTrue = norm360(a.hdgTrue + math.Max(-3*dt, math.Min(3*dt, d)))
	a.lat, a.lon = calc.DisplaceByHeading(a.lat, a.lon, a.hdgTrue+a.driftDeg, convert.NMToMeters(a.gsKt/3600*dt))
}

// TestAutopilotConverges: 1.5 NM right of a northbound leg in a wind
// drifting it 6° right, the steerer brings it onto the course and keeps
// it there: no overshoot past 0.1 NM, no weaving, the bug moving at most
// 3°/s, the master, heading and altitude holds engaged once.
func TestAutopilotConverges(t *testing.T) {
	r := testRoute()
	a, b := r.Waypoints[0], r.Waypoints[1]
	b.AltFt = 2950
	r.Waypoints[1] = b
	n := NewNavigator(r)
	n.Update(pos(a.Lat, a.Lon, 100)) // past A: leg A → B
	lat, lon := at(a.Lat, a.Lon, 0.5, 1.5)
	ac := &flyer{lat: lat, lon: lon, hdgTrue: 0, driftDeg: 6, gsKt: 100, magVar: 4}
	fc := &fakeControls{}
	ap := NewAutopilot(fc)
	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	const dt = 0.5
	var xtk []float64
	prevBug := math.NaN()
	for i := 0; i < 600; i++ { // 5 minutes, 8.3 NM
		g := n.Update(ac.position())
		if g.Leg != 1 {
			t.Fatalf("left the leg at %d: %+v", i, g)
		}
		s, err := ap.Update(g, ac.position(), systems.State{}, t0.Add(time.Duration(float64(i)*dt*float64(time.Second))))
		if err != nil {
			t.Fatal(err)
		}
		if !math.IsNaN(prevBug) && math.Abs(angleDiff(s.HeadingMag, prevBug)) > 3*dt+1e-9 {
			t.Fatalf("bug moved %.2f° in %.1f s", angleDiff(s.HeadingMag, prevBug), dt)
		}
		prevBug = s.HeadingMag
		ac.step(math.Round(s.HeadingMag), dt)
		xtk = append(xtk, g.XTKNM)
	}
	last := xtk[len(xtk)-1]
	if math.Abs(last) > 0.03 {
		t.Errorf("not on course after 5 min: xtk %.3f NM", last)
	}
	minX := 0.0
	for _, x := range xtk {
		minX = math.Min(minX, x)
	}
	if minX < -0.1 {
		t.Errorf("overshot to %.3f NM left of course", minX)
	}
	// No weaving: once within 0.05 NM it stays within it.
	in := -1
	for i, x := range xtk {
		if math.Abs(x) <= 0.05 && in < 0 {
			in = i
		}
		if in >= 0 && math.Abs(x) > 0.05 {
			t.Fatalf("left the course again at %d: %.3f NM", i, x)
		}
	}
	if in < 0 {
		t.Fatal("never within 0.05 NM")
	}
	t.Logf("within 0.05 NM after %.0f s; most left %.3f NM; last %.4f NM", float64(in)*dt, minX, last)
	// The heading held allows for the drift: true heading ≈ 360 − 6.
	near(t, "heading held (drift corrected)", angleDiff(ac.hdgTrue, 354), 0, 1.5)
	// Bug values are whole degrees, magnetic, in [0, 360).
	for _, v := range fc.values(systems.APHeadingSel) {
		if v != math.Round(v) || v < 0 || v >= 360 {
			t.Fatalf("bug value %v", v)
		}
	}
	if alts := fc.values(systems.APAltitudeSel); len(alts) != 1 || alts[0] != 3000 {
		t.Errorf("altitude sent %v, want once 3000", alts)
	}
	for _, k := range []string{systems.APMaster, systems.APHeadingHold, systems.APAltitudeHold} {
		if fc.sets(k) != 1 {
			t.Errorf("%s engaged %d times, want 1", k, fc.sets(k))
		}
	}
	// The heading is sent before the hold engages.
	firstBug, firstHold := -1, -1
	for i, c := range fc.calls {
		if c.name == systems.APHeadingSel && firstBug < 0 {
			firstBug = i
		}
		if c.name == systems.APHeadingHold && firstHold < 0 {
			firstHold = i
		}
	}
	if firstBug < 0 || firstHold < firstBug {
		t.Errorf("heading at call %d, hold at %d", firstBug, firstHold)
	}
}

// TestAutopilotTurnsShortWayRateLimited: a course 170° away, the bug
// starts at the aircraft's heading and moves the short way at 3°/s.
func TestAutopilotTurnsShortWayRateLimited(t *testing.T) {
	fc := &fakeControls{}
	ap := NewAutopilot(fc)
	g := Guidance{CourseTrue: 190, To: Waypoint{Name: "X"}}
	p := Position{HeadingTrue: 20, TrackTrue: 20, GSKt: 100}
	t0 := time.Now()
	s, _ := ap.Update(g, p, systems.State{}, t0)
	near(t, "first bug: the heading", s.HeadingMag, 20, 1e-9)
	s, _ = ap.Update(g, p, systems.State{}, t0.Add(time.Second))
	near(t, "after 1 s", s.HeadingMag, 23, 1e-9)
	// A long gap allows at most maxDt's worth.
	s, _ = ap.Update(g, p, systems.State{}, t0.Add(time.Minute))
	near(t, "after a gap", s.HeadingMag, 29, 1e-9)
	if len(fc.values(systems.APHeadingSel)) != 3 {
		t.Errorf("bug sends %v", fc.values(systems.APHeadingSel))
	}
	// No altitude: none sent nor held.
	if len(fc.values(systems.APAltitudeSel)) != 0 || fc.sets(systems.APAltitudeHold) != 0 {
		t.Error("altitude set without one")
	}
}

func TestAutopilotQuietOnCourse(t *testing.T) {
	fc := &fakeControls{}
	ap := NewAutopilot(fc)
	g := Guidance{CourseTrue: 90}
	p := Position{HeadingTrue: 90, TrackTrue: 90, GSKt: 100}
	t0 := time.Now()
	for i := 0; i < 20; i++ {
		ap.Update(g, p, systems.State{}, t0.Add(time.Duration(i)*time.Second))
	}
	if n := len(fc.values(systems.APHeadingSel)); n != 1 {
		t.Errorf("on course the bug was sent %d times, want 1", n)
	}
}

func TestAutopilotEngagesByState(t *testing.T) {
	fc := &fakeControls{}
	ap := NewAutopilot(fc)
	g := Guidance{CourseTrue: 90, To: Waypoint{AltFt: 2000}}
	p := Position{HeadingTrue: 90, TrackTrue: 90, GSKt: 100}
	on := systems.State{AP: systems.AutopilotState{Has: true, Master: true, HeadingHold: true, AltitudeHold: true}}
	t0 := time.Now()
	ap.Update(g, p, on, t0)
	if fc.sets(systems.APMaster)+fc.sets(systems.APHeadingHold)+fc.sets(systems.APAltitudeHold) != 0 {
		t.Fatalf("engaged while engaged: %+v", fc.calls)
	}
	// The player switched heading hold off: on again.
	off := on
	off.AP.HeadingHold = false
	ap.Update(g, p, off, t0.Add(time.Second))
	if fc.sets(systems.APHeadingHold) != 1 || fc.sets(systems.APMaster) != 0 {
		t.Fatalf("re-engage: %+v", fc.calls)
	}
	fc.err = errors.New("boom")
	if _, err := ap.Update(Guidance{CourseTrue: 180}, p, on, t0.Add(2*time.Second)); err == nil {
		t.Error("error not returned")
	}
}

func TestTrackFor(t *testing.T) {
	for _, c := range []struct{ xtk, want float64 }{{0, 90}, {0.25, 75}, {0.5, 60}, {5, 60}, {-0.25, 105}, {-3, 120}} {
		near(t, "track", TrackFor(Guidance{CourseTrue: 90, XTKNM: c.xtk}, 0, 0), c.want, 1e-9)
	}
	near(t, "wrap", TrackFor(Guidance{CourseTrue: 10, XTKNM: 1}, 30, 1), 340, 1e-9)
}

func TestAssistsApplyToAutopilot(t *testing.T) {
	fc := &fakeControls{}
	ap := NewAutopilot(fc)
	LevelSimulation.Assists().ApplyToAutopilot(ap)
	g := Guidance{CourseTrue: 90, XTKNM: 2, To: Waypoint{AltFt: 3000}}
	p := Position{HeadingTrue: 0, TrackTrue: 0, GSKt: 100}
	t0 := time.Now()
	s, err := ap.Update(g, p, systems.State{}, t0)
	if err != nil || len(fc.calls) != 0 || s.Sent {
		t.Fatalf("simulation level steered: %+v %+v %v", s, fc.calls, err)
	}
	near(t, "track still given", s.TrackTrue, 60, 1e-9)
	LevelFun.Assists().ApplyToAutopilot(ap)
	if ap.Off || ap.MaxInterceptDeg != 45 {
		t.Fatalf("fun: %+v", ap)
	}
	s, _ = ap.Update(g, p, systems.State{}, t0.Add(time.Second))
	near(t, "fun intercept", s.TrackTrue, 45, 1e-9)
	near(t, "afresh from the heading", s.HeadingMag, 0, 1e-9)
	if fc.sets(systems.APMaster) != 1 || len(fc.values(systems.APHeadingSel)) != 1 {
		t.Fatalf("fun did not steer: %+v", fc.calls)
	}
}
