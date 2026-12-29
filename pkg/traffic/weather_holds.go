package traffic

import (
	"fmt"
	"hash/fnv"
	"strings"
	"time"
)

// Holding for the weather, holding fuel and diversions (weather operations,
// step 2): an arrival whose runway is below its minima, under a storm cell
// or out of its wind limits holds for the weather to improve (UK CAA
// CAP 493 S3 Ch1 §17, S1 Ch4 §13B), runs short of holding fuel, and
// diverts or, with nowhere left to go, declares MINIMUM FUEL and then
// MAYDAY FUEL (CAP 493 S1 Ch4 §10A). The World keeps who holds and why
// (world/weather_holds.go); the rules and the numbers are here. Numbers no
// source read gives are marked "estimate".

// ApproachCat is the lowest approach an aircraft (its crew and equipment)
// may fly: CAT I, II, IIIA, IIIB or IIIC (GCAA CAAP 44, definitions).
type ApproachCat string

const (
	CatI    ApproachCat = "I"
	CatII   ApproachCat = "II"
	CatIIIA ApproachCat = "IIIA"
	CatIIIB ApproachCat = "IIIB"
	// CatIIIC: no RVR limit (CAAP 44: "no Runway Visual Range
	// limitations"); also an aircraft whose category is not set, so that
	// without capabilities nothing holds for its minima.
	CatIIIC ApproachCat = "IIIC"
)

// ParseApproachCat reads a category: "I", "CAT II", "IIIa", "3B" …; "III"
// is IIIB, "" IIIC (none set).
func ParseApproachCat(s string) (ApproachCat, error) {
	t := strings.ToUpper(strings.Join(strings.Fields(s), ""))
	t = strings.TrimPrefix(t, "CAT")
	switch t {
	case "1":
		t = "I"
	case "2":
		t = "II"
	case "3", "III":
		t = "IIIB"
	case "3A":
		t = "IIIA"
	case "3B":
		t = "IIIB"
	case "3C":
		t = "IIIC"
	}
	switch c := ApproachCat(t); c {
	case CatI, CatII, CatIIIA, CatIIIB, CatIIIC:
		return c, nil
	case "":
		return CatIIIC, nil
	}
	return "", fmt.Errorf("traffic: approach category %q: I, II, IIIA, IIIB or IIIC", s)
}

// MinRVRM is the least RVR (m) the category lands in (GCAA CAAP 44,
// definitions of the precision approach runways): CAT I 550 m, CAT II
// 300 m, CAT IIIA 175 m, CAT IIIB 50 m, CAT IIIC none (0). The decision
// heights are not used: the ceiling is not a runway's minimum here.
func (c ApproachCat) MinRVRM() float64 {
	switch c {
	case CatI:
		return 550 // CAAP 44: "a Runway Visual Range not less than 550 m"
	case CatII:
		return 300 // CAAP 44: "not less than 300 m"
	case CatIIIA:
		return 175 // CAAP 44: "not less than 175 m"
	case CatIIIB:
		return 50 // CAAP 44: "less than 175 m but not less than 50 m"
	}
	return 0
}

// Below reports an RVR (m, 0 unknown) under the category's minimum.
func (c ApproachCat) Below(rvrM float64) bool { return rvrM > 0 && rvrM < c.MinRVRM() }

// WxHoldReason is why an arrival cannot land: what it holds for.
type WxHoldReason string

const (
	WxHoldNone WxHoldReason = ""
	// WxHoldMinima: the RVR of its runway below its category's minimum.
	WxHoldMinima WxHoldReason = "minima"
	// WxHoldCell: a storm cell over the field or the final of its runway.
	WxHoldCell WxHoldReason = "cell"
	// WxHoldSurface: every runway closed by its surface (RWYCC 0).
	WxHoldSurface WxHoldReason = "surface"
	// WxHoldWind: no runway end open within the wind limits.
	WxHoldWind WxHoldReason = "wind"
)

// The hold wind limits: gusts included, a crew's, wider than the runway
// selection's (nav.DefaultMaxCrosswindKts): estimate.
const (
	WxHoldCrosswindKts = 35.0 // estimate
	WxHoldTailwindKts  = 10.0 // estimate
)

// Holding fuel and the decisions on it. A holding aircraft has its holding
// fuel: the minutes it can hold before it must leave for its alternate
// (CAP 493 S1 Ch4 §10A.1: with the delay the pilot decides to continue or
// divert). The amounts are estimates (no source read gives them); the
// steps are CAP 493's.
const (
	// WxAskDelayMin: this much holding fuel left, the crew asks for the
	// estimated delay (§10A.1, S3 Ch1 §16.2: "at the request of a pilot …
	// a general indication of the likely delay"): estimate.
	WxAskDelayMin = 10.0
	// WxCommittedMin: a crew committed to land here (MINIMUM FUEL, §10A.2:
	// no diversion left) holds this much longer above its final reserve
	// before it must declare MAYDAY FUEL (§10A.6, §10A.8): estimate (its
	// alternate fuel, kept).
	WxCommittedMin = 20.0
	// WxUnknownDelayMin: the general indication of a delay not determined
	// (§10A.5: "based on the best information available"): estimate.
	WxUnknownDelayMin = 30.0
	// WxEATFrom: an expected approach time is given only for a delay this
	// long or more (CAP 493 S3 Ch1 §16.2: "EATs shall not normally be
	// issued when the delay is expected to be less than 20 minutes").
	WxEATFrom = 20 * time.Minute
	// WxReleaseGap: the weather better, the holding aircraft are released
	// from the bottom (S3 Ch1 §15.4) this far apart at an airport:
	// estimate (a little more than 6 NM on final at 160 kt).
	WxReleaseGap = 3 * time.Minute
	// WxClearHold: the trigger must stay clear this long before the first
	// is released, so a value hovering at a minimum does not hold and
	// release on and off: estimate.
	WxClearHold = 2 * time.Minute
)

// HoldingFuelMin is an aircraft's holding fuel (minutes), the same for the
// same seed and call sign: by its wake category, light 30–60, medium
// 30–60, heavy and super 45–90 (estimate: a game's spread, not a fuel
// policy's).
func HoldingFuelMin(seed uint64, callsign, model string) float64 {
	h := fnv.New64a()
	fmt.Fprintf(h, "%d %s", seed, strings.ToUpper(callsign))
	f := float64(h.Sum64()%1000) / 1000
	lo, span := 30.0, 30.0
	switch WakeFor(model).ICAO {
	case WakeHeavy, WakeSuper:
		lo, span = 45, 45
	}
	return float64(int(lo + f*span))
}

// WxFuelStep is where a holding crew is with its fuel.
type WxFuelStep string

const (
	WxFuelHolding  WxFuelStep = "holding"     // holding fuel left
	WxFuelAsked    WxFuelStep = "delayAsked"  // asked for the delay (WxAskDelayMin)
	WxFuelDiverted WxFuelStep = "diverting"   // left for its alternate
	WxFuelMinimum  WxFuelStep = "minimumFuel" // MINIMUM FUEL: committed, no diversion
	WxFuelMayday   WxFuelStep = "maydayFuel"  // MAYDAY FUEL: priority
)

// WxFuelNext is the next step of a crew at step with left minutes of
// holding fuel (negative: past it; committed minutes counted after
// MINIMUM FUEL), canDivert an alternate it can land at, delayMin ATC's
// estimated delay (minutes) once told: the step it takes now, the same
// when none.
//
//   - holding, left ≤ WxAskDelayMin: asks for the delay (§10A.1);
//   - holding or asked, left ≤ 0: diverts when it can (§10A.1), else
//     MINIMUM FUEL (§10A.2: no diversion options left);
//   - minimum fuel, committed out or the delay told longer than
//     WxCommittedMin: MAYDAY FUEL (§10A.6, §10A.8).
func WxFuelNext(step WxFuelStep, left, committedLeft float64, canDivert bool, delayMin float64) WxFuelStep {
	switch step {
	case WxFuelHolding, WxFuelAsked:
		if left <= 0 {
			if canDivert {
				return WxFuelDiverted
			}
			return WxFuelMinimum
		}
		if step == WxFuelHolding && left <= WxAskDelayMin {
			return WxFuelAsked
		}
	case WxFuelMinimum:
		if committedLeft <= 0 || delayMin > WxCommittedMin {
			return WxFuelMayday
		}
	}
	return step
}
