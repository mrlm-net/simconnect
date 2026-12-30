package traffic

import (
	"fmt"
	"strings"
	"time"
)

// Weather operations: what real-life weather does to an airport's
// operations beyond the wind and the spacing on final (conditions.go).
// Low visibility procedures are prepared and declared by the visibility
// and the cloud (GCAA CAAP 44), the runway's surface is reported per third
// (UK CAA CAP 493 Section 2 Chapter 7) and storm cells are flown around
// (Airbus Safety First #22, "Optimum use of the weather radar"). The World
// keeps the operator's settings (world.WeatherOps); the rules are here.
// Numbers no source read gives are marked "estimate".

// WxMode says where the weather operations take their weather from.
type WxMode string

const (
	// WxOff: no weather operations, the traffic as without them (the zero
	// value: "" is off too).
	WxOff WxMode = "off"
	// WxFromSim: low visibility procedures and the runway's surface from the
	// simulator's visibility, cloud and precipitation (nav.Weather).
	WxFromSim WxMode = "fromSim"
	// WxScripted: cells, RVR, ceiling and runway state as the game sets them.
	WxScripted WxMode = "scripted"
	// WxRandom: storms and fog generated for each airport, by the level,
	// the same for the same seed.
	WxRandom WxMode = "random"
)

// Active reports a mode that does something.
func (m WxMode) Active() bool { return m == WxFromSim || m == WxScripted || m == WxRandom }

// ParseWxMode reads a mode by its name ("" off).
func ParseWxMode(s string) (WxMode, error) {
	switch m := WxMode(strings.TrimSpace(s)); m {
	case "", WxOff:
		return WxOff, nil
	case WxFromSim, WxScripted, WxRandom:
		return m, nil
	}
	return WxOff, fmt.Errorf("traffic: weather mode %q: off, fromSim, scripted or random", s)
}

// WxLevel is how hard the generated weather is (WxRandom): the game's
// difficulty words.
type WxLevel string

const (
	WxFun        WxLevel = "fun"
	WxStandard   WxLevel = "standard" // also ""
	WxSimulation WxLevel = "simulation"
)

// ParseWxLevel reads a level by its name ("" standard).
func ParseWxLevel(s string) (WxLevel, error) {
	switch l := WxLevel(strings.TrimSpace(s)); l {
	case "", WxStandard:
		return WxStandard, nil
	case WxFun, WxSimulation:
		return l, nil
	}
	return WxStandard, fmt.Errorf("traffic: weather level %q: fun, standard or simulation", s)
}

// LVPMode is the operator's word on low visibility procedures: "auto" (""
// too) by the RVR and the ceiling (LVPTracker), "on" in force whatever the
// weather, "off" never.
type LVPMode string

const (
	LVPAuto LVPMode = "auto"
	LVPOn   LVPMode = "on"
	LVPOff  LVPMode = "off"
)

// ParseLVPMode reads an LVP mode ("" auto).
func ParseLVPMode(s string) (LVPMode, error) {
	switch m := LVPMode(strings.TrimSpace(s)); m {
	case "", LVPAuto:
		return LVPAuto, nil
	case LVPOn, LVPOff:
		return m, nil
	}
	return LVPAuto, fmt.Errorf("traffic: lvp %q: auto, on or off", s)
}

// LVPPhase is where an aerodrome is with its low visibility procedures.
type LVPPhase uint8

const (
	// LVPNone: normal operations.
	LVPNone LVPPhase = iota
	// LVPPreparing: the visibility about 1000 m RVR and falling: non-
	// essential vehicles withdrawn from the manoeuvring area, the ILS
	// sensitive area cleared of all traffic (GCAA CAAP 44 §8.4). Not
	// announced: departures hold at the ILS holding points already.
	LVPPreparing
	// LVPInForce: RVR 600 m or a ceiling of 200 ft: the withdrawal
	// completed, everything on the manoeuvring area under ATC's specific
	// control (CAAP 44 §8.4, §11.1), the Category II/III safeguards in
	// place (§11.2); declared to the pilots (§12.1; UK CAA CAP 493 Section 2
	// Chapter 1 §6B: "Controllers shall advise pilots of the implementation
	// and subsequent cancellation of LVP").
	LVPInForce
)

var lvpPhaseNames = [...]string{"none", "preparing", "in force"}

func (p LVPPhase) String() string {
	if int(p) < len(lvpPhaseNames) {
		return lvpPhaseNames[p]
	}
	return "unknown"
}

// MarshalText makes the phase its name in JSON.
func (p LVPPhase) MarshalText() ([]byte, error) { return []byte(p.String()), nil }

// The LVP thresholds (GCAA CAAP 44): preparation at about 1000 m RVR
// (§8.4), in force at 600 m RVR or a 200 ft ceiling (§8.4, §11.1). The way
// back out is wider, so an RVR hovering at a threshold does not switch the
// procedures on and off: CAAP 44 §12.3 warns of misunderstandings "during
// periods when the procedures are being introduced or withdrawn" and of
// safeguards left in place through "a temporary improvement".
const (
	LVPPrepareRVRM      = 1000.0 // CAAP 44 §8.4 "about 1000 m RVR"
	LVPInForceRVRM      = 600.0  // CAAP 44 §8.4, §11.1
	LVPInForceCeilingFt = 200.0  // CAAP 44 §8.4, §11.1
	LVPPrepareCeilingFt = 300.0  // estimate: no source gives the preparation's cloud
	// Cancelled (in force → out) only at LVPCancelRVRM and
	// LVPCancelCeilingFt or better, held for LVPCancelHold.
	LVPCancelRVRM      = 800.0 // estimate
	LVPCancelCeilingFt = 300.0 // estimate
	// The preparation ends at LVPPrepCancelRVRM and LVPPrepCancelCeilingFt
	// or better, held for LVPCancelHold.
	LVPPrepCancelRVRM      = 1500.0 // estimate
	LVPPrepCancelCeilingFt = 500.0  // estimate
	LVPCancelHold          = 10 * time.Minute
	// LVPCancelHold: estimate; CAAP 44 §12.3 (safeguards kept through a
	// temporary improvement) is the reason, not the number.
)

// LVPPhaseFor is the phase the RVR (m) and the ceiling (ft) call for as
// they get worse: 0 is unknown (taken as good).
func LVPPhaseFor(rvrM, ceilingFt float64) LVPPhase {
	switch {
	case rvrM > 0 && rvrM <= LVPInForceRVRM, ceilingFt > 0 && ceilingFt <= LVPInForceCeilingFt:
		return LVPInForce
	case rvrM > 0 && rvrM <= LVPPrepareRVRM, ceilingFt > 0 && ceilingFt <= LVPPrepareCeilingFt:
		return LVPPreparing
	}
	return LVPNone
}

// lvpEasedTo is the phase the RVR and ceiling let phase p ease to (p when
// not better enough).
func lvpEasedTo(p LVPPhase, rvrM, ceilingFt float64) LVPPhase {
	good := func(rvr, ceil float64) bool {
		return (rvrM <= 0 || rvrM >= rvr) && (ceilingFt <= 0 || ceilingFt >= ceil)
	}
	switch {
	case p == LVPInForce && good(LVPPrepCancelRVRM, LVPPrepCancelCeilingFt):
		return LVPNone
	case p == LVPInForce && good(LVPCancelRVRM, LVPCancelCeilingFt):
		return LVPPreparing
	case p == LVPPreparing && good(LVPPrepCancelRVRM, LVPPrepCancelCeilingFt):
		return LVPNone
	}
	return p
}

// LVPTracker keeps an aerodrome's LVP phase through the weather's changes:
// worse at once, better only after LVPCancelHold of better weather. The
// zero value is LVPNone.
type LVPTracker struct {
	Phase LVPPhase
	// easing: since when the weather has let the phase ease (zero: not).
	easing time.Time
}

// Update feeds the RVR and ceiling at now; it reports whether the phase
// changed (Phase is the new one).
func (t *LVPTracker) Update(now time.Time, rvrM, ceilingFt float64) bool {
	if w := LVPPhaseFor(rvrM, ceilingFt); w > t.Phase {
		t.Phase, t.easing = w, time.Time{}
		return true
	}
	to := lvpEasedTo(t.Phase, rvrM, ceilingFt)
	if to >= t.Phase {
		t.easing = time.Time{}
		return false
	}
	if t.easing.IsZero() {
		t.easing = now
		return false
	}
	if now.Sub(t.easing) < LVPCancelHold {
		return false
	}
	t.Phase, t.easing = to, time.Time{}
	return true
}

// Set puts the phase as the operator declares it (LVPOn, LVPOff), whatever
// the weather; it reports a change.
func (t *LVPTracker) Set(p LVPPhase) bool {
	t.easing = time.Time{}
	if t.Phase == p {
		return false
	}
	t.Phase = p
	return true
}

// RunwayState is a runway's surface as the aerodrome reports it (UK CAA
// CAP 493 Section 2 Chapter 7, the ICAO Global Reporting Format): a runway
// condition code per third, in the direction of take-off or landing
// (§2.4), the surface of each third and the braking action.
type RunwayState struct {
	// RWYCC: the runway condition code of each third, 6 (dry) to 0 (braking
	// minimal to non-existent), first the third landed on first (RCAM,
	// CAP 493 S2 Ch7 Table 4). All three are given.
	RWYCC [3]int `json:"rwycc"`
	// Descriptor: each third's surface in the reporting terms (CAP 493 S2
	// Ch7 Tables 1, 2): "dry", "wet", "standing water", "slush", "ice" …;
	// "" the RCAM's term for its code (RWYCCDescriptor). "Contaminated" is
	// never said (Table 1: "not to be used in RTF phraseology").
	Descriptor [3]string `json:"descriptor,omitempty"`
	// Braking: a pilot report of braking action ("good", "medium", "poor"
	// …); "" the RCAM's for the worst third (RWYCCBraking).
	Braking string `json:"braking,omitempty"`
}

// Valid reports codes 0 to 6.
func (s RunwayState) Valid() bool {
	for _, c := range s.RWYCC {
		if c < 0 || c > 6 {
			return false
		}
	}
	return true
}

// Reversed is the state seen from the other end: the thirds the other way.
func (s RunwayState) Reversed() RunwayState {
	s.RWYCC[0], s.RWYCC[2] = s.RWYCC[2], s.RWYCC[0]
	s.Descriptor[0], s.Descriptor[2] = s.Descriptor[2], s.Descriptor[0]
	return s
}

// Worst is the lowest code of the three.
func (s RunwayState) Worst() int { return min(s.RWYCC[0], s.RWYCC[1], s.RWYCC[2]) }

// Closed reports a third at RWYCC 0: braking minimal to non-existent or
// directional control uncertain (RCAM): the runway is closed (UK runways
// with compacted snow and ice "are not normally made available for use",
// CAP 493 S2 Ch7 §7.1).
func (s RunwayState) Closed() bool { return s.Worst() == 0 }

// Surface is the state as the spacing and the runway occupancy take it
// (RunwaySurface: ArrivalSpacing, RunwayOccupancyIn): RWYCC 6 dry, 5 wet,
// 4 and below contaminated. Estimate: the RCAM's codes put onto the
// existing three surfaces (wet: 15 % longer on the runway, contaminated:
// 40 % and a mile more on final).
func (s RunwayState) Surface() RunwaySurface {
	switch w := s.Worst(); {
	case w >= 6:
		return RunwayDry
	case w == 5:
		return RunwayWet
	}
	return RunwayContaminated
}

// RWYCCDescriptor is a surface the RCAM (CAP 493 S2 Ch7 Table 4) gives
// for a code, its first: 6 dry, 5 wet, 4 compacted snow, 3 slippery wet,
// 2 standing water, 1 ice, 0 wet ice.
func RWYCCDescriptor(code int) string {
	switch code {
	case 6:
		return "dry"
	case 5:
		return "wet"
	case 4:
		return "compacted snow"
	case 3:
		return "slippery wet"
	case 2:
		return "standing water"
	case 1:
		return "ice"
	}
	return "wet ice"
}

// RWYCCBraking is the braking action a pilot reports for a code (RCAM,
// CAP 493 S2 Ch7 Table 4): "" for 6 (dry: none reported), "good" 5, "good
// to medium" 4, "medium" 3, "medium to poor" 2, "poor" 1, "less than
// poor" 0.
func RWYCCBraking(code int) string {
	switch code {
	case 6:
		return ""
	case 5:
		return "good"
	case 4:
		return "good to medium"
	case 3:
		return "medium"
	case 2:
		return "medium to poor"
	case 1:
		return "poor"
	}
	return "less than poor"
}

// DescriptorOf is third i's surface as said: its Descriptor, else the
// RCAM's; never "contaminated" (CAP 493 S2 Ch7 Table 1).
func (s RunwayState) DescriptorOf(i int) string {
	d := strings.ToLower(strings.TrimSpace(s.Descriptor[i]))
	if d == "" || strings.Contains(d, "contaminat") {
		return RWYCCDescriptor(s.RWYCC[i])
	}
	return d
}

// BrakingSaid is the braking action said: Braking, else the RCAM's for the
// worst third ("" none: dry).
func (s RunwayState) BrakingSaid() string {
	if b := strings.ToLower(strings.TrimSpace(s.Braking)); b != "" {
		return b
	}
	return RWYCCBraking(s.Worst())
}

// Said is the state as said on the ATIS and the radio, in the direction
// of use, the thirds in order (CAP 493 S2 Ch7 §2.4, §2.5 a, b): "runway 24
// condition code 5 5 2, wet, wet, standing water, braking action medium
// to poor". The wording is the project's: CAP 493 points to CAP 413 for
// the phraseology, not read here.
func (s RunwayState) Said(runway string) string {
	out := fmt.Sprintf("runway %s condition code %d %d %d", runway, s.RWYCC[0], s.RWYCC[1], s.RWYCC[2])
	d0, d1, d2 := s.DescriptorOf(0), s.DescriptorOf(1), s.DescriptorOf(2)
	if d0 == d1 && d1 == d2 {
		out += ", " + d0
	} else {
		out += ", " + d0 + ", " + d1 + ", " + d2
	}
	if b := s.BrakingSaid(); b != "" {
		out += ", braking action " + b
	}
	return out
}

// RunwayStateFrom is the state the simulator's weather suggests (WxFromSim):
// rain wet (RWYCC 5, RCAM "WET" up to 3 mm), snow or rain at or below 0 °C
// RWYCC 3 (estimate: the RCAM's "more than 3 mm" of dry or wet snow;
// SimConnect gives no depth); ok false for none (dry).
func RunwayStateFrom(s RunwaySurface) (RunwayState, bool) {
	switch s {
	case RunwayWet:
		return RunwayState{RWYCC: [3]int{5, 5, 5}}, true
	case RunwayContaminated:
		return RunwayState{RWYCC: [3]int{3, 3, 3}, Descriptor: [3]string{"wet snow", "wet snow", "wet snow"}}, true
	}
	return RunwayState{}, false
}

// WxShear is wind shear on a runway's final or climb-out (weather_shear.go):
// as set (WeatherOps.WindShear: there until taken out) or reported by a
// crew, with the report's items (UK CAA CAP 493 S2 Ch4 §5.3): the warning,
// the height, the time and the effect.
type WxShear struct {
	Runway  string  `json:"runway"`
	LossKts float64 `json:"lossKts,omitempty"` // airspeed lost (negative: gained)
	AtFt    float64 `json:"atFt,omitempty"`    // height above the runway
	Text    string  `json:"text,omitempty"`    // as reported
	// At: when it was met (a report; zero: as set). Type: the reporting
	// aircraft's type as said ("A320"; "" none). Departure: on the
	// climb-out, else on the final.
	At        time.Time `json:"at,omitzero"`
	Type      string    `json:"type,omitempty"`
	Departure bool      `json:"departure,omitempty"`
}
