//go:build windows

package pilot

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/flight"
	"github.com/mrlm-net/simconnect/pkg/systems"
)

// gaSim is a crude light single: on the ground it accelerates with the
// throttle and pitches up with the elevator only from 50 kt, lifting off
// at 5° and 55 kt; by hand its vertical speed follows the pitch; on the
// autopilot it holds the vertical speed or the selected altitude and
// turns the shorter way to the heading bug at 3° a second.
type gaSim struct {
	in       Input
	dt       float64
	elev     float64
	throttle float64
	actions  []Action
	says     []string
	flaps    float64
	// elevBelowVR: the largest elevator sent on the ground below VR.
	elevBelowVR float64
	headings    []float64 // magnetic, each tick in the air
	// seenAGL: the height the engine was given at the last Update.
	seenAGL float64
}

var gaDetents = []string{"up", "10", "20", "full"}

func gaSysState() systems.State {
	return systems.State{Class: systems.ClassGA,
		Values:  map[string]float64{systems.FlapsIndex: 1, systems.FuelQty: 40},
		AP:      systems.AutopilotState{Has: true, PowerKnown: true, Powered: true},
		VSpeeds: systems.VSpeeds{VR: 55, VY: 74, ApproachFlapsUpMin: 65, ApproachFlapsUpMax: 75, VNO: 129, VFE: map[string]float64{"10": 110, "20": 85, "full": 85}}}
}

func newGASim() *gaSim {
	thr := airport.LatLon{Lat: 50, Lon: 14}
	s := &gaSim{dt: 0.2, flaps: 1}
	s.in = Input{Now: time.Unix(0, 0), State: gaSysState(),
		Air:    flight.Sample{Lat: thr.Lat, Lon: thr.Lon, AltFt: 1000, GroundFt: 1000, Heading: 90, OnGround: true, GearHandle: true},
		Plan:   Plan{CruiseFt: 3000, DestElevFt: 1000},
		ATC:    Clearance{Takeoff: true, AltitudeFt: 3000},
		Runway: Runway{Threshold: thr, Heading: 90, ElevFt: 1000, LengthM: 1500, WidthM: 30}}
	return s
}

func (s *gaSim) apply(a Action) {
	s.actions = append(s.actions, a)
	ap := &s.in.State.AP
	v := func() float64 { return *a.Value }
	switch a.Name {
	case systems.Elevator:
		s.elev = v()
		if s.in.Air.OnGround && s.in.Air.IAS < 55 {
			s.elevBelowVR = math.Max(s.elevBelowVR, s.elev)
		}
	case systems.Throttle:
		s.throttle = v()
	case systems.APMaster:
		ap.Master = *a.On
	case systems.APHeadingSel:
		ap.HeadingSel = v()
	case systems.APAltitudeSel:
		ap.AltitudeSel = v()
	case systems.APVSSel:
		ap.VSSel = v()
	case systems.APHeadingHold:
		ap.HeadingHold = *a.On
	case systems.APVSHold:
		ap.VSHold, ap.AltitudeHold = *a.On, false
	case systems.APAltitudeHold:
		ap.AltitudeHold, ap.VSHold = *a.On, false
	case systems.FlapsUp:
		s.flaps = math.Max(0, s.flaps-1)
	case systems.FlapsDown:
		s.flaps = math.Min(3, s.flaps+1)
	}
}

func (s *gaSim) step(e *Engine) Output {
	s.seenAGL = s.in.AGLFt()
	out := e.Update(s.in)
	for _, a := range out.Actions {
		s.apply(a)
	}
	for _, r := range out.Requests {
		for _, a := range r.Do {
			s.apply(a) // the pilot monitoring does what is asked
		}
	}
	s.says = append(s.says, out.Say...)
	in := &s.in
	dt := s.dt
	in.Now = in.Now.Add(time.Duration(dt * float64(time.Second)))
	air := &in.Air
	ap := in.State.AP
	switch {
	case air.OnGround:
		air.IAS += s.throttle / 100 * 4 * dt
		if air.IAS >= 50 {
			air.Pitch = math.Max(0, air.Pitch+clamp(s.elev/10, -3, 3)*dt)
		}
		if air.IAS >= 55 && air.Pitch >= 5 {
			air.OnGround = false
		}
	case ap.Master:
		switch {
		case ap.VSHold:
			air.VS = ap.VSSel
		case ap.AltitudeHold:
			air.VS = clamp((ap.AltitudeSel-air.AltFt)*2, -500, 500)
		}
		if ap.HeadingHold {
			mag := calc.TrueToMagnetic(air.Heading, in.MagVar)
			air.Heading = math.Mod(air.Heading+clamp(angleDiff(mag, ap.HeadingSel), -3*dt, 3*dt)+360, 360)
		}
		air.IAS += clamp((80-air.VS/100)-air.IAS, -1, 1) * dt
	default:
		air.Pitch += clamp(s.elev/10, -3, 3) * dt
		air.VS = (air.Pitch - 2) * 120
		air.IAS += clamp(74+(6-air.Pitch)*3-air.IAS, -1, 1) * dt
	}
	air.GS = air.IAS
	air.AltFt += air.VS / 60 * dt
	if air.AltFt < air.GroundFt {
		air.AltFt = air.GroundFt
	}
	lat, lon := calc.DisplaceByHeading(air.Lat, air.Lon, air.Heading, air.GS*0.5144*dt)
	air.Lat, air.Lon = lat, lon
	in.State.Values[systems.FlapsIndex] = s.flaps
	if !air.OnGround {
		s.headings = append(s.headings, calc.TrueToMagnetic(air.Heading, in.MagVar))
	}
	return out
}

func (s *gaSim) run(e *Engine, seconds float64, until func(Output) bool) (Output, bool) {
	var out Output
	for range int(seconds / s.dt) {
		if out = s.step(e); until(out) {
			return out, true
		}
	}
	return out, false
}

func hasAction(as []Action, name string) bool {
	return slices.ContainsFunc(as, func(a Action) bool { return a.Name == name })
}

// TestGAFlight: a light aircraft flown from the take-off roll to the
// hand-back: full throttle and the centreline kept by the runway keeper,
// the elevator neutral until VR, the climb by hand to the engage height,
// then on the autopilot in heading and vertical speed to the cleared
// altitude and altitude hold; orders turn it left the long way round and
// climb it; on the approach the controls go back at the hand-back height
// with the reason. No TOGA, autothrust or gear anywhere.
func TestGAFlight(t *testing.T) {
	s := newGASim()
	e := New(Config{HandFly: true}, gaDetents)
	first := s.step(e)
	if e.Phase() != PhaseRoll || !slices.Contains(first.Say, "Takeoff") {
		t.Fatalf("phase %v, said %v", e.Phase(), first.Say)
	}
	for i, want := range []string{systems.Elevator, systems.Aileron, systems.Rudder} {
		if a := first.Actions[i]; a.Name != want || *a.Value != 0 {
			t.Errorf("take-over action %d: %v, want %s centred", i, a, want)
		}
	}
	if _, ok := s.run(e, 600, func(Output) bool { return e.Phase() == PhaseClimb }); !ok {
		t.Fatalf("no autopilot: phase %v at %.0f ft AGL, %.0f kt", e.Phase(), s.in.AGLFt(), s.in.Air.IAS)
	}
	if s.elevBelowVR > 0 {
		t.Errorf("elevator %v on the ground below VR", s.elevBelowVR)
	}
	if !slices.Contains(s.says, "Autopilot on") || !s.in.State.AP.Master || s.in.AGLFt() < 1000 {
		t.Errorf("hand-off at %.0f ft AGL: said %v, AP %v", s.in.AGLFt(), s.says, s.in.State.AP.Master)
	}
	if !slices.ContainsFunc(s.actions, func(a Action) bool { return a.Name == systems.Throttle && *a.Value == 100 }) {
		t.Error("no full throttle on the take-off")
	}
	if _, ok := s.run(e, 600, func(Output) bool { return e.Phase() == PhaseCruise }); !ok {
		t.Fatalf("no cruise: phase %v at %.0f ft", e.Phase(), s.in.Air.AltFt)
	}
	ap := s.in.State.AP
	if !ap.HeadingHold || !ap.AltitudeHold || ap.AltitudeSel != 3000 || math.Abs(s.in.Air.AltFt-3000) > 150 {
		t.Errorf("cruise: %+v at %.0f ft", ap, s.in.Air.AltFt)
	}
	if s.flaps != 0 {
		t.Errorf("flaps %v after the climb", s.flaps)
	}
	// Turn left heading 180 from about 090: the long way round.
	if err := e.Order(Order{Intent: OrderHeading, Heading: 180, Turn: TurnLeft}); err != nil {
		t.Fatal(err)
	}
	s.headings = nil
	s.run(e, 200, func(Output) bool { return false })
	if hd := s.in.State.AP.HeadingSel; hd != 180 || math.Abs(angleDiff(s.headings[len(s.headings)-1], 180)) > 3 {
		t.Errorf("heading bug %v, heading %v", hd, s.headings[len(s.headings)-1])
	}
	if !slices.ContainsFunc(s.headings, func(h float64) bool { return math.Abs(angleDiff(h, 315)) < 5 }) {
		t.Error("turned right: never through 315")
	}
	// Climb to FL 45, then level off on the way.
	if err := e.Order(Order{Intent: OrderAltitude, FL: 45, Vertical: VerticalClimb}); err != nil {
		t.Fatal(err)
	}
	s.run(e, 30, func(Output) bool { return false })
	if e.Phase() != PhaseClimb || !s.in.State.AP.VSHold || s.in.State.AP.VSSel != 500 || s.in.State.AP.AltitudeSel != 4500 {
		t.Errorf("climb order: phase %v, %+v", e.Phase(), s.in.State.AP)
	}
	if err := e.Order(Order{Intent: OrderLevelOff}); err != nil {
		t.Fatal(err)
	}
	s.step(e)
	if sel := s.in.State.AP.AltitudeSel; sel <= 3000 || sel >= 4500 {
		t.Errorf("level off: selected %v", sel)
	}
	// Cleared for the approach: down to the hand-back height.
	s.in.ATC.Approach = true
	out, ok := s.run(e, 900, func(o Output) bool { return o.Handback })
	if !ok || out.HandbackReason != ReasonGALanding || e.Phase() != PhaseHandback || s.in.State.AP.Master {
		t.Fatalf("handback %v %q, phase %v at %.0f ft AGL, AP %v", ok, out.HandbackReason, e.Phase(), s.in.AGLFt(), s.in.State.AP.Master)
	}
	if agl := s.seenAGL; agl > 1000 || agl < 900 {
		t.Errorf("handed back at %.0f ft AGL", agl)
	}
	for _, never := range []string{systems.TOGA, systems.ATHR, systems.GearDown, systems.APFLC, systems.APSpeedSel} {
		if hasAction(s.actions, never) {
			t.Errorf("%s sent in a light aircraft", never)
		}
	}
	t.Logf("said: %s", strings.Join(s.says, " | "))
}

// TestGANoAutopilotPower: a light aircraft whose autopilot has no power
// is not taken over in the air (Refused, ReasonAPUnpowered); flown off by
// hand, the controls go back at the engage height instead of engaging it.
func TestGANoAutopilotPower(t *testing.T) {
	s := newGASim()
	s.in.State.AP.Powered = false
	s.in.Air = flight.Sample{AltFt: 4000, GroundFt: 1000, IAS: 100, Heading: 90}
	e := New(Config{}, gaDetents)
	out := s.step(e)
	var re *RefusedError
	if !errors.As(out.Refused, &re) || re.Reason != ReasonAPUnpowered || !errors.Is(out.Refused, ErrRefused) || s.in.State.AP.Master || e.Phase() != PhaseTakeoff {
		t.Fatalf("refused %v, AP %v, phase %v", out.Refused, s.in.State.AP.Master, e.Phase())
	}
	s = newGASim()
	s.in.State.AP.Powered = false
	e = New(Config{HandFly: true}, gaDetents)
	out, ok := s.run(e, 600, func(o Output) bool { return o.Handback })
	if !ok || out.HandbackReason != ReasonAPUnpowered || s.in.State.AP.Master {
		t.Fatalf("handback %v %q at %.0f ft AGL, AP %v", ok, out.HandbackReason, s.in.AGLFt(), s.in.State.AP.Master)
	}
}

// TestTakeOverPrep: every class centres the flight controls when taking
// over (an airliner in cruise here), and none takes over with no fuel on
// board: refused (ReasonNoFuel), nothing sent, tried again once fuel is
// read; a profile that does not read the fuel is not refused.
func TestTakeOverPrep(t *testing.T) {
	s := newSim(true)
	s.in.Air.AltFt, s.in.Air.VS, s.in.Air.IAS, s.in.Air.GearHandle = 35000, 0, 280, false
	s.in.ATC.AltitudeFt = 35000
	s.in.State.Values[systems.FuelQty] = 0
	e := New(Config{}, nil)
	out := s.step(e)
	var re *RefusedError
	if !errors.As(out.Refused, &re) || re.Reason != ReasonNoFuel || len(out.Actions) != 0 || len(out.Say) != 0 || e.Phase() != PhaseTakeoff {
		t.Fatalf("no fuel: refused %v, actions %v, said %v, phase %v", out.Refused, out.Actions, out.Say, e.Phase())
	}
	s.in.State.Values[systems.FuelQty] = 5000
	out = s.step(e)
	if out.Refused != nil || e.Phase() != PhaseCruise || !slices.Contains(out.Say, "I have control") {
		t.Fatalf("with fuel: refused %v, phase %v, said %v", out.Refused, e.Phase(), out.Say)
	}
	for i, want := range []string{systems.Elevator, systems.Aileron, systems.Rudder} {
		if a := out.Actions[i]; a.Name != want || *a.Value != 0 {
			t.Errorf("take-over action %d: %v, want %s centred", i, a, want)
		}
	}
	if err := Ready(systems.State{Values: map[string]float64{}}); err != nil {
		t.Errorf("fuel not read: %v", err)
	}
	if err := Ready(systems.State{Values: map[string]float64{systems.FuelQty: 0}}); !errors.Is(err, ErrRefused) {
		t.Errorf("empty: %v", err)
	}
	// Hand flying: the roll does not start with no fuel.
	h := newGASim()
	h.in.State.Values[systems.FuelQty] = 0
	e = New(Config{HandFly: true}, gaDetents)
	if out := h.step(e); !errors.As(out.Refused, &re) || re.Reason != ReasonNoFuel || e.Phase() == PhaseRoll {
		t.Errorf("GA roll with no fuel: %v, phase %v", out.Refused, e.Phase())
	}
}

// TestClassOverride: Config.Class flies a light aircraft as an airliner
// (autothrust armed at the take-over) and an aircraft of no class as a
// light one (no autothrust, vertical speed or altitude hold).
func TestClassOverride(t *testing.T) {
	s := newGASim()
	s.in.Air = flight.Sample{AltFt: 4000, GroundFt: 1000, IAS: 100, Heading: 90}
	s.in.ATC = Clearance{AltitudeFt: 4000}
	e := New(Config{Class: systems.ClassAirliner}, gaDetents)
	if out := s.step(e); !hasAction(out.Actions, systems.ATHR) {
		t.Errorf("as an airliner: %v", out.Actions)
	}
	s = newGASim()
	s.in.State.Class = ""
	s.in.Air = flight.Sample{AltFt: 4000, GroundFt: 1000, IAS: 100, Heading: 90}
	s.in.ATC = Clearance{AltitudeFt: 4000}
	e = New(Config{Class: systems.ClassGA}, gaDetents)
	out := s.step(e)
	if hasAction(out.Actions, systems.ATHR) || !hasAction(out.Actions, systems.APAltitudeHold) || e.Phase() != PhaseCruise {
		t.Errorf("as a light aircraft: phase %v, %v", e.Phase(), out.Actions)
	}
}

// TestOrders: bad orders are refused; an ATC heading or altitude that
// changes ends the order; an airliner flies an ordered heading as its
// clearance; the autopilot ordered off hands back (ReasonAPOff) and on
// takes the controls again.
func TestOrders(t *testing.T) {
	e := New(Config{}, nil)
	for _, o := range []Order{
		{Intent: OrderHeading}, {Intent: OrderHeading, Heading: 400}, {Intent: OrderHeading, Heading: 90, Turn: "up"},
		{Intent: OrderAltitude}, {Intent: OrderAltitude, AltitudeFt: 5000, Vertical: "sideways"}, {Intent: "dance"},
	} {
		if err := e.Order(o); !errors.Is(err, ErrBadOrder) {
			t.Errorf("%+v: %v", o, err)
		}
	}
	s := newSim(true)
	s.in.Air.AltFt, s.in.Air.VS, s.in.Air.IAS, s.in.Air.GearHandle, s.in.Air.Heading = 35000, 0, 280, false, 90
	s.in.ATC.AltitudeFt = 35000
	s.flaps = 0
	s.in.State.Values[systems.FlapsIndex] = 0
	s.step(e)
	if err := e.Order(Order{Intent: OrderAltitude, AltitudeFt: 40000, Vertical: VerticalDescend}); !errors.Is(err, ErrBadOrder) {
		t.Errorf("descend to above: %v", err)
	}
	if err := e.Order(Order{Intent: OrderHeading, Heading: 120}); err != nil {
		t.Fatal(err)
	}
	s.step(e)
	if s.in.State.AP.HeadingSel != 120 || !slices.Contains(s.actions, "apHeadingHold=true") {
		t.Errorf("airliner heading order: bug %v, actions %v", s.in.State.AP.HeadingSel, s.actions)
	}
	s.in.ATC.HeadingDeg = 200 // ATC's new heading ends the order
	s.step(e)
	if s.in.State.AP.HeadingSel != 200 {
		t.Errorf("after ATC's heading: bug %v", s.in.State.AP.HeadingSel)
	}
	if err := e.Order(Order{Intent: OrderAPOff}); err != nil {
		t.Fatal(err)
	}
	out := s.step(e)
	if !out.Handback || out.HandbackReason != ReasonAPOff || s.in.State.AP.Master || e.Phase() != PhaseHandback {
		t.Fatalf("AP off: %+v, phase %v", out, e.Phase())
	}
	if out := s.step(e); len(out.Actions) != 0 {
		t.Errorf("handed back, still acting: %v", out.Actions)
	}
	_ = e.Order(Order{Intent: OrderAPOn})
	out = s.step(e)
	if e.Phase() != PhaseCruise || !s.in.State.AP.Master || !slices.Contains(out.Say, "I have control") {
		t.Errorf("AP on: phase %v, AP %v, said %v", e.Phase(), s.in.State.AP.Master, out.Say)
	}
}

// TestOrderIntentStrings: the intents are the crew speech grammar's
// strings (its Result.Intent, Turn and Vertical), so an app converts them
// as they are.
func TestOrderIntentStrings(t *testing.T) {
	want := map[string]string{
		string(OrderHeading): "heading", string(OrderAltitude): "altitude", string(OrderLevelOff): "level_off",
		string(OrderAPOn): "autopilot_on", string(OrderAPOff): "autopilot_off",
		string(TurnLeft): "left", string(TurnRight): "right",
		string(VerticalClimb): "climb", string(VerticalDescend): "descend",
	}
	for got, w := range want {
		if got != w {
			t.Errorf("%q, want %q", got, w)
		}
	}
}
