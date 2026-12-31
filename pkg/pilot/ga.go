//go:build windows

package pilot

import (
	"math"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/systems"
	"github.com/mrlm-net/simconnect/pkg/vfr"
)

// Light aircraft flying (ClassGA, the stock C172 G1000 first): no TOGA,
// FLEX, thrust detents or MCDU. With HandFly the take-off is flown by
// hand: full throttle, the centreline by vfr.RunwayKeeper's rudder and
// into-wind aileron, the nose wheel lifted at VR, the climb at VY by pitch
// to the engage height; then the autopilot in heading and altitude hold,
// vertical speed to a new altitude, flies the climb, the cruise, the
// descent and the approach, the throttle set by phase. The first release
// lands no light aircraft: on the approach at Config.HandbackAGLFt the
// controls go back to the pilot (ReasonGALanding).

// GA defaults: estimates, not from a read source (the speeds are the
// profile's, from the type's handbook: systems.VSpeeds).
const (
	gaRotatePitch    = 8.0  // the pitch the rotation aims at, degrees (estimate)
	gaClimbPitch     = 8.0  // the climb's pitch before the VY correction (estimate)
	gaClimbFPM       = 500  // the autopilot's climb (estimate)
	gaDescentFPM     = 500  // and descent (estimate)
	gaCruiseThrottle = 75   // percent (estimate; the C172S handbook: 2100–2700 RPM, at most 75 % power)
	gaDescentThrot   = 40   // percent (estimate)
	gaRunwayWidthM   = 30.0 // a runway's width when Runway.WidthM is 0 (estimate)
	gaRollBackM      = 200  // the keeper's runway starts this far before the threshold: a roll from a run-up area or a displaced threshold
	gaApproachNM     = 10   // the approach this close to the destination along the plan (estimate)
	gaLevelFt        = 100  // within this of the target: altitude hold
	gaPhaseFt        = 300  // a target this far off: a climb or descent
	gaHandbackDropFt = 200  // the approach descends to this below the hand-back height
	gaVYFallback     = 20.0 // VY, no handbook speeds: VR + this (estimate)
)

// gaState is the light aircraft flying's state between ticks.
type gaState struct {
	keeper  *vfr.RunwayKeeper
	hdg     float64 // the heading held, magnetic
	haveHdg bool
	flaps   bool // the flaps asked for on this approach
}

// isGA reports whether the engine flies in as a light aircraft: Config.Class,
// else the aircraft's (systems.State.Class).
func (c Config) isGA(s systems.State) bool {
	if c.Class != "" {
		return c.Class == systems.ClassGA
	}
	return s.Class == systems.ClassGA
}

// gaVR and gaVY are the handbook's rotation and best-rate climb speeds,
// else the aircraft's VR and VR + 20.
func (c Config) gaVR(s systems.State) float64 {
	if s.VSpeeds.VR > 0 {
		return s.VSpeeds.VR
	}
	return c.rotateKts(s)
}

func (c Config) gaVY(s systems.State) float64 {
	if s.VSpeeds.VY > 0 {
		return s.VSpeeds.VY
	}
	return c.gaVR(s) + gaVYFallback
}

// gaApproachKts: the handbook's normal approach flaps up (mid range),
// else Config.ApproachKts.
func (c Config) gaApproachKts(s systems.State) float64 {
	v := s.VSpeeds
	if v.ApproachFlapsUpMin > 0 && v.ApproachFlapsUpMax > 0 {
		return (v.ApproachFlapsUpMin + v.ApproachFlapsUpMax) / 2
	}
	return c.ApproachKts
}

// updateGA is a tick of light aircraft flying.
func (e *Engine) updateGA(in Input, c Config, out *Output, goAround bool) {
	agl := in.AGLFt()
	ap := in.State.AP
	switch e.phase {
	case PhaseTakeoff:
		if c.HandFly && in.Air.OnGround && in.ATC.Takeoff && in.Runway.valid() {
			if err := readyOnGround(in.State); err != nil {
				out.Refused = err
				return
			}
			out.Actions = append(out.Actions, centred()...)
			e.phase, e.hand, e.ga = PhaseRoll, hand{}, gaState{}
			e.gaTakeoff(in, c, out)
			return
		}
		if !in.Air.OnGround && agl >= c.EngageAGLFt && (in.Air.VS > 0 || e.taking) {
			if err := Ready(in.State); err != nil {
				out.Refused = err
				return
			}
			out.Actions = append(out.Actions, centred()...)
			if ap.Master {
				out.Say = append(out.Say, "I have control")
			} else {
				out.Say = append(out.Say, "Autopilot on", "I have control")
				e.act(in, out, set(systems.APMaster, true), true)
			}
			e.ga = gaState{hdg: magHeading(in), haveHdg: true}
			e.phase, e.taking = e.gaPhaseNow(in), false
			e.gaAutopilot(in, c, out)
		}
		return
	case PhaseRoll:
		e.gaTakeoff(in, c, out)
		if in.Air.OnGround || agl < c.EngageAGLFt {
			return
		}
		out.Actions = append(out.Actions, centred()...)
		if !ap.Usable() {
			out.Say = append(out.Say, "No autopilot", "Your controls")
			e.handback(out, ReasonAPUnpowered)
			return
		}
		out.Say = append(out.Say, "Autopilot on")
		e.act(in, out, set(systems.APMaster, true), true)
		e.ga.hdg, e.ga.haveHdg = magHeading(in), true
		e.phase, e.taking = PhaseClimb, false
		if flapsIndex(in) > 0 {
			e.ask(in, c, out, "flaps", e.flapsSaid(0), func(in Input) bool { return flapsIndex(in) == 0 }, Action{Name: systems.FlapsUp})
		}
		e.gaAutopilot(in, c, out)
		return
	case PhaseHandback:
		return
	}
	// On the autopilot.
	if e.phase == PhaseApproach && goAround && !in.Air.OnGround {
		out.Say = append(out.Say, "Going around")
		e.newApproach()
		e.ga.flaps = false
		e.phase = PhaseClimb
	}
	if e.phase == PhaseApproach && agl <= c.HandbackAGLFt && !in.Air.OnGround {
		e.act(in, out, set(systems.APMaster, false), true)
		out.Say = append(out.Say, "Autopilot off", "Your controls")
		e.handback(out, ReasonGALanding)
		return
	}
	e.gaAutopilot(in, c, out)
}

// handback gives the controls back with reason.
func (e *Engine) handback(out *Output, r Reason) {
	out.Handback, out.HandbackReason = true, r
	e.phase, e.taking = PhaseHandback, false
}

// magHeading is the aircraft's heading, magnetic.
func magHeading(in Input) float64 {
	return norm360(math.Round(calc.TrueToMagnetic(in.Air.Heading, in.MagVar)))
}

// gaTarget is the altitude to fly: the cleared (or ordered), else the
// plan's cruise, else the altitude now; on the approach cleared (or with
// none lower) down to below the hand-back height.
func (e *Engine) gaTarget(in Input, c Config) float64 {
	t := in.ATC.AltitudeFt
	if t == 0 {
		t = in.Plan.CruiseFt
	}
	if e.phase == PhaseApproach && (in.ATC.Approach || t == 0 || t >= in.Air.AltFt-gaPhaseFt) {
		ground := in.Air.AltFt - in.AGLFt()
		t = ground + c.HandbackAGLFt - gaHandbackDropFt
	}
	if t == 0 {
		t = in.Air.AltFt
	}
	return math.Round(t/100) * 100
}

// gaPhaseNow is the phase of a light aircraft taken over in the air.
func (e *Engine) gaPhaseNow(in Input) Phase {
	t := in.ATC.AltitudeFt
	if t == 0 {
		t = in.Plan.CruiseFt
	}
	switch {
	case in.ATC.Approach || (in.Plan.DistanceToGoNM > 0 && in.Plan.DistanceToGoNM < gaApproachNM):
		return PhaseApproach
	case t > 0 && t < in.Air.AltFt-gaPhaseFt:
		return PhaseDescent
	case t == 0 || math.Abs(t-in.Air.AltFt) <= gaPhaseFt:
		return PhaseCruise
	}
	return PhaseClimb
}

// gaAutopilot flies the phase on the autopilot: heading hold on the
// heading cleared or ordered (else the one held since the take-over),
// the altitude selected, vertical speed to it and altitude hold within
// gaLevelFt; the throttle by phase (full in the climb, the handbook's
// "throttle full" for the en-route climb); on the approach the speed
// flown by the throttle and the first flap step asked for below its VFE.
func (e *Engine) gaAutopilot(in Input, c Config, out *Output) {
	ap := in.State.AP
	alt := in.Air.AltFt
	// The phase from the target and the plan.
	target := e.gaTarget(in, c)
	approach := in.ATC.Approach || (in.Plan.DistanceToGoNM > 0 && in.Plan.DistanceToGoNM < gaApproachNM)
	switch e.phase {
	case PhaseClimb, PhaseCruise, PhaseDescent:
		switch {
		case approach:
			e.phase = PhaseApproach
			target = e.gaTarget(in, c)
		case target > alt+gaPhaseFt:
			e.phase = PhaseClimb
		case target < alt-gaPhaseFt:
			e.phase = PhaseDescent
		case math.Abs(target-alt) <= gaLevelFt && math.Abs(in.Air.VS) < 300:
			e.phase = PhaseCruise
		}
	}
	// Lateral.
	hdg := e.ga.hdg
	if in.ATC.HeadingDeg > 0 {
		hdg = in.ATC.HeadingDeg
	} else if !e.ga.haveHdg {
		hdg = magHeading(in)
		e.ga.hdg, e.ga.haveHdg = hdg, true
	}
	e.value(in, out, systems.APHeadingSel, ap.HeadingSel, hdg, 1)
	if !ap.HeadingHold {
		e.act(in, out, set(systems.APHeadingHold, true), false)
	}
	// Vertical.
	e.value(in, out, systems.APAltitudeSel, ap.AltitudeSel, target, 50)
	diff := target - alt
	if math.Abs(diff) > gaLevelFt {
		rate := c.GAClimbFPM
		if diff < 0 {
			rate = -c.GADescentFPM
		}
		// Easing into the level: twice the feet to go a minute, at least 200.
		vs := math.Copysign(math.Min(math.Abs(rate), math.Max(200, 2*math.Abs(diff))), diff)
		// Climbing below VY − 5: a shallower climb for the speed.
		if vs > 0 && in.Air.IAS > 0 && in.Air.IAS < c.gaVY(in.State)-5 {
			vs = math.Min(vs, 200)
		}
		vs = math.Round(vs/100) * 100
		e.value(in, out, systems.APVSSel, ap.VSSel, vs, 50)
		if !ap.VSHold {
			e.act(in, out, set(systems.APVSHold, true), false)
		}
	} else if !ap.AltitudeHold {
		e.act(in, out, set(systems.APAltitudeHold, true), false)
	}
	// Power.
	h := &e.hand
	_, _, dt := h.rates(in)
	switch {
	case e.phase == PhaseApproach:
		thr := h.speedThrottle(c.gaApproachKts(in.State), in.Air.IAS, dt, 45)
		out.Actions = append(out.Actions, setValue(systems.Throttle, math.Round(thr)))
		e.gaFlaps(in, c, out)
	case e.phase == PhaseClimb || diff > gaLevelFt:
		e.act(in, out, setValue(systems.Throttle, c.GAClimbThrottle), false)
	case e.phase == PhaseDescent || diff < -gaLevelFt:
		thr := c.GADescentThrottle
		if vno := in.State.VSpeeds.VNO; vno > 0 && in.Air.IAS > vno-10 {
			thr = math.Max(0, thr-20) // kept out of the caution range
		}
		e.act(in, out, setValue(systems.Throttle, thr), false)
	default:
		e.act(in, out, setValue(systems.Throttle, c.GACruiseThrottle), false)
	}
}

// gaFlaps asks for the first flap step on the approach once below its
// VFE (the handbook's, by the detent as said).
func (e *Engine) gaFlaps(in Input, c Config, out *Output) {
	if e.ga.flaps || flapsIndex(in) > 0 || len(e.detents) < 2 {
		return
	}
	vfe := in.State.VSpeeds.VFE[e.detents[1]]
	if vfe <= 0 || in.Air.IAS > vfe-5 {
		return
	}
	e.ga.flaps = true
	e.ask(in, c, out, "flaps", e.flapsSaid(1), func(in Input) bool { return flapsIndex(in) >= 1 }, Action{Name: systems.FlapsDown})
}

// gaTakeoff flies the take-off roll and the climb to the engage height:
// full throttle; on the ground the rudder and aileron by vfr.RunwayKeeper
// (the centreline, into wind), the elevator neutral until VR, then the
// rotation; in the air the pitch for VY, the wings on the runway heading.
func (e *Engine) gaTakeoff(in Input, c Config, out *Output) {
	h := &e.hand
	pr, br, dt := h.rates(in)
	if h.started.IsZero() {
		h.started, h.pitchCmd = in.Now, in.Air.Pitch
		out.Say = append(out.Say, "Takeoff")
	}
	act := func(name string, v float64) { out.Actions = append(out.Actions, setValue(name, v)) }
	act(systems.Throttle, 100)
	r := h.rollLine(in.Runway, in)
	if e.ga.keeper == nil {
		width := r.WidthM
		if width <= 0 {
			width = gaRunwayWidthM
		}
		lat, lon := calc.DisplaceByHeading(r.Threshold.Lat, r.Threshold.Lon, r.Heading+180, gaRollBackM)
		e.ga.keeper = vfr.NewRunwayKeeper(vfr.Runway{Lat: lat, Lon: lon, HeadingTrue: r.Heading,
			LengthM: math.Max(r.LengthM, 1000) + gaRollBackM, WidthM: width, ElevFt: r.ElevFt})
	}
	vr, vy := c.gaVR(in.State), c.gaVY(in.State)
	switch {
	case in.Air.OnGround && in.Air.IAS < vr:
		h.pitchCmd = in.Air.Pitch
	case in.Air.OnGround:
		h.pitchCmd = math.Min(c.learned(c.Learned.RotatePitch, gaRotatePitch), h.pitchCmd+rotateRateDeg*dt)
	default:
		want := c.learned(c.Learned.ClimbPitch, gaClimbPitch) + clamp((in.Air.IAS-vy)*0.4, -5, 5)
		h.pitchCmd += clamp(want-h.pitchCmd, -rotateRateDeg*dt, rotateRateDeg*dt)
	}
	if in.Air.OnGround && in.Air.IAS < vr {
		act(systems.Elevator, 0)
	} else {
		act(systems.Elevator, elevator(h.pitchCmd, in.Air.Pitch, pr))
	}
	if in.Air.OnGround {
		kc := e.ga.keeper.Update(vfr.KeeperSample{Time: in.Now, Lat: in.Air.Lat, Lon: in.Air.Lon, HeadingTrue: in.Air.Heading,
			GSKt: in.Air.GS, IASKt: in.Air.IAS, OnGround: true, WindDirTrue: in.WindDirTrue, WindKt: in.WindKt})
		if kc.Active || kc.Released {
			act(systems.Rudder, kc.Rudder*100)
			act(systems.Aileron, kc.Aileron*100)
		} else {
			act(systems.Rudder, centreline(r, in))
			act(systems.Aileron, aileron(0, in.Air.Bank, br))
		}
		return
	}
	act(systems.Rudder, 0)
	bank := clamp(2*angleDiff(in.Air.Heading, r.Heading), -10, 10)
	act(systems.Aileron, aileron(bank, in.Air.Bank, br))
}

// gaDefaults fills the light aircraft settings of c.
func (c *Config) gaDefaults() {
	def := func(v *float64, d float64) {
		if *v == 0 {
			*v = d
		}
	}
	def(&c.HandbackAGLFt, 1000)
	def(&c.GAClimbFPM, gaClimbFPM)
	def(&c.GADescentFPM, gaDescentFPM)
	def(&c.GAClimbThrottle, 100)
	def(&c.GACruiseThrottle, gaCruiseThrottle)
	def(&c.GADescentThrottle, gaDescentThrot)
}
