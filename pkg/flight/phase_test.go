package flight

import (
	"math"
	"math/rand"
	"slices"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
)

// The test field: runway 09/27, 1500 by 30 m, elevation 1000 ft, the 09
// threshold at phThr; x metres east and y north of it.
var phThr = airport.LatLon{Lat: 49.5, Lon: 15.5}

const phElev = 1000.0

func phAt(x, y float64) airport.LatLon {
	lat, lon := calc.DisplaceByHeading(phThr.Lat, phThr.Lon, 90, x)
	lat, lon = calc.DisplaceByHeading(lat, lon, 0, y)
	return airport.LatLon{Lat: lat, Lon: lon}
}

func phRunways() []airport.Runway {
	return []airport.Runway{{Center: phAt(750, 0), Heading: 90, Length: 1500, Width: 30,
		Primary:   airport.RunwayEnd{Name: "09", Heading: 90, Threshold: phAt(0, 0)},
		Secondary: airport.RunwayEnd{Name: "27", Heading: 270, Threshold: phAt(1500, 0)}}}
}

// phGen flies a synthetic aircraft: a heading, ground speed and vertical
// speed, turning at rate degrees a second (bank from the turn), at 5 Hz.
type phGen struct {
	t, x, y, hdg, gs, accel, rate, vs, agl, thr float64
	ground, brake                               bool
	out                                         []Sample
}

const phDt = 0.2

func (g *phGen) step() {
	g.t += phDt
	g.gs = math.Max(0, g.gs+g.accel*phDt)
	g.hdg = math.Mod(g.hdg+g.rate*phDt+360, 360)
	v := g.gs * 0.5144
	h := g.hdg * math.Pi / 180
	g.x += v * math.Sin(h) * phDt
	g.y += v * math.Cos(h) * phDt
	vs, bank := 0.0, 0.0
	if !g.ground {
		g.agl += g.vs / 60 * phDt
		vs = g.vs
		bank = math.Atan(v*g.rate*math.Pi/180/9.81) * 180 / math.Pi
	}
	p := phAt(g.x, g.y)
	s := Sample{T: g.t, Lat: p.Lat, Lon: p.Lon, AltFt: phElev + g.agl, GroundFt: phElev, Heading: g.hdg,
		Bank: bank, IAS: g.gs, GS: g.gs, VS: vs, OnGround: g.ground, ParkingBrake: g.brake, EngineCount: 1}
	s.Throttle[0] = g.thr
	g.out = append(g.out, s)
}

func (g *phGen) run(secs float64) {
	for n := int(secs/phDt + 0.5); n > 0; n-- {
		g.step()
	}
}

func (g *phGen) until(done func() bool) {
	for i := 0; !done() && i < 100000; i++ {
		g.step()
	}
}

func (g *phGen) turn(deg, rate float64) {
	g.rate = math.Copysign(rate, deg)
	g.run(math.Abs(deg) / rate)
	g.rate = 0
}

// phCircuit flies from a stand south of runway 09 to a line-up, a
// take-off, a climb with a left turn back to a downwind, S-turns at
// cruise, a descent into the approach, the final turn, a final to 09, the
// landing roll, a vacate to the south and parking. stopAGL > 0 ends it on
// the final at that height.
func phCircuit(stopAGL float64) *phGen {
	g := &phGen{x: 100, y: -150, brake: true, ground: true}
	g.run(20) // parked
	g.brake, g.thr, g.accel = false, 20, 2
	g.until(func() bool { return g.gs >= 10 })
	g.gs, g.accel = 10, 0
	r := 10 * 0.5144 / (15 * math.Pi / 180)
	g.until(func() bool { return g.y >= -r })
	g.turn(90, 15) // onto the runway, aligned
	g.accel = -3
	g.until(func() bool { return g.gs == 0 })
	g.accel = 0
	g.run(10) // lined up
	g.thr, g.accel = 100, 4
	g.until(func() bool { return g.gs >= 55 })
	g.ground, g.vs, g.accel = false, 800, 1
	g.until(func() bool { return g.gs >= 80 })
	g.gs, g.accel = 80, 0
	g.run(160)
	g.turn(-180, 3) // climbing, back to a downwind
	g.until(func() bool { return g.agl >= 3500 })
	g.vs, g.thr = 0, 65
	g.run(40)
	g.turn(30, 3)
	g.turn(-30, 3)
	g.run(30)
	g.turn(-30, 3)
	g.turn(30, 3)
	g.run(20)
	g.vs, g.thr = -800, 30
	g.until(func() bool { return g.agl <= 1500 })
	g.vs = 0 // level on the approach
	g.until(func() bool { return g.x <= -5556 })
	g.vs = -400
	g.turn(-180, 3) // onto the final
	v := g.gs * 0.5144
	g.vs = -g.agl / ((150 - g.x) / v) * 60
	if stopAGL > 0 {
		g.until(func() bool { return g.agl <= stopAGL })
		return g
	}
	g.until(func() bool { return g.agl <= 0 })
	g.ground, g.agl, g.vs, g.accel, g.thr = true, 0, 0, -3, 0
	g.until(func() bool { return g.gs <= 10 })
	g.gs, g.accel, g.thr = 10, 0, 20
	g.turn(90, 15) // vacate to the south
	g.run(15)
	g.accel, g.thr = -2, 0
	g.until(func() bool { return g.gs == 0 })
	g.accel, g.brake = 0, true
	g.run(10)
	return g
}

func phPhases(t *testing.T, tr *PhaseTracker, ss []Sample) []Phase {
	t.Helper()
	var got []Phase
	for _, s := range ss {
		if p, changed := tr.Update(s); changed {
			got = append(got, p)
		}
	}
	return got
}

var phCircuitWant = []Phase{PhaseParked, PhaseTaxi, PhaseLineup, PhaseTakeoffRoll, PhaseClimb, PhaseTurnLeft, PhaseClimb,
	PhaseCruise, PhaseTurnRight, PhaseTurnLeft, PhaseCruise, PhaseTurnLeft, PhaseTurnRight, PhaseCruise,
	PhaseDescent, PhaseApproach, PhaseTurnLeft, PhaseFinal, PhaseLandingRoll, PhaseTaxi, PhaseParked}

// TestPhaseTrackerCircuit: a whole flight with the runway known reads
// phase by phase, each once, and Listen hears every change.
func TestPhaseTrackerCircuit(t *testing.T) {
	g := phCircuit(0)
	tr := NewPhaseTracker(PhaseConfig{}, phRunways())
	var heard []Phase
	tr.Listen(func(c PhaseChange) { heard = append(heard, c.To) })
	got := phPhases(t, tr, g.out)
	if !slices.Equal(got, phCircuitWant) {
		t.Errorf("phases\n got %v\nwant %v", got, phCircuitWant)
	}
	if !slices.Equal(heard, got) {
		t.Errorf("listened %v", heard)
	}
	if tr.Base() != PhaseParked {
		t.Errorf("base %q", tr.Base())
	}
}

// TestPhaseTrackerWhere: on the runway aligned with 09 at the line-up,
// on final to 09 in the air.
func TestPhaseTrackerWhere(t *testing.T) {
	tr := NewPhaseTracker(PhaseConfig{}, phRunways())
	p := phAt(120, 2)
	tr.Update(Sample{T: 1, Lat: p.Lat, Lon: p.Lon, AltFt: phElev, GroundFt: phElev, Heading: 92, OnGround: true})
	if w := tr.Where(); w.OnRunway != "09/27" || w.AlignedEnd != "09" || w.FinalEnd != "" {
		t.Errorf("lined up: %+v", w)
	}
	p = phAt(-3000, 60)
	tr.Update(Sample{T: 2, Lat: p.Lat, Lon: p.Lon, AltFt: phElev + 600, GroundFt: phElev, Heading: 88, VS: -500})
	if w := tr.Where(); w.OnRunway != "" || w.FinalEnd != "09" || math.Abs(w.NearestM-3000) > 20 {
		t.Errorf("on final: %+v", w)
	}
	p = phAt(-3000, 900)
	tr.Update(Sample{T: 3, Lat: p.Lat, Lon: p.Lon, AltFt: phElev + 600, GroundFt: phElev, Heading: 88, VS: -500})
	if w := tr.Where(); w.FinalEnd != "" {
		t.Errorf("900 m off the centreline: %+v", w)
	}
}

// TestPhaseTrackerGoAround: power and a climb on the final at 400 ft is
// a go-around, then the climb once 1000 ft higher; the same climb with
// the throttle back is none.
func TestPhaseTrackerGoAround(t *testing.T) {
	for _, thr := range []float64{100, 30} {
		g := phCircuit(400)
		g.thr, g.vs = thr, 700
		g.run(120)
		got := phPhases(t, NewPhaseTracker(PhaseConfig{}, phRunways()), g.out)
		i := slices.Index(got, PhaseFinal)
		if i < 0 {
			t.Fatalf("throttle %v: no final in %v", thr, got)
		}
		tail := got[i:]
		want := []Phase{PhaseFinal, PhaseGoAround, PhaseClimb}
		if thr < 75 {
			want = []Phase{PhaseFinal, PhaseClimb}
		}
		if !slices.Equal(tail, want) {
			t.Errorf("throttle %v: after the final %v, want %v", thr, tail, want)
		}
	}
}

// TestPhaseTrackerNoise: the circuit with noisy vertical speed, bank,
// heading and ground speed reads the same phases, none twice in a row
// (no flicker).
func TestPhaseTrackerNoise(t *testing.T) {
	g := phCircuit(0)
	rnd := rand.New(rand.NewSource(7))
	noisy := make([]Sample, len(g.out))
	for i, s := range g.out {
		u := func(a float64) float64 { return (rnd.Float64()*2 - 1) * a }
		s.VS += u(400)
		s.Bank += u(6)
		s.Heading = math.Mod(s.Heading+u(2)+360, 360)
		s.GS = math.Max(0, s.GS+u(0.4))
		noisy[i] = s
	}
	got := phPhases(t, NewPhaseTracker(PhaseConfig{}, phRunways()), noisy)
	if !slices.Equal(got, phCircuitWant) {
		t.Errorf("noisy phases\n got %v\nwant %v", got, phCircuitWant)
	}
	// With no dwell and no smoothing the same samples flicker: the test
	// has teeth.
	raw := phPhases(t, NewPhaseTracker(PhaseConfig{DwellS: 1e-9, TurnDwellS: 1e-9, GroundDwellS: 1e-9, SmoothS: 1e-9}, phRunways()), noisy)
	if len(raw) <= len(phCircuitWant)+5 {
		t.Errorf("undamped: %d changes, expected flicker", len(raw))
	}
}

// TestPhaseTrackerNoRunways: the circuit without runways: no line-up, the
// final by height (approach after the final turn first).
func TestPhaseTrackerNoRunways(t *testing.T) {
	g := phCircuit(0)
	got := phPhases(t, NewPhaseTracker(PhaseConfig{}, nil), g.out)
	want := []Phase{PhaseParked, PhaseTaxi, PhaseTakeoffRoll, PhaseClimb, PhaseTurnLeft, PhaseClimb,
		PhaseCruise, PhaseTurnRight, PhaseTurnLeft, PhaseCruise, PhaseTurnLeft, PhaseTurnRight, PhaseCruise,
		PhaseDescent, PhaseApproach, PhaseTurnLeft, PhaseApproach, PhaseFinal, PhaseLandingRoll, PhaseTaxi, PhaseParked}
	if !slices.Equal(got, want) {
		t.Errorf("phases\n got %v\nwant %v", got, want)
	}
}

// TestPhasePilotName: the phases as pkg/pilot (and checklist Set.Due)
// names them.
func TestPhasePilotName(t *testing.T) {
	for p, want := range map[Phase]string{PhaseParked: "ground", PhaseLineup: "ground", PhaseTakeoffRoll: "roll",
		PhaseClimb: "climb", PhaseApproach: "approach", PhaseFinal: "landing", PhaseLandingRoll: "landing",
		PhaseGoAround: "go-around", PhaseTurnLeft: ""} {
		if got := p.PilotName(); got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
}
