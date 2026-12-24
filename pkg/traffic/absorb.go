package traffic

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Delay absorption (#391): an arrival the sequencer delays loses the time
// in the air before it would hold, the way approach control does it —
// first by flying slower on the STAR, then by a longer path (a dog-leg
// off the route, as vectors would give), and what still remains goes to
// the hold (#392). The final part of the approach (align and join points)
// is never touched.

// Speeds and limits of the absorption.
const (
	// MinProcedureSpeedKts is the slowest an arrival is asked to fly on the
	// STAR, clean (jets); MinProcedureSpeedTurbopropKts for turboprops.
	MinProcedureSpeedKts          = 210.0
	MinProcedureSpeedTurbopropKts = 170.0
	// MaxStretchNM is the most track path stretching adds.
	MaxStretchNM = 30.0
	// MinStretchLegNM: a leg shorter than this is not stretched.
	MinStretchLegNM = 3.0
	// MinDogLegOut: a vector off the STAR flown for less than this before
	// the turn back is not given (live, OKBZM told to resume 12 s after it).
	MinDogLegOut = 30 * time.Second
	// MinDownwindVector: a downwind extended for less than this flown
	// before the turn for base is not extended (the heading off the STAR
	// and the base turn would come seconds apart); speed takes it.
	MinDownwindVector = 30 * time.Second
	// SecondDogLegFrom: a second dog-leg on one approach only for this much
	// time or more still to lose; less is left to speed.
	SecondDogLegFrom = 2 * time.Minute
	// SpacingSlowNM: within this of the end of its STAR an arrival may be
	// slowed to ProcedureApproachSpeedKts, as those ahead fly from the IAF.
	SpacingSlowNM = 30.0
)

// extraFor is the time a.ExtraNM takes at its speed (speed when none).
func extraFor(a Absorption, speed float64) time.Duration {
	return time.Duration(a.ExtraNM / math.Max(a.SpeedKts, speed) * float64(time.Hour))
}

// Absorption is how an arrival loses a delay.
type Absorption struct {
	// SpeedKts is the speed assigned on the STAR (0: unchanged).
	SpeedKts float64 `json:"speedKts,omitempty"`
	// ExtraNM is the track added by path stretching.
	ExtraNM float64 `json:"extraNM,omitempty"`
	// Downwind: the stretch is the STAR's downwind extended (a trombone):
	// flown on vectors, "fly heading, for spacing" leaving the STAR, then
	// the turn for base (not the circuit's "extend downwind": Doc 4444
	// 12.4.1.3, the user).
	Downwind bool `json:"downwind,omitempty"`
	// Left is what neither absorbs: for the hold.
	Left time.Duration `json:"left,omitempty"`
}

func (a Absorption) String() string {
	s := ""
	if a.SpeedKts > 0 {
		s = fmt.Sprintf("%.0f kt", a.SpeedKts)
	}
	if a.ExtraNM > 0 {
		if s != "" {
			s += ", "
		}
		s += fmt.Sprintf("+%.1f NM", a.ExtraNM)
	}
	if a.Left > 0 {
		if s != "" {
			s += ", "
		}
		s += fmt.Sprintf("%s left to hold", a.Left.Round(time.Second))
	}
	return s
}

// PlanAbsorption plans losing delay over starNM still to fly at speedKts:
// a speed down to minKts that loses it all, else minKts and a path
// stretch at it of at most MaxStretchNM, and what is left.
func PlanAbsorption(delay time.Duration, starNM, speedKts, minKts float64) Absorption {
	if delay <= 0 || starNM <= 0 || speedKts <= 0 {
		return Absorption{}
	}
	h := delay.Hours()
	minKts = math.Min(minKts, speedKts)
	// Speeds as ATC gives them, in tens of knots ("210", not "239"): down
	// to the ten below, which loses a little more; the rest is asked again.
	if v := math.Floor(starNM/(starNM/speedKts+h)/10) * 10; v >= minKts {
		return Absorption{SpeedKts: v}
	}
	a := Absorption{SpeedKts: minKts}
	rest := h - (starNM/minKts - starNM/speedKts) // hours after slowing down
	a.ExtraNM = rest * minKts
	if a.ExtraNM > MaxStretchNM {
		a.Left = time.Duration((a.ExtraNM - MaxStretchNM) / minKts * float64(time.Hour))
		a.ExtraNM = MaxStretchNM
	}
	return a
}

// StretchLeg is the apex of a dog-leg on the leg a → b that makes it
// extraNM longer: abeam the middle of the leg, off to the given side
// (+1 right, -1 left of the track).
func StretchLeg(a, b airport.LatLon, extraNM float64, side float64) airport.LatLon {
	l := calc.HaversineNM(a.Lat, a.Lon, b.Lat, b.Lon)
	half, hyp := l/2, (l+extraNM)/2
	x := math.Sqrt(math.Max(0, hyp*hyp-half*half))
	brg := calc.BearingDegrees(a.Lat, a.Lon, b.Lat, b.Lon)
	mLat, mLon := calc.DisplaceByHeading(a.Lat, a.Lon, brg, half*1852)
	lat, lon := calc.DisplaceByHeading(mLat, mLon, math.Mod(brg+90*side+360, 360), x*1852)
	return airport.LatLon{Lat: lat, Lon: lon}
}

// ErrNotOnProcedure is returned when an arrival is not flying its STAR;
// ErrHolding when it is in a hold (it loses its delay there).
var (
	ErrNotOnProcedure = errors.New("traffic: not flying the STAR")
	ErrHolding        = errors.New("traffic: holding")
)

// CanLoseTime reports whether approach can still make the arrival lose
// time: flying its STAR with some of it left before the final part (the
// align and join points: AbsorbDelay, AbsorbWithin), holding, in a VFR
// circuit, or not flying it yet. False, until it lands, for one that came
// onto its procedure with none of its STAR left before the final part,
// put there at or past its STAR's last fix: speed, path and hold all
// refuse it ("not flying the STAR", "on the final"), and so does its
// injected approach after. The sequencer counts it fixed: its slot is its
// own and the delay goes to those that can lose it (VECTOR.PRO #133, LOWI:
// the game's draws on two-leg STARs given 1 to 11 minutes and departure
// gaps 20 to 50 NM out that nothing could fly; #135 a). One that had STAR
// to lose time on keeps the closing-up on its final as before, and so does
// one with no STAR at all, put on its injected approach (its final speed
// and dog-leg, #1728).
func (c *ArrivalController) CanLoseTime() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.holding != nil || c.req.Circuit != nil {
		return true
	}
	switch {
	case c.flyingProc && c.proc != nil && len(c.proc.Waypoints) >= 3:
		if c.last.Position == (airport.LatLon{}) {
			return true // where it is not known yet
		}
		wps := c.proc.Waypoints
		final := len(wps) - 2
		left := c.procWaypoint(wps[:final]) < final
		if n := len(c.corners); left && n >= 3 && c.cornerAhead() >= n-2 {
			left = false
		}
		if left {
			c.hadRoom = true
			return true
		}
	case len(c.req.Procedure) == 0:
		// No STAR at all, put on its injected approach: the sequencer has
		// it lose time on the final (finalSpeedForGap, its dog-leg; offline
		// XDEC #1728, the A320 40 NM out held for the departure off the
		// other end). Counted fixed, the gap went and the departure waited
		// for it (TestDeclaredFieldTypes jetBoth, 4 of 8).
		return true
	case c.flyingProc, !c.flyingProc && c.approach != nil:
	default:
		return true
	}
	if !c.hadRoom {
		c.roomless = true
	}
	return !c.roomless
}

// AbsorbDelay has an arrival on its STAR (MSFS AI, before the final) lose
// delay: slower on the rest of the STAR and, if need be, a longer downwind —
// on along it past the last STAR point and onto the final that much further
// out (a trombone, once an approach) — or where the STAR does not end on a
// downwind, a dog-leg on its longest leg ahead; the waypoints are sent again. It returns how, with
// what is left for the hold. Call it with the sequencer's delay; a later
// call adds to what was absorbed (the sequencer sees the slower, longer
// flight and asks for the rest).
func (c *ArrivalController) AbsorbDelay(delay time.Duration) (Absorption, error) {
	return c.absorb(delay, 0)
}

// AbsorbWithin is AbsorbDelay for spacing behind another arrival: the time
// is lost within the next withinNM of its route, before it would meet the
// other — slower, its downwind extended where the downwind and the base
// turn come before they meet, else on a vector off its STAR from there,
// never a longer downwind after it (live, OKCMB told to extend its downwind
// four times behind CSA1305 on a merging STAR, then 800 ft from it before
// PR518).
func (c *ArrivalController) AbsorbWithin(delay time.Duration, withinNM float64) (Absorption, error) {
	return c.absorb(delay, math.Max(withinNM, 0.1))
}

// absorb is AbsorbDelay; withinNM > 0 is AbsorbWithin.
func (c *ArrivalController) absorb(delay time.Duration, withinNM float64) (Absorption, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || len(c.proc.Waypoints) < 3 {
		return Absorption{}, ErrNotOnProcedure
	}
	if c.holding != nil {
		return Absorption{}, ErrHolding
	}
	if c.req.Circuit != nil {
		return c.absorbInCircuit(delay) // a VFR circuit: its downwind, then an orbit (#569)
	}
	pos := c.last.Position
	wps := c.proc.Waypoints
	final := len(wps) - 2 // align and join: never touched
	next := c.procWaypoint(wps[:final])
	if next >= final || pos == (airport.LatLon{}) {
		return Absorption{}, ErrNotOnProcedure // on the final
	}
	// The track still to fly as flown, its turns rounded.
	before := pathNMOf(pos, wps[next:final], wps[final])
	names := make([]string, len(wps))
	if len(c.corners) >= 3 { // re-planned from the corners, not the rounded turns
		wps, names, final = c.corners, c.cornerNames, len(c.corners)-2
		if next = c.cornerAhead(); next >= final {
			return Absorption{}, ErrNotOnProcedure
		}
		// Measured as the stretched track will be: rounded from here.
		r := roundedChain(pos, wps[next:], MaxBankDeg(*c.aircraft()))
		before = pathNMOf(pos, r[:len(r)-2], r[len(r)-2])
	}
	// The STAR still to fly: to the next point, then on to the align point.
	pts := []airport.LatLon{pos}
	for _, w := range wps[next : final+1] {
		pts = append(pts, airport.LatLon{Lat: w.Latitude, Lon: w.Longitude})
	}
	starNM := 0.0
	cum := make([]float64, len(pts)) // along the STAR to each point
	for i := 1; i < len(pts); i++ {
		starNM += calc.HaversineNM(pts[i-1].Lat, pts[i-1].Lon, pts[i].Lat, pts[i].Lon)
		cum[i] = starNM
	}
	planNM := starNM // the time is lost over this much of it
	if withinNM > 0 {
		planNM = math.Min(starNM, withinNM)
	}
	speed := c.procSpeed
	if speed == 0 {
		speed = ProcedureSpeedKts
	}
	minKts := MinProcedureSpeedKts
	if c.aircraft().Category == CategoryTurboprop {
		minKts = MinProcedureSpeedTurbopropKts
	}
	// Spacing behind the one ahead, or near the end of the STAR: down to
	// the approach speed the arrivals ahead fly from the IAF, speed before
	// a vector (the user, in trail: live, LKPR, CSA495 at 210 kt behind
	// TVS252 at 180 given a dog-leg instead of the speed).
	if (withinNM > 0 || planNM <= SpacingSlowNM) && minKts > ProcedureApproachSpeedKts {
		minKts = ProcedureApproachSpeedKts
	}
	if c.req.Circuit != nil {
		// In the circuit (#569): at circuit speed throughout; the delay all
		// in a longer downwind, as a tower extends it.
		speed = CircuitKts(*c.aircraft())
		minKts = speed
	}
	a := PlanAbsorption(delay, planNM, speed, minKts)
	if a.SpeedKts >= speed {
		a.SpeedKts = 0 // flying it already: nothing to say about the speed
	}
	if a.SpeedKts == 0 && a.ExtraNM == 0 {
		return a, nil
	}
	// The rest of the STAR at the new speed (never faster than it was).
	var out []types.SIMCONNECT_DATA_WAYPOINT
	outNames := append([]string(nil), names[next:final]...)
	for _, w := range wps[next:final] {
		if a.SpeedKts > 0 {
			w.KtsSpeed = math.Min(w.KtsSpeed, a.SpeedKts)
		}
		out = append(out, w)
	}
	stretched := false
	overshot := false // a downwind extension would add far more than asked
	// Round its circuit back to the final after a go-around: the others
	// it follows meet it where it turns base, so its downwind is extended
	// however far on that is, and never a dog-leg off its climb-out or
	// crosswind (#1573: DLH299 at LKPR 06 sent off its upwind on "heading
	// 130" and round a loop, its downwind ahead and the meeting at its base
	// turn, past "within").
	circuitBack := c.circuit && c.req.Circuit == nil
	baseAt, apexAt := -1, -1          // the new base turn, the dog-leg's apex (in out)
	var legFrom, legTo airport.LatLon // the leg the dog-leg stretches
	// A longer downwind, the way a controller extends it: on along the
	// downwind past its last point, the base turn and the final that much
	// further out (each mile on adds two), again as more is asked, up to
	// MaxStretchNM an approach; beyond that the hold.
	// For spacing, only where the downwind and its base turn come before
	// the two meet, so the time is lost before it (live, UAE364 vectored off
	// to the side on VLM for 24, its downwind ahead and the meeting at PR532;
	// OKCMB's met at the downwind's start).
	if a.ExtraNM > 0 && len(out) > 0 {
		x := math.Min(a.ExtraNM/2, MaxStretchNM/2-c.tromboneNM)
		// A first extension flown for less than MinDownwindVector is no
		// vector: speed takes it (live, WZZ1042 "fly heading 060, for
		// spacing", 17 s later "turn left heading 330, for base").
		short := c.tromboneNM == 0 && x < math.Max(a.SpeedKts, speed)*MinDownwindVector.Hours()
		if x > 0.2 {
			ext, k, f, ok := extendDownwindAt(pos, out, wps[final], wps[final+1], x)
			if ok && withinNM > 0 && !circuitBack && cum[min(f+1, len(cum)-1)] > withinNM+downwindMeetSlackNM {
				ok = false
			}
			if ok && short {
				// Speed is at its minimum already (a stretch is planned only
				// then) and takes none of it: the time is lost all the same,
				// by the shortest extension that is a vector, MinDownwindVector
				// flown before the turn for base, a little more than asked
				// (#1691: 10-45 s left to a hold that never came).
				x = math.Min(math.Max(a.SpeedKts, speed)*MinDownwindVector.Hours(), MaxStretchNM/2-c.tromboneNM)
				ext, k, f, ok = extendDownwindAt(pos, out, wps[final], wps[final+1], x)
				if ok && withinNM > 0 && !circuitBack && cum[min(f+1, len(cum)-1)] > withinNM+downwindMeetSlackNM {
					ok = false
				}
				if !ok {
					a.Left += time.Duration(a.ExtraNM / math.Max(a.SpeedKts, speed) * float64(time.Hour))
					a.ExtraNM = 0
				}
			}
			if ok && circuitBack {
				widenGoAroundDownwind(ext, k+1, wps[final], wps[final+1])
			}
			// A first extension adds as flown at most twice the track asked
			// and downwindOverNM: past a STAR that joins the final at a slant
			// it is a whole downwind, base and intercept (LKPR LOMKI 8S for
			// 24: 1.75 NM on added 9.9 NM, 2m49s for 10-60 s; behind the
			// slower chains of v0.197.0, TestSpottingObserver a landing
			// short): not that, a dog-leg sized to the time instead.
			if ok && !circuitBack && c.tromboneNM == 0 {
				if got := c.flownExtraNM(pos, ext, outNames, k, f, wps[final:], names[final:], before); got > 2*a.ExtraNM+downwindOverNM {
					ok, overshot = false, true
				}
			}
			if ok {
				out, c.tromboneNM, stretched, baseAt = ext, c.tromboneNM+x, true, k+1
				a.Downwind = true
				// The old base turn is on the downwind now; the new one after it.
				kept := append([]string(nil), outNames[:k+1]...)
				for i := range kept {
					if kept[i] == "BASE" {
						kept[i] = ""
					}
				}
				outNames = append(append(kept, "BASE", ""), outNames[f:]...)
				if lost := a.ExtraNM - 2*x; lost > 0 {
					a.Left += time.Duration(lost / math.Max(a.SpeedKts, speed) * float64(time.Hour))
				}
			}
		}
		if !stretched && c.tromboneNM > 0 && withinNM == 0 { // extended already, as far as it goes
			a.Left += time.Duration(a.ExtraNM / math.Max(a.SpeedKts, speed) * float64(time.Hour))
			a.ExtraNM = 0
		}
	}
	// Under a mile is not worth a turn: the hold, or the sequencer asks again.
	// At the minimum speed with a downwind that would add minutes, a mile:
	// a little more than asked, lost all the same (#1691).
	if a.ExtraNM > 0 && a.ExtraNM < 1 && !stretched && overshot {
		a.ExtraNM = 1
	}
	if a.ExtraNM > 0 && a.ExtraNM < 1 && !stretched {
		a.Left += time.Duration(a.ExtraNM / math.Max(a.SpeedKts, speed) * float64(time.Hour))
		a.ExtraNM = 0
	}
	// A dog-leg given already: its apex further out while still ahead (one
	// dog-leg, lengthened as a controller does); flown past it, a second one
	// only for SecondDogLegFrom or more (holds are for emergencies, weather
	// and closures, the user: live, FVLJX and EZY1907 held at PR707 for
	// the sequence), the rest by speed.
	reuse, base := -1, 0.0
	if a.ExtraNM > 0 && !stretched && c.dogLeg != nil {
		at := -1 // its apex in the route: gone from it (re-planned since), none
		for i, w := range wps {
			if w.Latitude == c.dogLeg.apex.Lat && w.Longitude == c.dogLeg.apex.Lon {
				at = i
			}
		}
		switch {
		case at < 0:
			c.dogLeg = nil // a new route: a dog-leg of its own
		case at >= next && at < final:
			reuse = at - next
		}
		if withinNM > 0 && (reuse < 0 || cum[reuse+1] > withinNM) {
			// For spacing: a vector of its own before they meet, not the
			// one given for the sequence further on — which stays known (it is
			// still in the route) until a new one is given below.
			reuse = -1
		}
		switch {
		case c.dogLeg == nil: // re-planned since: a new dog-leg below
		case reuse < 0 && extraFor(a, speed) >= SecondDogLegFrom: // flown past its apex: a second one below
			c.dogLeg = nil
		case reuse < 0: // flown past its apex, little more to lose: by speed
			a.Left += extraFor(a, speed)
			a.ExtraNM = 0
		default:
			base, legFrom, legTo, apexAt = c.dogLeg.extraNM, c.dogLeg.from, c.dogLeg.to, reuse
			p := dogLegApex(legFrom, legTo, base+a.ExtraNM, c.plan.End.LandingThreshold(), c.plan.End.Heading)
			out[reuse].Latitude, out[reuse].Longitude = p.Lat, p.Lon
		}
	}
	// The dog-leg on the longest leg ahead (from here, or between STAR
	// points), off to the side away from the runway's centreline: only where
	// the STAR has no downwind to extend.
	// One dog-leg an approach as a rule: given one already (flown, or
	// re-planned away), another only for SecondDogLegFrom or more (live,
	// OKBZM: out and back for 12 s, then out again); less is left to speed.
	if a.ExtraNM > 0 && !stretched && reuse < 0 && (circuitBack || c.dogLegs > 0 && extraFor(a, speed) < SecondDogLegFrom) {
		a.Left += extraFor(a, speed)
		a.ExtraNM = 0
	}
	if a.ExtraNM > 0 && !stretched && reuse < 0 {
		longest, at := 0.0, -1
		for i := 1; i < len(pts)-1; i++ { // not the leg into the align point
			if withinNM > 0 && cum[i] > withinNM {
				break // beyond where they meet
			}
			if l := calc.HaversineNM(pts[i-1].Lat, pts[i-1].Lon, pts[i].Lat, pts[i].Lon); l > longest {
				longest, at = l, i
			}
		}
		if at < 0 || longest < MinStretchLegNM {
			// No leg long enough (near the end of the STAR): vectors from
			// where it is, out and back to its next point — a hold is for
			// long delays only (live, LOT775 held at PR532 for a minute).
			// No 360 for spacing: orbits are for emergencies, a standard
			// operation is vectors, a longer leg or the hold.
			at = 1
		}
		if at > 0 {
			from, to := pts[at-1], pts[at]
			// The side with more room: the apex farther from the final
			// approach path, where arrivals join base and final (live, FINZX
			// vectored toward them, #706).
			apex := dogLegApex(from, to, a.ExtraNM, c.plan.End.LandingThreshold(), c.plan.End.Heading)
			// Out for MinDogLegOut at least, or no vector at all: speed, or the hold.
			if out := calc.HaversineNM(from.Lat, from.Lon, apex.Lat, apex.Lon); out/math.Max(a.SpeedKts, speed) < MinDogLegOut.Hours() {
				a.Left += time.Duration(a.ExtraNM / math.Max(a.SpeedKts, speed) * float64(time.Hour))
				a.ExtraNM, at = 0, 0
			}
		}
		if at > 0 {
			from, to := pts[at-1], pts[at]
			apex := dogLegApex(from, to, a.ExtraNM, c.plan.End.LandingThreshold(), c.plan.End.Heading)
			legFrom, legTo = from, to
			ref := wps[final] // no STAR point left: the align point's
			if at-1 < len(out) {
				ref = out[at-1]
			}
			alt := ref.Altitude
			if at >= 2 {
				alt = (out[at-2].Altitude + out[at-1].Altitude) / 2
			}
			kts := ref.KtsSpeed
			if a.SpeedKts > 0 {
				kts = math.Min(kts, a.SpeedKts) // never 0 kt: unchanged keeps its own
			}
			wp := procedureWaypoint(apex, alt, kts)
			out = append(out[:at-1], append([]types.SIMCONNECT_DATA_WAYPOINT{wp}, out[at-1:]...)...)
			outNames = append(outNames[:at-1], append([]string{""}, outNames[at-1:]...)...)
			apexAt = at - 1
			c.dogLegs++
		}
	}
	plain := append(append([]types.SIMCONNECT_DATA_WAYPOINT(nil), out...), wps[final:]...)
	plainNames := append(outNames, names[final:]...)
	if baseAt >= 0 {
		plain, plainNames = withIntercept(plain, plainNames)
	}
	noClimb(plain, c.climbCap())
	out = roundedChain(pos, plain, MaxBankDeg(*c.aircraft()))
	extra := a.ExtraNM
	if apexAt >= 0 && a.ExtraNM > 0 {
		// Flown, the apex is rounded off and the dog-leg adds less than
		// asked (live, FINZX: 16 s of 1m08s left over): stretched further
		// until the track as flown adds it (#706).
		want := a.ExtraNM
		for i := 0; i < 3; i++ {
			got := pathNMOf(pos, out[:len(out)-2], out[len(out)-2]) - before
			if got >= want || extra >= 2*want {
				break
			}
			extra = math.Min(2*want, extra+want-got)
			p := dogLegApex(legFrom, legTo, base+extra, c.plan.End.LandingThreshold(), c.plan.End.Heading)
			plain[apexAt].Latitude, plain[apexAt].Longitude = p.Lat, p.Lon
			out = roundedChain(pos, plain, MaxBankDeg(*c.aircraft()))
		}
	}
	if a.ExtraNM > 0 {
		// The track added as flown: the rounded turns included.
		a.ExtraNM = pathNMOf(pos, out[:len(out)-2], out[len(out)-2]) - before
	}
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, c.airWaypoints(out)); err != nil {
		return Absorption{}, err
	}
	c.keepReach(plain)
	c.proc.Waypoints, c.procNext = out, 0
	c.corners, c.cornerNames, c.cornerNext, c.cornerFrom = plain, plainNames, 0, pos
	prevOut := 0.0
	if c.dogLeg != nil {
		prevOut = c.dogLeg.outHdg
	}
	if apexAt >= 0 {
		c.dogLeg = &dogLegState{apex: airport.LatLon{Lat: plain[apexAt].Latitude, Lon: plain[apexAt].Longitude}, from: legFrom, to: legTo, extraNM: base + extra}
	}
	if v := vectorsFor(pos, plain, plainNames, baseAt, apexAt); len(v) > 0 {
		// Lengthened on its way out: the heading it flies or was given, unless
		// it changes by more than a correction; the turn back, at the new
		// apex (live, THY902 "fly heading 241", then "239" 14 s later while
		// still turning).
		if reuse >= 0 && v[0].Fix == "" && (math.Abs(headingDiff(v[0].HeadingDeg, c.last.Heading)) < dogLegResayDeg ||
			prevOut != 0 && math.Abs(headingDiff(v[0].HeadingDeg, prevOut)) < dogLegResayDeg) {
			v = v[1:]
			if c.dogLeg != nil {
				c.dogLeg.outHdg = prevOut
			}
		} else if apexAt >= 0 && c.dogLeg != nil && v[0].Fix == "" {
			c.dogLeg.outHdg = v[0].HeadingDeg
		}
		c.vectors, c.vectored = v, true
	}
	if a.SpeedKts > 0 {
		c.procSpeed = a.SpeedKts
	}
	c.note(fmt.Sprintf("absorbing %s: %s", delay.Round(time.Second), a), nil)
	return a, nil
}

// A base leg on vectors that would meet the final at more than
// InterceptMaxDeg (square to it: live, LKPR, every vectored arrival turned
// 90° onto the localizer, its clearance said with no heading) ends in an
// intercept leg instead: InterceptLegNM at InterceptAngleDeg to the final
// course, meeting it InterceptBeyondNM outside the align point. The final
// vector should give an intercept of 45° or less (Doc 4444 8.9.3.6); it is
// said with the approach clearance (FAA 7110.65 5-9-4: position, heading,
// clearance in one call; CAP 413, the note before 6.26: the phrases may be combined).
const (
	InterceptMaxDeg   = 45.0
	InterceptAngleDeg = 30.0
	InterceptLegNM    = 3.0
	InterceptBeyondNM = 1.0
	interceptRoomNM   = 1.0 // the base corner at least this farther out than the leg's start
)

// downwindOverNM: a first extension of the downwind adds as flown at most
// twice the track asked and this.
const downwindOverNM = 2.0

// flownExtraNM is the track ext adds over before as flown from pos: ext
// (the STAR ahead with its downwind extended, outNames its names, k the
// last downwind point kept and f the first after the new base turn and
// final) then the align and join points (tail, tailNames), its turns
// rounded and its intercept as the extended chain gets them. c.mu held.
func (c *ArrivalController) flownExtraNM(pos airport.LatLon, ext []types.SIMCONNECT_DATA_WAYPOINT, outNames []string, k, f int, tail []types.SIMCONNECT_DATA_WAYPOINT, tailNames []string, before float64) float64 {
	kept := append([]string(nil), outNames[:k+1]...)
	for i := range kept {
		if kept[i] == "BASE" {
			kept[i] = ""
		}
	}
	names := append(append(append(kept, "BASE", ""), outNames[f:]...), tailNames...)
	plain := append(append([]types.SIMCONNECT_DATA_WAYPOINT(nil), ext...), tail...)
	plain, _ = withIntercept(plain, names)
	r := roundedChain(pos, plain, MaxBankDeg(*c.aircraft()))
	return pathNMOf(pos, r[:len(r)-2], r[len(r)-2]) - before
}

// withIntercept gives plain (…, base corner, the final's points, align,
// join) an intercept leg before the corner where its final begins when the
// leg into that corner meets the final course at more than
// InterceptMaxDeg; plain unchanged otherwise.
func withIntercept(plain []types.SIMCONNECT_DATA_WAYPOINT, names []string) ([]types.SIMCONNECT_DATA_WAYPOINT, []string) {
	m := len(plain)
	if m < 3 || len(names) != m {
		return plain, names
	}
	ll := func(w types.SIMCONNECT_DATA_WAYPOINT) airport.LatLon {
		return airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}
	}
	leg := func(i int) float64 { // corner i to i+1
		a, b := ll(plain[i]), ll(plain[i+1])
		return calc.BearingDegrees(a.Lat, a.Lon, b.Lat, b.Lon)
	}
	course, f := leg(m-2), m-2 // the final: the align point to the join
	for f > 0 && math.Abs(headingDiff(leg(f-1), course)) < finalAlignedDeg {
		f--
	}
	if f < 1 {
		return plain, names
	}
	b, a := ll(plain[f-1]), ll(plain[f])
	d := headingDiff(course, calc.BearingDegrees(b.Lat, b.Lon, a.Lat, a.Lon))
	if math.Abs(d) <= InterceptMaxDeg {
		return plain, names
	}
	hdg := course + math.Copysign(InterceptAngleDeg, d) // from the side it comes from
	meet := offsetHeading(a, course+180, InterceptBeyondNM*1852)
	start := offsetHeading(meet, hdg+180, InterceptLegNM*1852)
	if calc.HaversineNM(b.Lat, b.Lon, meet.Lat, meet.Lon) < InterceptLegNM+interceptRoomNM {
		return plain, names // no room for it: the base as it is
	}
	// The leg starts on the base: a base turn short of its start moves out
	// along the final's line to abeam it, never out past the turn and back
	// (the user, live: CSA188's base flew out past its turn and hooked back
	// onto the final; extended again, its downwind ran on from that hook 1.5
	// NM beside the final).
	if out := alongHeading(b, course+180, start); out > 0 {
		plain = append([]types.SIMCONNECT_DATA_WAYPOINT(nil), plain...)
		p := offsetHeading(b, course+180, out)
		plain[f-1].Latitude, plain[f-1].Longitude = p.Lat, p.Lon
	}
	al := plain[f]
	legs := []types.SIMCONNECT_DATA_WAYPOINT{procedureWaypoint(start, al.Altitude, al.KtsSpeed), procedureWaypoint(meet, al.Altitude, al.KtsSpeed)}
	out := append(append(append([]types.SIMCONNECT_DATA_WAYPOINT(nil), plain[:f]...), legs...), plain[f:]...)
	outNames := append(append(append([]string(nil), names[:f]...), "", ""), names[f:]...)
	return out, outNames
}

// downwindMeetSlackNM: a downwind extended for spacing joins the final at
// most this far past where the two meet (a meeting at the base turn's own
// fix, measured to a rounded turn).
const downwindMeetSlackNM = 1.0

// extendDownwind is out (the STAR ahead, up to the align point) with its
// downwind extended by x NM: on along it past its last point, the base turn
// that much further out and onto the centreline x NM beyond where the STAR
// joined it (its own base turn may be well beyond the align point: LKPR
// VLM6T turns base some 16 NM out), at the intercept altitude (#797). The
// downwind is the last point ahead more than a mile beside the centreline
// reached flying away from the runway; the base turn after it is replaced.
// False where the STAR does not end on a downwind.
func extendDownwind(pos airport.LatLon, out []types.SIMCONNECT_DATA_WAYPOINT, align, join types.SIMCONNECT_DATA_WAYPOINT, x float64) ([]types.SIMCONNECT_DATA_WAYPOINT, bool) {
	ext, _, _, ok := extendDownwindAt(pos, out, align, join, x)
	return ext, ok
}

// extendDownwindAt is extendDownwind, with the index in out of the last
// downwind point kept (k) and of the first point after the new base turn
// and final (f): the result is out[:k+1], the base turn, the point on the
// final, out[f:].
func extendDownwindAt(pos airport.LatLon, out []types.SIMCONNECT_DATA_WAYPOINT, align, join types.SIMCONNECT_DATA_WAYPOINT, x float64) ([]types.SIMCONNECT_DATA_WAYPOINT, int, int, bool) {
	ll := func(w types.SIMCONNECT_DATA_WAYPOINT) airport.LatLon {
		return airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}
	}
	a, j := ll(align), ll(join)
	hOut := calc.BearingDegrees(j.Lat, j.Lon, a.Lat, a.Lon) // away from the runway
	x = math.Min(x, MaxStretchNM/2)
	for k := len(out) - 1; k >= 0 && k >= len(out)-16; k-- { // (a rounded base turn has several points)
		d, from := ll(out[k]), pos
		if k > 0 {
			from = ll(out[k-1])
		}
		leg := calc.BearingDegrees(from.Lat, from.Lon, d.Lat, d.Lon)
		cross := math.Abs(calc.CrossTrackMeters(j.Lat, j.Lon, a.Lat, a.Lon, d.Lat, d.Lon))
		if cross < 1852 || math.Abs(headingDiff(leg, hOut)) > 60 {
			continue
		}
		// Where the STAR reaches the centreline after the downwind (else the
		// align point): the new base turn joins x NM beyond it.
		f, onto := len(out), align
		for i := k + 1; i < len(out); i++ {
			p := ll(out[i])
			if math.Abs(calc.CrossTrackMeters(j.Lat, j.Lon, a.Lat, a.Lon, p.Lat, p.Lon)) < 0.3*1852 {
				f, onto = i, out[i]
				break
			}
		}
		dLat, dLon := calc.DisplaceByHeading(d.Lat, d.Lon, hOut, x*1852)
		eLat, eLon := calc.DisplaceByHeading(onto.Latitude, onto.Longitude, hOut, x*1852)
		d2, e := out[k], onto
		d2.Latitude, d2.Longitude = dLat, dLon
		e.Latitude, e.Longitude = eLat, eLon
		e.Altitude = onto.Altitude // the intercept altitude: joined level, the glide slope from below (#797)
		ext := append(append([]types.SIMCONNECT_DATA_WAYPOINT(nil), out[:k+1]...), d2, e)
		return append(ext, out[f:]...), k, f, true
	}
	return nil, 0, 0, false
}

// noClimb caps chain's MSL altitudes at fromFt (0: not known) and each at
// the one before it: an arrival losing time is never sent up (live, LKPR:
// SWR1813 at 7200 ft climbed toward FL080 on an extended downwind, #797).
func noClimb(chain []types.SIMCONNECT_DATA_WAYPOINT, fromFt float64) {
	top := math.Inf(1)
	if fromFt > 0 {
		top = fromFt
	}
	for i := range chain {
		alt := mslAltitude(chain[i])
		if alt <= 0 {
			continue
		}
		if alt > top {
			chain[i].Altitude = top
		}
		top = chain[i].Altitude
	}
}

// climbCap is the highest a re-planned route goes (noClimb): where the
// aircraft is, or on a go-around's climb the level it climbs to. c.mu held.
func (c *ArrivalController) climbCap() float64 {
	alt := c.altitudeNow()
	top := alt
	if c.goAroundFt > 0 && alt > 0 {
		if alt < c.goAroundFt-goAroundLevelMarginFt {
			top = c.goAroundFt
		} else {
			c.goAroundFt = 0 // reached: as any other
		}
	}
	// A controller's climb (ClimbTo), on the way up: the level cleared to.
	if c.climbFt > 0 && alt > 0 {
		if alt < c.climbFt-goAroundLevelMarginFt {
			top = math.Max(top, c.climbFt)
		} else {
			c.climbFt = 0
		}
	}
	return top
}

// goAroundLevelMarginFt: a go-around this close below its level has reached it.
const goAroundLevelMarginFt = 200.0

// altitudeNow is the aircraft's altitude in feet MSL (0: not reported).
// c.mu held.
func (c *ArrivalController) altitudeNow() float64 {
	if c.last.AGL <= 0 {
		return 0
	}
	return c.last.AGL + convert.MetersToFeet(c.req.Graph.Layout.Altitude)
}

// pathNMOf is the track from pos along wps to the point to, in NM.
func pathNMOf(pos airport.LatLon, wps []types.SIMCONNECT_DATA_WAYPOINT, to types.SIMCONNECT_DATA_WAYPOINT) float64 {
	d, at := 0.0, pos
	for _, w := range append(append([]types.SIMCONNECT_DATA_WAYPOINT(nil), wps...), to) {
		d += calc.HaversineNM(at.Lat, at.Lon, w.Latitude, w.Longitude)
		at = airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}
	}
	return d
}

// setCorners keeps wps, a procedure's points before its turns are rounded,
// with their names (nil: none). c.mu held.
func (c *ArrivalController) setCorners(wps []types.SIMCONNECT_DATA_WAYPOINT, names []string) {
	c.corners = append([]types.SIMCONNECT_DATA_WAYPOINT(nil), wps...)
	c.cornerNames = make([]string, len(wps))
	copy(c.cornerNames, names)
	c.cornerNext, c.cornerFrom = -1, airport.LatLon{}
	c.vectors, c.vectored = nil, false   // a new procedure: on its own navigation
	c.hadRoom, c.roomless = false, false // its room to lose time looked at afresh (CanLoseTime)
}

// cornerAhead is the index of the corner the aircraft flies to, tracked
// forward as procWaypoint tracks the rounded points. c.mu held.
func (c *ArrivalController) cornerAhead() int {
	all, pos := c.corners, c.last.Position
	if pos == (airport.LatLon{}) {
		// No position yet (asked for the map right after the spawn): nothing
		// passed, and nothing latched — taken as nearest to 0°N 0°E, the
		// STAR's south-westernmost point was "ahead" for good and the route
		// re-sent from it went straight there (live, TVS1012 to PR742).
		return max(c.cornerNext, 0)
	}
	i := c.cornerNext
	if i < 0 {
		i = nextWaypoint(pos, all)
	}
	for i+1 < len(all) {
		n, m := all[i], all[i+1]
		d := calc.HaversineNM(pos.Lat, pos.Lon, n.Latitude, n.Longitude)
		if i == 0 && c.reachFirst {
			if d >= 1.5 {
				break // a picked point: not passed until reached
			}
			c.reachFirst = false
		} else if d >= 1.5 {
			// A turn: passed once more than halfway round it. Nearly straight
			// on: once nearer the next corner than this one is (at a turn
			// back that holds on the way out already, live RYR1785). The
			// first corner turns from where the route was given from
			// (cornerFrom): a dog-leg's apex put first was "passed" at once,
			// the aircraft nearer the fix after it than the apex is, and
			// told to resume a second after its vector (live, LKPR: OKUTI,
			// CSA253 "fly heading", then "resume own navigation direct
			// PR742", the spacing never flown).
			prev, ok := c.cornerFrom, i == 0 && c.cornerFrom != (airport.LatLon{})
			if i > 0 {
				prev, ok = airport.LatLon{Lat: all[i-1].Latitude, Lon: all[i-1].Longitude}, true
			}
			pw := types.SIMCONNECT_DATA_WAYPOINT{Latitude: prev.Lat, Longitude: prev.Lon}
			if ok && turnAt(pw, n, m) >= turnedPastMinDeg {
				if d >= turnedPastNM || !c.turnedPast(pw, n, m) {
					break // not passed yet
				}
			} else if calc.HaversineNM(pos.Lat, pos.Lon, m.Latitude, m.Longitude) >= calc.HaversineNM(n.Latitude, n.Longitude, m.Latitude, m.Longitude) {
				break // not passed yet
			}
		}
		i++
	}
	c.cornerNext = i
	return i
}

// turnedPast reports the arrival more than halfway round its turn at
// corner n, from the leg prev→n onto n→next: its heading nearer the new
// leg's. A wide turn (a dog-leg's turn back) passes more than 1.5 NM inside
// its corner: still counted ahead, the route on the map went back to it
// from an aircraft already flying the other way (live, RYR1785).
func (c *ArrivalController) turnedPast(prev, n, next types.SIMCONNECT_DATA_WAYPOINT) bool {
	in := calc.BearingDegrees(prev.Latitude, prev.Longitude, n.Latitude, n.Longitude)
	out := calc.BearingDegrees(n.Latitude, n.Longitude, next.Latitude, next.Longitude)
	h := c.last.Heading
	return math.Abs(headingDiff(h, out)) < math.Abs(headingDiff(h, in))
}

// turnAt is the turn (degrees) at corner n from the leg prev→n onto n→next.
func turnAt(prev, n, next types.SIMCONNECT_DATA_WAYPOINT) float64 {
	in := calc.BearingDegrees(prev.Latitude, prev.Longitude, n.Latitude, n.Longitude)
	out := calc.BearingDegrees(n.Latitude, n.Longitude, next.Latitude, next.Longitude)
	return math.Abs(headingDiff(in, out))
}

// A corner is passed once the arrival has turned more than halfway onto the
// next leg within turnedPastNM of it, for turns of turnedPastMinDeg or more.
const (
	turnedPastNM     = 5.0
	turnedPastMinDeg = 30.0
)

// TurningFinal reports whether the arrival flies the last leg of its
// procedure before the final — the base, into the turn onto the final —
// where approach clears it for the approach.
func (c *ArrivalController) TurningFinal() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || len(c.corners) < 3 || c.last.Position == (airport.LatLon{}) {
		return false
	}
	n, k := len(c.corners), c.cornerAhead()
	if k >= n-2 {
		// Only flying toward it: a corner counted passed that the aircraft
		// still flies back to is not its final turn (live, LKPR: CSA253
		// "turn left heading 060 to intercept" while flying 146 back to
		// PR742, the cascade behind it).
		return c.headingFor(k)
	}
	if !c.vectored {
		return false
	}
	// On vectors: the turn onto the final course is where its straight
	// legs begin, however far out (live, OKKSC turned onto a 26 NM final
	// from its base heading with no call, the clearance due only at the
	// final's last two points).
	at := c.finalTurn()
	// Turning in off a downwind (more than a right angle), the clearance
	// and its heading come at the turn, not interceptOnBaseNM before it on
	// the downwind (live, OKZSU cleared 31 s after "fly heading 060, for
	// spacing").
	w, lead := c.corners[at], interceptOnBaseNM
	if at > 0 && math.Abs(headingDiff(c.legBearing(at-1), c.legBearing(at))) > 90 {
		lead = interceptAtTurnNM
	}
	near := calc.HaversineNM(c.last.Position.Lat, c.last.Position.Lon, w.Latitude, w.Longitude) <= lead
	if k > at {
		// A corner within 1.5 NM counts passed (cornerAhead): the turn is
		// not yet the intercept's until within lead of it or turning there,
		// the base flown straight to its end.
		if k > at+1 || at == 0 || near {
			return true
		}
		p := c.corners[at-1]
		return c.turnedPast(p, w, c.corners[at+1])
	}
	return k == at && near && c.headingFor(k)
}

// interceptAtTurnNM: turning in off a downwind, the approach clearance
// comes this far before the turn (headingFor's "at it").
const interceptAtTurnNM = 1.5

// legBearing is the bearing of the leg from corner i to i+1. c.mu held.
func (c *ArrivalController) legBearing(i int) float64 {
	a, b := c.corners[i], c.corners[i+1]
	return calc.BearingDegrees(a.Latitude, a.Longitude, b.Latitude, b.Longitude)
}

// headingFor reports whether the aircraft flies toward corner k (within
// headingForDeg of the bearing to it), or is at it. c.mu held.
func (c *ArrivalController) headingFor(k int) bool {
	if k >= len(c.corners) {
		return true
	}
	p, w := c.last.Position, c.corners[k]
	if calc.HaversineNM(p.Lat, p.Lon, w.Latitude, w.Longitude) < 1.5 {
		return true
	}
	return math.Abs(headingDiff(calc.BearingDegrees(p.Lat, p.Lon, w.Latitude, w.Longitude), c.last.Heading)) <= headingForDeg
}

// headingForDeg: an arrival flies toward a corner within this of the
// bearing to it.
const headingForDeg = 70.0

// interceptOnBaseNM: on vectors, the approach clearance with the heading to
// intercept comes this far before the turn onto the intercept, about the
// anticipation of that turn: the base is flown straight to there. Said 3 NM
// before (once interceptLeadNM), it came 15–30 s after "for base" and the
// heading flown from there (InterceptOnHeading) cut the base short, onto
// the final ahead of the traffic behind (the user, live LKPR: KAL606,
// RYR1865, RYR1754).
const interceptOnBaseNM = 1.0

// finalTurn is the index of the corner where the straight legs along the
// final course begin (within finalAlignedDeg of it). c.mu held, corners 3+.
func (c *ArrivalController) finalTurn() int {
	n := len(c.corners)
	leg := func(i int) float64 { // the leg from corner i to i+1
		a, b := c.corners[i], c.corners[i+1]
		return calc.BearingDegrees(a.Latitude, a.Longitude, b.Latitude, b.Longitude)
	}
	course, at := leg(n-3), n-3
	for at > 0 && math.Abs(headingDiff(leg(at-1), course)) < finalAlignedDeg {
		at--
	}
	// On vectors an intercept leg (withIntercept) is the turn onto the
	// final: the clearance comes with the heading onto it.
	if c.vectored && at > 0 && math.Abs(headingDiff(leg(at-1), course)) <= InterceptMaxDeg {
		at--
	}
	return at
}

// finalAlignedDeg: a leg within this of the final course is along it.
const finalAlignedDeg = 15.0

// CircuitFixes are the named points still ahead of a go-around's circuit
// back to the final ("CROSSWIND", "DOWNWIND", "BASE", "FINAL", or the
// published missed approach's fixes), with their altitude in meters
// (AltMin); none when not flying one.
func (c *ArrivalController) CircuitFixes() []airport.NavPoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.circuit || !c.flyingProc || len(c.corners) == 0 {
		return nil
	}
	var out []airport.NavPoint
	for i := c.cornerAhead(); i < len(c.corners); i++ {
		if n := c.cornerNames[i]; n != "" {
			w := c.corners[i]
			out = append(out, airport.NavPoint{Ident: n, Position: airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}, AltMin: w.Altitude / ftPerMeter})
		}
	}
	return out
}

// ProcedureRoute is the rest of the arrival's STAR and approach as it
// flies it now (with any dog-leg), up to the join point.
// A dog-leg off an injected final is not in it: on the final it still is
// (DogLegOnFinal), the tower's, cleared for its approach.
func (c *ArrivalController) ProcedureRoute() []airport.LatLon {
	c.mu.Lock()
	plan := c.procedurePlan()
	c.mu.Unlock()
	var out []airport.LatLon
	for _, p := range plan {
		out = append(out, p.Position)
	}
	return out
}

// mslAltitude is w's altitude in feet MSL, 0 (none) for one above ground.
func mslAltitude(w types.SIMCONNECT_DATA_WAYPOINT) float64 {
	if w.Flags&uint32(types.SIMCONNECT_WAYPOINT_ALTITUDE_IS_AGL) != 0 {
		return 0
	}
	return w.Altitude
}

// ProcedurePlan is ProcedureRoute with the altitude and speed of each
// point: the vertical profile ahead, for predicting conflicts (#657). On
// its injected final: the rest of its dog-leg off it (DogLegOnFinal), to
// where it is back on the final; none straight in.
func (c *ArrivalController) ProcedurePlan() []RoutePoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	if m := c.approach; m != nil && !c.flyingProc {
		return c.dogLegPlan(m)
	}
	return c.procedurePlan()
}

// procedurePlan is ProcedurePlan along the procedure. c.mu held.
func (c *ArrivalController) procedurePlan() []RoutePoint {
	if !c.flyingProc || c.proc == nil {
		return nil
	}
	wps := c.proc.Waypoints
	var out []RoutePoint
	if h := c.holding; h != nil { // from the fix on, where it will go on
		// Holding: at the hold's altitude until cleared out of it, not
		// down the STAR (two stacked a level apart are no conflict).
		out = append(out, RoutePoint{Position: h.hold.Fix, AltFt: h.altFt})
		for _, w := range wps[min(h.resume, len(wps)):] {
			out = append(out, RoutePoint{Position: airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}, AltFt: h.altFt, Kts: w.KtsSpeed})
		}
		return out
	}
	for _, w := range wps[c.procWaypoint(wps):] {
		out = append(out, RoutePoint{Position: airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}, AltFt: mslAltitude(w), Kts: w.KtsSpeed})
	}
	return out
}

// procWaypoint is the index in wps (the procedure's waypoints, or the
// first of them) of the one the aircraft flies to: tracked forward from
// procNext, else nextWaypoint. c.mu held.
func (c *ArrivalController) procWaypoint(wps []types.SIMCONNECT_DATA_WAYPOINT) int {
	if c.last.Position == (airport.LatLon{}) {
		return max(c.procNext, 0) // no position yet: nothing passed (cornerAhead)
	}
	if c.procNext < 0 || len(wps) == 0 {
		return nextWaypoint(c.last.Position, wps)
	}
	pos, all := c.last.Position, c.proc.Waypoints
	i := c.procNext
	for i+1 < len(all) {
		n, m := all[i], all[i+1]
		d := calc.HaversineNM(pos.Lat, pos.Lon, n.Latitude, n.Longitude)
		if i == 0 && c.reachFirst {
			if d >= 1.5 {
				break // a picked point: not passed until reached
			}
			c.reachFirst = false
		} else if d >= 1.5 && calc.HaversineNM(pos.Lat, pos.Lon, m.Latitude, m.Longitude) >= calc.HaversineNM(n.Latitude, n.Longitude, m.Latitude, m.Longitude) {
			break // not passed yet
		}
		i++
	}
	c.procNext = i
	return min(i, len(wps))
}

// nextWaypoint is the index of the waypoint the aircraft at pos flies to:
// the nearest one, or the one after it once that is passed.
func nextWaypoint(pos airport.LatLon, wps []types.SIMCONNECT_DATA_WAYPOINT) int {
	if len(wps) == 0 {
		return 0
	}
	nearest, best := 0, math.Inf(1)
	for i, w := range wps {
		if d := calc.HaversineNM(pos.Lat, pos.Lon, w.Latitude, w.Longitude); d < best {
			nearest, best = i, d
		}
	}
	if nearest+1 < len(wps) {
		n, m := wps[nearest], wps[nearest+1]
		// Passed: nearer to the next than the nearest is, or on top of it.
		if best < 1.5 || calc.HaversineNM(pos.Lat, pos.Lon, m.Latitude, m.Longitude) < calc.HaversineNM(n.Latitude, n.Longitude, m.Latitude, m.Longitude) {
			return nearest + 1
		}
	}
	return nearest
}

// DirectToJoin sends an arrival on its procedure straight to the join point
// on the final, leaving out the rest of its STAR (a shortcut a controller
// gives to fill a gap): its waypoints become the align and join points,
// with a point halfway to the align point when that is 2×MinStretchLegNM
// or more away, for a delay still to be absorbed.
// It returns ErrNotOnProcedure on the final or off a procedure and
// ErrHolding while holding (LeaveHold first).
func (c *ArrivalController) DirectToJoin() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || len(c.proc.Waypoints) < 2 {
		return ErrNotOnProcedure
	}
	if c.holding != nil {
		return ErrHolding
	}
	wps := c.proc.Waypoints
	final := wps[len(wps)-2:]
	next := c.procWaypoint(wps)
	if next >= len(wps)-2 {
		return nil // already on its way to the final
	}
	// A point halfway along the direct leg, at the level and speed it flew
	// to: the way to the final stays a leg of its STAR, so a delay is still
	// lost on it by speed or a dog-leg (AbsorbDelay), not on the final
	// (offline LKPR: a B738 sent direct 20 NM behind a TBM9 joined ahead of
	// it, 5 min early, with nothing left to absorb it on).
	route := append([]types.SIMCONNECT_DATA_WAYPOINT(nil), final...)
	var mid []types.SIMCONNECT_DATA_WAYPOINT
	pos, align := c.last.Position, airport.LatLon{Lat: final[0].Latitude, Lon: final[0].Longitude}
	if pos != (airport.LatLon{}) && calc.HaversineNM(pos.Lat, pos.Lon, align.Lat, align.Lon) >= 2*MinStretchLegNM {
		to := wps[next]
		p := airport.LatLon{Lat: (pos.Lat + align.Lat) / 2, Lon: (pos.Lon + align.Lon) / 2}
		mid = []types.SIMCONNECT_DATA_WAYPOINT{procedureWaypoint(p, math.Max(to.Altitude, final[0].Altitude), to.KtsSpeed)}
		route = append(mid, route...)
	}
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, c.airWaypoints(route)); err != nil {
		return err
	}
	c.proc.Waypoints, c.procNext = route, 0
	// Its downwind and dog-leg are gone with the STAR: a new one on the
	// direct leg, not all left over as extended already.
	c.tromboneNM, c.dogLeg = 0, nil
	if n := len(c.corners); n >= 2 { // the corners too: the map draws them
		c.corners = append(append([]types.SIMCONNECT_DATA_WAYPOINT(nil), mid...), c.corners[n-2:]...)
		c.cornerNames = append(make([]string, len(mid)), c.cornerNames[n-2:]...)
		c.cornerNext = 0
	}
	c.note("direct to the join point", nil)
	return nil
}

// StopDescent has an arrival on its STAR stop its descent at altFt (no
// lower) for the next forNM of its route, then descend as planned: a level
// that keeps it above traffic merging below it (live, LKPR: AUA529 on VLM6T
// and CSA1871 descending to the same level at the merge, held instead).
// The align and join points are never raised. ErrNotOnProcedure on the
// final, ErrHolding in the hold.
func (c *ArrivalController) StopDescent(altFt, forNM float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || len(c.proc.Waypoints) < 3 {
		return ErrNotOnProcedure
	}
	if c.holding != nil {
		return ErrHolding
	}
	pos := c.last.Position
	wps := c.proc.Waypoints
	final := len(wps) - 2
	next := c.procWaypoint(wps[:final])
	if next >= final || pos == (airport.LatLon{}) {
		return ErrNotOnProcedure
	}
	raise := func(chain []types.SIMCONNECT_DATA_WAYPOINT, end int) []types.SIMCONNECT_DATA_WAYPOINT {
		out := append([]types.SIMCONNECT_DATA_WAYPOINT(nil), chain...)
		prev, gone := pos, 0.0
		for i := range out[:end] {
			gone += calc.HaversineNM(prev.Lat, prev.Lon, out[i].Latitude, out[i].Longitude)
			prev = airport.LatLon{Lat: out[i].Latitude, Lon: out[i].Longitude}
			if gone > forNM {
				break
			}
			out[i].Altitude = math.Max(out[i].Altitude, altFt)
		}
		return out
	}
	out := raise(wps[next:], final-next)
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, c.airWaypoints(out)); err != nil {
		return err
	}
	c.proc.Waypoints, c.procNext = out, 0
	if len(c.corners) >= 3 {
		if k := c.cornerAhead(); k < len(c.corners)-2 {
			c.corners = append(append([]types.SIMCONNECT_DATA_WAYPOINT(nil), c.corners[:k]...), raise(c.corners[k:], len(c.corners)-2-k)...)
		}
	}
	c.note(fmt.Sprintf("stop descent at %.0f ft for %.0f NM", altFt, forNM), nil)
	return nil
}

// DescendTo has an arrival on its STAR descend to altFt now: its STAR
// points ahead no higher than altFt (those already lower kept), a level
// below traffic it merges with level or above it — never a climb (live,
// EZY131 200 ft below OKGOZ, both at FL100 converging: only speed was
// tried and they met at 0.4 NM). The align and join points are never
// touched. ErrNotOnProcedure on the final, ErrHolding in the hold.
func (c *ArrivalController) DescendTo(altFt float64) error {
	return c.DescendExpedited(0, altFt, 0, 0)
}

// DescendExpedited is DescendTo at expeditedFPM from fromFt as far as
// throughFt (altFt for the whole descent, 0 not expedited), flying at kts; down
// to the next waypoint's own descent from there (#1331).
func (c *ArrivalController) DescendExpedited(fromFt, altFt, throughFt, kts float64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || len(c.proc.Waypoints) < 2 {
		return ErrNotOnProcedure
	}
	if c.holding != nil {
		return ErrHolding
	}
	wps := c.proc.Waypoints
	final := len(wps) - 2
	next := c.procWaypoint(wps[:final])
	if c.last.Position == (airport.LatLon{}) {
		return ErrNotOnProcedure
	}
	if next >= final {
		// Only the final ahead, still short of it (#97): to the level, then
		// down to the final.
		if err := c.levelBeforeFinal(fromFt, altFt, throughFt, kts); err != nil {
			return err
		}
		c.climbFt = 0
		c.note(fmt.Sprintf("descend to %.0f ft", altFt), nil)
		return nil
	}
	lower := func(chain []types.SIMCONNECT_DATA_WAYPOINT, end int) []types.SIMCONNECT_DATA_WAYPOINT {
		out := append([]types.SIMCONNECT_DATA_WAYPOINT(nil), chain...)
		for i := range out[:end] {
			out[i].Altitude = math.Min(out[i].Altitude, altFt)
		}
		return out
	}
	out := lower(wps[next:], final-next)
	if len(out) > 0 && throughFt < fromFt {
		first := out[0]
		if p, ok := expeditePoint(c.last.Position, airport.LatLon{Lat: first.Latitude, Lon: first.Longitude}, fromFt, throughFt, kts); ok {
			first.Latitude, first.Longitude, first.Altitude = p.Lat, p.Lon, throughFt
			out = append([]types.SIMCONNECT_DATA_WAYPOINT{first}, out...)
		}
	}
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, c.airWaypoints(out)); err != nil {
		return err
	}
	c.proc.Waypoints, c.procNext = out, 0
	if len(c.corners) >= 3 {
		if k := c.cornerAhead(); k < len(c.corners)-2 {
			c.corners = append(append([]types.SIMCONNECT_DATA_WAYPOINT(nil), c.corners[:k]...), lower(c.corners[k:], len(c.corners)-2-k)...)
		}
	}
	c.climbFt = 0 // a climb told before: down now
	c.note(fmt.Sprintf("descend to %.0f ft", altFt), nil)
	return nil
}

// ShortcutDescentFtPerNM is the steepest descent a shortcut may leave an
// arrival to the fix it goes direct to: about a 3° path (318 ft/NM), so
// the descent profile still works.
const ShortcutDescentFtPerNM = 320.0

// ShortcutAirportClearNM: a shortcut's straight leg keeps this far from the
// runway (both thresholds and its middle): never across the field (live,
// LKPR: CSA1909 direct PR532 over the airport).
const ShortcutAirportClearNM = 4.0

// ShortcutMinKts: no shortcut before the aircraft is reported this fast
// (flying, its heading known).
const ShortcutMinKts = 100.0

// ErrNoShortcut: no direct fits now; the error says why (Shortcut).
var ErrNoShortcut = errors.New("no shortcut")

// ShortcutMinNM: a shortcut saving less is not worth the call.
const ShortcutMinNM = 2.0

// ShortcutMinShare: nor one saving less than this share of the way to the
// fix: a direct for anything but spacing is worth a call only when it saves
// a real part of the way (the user, #670: BALTU or LOMKI to runway 24 were
// sent direct for a mile or two of a nearly straight route).
const ShortcutMinShare = 0.10

// DirectWorthIt reports whether flying directNM straight to a fix instead
// of alongNM along the route saves enough for a direct not given for
// spacing: ShortcutMinNM and ShortcutMinShare of the way (#670).
func DirectWorthIt(alongNM, directNM float64) bool {
	save := alongNM - directNM
	return save >= ShortcutMinNM && save >= ShortcutMinShare*alongNM
}

// AlongTo is how far it is from pos along route (the points ahead, in
// order) to the point of route nearest fix, and straight to fix.
func AlongTo(pos airport.LatLon, route []airport.LatLon, fix airport.LatLon) (alongNM, directNM float64) {
	k := nearestOn(route, fix)
	prev := pos
	for i := 0; i <= k; i++ {
		alongNM += calc.HaversineNM(prev.Lat, prev.Lon, route[i].Lat, route[i].Lon)
		prev = route[i]
	}
	return alongNM, calc.HaversineNM(pos.Lat, pos.Lon, fix.Lat, fix.Lon)
}

// Shortcut sends an arrival on its STAR direct to a named fix further on,
// saving up to maxSaveNM of track (the room ahead of it in the sequence)
// where it can still descend to that fix's altitude at
// ShortcutDescentFtPerNM or less, the longest such saving. It returns the
// fix and the track saved; "" when none fits (too high, too little room,
// none named). ErrNotOnProcedure on the final or in a circuit, ErrHolding
// in the hold. It goes no further than a fix named in keep: a merge point
// an arrival ahead of it still has to pass, where it follows in trail
// instead of cutting across that one's way (#788).
func (c *ArrivalController) Shortcut(maxSaveNM float64, keep []string) (string, float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.req.Circuit != nil || len(c.corners) < 3 {
		return "", 0, ErrNotOnProcedure
	}
	if c.holding != nil {
		return "", 0, ErrHolding
	}
	pos := c.last.Position
	final := len(c.corners) - 2 // align and join: never left out
	k := c.cornerAhead()
	if pos == (airport.LatLon{}) || k >= final-1 {
		return "", 0, ErrNotOnProcedure
	}
	if c.last.GroundSpeed < ShortcutMinKts {
		return "", 0, fmt.Errorf("%w: not reported flying yet", ErrNoShortcut) // no heading to turn from
	}
	// Only with a long way to go: near the end of the STAR a direct only
	// muddles the join.
	togo := 0.0
	for j, q := k, pos; j < len(c.corners); j++ {
		w := c.corners[j]
		togo += calc.HaversineNM(q.Lat, q.Lon, w.Latitude, w.Longitude)
		q = airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}
	}
	if togo < ShortcutMinToGoNM {
		return "", 0, fmt.Errorf("%w: %.0f NM to go", ErrNoShortcut, togo)
	}
	altFt := c.last.AGL + convert.MetersToFeet(c.req.Graph.Layout.Altitude)
	best, bestSave := -1, 0.0
	why := "no named fix ahead before the IAF" // why none fits: the last named one's
	along := 0.0
	prev := pos
	last := final - 1
	for j := k + 1; j < final; j++ {
		if slices.Contains(keep, c.cornerName(j)) {
			last = j // never past a merge point kept
			break
		}
	}
	for j := k; j <= last; j++ {
		w := c.corners[j]
		p := airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}
		along += calc.HaversineNM(prev.Lat, prev.Lon, p.Lat, p.Lon)
		prev = p
		if j == k || c.cornerName(j) == "" || c.pastIAF(c.cornerName(j)) {
			continue // at least one point left out; to a named fix, the IAF at the latest
		}
		direct := calc.HaversineNM(pos.Lat, pos.Lon, p.Lat, p.Lon)
		save := along - direct
		name := c.cornerName(j)
		switch {
		case save <= bestSave:
			continue
		case save > maxSaveNM:
			why = fmt.Sprintf("%s saves %.1f NM, more than the room (%.1f)", name, save, maxSaveNM)
			continue
		case !DirectWorthIt(along, direct):
			why = fmt.Sprintf("%s saves %.1f NM, not worth a call", name, save)
			continue
		case c.overAirport(pos, p):
			why = fmt.Sprintf("%s: across the field", name)
			continue
		case !c.shortcutSensible(pos, p):
			why = fmt.Sprintf("%s: too sharp a turn or too close in", name)
			continue // across the final, too sharp a turn, too close in
		case altFt-w.Altitude > direct*ShortcutDescentFtPerNM:
			why = fmt.Sprintf("%s: too high (%.0f ft for %.0f ft in %.1f NM)", name, altFt, w.Altitude, direct)
			continue // too high to make its altitude
		}
		best, bestSave = j, save
	}
	if best < 0 {
		return "", 0, fmt.Errorf("%w: %s", ErrNoShortcut, why)
	}
	plain := append([]types.SIMCONNECT_DATA_WAYPOINT(nil), c.corners[best:]...)
	names := append([]string(nil), c.cornerNames[best:]...)
	out := roundedChain(pos, plain, MaxBankDeg(*c.aircraft()))
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, c.airWaypoints(out)); err != nil {
		return "", 0, err
	}
	fix := c.cornerName(best)
	c.keepReach(plain)
	c.proc.Waypoints, c.procNext = out, 0
	c.corners, c.cornerNames, c.cornerNext, c.cornerFrom = plain, names, 0, pos
	c.vectors, c.vectored = nil, false // direct to a fix of its STAR: its own navigation
	c.note(fmt.Sprintf("direct %s: %.1f NM shorter", fix, bestSave), nil)
	return fix, bestSave, nil
}

// cornerName is corner j's fix: its name, else the procedure's fix within
// 0.3 NM of it ("" none: a computed point). c.mu held.
func (c *ArrivalController) cornerName(j int) string {
	if j < len(c.cornerNames) && c.cornerNames[j] != "" {
		return c.cornerNames[j]
	}
	w := c.corners[j]
	for _, n := range c.req.Procedure {
		if n.Ident != "" && calc.HaversineNM(w.Latitude, w.Longitude, n.Position.Lat, n.Position.Lon) < 0.3 {
			return n.Ident
		}
	}
	return ""
}

// overAirport reports a straight leg a→b passing within
// ShortcutAirportClearNM of the runway (its thresholds and its middle).
// c.mu held.
func (c *ArrivalController) overAirport(a, b airport.LatLon) bool {
	r := c.plan.Runway
	mid := airport.LatLon{Lat: (r.Primary.Threshold.Lat + r.Secondary.Threshold.Lat) / 2, Lon: (r.Primary.Threshold.Lon + r.Secondary.Threshold.Lon) / 2}
	for _, p := range []airport.LatLon{r.Primary.Threshold, r.Secondary.Threshold, mid} {
		if legDistNM(p, a, b) < ShortcutAirportClearNM {
			return true
		}
	}
	return false
}

// legDistNM is the distance from p to the leg a→b, in NM (flat earth: legs
// of tens of miles).
func legDistNM(p, a, b airport.LatLon) float64 {
	k := math.Cos(a.Lat * math.Pi / 180)
	ax, ay := 0.0, 0.0
	bx, by := (b.Lon-a.Lon)*k*60, (b.Lat-a.Lat)*60
	px, py := (p.Lon-a.Lon)*k*60, (p.Lat-a.Lat)*60
	l2 := bx*bx + by*by
	t := 0.0
	if l2 > 0 {
		t = math.Max(0, math.Min(1, (px*bx+py*by)/l2))
	}
	dx, dy := px-(ax+t*bx), py-(ay+t*by)
	return math.Hypot(dx, dy)
}

// Where a shortcut makes sense (shortcutSensible), besides keeping off the
// field (ShortcutAirportClearNM): a turn of ShortcutMaxTurnDeg at most to
// the fix, the fix ShortcutFixFromThresholdNM or more from the threshold,
// and the leg not across the final within ShortcutFinalClearNM of the
// threshold; and only with ShortcutMinToGoNM or more of the STAR left.
const (
	ShortcutMaxTurnDeg         = 60.0
	ShortcutFixFromThresholdNM = 10.0
	ShortcutFinalClearNM       = 20.0
	ShortcutMinToGoNM          = 20.0
)

// shortcutSensible reports whether direct from pos to fix makes sense
// (see the constants). c.mu held.
func (c *ArrivalController) shortcutSensible(pos, fix airport.LatLon) bool {
	thr := c.plan.End.LandingThreshold()
	if calc.HaversineNM(fix.Lat, fix.Lon, thr.Lat, thr.Lon) < ShortcutFixFromThresholdNM {
		return false
	}
	brg := calc.BearingDegrees(pos.Lat, pos.Lon, fix.Lat, fix.Lon)
	if math.Abs(headingDiff(c.last.Heading, brg)) > ShortcutMaxTurnDeg {
		return false
	}
	// The final: from the threshold out against the landing direction.
	out := offsetHeading(thr, c.plan.End.Heading+180, ShortcutFinalClearNM*1852)
	return !segmentsCross(pos, fix, thr, out)
}

// segmentsCross reports whether legs a1→a2 and b1→b2 cross (flat earth).
func segmentsCross(a1, a2, b1, b2 airport.LatLon) bool {
	k := math.Cos(a1.Lat * math.Pi / 180)
	xy := func(p airport.LatLon) (float64, float64) { return (p.Lon - a1.Lon) * k, p.Lat - a1.Lat }
	ax1, ay1 := xy(a1)
	ax2, ay2 := xy(a2)
	bx1, by1 := xy(b1)
	bx2, by2 := xy(b2)
	side := func(x1, y1, x2, y2, px, py float64) float64 { return (x2-x1)*(py-y1) - (y2-y1)*(px-x1) }
	d1, d2 := side(bx1, by1, bx2, by2, ax1, ay1), side(bx1, by1, bx2, by2, ax2, ay2)
	d3, d4 := side(ax1, ay1, ax2, ay2, bx1, by1), side(ax1, ay1, ax2, ay2, bx2, by2)
	return d1*d2 < 0 && d3*d4 < 0
}

// pastIAF reports a fix after the procedure's initial approach fix: a
// shortcut goes to the IAF at the latest (live, LKPR: TVS1442 sent direct
// PR532, a point on the approach, where ERASU was the one). False when the
// procedure marks no IAF. c.mu held.
func (c *ArrivalController) pastIAF(fix string) bool {
	iaf := -1
	at := -1
	for i, n := range c.req.Procedure {
		if n.IAF && iaf < 0 {
			iaf = i
		}
		if n.Ident == fix && at < 0 {
			at = i
		}
	}
	return iaf >= 0 && at > iaf
}

// dogLegApex is the apex of a dog-leg adding extraNM to the leg from-to,
// on the side farther from the final approach path (threshold thr, runway
// heading hdg).
func dogLegApex(from, to airport.LatLon, extraNM float64, thr airport.LatLon, hdg float64) airport.LatLon {
	apex := StretchLeg(from, to, extraNM, 1)
	if other := StretchLeg(from, to, extraNM, -1); finalDistanceNM(other, thr, hdg) > finalDistanceNM(apex, thr, hdg) {
		apex = other
	}
	return apex
}

// finalAreaNM is how far out the final approach path counts for a
// dog-leg's room: where arrivals join base and final.
const finalAreaNM = 15.0

// finalDistanceNM is how far p is from the final approach path: the
// extended centreline from the threshold thr (runway heading hdg) out to
// finalAreaNM.
func finalDistanceNM(p, thr airport.LatLon, hdg float64) float64 {
	best := math.Inf(1)
	for d := 0.0; d <= finalAreaNM; d += 0.5 {
		lat, lon := calc.DisplaceByHeading(thr.Lat, thr.Lon, hdg+180, d*1852)
		best = math.Min(best, calc.HaversineNM(p.Lat, p.Lon, lat, lon))
	}
	return best
}

// ProcedureCorners is the procedure still ahead as flown on the chart: its
// corners from where it is, fix to fix without the rounded turns (the map's
// line). Nil when not on its procedure or holding: ProcedureRoute then.
func (c *ArrivalController) ProcedureCorners() []airport.LatLon {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.holding != nil || len(c.corners) < 2 {
		return nil
	}
	ahead := c.corners[c.cornerAhead():]
	// Only when it is the way it flies: the corners and the flown waypoints
	// can part (a command that changed one, a hold left), and a straight
	// line to the final was drawn for an arrival flying its STAR or a
	// dog-leg (live: CSA1993, TVS1878). Apart: nil, the flown route.
	pos := c.last.Position
	wps := c.proc.Waypoints
	if k := c.procWaypoint(wps); pos != (airport.LatLon{}) && k < len(wps) && len(ahead) > 0 {
		flown := pathNMOf(pos, wps[k:len(wps)-1], wps[len(wps)-1])
		drawn := pathNMOf(pos, ahead[:len(ahead)-1], ahead[len(ahead)-1])
		if math.Abs(flown-drawn) > math.Max(cornersApartNM, cornersApartShare*flown) {
			return nil
		}
	}
	var out []airport.LatLon
	for _, w := range ahead {
		out = append(out, airport.LatLon{Lat: w.Latitude, Lon: w.Longitude})
	}
	return out
}

// The corners are drawn when their way is within cornersApartNM, or
// cornersApartShare of it, of the way flown (rounded turns shorten it a
// little).
const (
	cornersApartNM    = 2.0
	cornersApartShare = 0.1
)

// dogLegState is the dog-leg an approach was given: its apex (as in the
// corners), the leg it stretches and how far.
type dogLegState struct {
	apex, from, to airport.LatLon
	extraNM        float64
	// outHdg: the heading out it was given (0: none yet).
	outHdg float64
}

// dogLegResayDeg: a dog-leg lengthened on the way out is said again only
// when its heading changes by this much or more.
const dogLegResayDeg = 10.0

// keepReach keeps reachFirst (the first corner flown to, not passed by
// geometry) only while plain, the new corners, still start at that corner:
// a dog-leg put before it, or a direct past it, is passed as any other
// (live, THY869: a runway change's first point "to reach", a dog-leg's
// apex put first, rounded more than 1.5 NM inside, never reached; the
// route drawn back to it and re-planned from it for good). c.mu held.
func (c *ArrivalController) keepReach(plain []types.SIMCONNECT_DATA_WAYPOINT) {
	if !c.reachFirst || len(c.corners) == 0 || len(plain) == 0 {
		return
	}
	a, b := c.corners[0], plain[0]
	if a.Latitude != b.Latitude || a.Longitude != b.Longitude {
		c.reachFirst = false
	}
}

// goAroundWidenNM: how much wider than GoAroundOffsetNm a go-around's
// extended downwind runs (widenGoAroundDownwind).
const goAroundWidenNM = 1.5

// widenGoAroundDownwind moves the end of a go-around's extended downwind
// (ext[at]) out to GoAroundOffsetNm+goAroundWidenNM off the final (align,
// join): the arrivals it follows turn base inside it there, coming down
// to the final beside it (#1573, offline LKPR 24: AFR971 leaving 6000 ft
// on its base 2.9 NM from DLH299 on its downwind at 5000). Once: an end
// that far out already stays.
func widenGoAroundDownwind(ext []types.SIMCONNECT_DATA_WAYPOINT, at int, align, join types.SIMCONNECT_DATA_WAYPOINT) {
	if at < 0 || at >= len(ext) {
		return
	}
	d := ext[at]
	x := calc.CrossTrackMeters(join.Latitude, join.Longitude, align.Latitude, align.Longitude, d.Latitude, d.Longitude)
	more := (GoAroundOffsetNm+goAroundWidenNM)*1852 - math.Abs(x)
	if more <= 0 {
		return
	}
	hdg := calc.BearingDegrees(join.Latitude, join.Longitude, align.Latitude, align.Longitude) + 90
	if x < 0 {
		hdg += 180
	}
	ext[at].Latitude, ext[at].Longitude = calc.DisplaceByHeading(d.Latitude, d.Longitude, math.Mod(hdg, 360), more)
}
