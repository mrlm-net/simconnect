package traffic

import (
	"fmt"
	"math"
	"strings"
)

// Violations (docs/traffic-violations.md): errors our AI traffic makes for
// a controller to catch (a runway incursion at a holding point, a level
// bust, a wrong turn on the taxi route, an infringement of a control zone,
// a wrong or missed readback), and the user aircraft's own violations
// reported for an app to score (controlled airspace entered without a
// clearance, a level bust, the speed limit below FL100, a runway entered
// without a clearance, a lit stop bar crossed, the taxi route left). The
// rules are UK CAA CAP 493 (MATS Part 1) and CAP 413 (radiotelephony); the
// World keeps the settings (world.ViolationOps). Numbers no source read
// gives are marked "estimate".

// ViolationMode says where the AI traffic's errors come from.
type ViolationMode string

const (
	// ViolationsOff: none, and no player checks: the traffic as without
	// them (the zero value: "" is off too).
	ViolationsOff ViolationMode = "off"
	// ViolationsScripted: only the errors the host names (its flights and
	// shares); the player checks on.
	ViolationsScripted ViolationMode = "scripted"
	// ViolationsRandom: errors at the level's shares, seeded; the host's
	// settings on top; the player checks on.
	ViolationsRandom ViolationMode = "random"
)

// Active reports a mode that does something.
func (m ViolationMode) Active() bool { return m == ViolationsScripted || m == ViolationsRandom }

// ParseViolationMode reads a mode by its name ("" off).
func ParseViolationMode(s string) (ViolationMode, error) {
	switch m := ViolationMode(strings.TrimSpace(s)); m {
	case "", ViolationsOff:
		return ViolationsOff, nil
	case ViolationsScripted, ViolationsRandom:
		return m, nil
	}
	return ViolationsOff, fmt.Errorf("traffic: violation mode %q: off, scripted or random", s)
}

// ViolationKind is what was done wrong.
type ViolationKind string

const (
	// ViolationRunwayIncursion: past a runway holding point, or on the
	// runway, without a clearance (CAP 493 S2 Ch1 §10C.2: "the incorrect
	// presence of an aircraft ... on the protected area of a surface
	// designated for aircraft take-off and landing").
	ViolationRunwayIncursion ViolationKind = "runway_incursion"
	// ViolationLevelBust: past the cleared level (CAP 493 S1 Ch6 §10C.1:
	// at an assigned level within 200 ft of it).
	ViolationLevelBust ViolationKind = "level_bust"
	// ViolationWrongTurn: an AI crew off its taxi route at a junction.
	ViolationWrongTurn ViolationKind = "wrong_turn"
	// ViolationAirspace: controlled airspace entered without a clearance
	// (CAP 493 S1 Ch2 §2.5, Table 2).
	ViolationAirspace ViolationKind = "airspace_infringement"
	// ViolationReadback: a clearance read back wrong (CAP 413 §2.71).
	ViolationReadback ViolationKind = "readback_error"
	// ViolationMissedReadback: a clearance not read back (CAP 413 §2.69).
	ViolationMissedReadback ViolationKind = "missed_readback"
	// ViolationSpeed: above 250 kt IAS below FL100 (CAP 493 S1 Ch2 §3A).
	ViolationSpeed ViolationKind = "speed"
	// ViolationStopBar: a lit stop bar crossed (CAP 493 S2 Ch1 §11A.4:
	// controllers are not to instruct aircraft to cross one).
	ViolationStopBar ViolationKind = "stop_bar"
	// ViolationTaxiRoute: the user aircraft off the taxi route it was
	// given.
	ViolationTaxiRoute ViolationKind = "taxi_deviation"
)

// AIErrorKinds are the errors our AI traffic makes, in order.
var AIErrorKinds = []ViolationKind{ViolationRunwayIncursion, ViolationLevelBust, ViolationWrongTurn, ViolationAirspace, ViolationReadback, ViolationMissedReadback}

// PlayerViolationKinds are the user aircraft's violations checked, in
// order.
var PlayerViolationKinds = []ViolationKind{ViolationAirspace, ViolationLevelBust, ViolationSpeed, ViolationRunwayIncursion, ViolationStopBar, ViolationTaxiRoute}

// ParseViolationKind reads a kind by its name.
func ParseViolationKind(s string) (ViolationKind, error) {
	k := ViolationKind(strings.ToLower(strings.TrimSpace(s)))
	for _, x := range append(append([]ViolationKind{}, AIErrorKinds...), PlayerViolationKinds...) {
		if k == x {
			return k, nil
		}
	}
	return "", fmt.Errorf("traffic: violation kind %q not known", s)
}

// Severities of a violation (estimate: the grades are the project's, no
// source read grades them).
const (
	SeverityMinor   = "minor"
	SeverityMajor   = "major"
	SeveritySerious = "serious"
)

// AIErrorShare is the share of the chances to make error k our AI crews
// take in mode random, by the level: per departure at its holding point
// (incursion), per departure levelling off (level bust), per taxi-out
// (wrong turn), per VFR arrival (infringement), per clearance read back
// (readback errors). Estimates, all: real crews make them far more rarely
// (a game would never see one), so they are chosen to be seen now and
// then, more at simulation as the other operations' shares are.
func AIErrorShare(k ViolationKind, l WxLevel) float64 {
	by := map[ViolationKind][3]float64{
		ViolationRunwayIncursion: {0.01, 0.02, 0.04},
		ViolationLevelBust:       {0.01, 0.02, 0.04},
		ViolationWrongTurn:       {0.01, 0.03, 0.05},
		ViolationAirspace:        {0.02, 0.05, 0.1},
		ViolationReadback:        {0.005, 0.01, 0.02},
		ViolationMissedReadback:  {0.002, 0.005, 0.01},
	}
	s, ok := by[k]
	if !ok {
		return 0
	}
	switch l {
	case WxFun:
		return s[0]
	case WxSimulation:
		return s[2]
	}
	return s[1]
}

// ViolationRoll reports whether chance n of call sign cs makes error k
// (share), the same for the same seed.
func ViolationRoll(seed uint64, k ViolationKind, cs string, n int, share float64) bool {
	return share > 0 && realismRand(seed, "violation "+string(k)+" "+cs, n) < share
}

// The AI errors' sizes and times (defaults; each overridable in
// world.ViolationOps). Estimates, all.
const (
	// IncursionMeters: how far past the holding point's line a crew's
	// nose wheel goes before it stops (capped clear of the runway strip
	// by IncursionRunwayClearM).
	IncursionMeters = 15.0
	// IncursionRunwayClearM: the nose stops at least this far outside the
	// runway's edge (RunwayClearMeters past the pavement edge on top).
	IncursionRunwayClearM = 25.0
	// IncursionPastLineM: a nose this far past the line is past it (the
	// detection).
	IncursionPastLineM = 2.0
	// LevelBustOvershootFt: how far past its cleared level a crew climbs.
	LevelBustOvershootFt = 500.0
	// WrongTurnOffRouteM: an aircraft this far off its cleared route is
	// off it (the detection).
	WrongTurnOffRouteM = 25.0
	// InfringementSilentSec: a VFR crew this long in the zone without
	// calling is seen (the detection).
	InfringementSilentSec = 30.0
	// SelfCorrectSec: on a station a player works, the crew finds its own
	// error this long after it was made if the player has not.
	SelfCorrectSec = 90.0
)

// The player checks' rules (defaults; each overridable).
const (
	// LevelBustFt: an aircraft more than this off its cleared level is not
	// at it (CAP 493 S1 Ch6 §10C.1 (1): "at an assigned level provided
	// that the Mode C readout indicates 200 ft or less from that level").
	LevelBustFt = 200.0
	// LevelBustSec: that long off it, on three readouts a second apart
	// (estimate after §10C.1 (4)'s three successive readouts).
	LevelBustSec = 3.0
	// SpeedLimitKts below SpeedLimitBelowFt (pressure altitude): CAP 493
	// S1 Ch2 §3A.1 ("Aircraft flying below FL100 are required to observe,
	// with exceptions, a speed limit of 250 kt IAS").
	SpeedLimitKts     = 250.0
	SpeedLimitBelowFt = 10000.0
	// SpeedMarginKts and SpeedSec: over the limit by more than this, this
	// long (estimates).
	SpeedMarginKts = 5.0
	SpeedSec       = 5.0
	// TaxiDeviationSec: on a taxiway not on its route this long
	// (estimate).
	TaxiDeviationSec = 10.0
)

// SpeedLimitApplies reports whether the 250 kt limit applies in class cl
// to a flight of rules ("IFR", "VFR"): not in classes A and B, nor to IFR
// flights in class C (CAP 493 S1 Ch2 §3A.5 (1), (2)).
func SpeedLimitApplies(cl AirspaceClass, rules string) bool {
	switch cl {
	case "A", "B":
		return false
	case ClassC:
		return !strings.EqualFold(rules, "IFR")
	}
	return true
}

// ControlledClasses are the classes of controlled airspace a flight needs
// a clearance for: A to D (CAP 493 S1 Ch2 Table 1 note 1: "Airspace
// Classes A, C, D and E are controlled airspace"; class B, which the UK
// does not use, as controlled too; class E is left out: VFR flights need
// no clearance there, §2.5).
var ControlledClasses = []AirspaceClass{"A", "B", ClassC, ClassD}

// IASFromGround is an indicated airspeed for ground speed gs at altFt with
// no wind: the true airspeed less about 2% a thousand feet (estimate, the
// pilots' rule of thumb; the simulator's indicated airspeed is better when
// a host gives it).
func IASFromGround(gs, altFt float64) float64 {
	return gs / (1 + 0.02*math.Max(0, altFt)/1000)
}

// PressureAltitudeFt is altFt (MSL, QNH) as a flight level's pressure
// altitude for qnh hPa (0: standard): 27 ft a hectopascal (estimate, the
// rule of thumb near sea level).
func PressureAltitudeFt(altFt, qnh float64) float64 {
	if qnh <= 0 {
		return altFt
	}
	return altFt + (1013.25-qnh)*27
}

// ParamViolation on a transmission: the violation it is about (a
// ViolationKind).
const ParamViolation = "violation"

// The controllers' words for the errors, and the crews' answers.
const (
	// IntentCheckLevel: "CSA1, confirm level, cleared level is flight
	// level 240".
	IntentCheckLevel Intent = "check_level"
	// IntentZoneInfringement: "CSA1, caution, traffic believed to be you
	// in the Ruzyne control zone without clearance, confirm intentions".
	IntentZoneInfringement Intent = "zone_infringement"
	// IntentReadBackRequest: "CSA1, read back".
	IntentReadBackRequest Intent = "read_back"
)

// IncursionHold is the controller at pos stopping an aircraft past its
// holding point: "CSA1, hold position" (CAP 413 §2.69's example; read back
// "Hold position" as any hold position), marked with the violation.
func IncursionHold(pos Position, cs string) Transmission {
	return Say(Transmission{Position: pos, Callsign: cs, Intent: IntentHoldPosition, Params: map[string]string{ParamViolation: string(ViolationRunwayIncursion)}})
}

// CheckLevel is the controller at pos querying a crew past its cleared
// level: "CSA1, confirm level, cleared level is flight level 240" (CAP 413
// Ch5 §5.8 Table 2, "Confirm (level)": "Check and confirm your level", and
// CAP 493 S1 Ch6 §5C's "Cleared level is (correct cleared level)"). The
// crew reads back the level: "Flight level 240, CSA1" (estimate: no
// source read words the answer).
func CheckLevel(pos Position, cs, level string) Transmission {
	return Transmission{Position: pos, Callsign: cs, Intent: IntentCheckLevel,
		Params: map[string]string{ParamLevel: level, ParamViolation: string(ViolationLevelBust)},
		Text:   cs + ", confirm level, cleared level is " + level}
}

// ZoneInfringement is the controller at pos to a VFR crew seen in its
// control zone without a clearance: "CSA1, caution, traffic believed to be
// you in the Ruzyne control zone without clearance, confirm intentions"
// (after CAP 413 Ch5 §5.48's "CAUTION, TRAFFIC BELIEVED TO BE YOU
// APPROACHING THE (location) CONTROL ZONE, CONFIRM INTENTIONS": "in" for
// "approaching" and "without clearance" are an estimate). The crew answers
// with the call it should have made.
func ZoneInfringement(pos Position, cs, zone string) Transmission {
	where := "the control zone"
	if zone != "" {
		where = "the " + zone + " control zone"
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentZoneInfringement,
		Params: map[string]string{ParamViolation: string(ViolationAirspace), ParamNoReadback: "1"},
		Text:   cs + ", caution, traffic believed to be you in " + where + " without clearance, confirm intentions"}
}

// ReadBackRequest is the controller at pos asking for a readback not
// received: "CSA1, read back" (CAP 413 §2.69: "If a readback is not
// received the pilot/driver will be instructed to do so"; "READ BACK" is
// one of Ch2's standard words).
func ReadBackRequest(pos Position, cs string) Transmission {
	return Transmission{Position: pos, Callsign: cs, Intent: IntentReadBackRequest,
		Params: map[string]string{ParamViolation: string(ViolationMissedReadback), ParamNoReadback: "1"},
		Text:   cs + ", read back"}
}

// WrongTurn is ground at pos giving a crew off its taxi route the route on
// from where it is: "CSA1, taxi via B, F to holding point runway 24" — a
// taxi instruction, read back in full (CAP 413 §2.69 (1)); the words
// "wrong turn" are not said (estimate: no source read words it).
func WrongTurn(pos Position, cs string, taxi Transmission) Transmission {
	t := taxi
	t.Position, t.Callsign = pos, cs
	t.Params = cloneParams(taxi.Params, ParamViolation, string(ViolationWrongTurn))
	return t
}

// violationReadback is the crew's readback of the violations' own calls;
// false for others.
func violationReadback(t Transmission) (string, bool) {
	if t.Intent == IntentCheckLevel {
		return capital(t.Params[ParamLevel]), true
	}
	return "", false
}
