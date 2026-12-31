//go:build windows

package pilot

import (
	"math"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/flight"
)

// LKJI 10 (live 2026-12-31): the runway data's centreline lies 28.7 m right
// of the painted strip the aircraft is lined up on; the data's runway is
// 157 m wide (the grass strip). The take-off roll keeps the line it starts
// on instead of swerving onto the data's line.

// TestGARollKeepsStartLine: a light aircraft lined up 28.7 m left of the
// data's centreline steers its roll (vfr.RunwayKeeper) along its own line:
// the keeper's centreline runs through where it lined up. (The GA test sim
// does not steer with the rudder on the ground, so the keeper's line is
// what is checked.)
func TestGARollKeepsStartLine(t *testing.T) {
	s := newGASim()
	s.in.Runway.WidthM = 157
	lat, lon := calc.DisplaceByHeading(s.in.Air.Lat, s.in.Air.Lon, 0, 28.7) // runway heading 90: north is left
	s.in.Air.Lat, s.in.Air.Lon = lat, lon
	e := New(Config{HandFly: true}, gaDetents)
	for i := 0; i < 5 && e.ga.keeper == nil; i++ {
		s.step(e)
	}
	if e.ga.keeper == nil {
		t.Fatalf("no runway keeper: phase %v", e.Phase())
	}
	if _, right := e.ga.keeper.Runway.Offsets(lat, lon); math.Abs(right) > 0.5 {
		t.Errorf("keeper's line %.1f m from where it lined up (the data's line is 28.7 m right)", right)
	}
	for i := 0; i < 600 && s.in.Air.OnGround; i++ {
		s.step(e)
	}
	if s.in.Air.OnGround {
		t.Fatal("never airborne")
	}
}

// TestHandRollKeepsStartLine: the same for an airliner's hand-flown roll.
func TestHandRollKeepsStartLine(t *testing.T) {
	saved := rwy
	defer func() { rwy = saved }()
	rwy.WidthM = 157
	p := newPlane()
	p.at(0, -28.7)
	p.in.ATC = Clearance{Takeoff: true, AltitudeFt: 5000}
	e := New(Config{HandFly: true}, []string{"zero", "one", "two", "three", "full"})
	worst := 0.0
	h := rwy.Heading * math.Pi / 180
	for i := 0; i < 20*120 && p.in.Air.OnGround; i++ {
		p.step(e)
		right := p.x*math.Cos(h) - p.y*math.Sin(h)
		worst = math.Max(worst, math.Abs(right+28.7))
	}
	if p.in.Air.OnGround {
		t.Fatal("never airborne")
	}
	if worst > 3 {
		t.Errorf("off its own line up to %.1f m on the roll (the data's line is 28.7 m right)", worst)
	}
}

// TestRollLineOffRunway: a start further off than the runway's half width
// keeps the runway's own centreline.
func TestRollLineOffRunway(t *testing.T) {
	r := Runway{Threshold: airport.LatLon{Lat: 50, Lon: 14}, Heading: 90, LengthM: 1500, WidthM: 30}
	lat, lon := calc.DisplaceByHeading(50, 14, 0, 40)
	var h hand
	got := h.rollLine(r, Input{Air: flight.Sample{Lat: lat, Lon: lon}})
	if got.Threshold != r.Threshold {
		t.Errorf("40 m off a 30 m runway: line moved to %+v", got.Threshold)
	}
	var h2 hand
	lat, lon = calc.DisplaceByHeading(50, 14, 180, 10)
	got = h2.rollLine(r, Input{Air: flight.Sample{Lat: lat, Lon: lon}})
	if right, _ := got.track(airport.LatLon{Lat: lat, Lon: lon}); math.Abs(right) > 0.1 {
		t.Errorf("10 m right on a 30 m runway: %.2f m off the roll's line", right)
	}
}
