package traffic

import (
	"math"
	"testing"
	"time"
)

// A light aircraft never gets a pushback (CAP 413 4.11-4.12). Live, LOWI:
// OKLUX, a C172 on GA stand 14 facing 088 with its taxilane behind, asked
// "request pushback and start up" and was pushed round on the spot to
// face west. Now its first call is for taxi, no push or start-up; cleared,
// it moves off forward and turns round under its own power on a small,
// smooth turn: no frame jump, no pivot, the turn within the profile.
func TestLightAircraftTaxisOutLOWI(t *testing.T) {
	g := lowiGraph(t)
	st, err := g.Layout.ParkingIndex("14")
	if err != nil {
		t.Fatal(err)
	}
	stand := g.Layout.Parking[st]
	ec := &eventClient{}
	inj := NewInjector(ec)
	ctl := NewTaxiController(NewFleet(ec), TaxiWithInjector(inj))
	req := TaxiRequest{Graph: g, Parking: st, Runway: "26", Model: "Asobo PassiveAircraft C172", Tail: "OKLUX",
		PowerOut: true, HoldForClearances: true, RollingTakeoffChance: -1}
	if err := ctl.Start(req); err != nil {
		t.Fatal(err)
	}
	if !ctl.FacesOut() {
		t.Fatal("C172 on LOWI 14 not planned out under its own power: it would be pushed")
	}
	now := time.Now()
	ctl.now = func() time.Time { return now }
	ctl.Handle(assignedMsg(DefaultTaxiRequestBase+reqOffSpawn, 77))
	inj.Handle(groundMsg(DefaultInjectRequestBase+1, 77, 1900, 3))
	const dt = 1.0 / 60
	frame := func() {
		now = now.Add(time.Second / 60)
		ctl.Handle(positionMsg(DefaultTaxiRequestBase+reqOffMonitor, 77, stand.Position, stand.Heading, 0, true))
	}
	for i := 0; i < 60*60*15 && ctl.last.Request == ""; i++ {
		frame()
	}
	if ctl.last.Request != "taxi" || ctl.State() != TaxiAwaitingPushback {
		t.Fatalf("first call %q in %v, want a taxi request on the stand", ctl.last.Request, ctl.State())
	}
	ctl.ClearToTaxi()
	prof := ctl.profile()
	// Its tightest: the nose gear about a centre a half track beyond the
	// inner main wheel; the reference point, behind the nose gear, turns a
	// little inside that.
	gear := turnGearFor(req.Model)
	minR := 0.75 * math.Hypot(gear.wheelbase, 2*gear.halfTrack)
	start := NoseGear(StandPointSide(stand, ctl.req.NoseOffset, ctl.req.StandSide), stand.Heading, prof)
	var states []TaxiState
	var prevH, travelled, turned float64
	prevAt := start
	first, forward, moving := true, false, false
	for i := 0; i < 60*60*5 && travelled < 80; i++ {
		frame()
		s := ctl.State()
		if len(states) == 0 || states[len(states)-1] != s {
			states = append(states, s)
		}
		if s == TaxiPushback {
			t.Fatalf("pushed back: %v", states)
		}
		if s != TaxiTaxiing || ctl.mover == nil {
			continue
		}
		p := ctl.mover.Pose()
		if first {
			prevAt, prevH, first = p.Position, p.Heading, false
			continue
		}
		step := localDist(prevAt, p.Position)
		dh := math.Abs(headingDiff(prevH, p.Heading))
		// No frame jump: at most the cruise speed's step, with a margin,
		// and no heading jump.
		if maxStep := prof.CruiseKts * knot * dt * 1.5; step > maxStep+0.01 {
			t.Fatalf("frame jump %.2f m at %.1f m (max %.2f)", step, travelled, maxStep)
		}
		if dh > 1 {
			t.Fatalf("heading jump %.1f° in a frame at %.1f m", dh, travelled)
		}
		// No pivot: the heading changes only as it rolls.
		if dh > 0.05 && step < 1e-4 {
			t.Fatalf("turned %.2f° standing still at %.1f m: a pivot", dh, travelled)
		}
		if step > 1e-3 && dh > 0.01 {
			if r := step / (dh * math.Pi / 180); r < minR {
				t.Fatalf("turn radius %.2f m at %.1f m: tighter than %.2f", r, travelled, minR)
			}
			// The turn within the profile: v·ω no more than its lateral
			// acceleration allows, with a margin for the path's smoothing.
			v, w := step/dt, dh*math.Pi/180/dt
			if v*w > prof.LateralAccel*1.5 {
				t.Fatalf("turning %.1f m/s at %.1f°/s at %.1f m: %.2f m/s² over the profile's %.1f", v, w*180/math.Pi, travelled, v*w, prof.LateralAccel)
			}
		}
		if nose := NoseGear(p.Position, p.Heading, prof); !moving && localDist(start, nose) > 0.5 {
			moving = true
			forward = alongHeading(start, stand.Heading, nose) > 0
		}
		travelled += step
		turned = math.Max(turned, math.Abs(headingDiff(stand.Heading, p.Heading)))
		prevAt, prevH = p.Position, p.Heading
	}
	t.Logf("states %v, travelled %.0f m, turned %.0f°", states, travelled, turned)
	if !forward {
		t.Error("did not move forward off the stand first")
	}
	if turned < 150 {
		t.Errorf("turned %.0f° in %.0f m: not round towards the taxilane behind the stand", turned, travelled)
	}
}

// An airliner keeps its pushback: an A320 with PowerOut set (as the World
// never sets it for one) on the same stand is not given the light turn.
func TestLightTurnOnlyForLight(t *testing.T) {
	g := lowiGraph(t)
	st, err := g.Layout.ParkingIndex("14")
	if err != nil {
		t.Fatal(err)
	}
	ec := &eventClient{}
	ctl := NewTaxiController(NewFleet(ec), TaxiWithInjector(NewInjector(ec)))
	if err := ctl.Start(TaxiRequest{Graph: g, Parking: st, Runway: "26", Model: "FSLTL A320 Air France", Tail: "AFR1",
		PowerOut: true, HoldForClearances: true, RollingTakeoffChance: -1}); err != nil {
		t.Fatal(err)
	}
	if ctl.FacesOut() {
		t.Error("A320 on LOWI 14 planned out under its own power")
	}
}
