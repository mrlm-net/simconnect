package flight

import (
	"math"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/convert"
)

// Phase is a live flight phase of an aircraft, as a PhaseTracker reads it
// from its samples.
type Phase string

// The phases a PhaseTracker reports.
const (
	PhaseUnknown Phase = "" // no sample yet
	// PhaseParked: stopped off the runways, with the parking brake set or
	// for PhaseConfig.ParkedAfterS (also stopped at a run-up with the
	// parking brake set).
	PhaseParked Phase = "parked"
	// PhaseTaxi: on the ground, moving or briefly stopped, not on the
	// runway aligned with it.
	PhaseTaxi Phase = "taxi"
	// PhaseLineup: on a runway, aligned with one of its ends, slow (runways
	// given only).
	PhaseLineup Phase = "lineup"
	// PhaseTakeoffRoll: on the ground, fast, or on a runway aligned with
	// take-off power.
	PhaseTakeoffRoll Phase = "takeoffRoll"
	PhaseClimb       Phase = "climb"
	// PhaseTurnLeft, PhaseTurnRight: airborne in a sustained bank (Base has
	// the vertical phase under the turn).
	PhaseTurnLeft  Phase = "turnLeft"
	PhaseTurnRight Phase = "turnRight"
	PhaseCruise    Phase = "cruise"
	PhaseDescent   Phase = "descent"
	// PhaseApproach: descending low (below PhaseConfig.ApproachAGLFt), near
	// a runway when runways are given; held through level-offs.
	PhaseApproach Phase = "approach"
	// PhaseFinal: aligned with a runway end, near it, low and descending;
	// without runways: descending below NoRunwayFinalAGLFt.
	PhaseFinal Phase = "final"
	// PhaseLandingRoll: on the ground after touchdown, until slow (or off
	// the runway).
	PhaseLandingRoll Phase = "landingRoll"
	// PhaseGoAround: climbing with power from the approach or the final.
	PhaseGoAround Phase = "goAround"
)

// Airborne reports whether p is a phase in the air.
func (p Phase) Airborne() bool {
	switch p {
	case PhaseClimb, PhaseTurnLeft, PhaseTurnRight, PhaseCruise, PhaseDescent, PhaseApproach, PhaseFinal, PhaseGoAround:
		return true
	}
	return false
}

// Turn reports whether p is PhaseTurnLeft or PhaseTurnRight.
func (p Phase) Turn() bool { return p == PhaseTurnLeft || p == PhaseTurnRight }

// PilotName is p as pkg/pilot names its phases (the names pkg/checklist's
// Set.Due takes as a phase): parked, taxi and lineup "ground", takeoffRoll
// "roll", climb, cruise, descent and approach as they are, final and
// landingRoll "landing", goAround "go-around"; "" for a turn (use
// PhaseTracker.Base) and PhaseUnknown.
func (p Phase) PilotName() string {
	switch p {
	case PhaseParked, PhaseTaxi, PhaseLineup:
		return "ground"
	case PhaseTakeoffRoll:
		return "roll"
	case PhaseClimb, PhaseCruise, PhaseDescent, PhaseApproach:
		return string(p)
	case PhaseFinal, PhaseLandingRoll:
		return "landing"
	case PhaseGoAround:
		return "go-around"
	}
	return ""
}

// PhaseConfig tunes a PhaseTracker; a zero field takes its default
// (DefaultPhaseConfig). Every default is an estimate for a light aircraft
// to an airliner, not from a read source.
type PhaseConfig struct {
	// ParkedMaxKt: slower than this counts as stopped; ParkedAfterS: stopped
	// this long off the runways is parked even without the parking brake.
	ParkedMaxKt  float64
	ParkedAfterS float64
	// LineupMaxKt: on a runway aligned and at most this fast is the
	// line-up; AlignDeg: within this of a runway end's heading is aligned
	// with it on the ground; RunwayMarginM: beyond the runway's edges and
	// ends that still counts as on it.
	LineupMaxKt   float64
	AlignDeg      float64
	RunwayMarginM float64
	// TakeoffRollKt: on the ground at least this fast is the take-off
	// roll; TakeoffThrottlePct: a throttle lever at least this far is
	// take-off power (on a runway aligned, the roll from a standstill).
	TakeoffRollKt      float64
	TakeoffThrottlePct float64
	// LandingRollEndKt: the landing roll (and a rejected take-off) ends
	// below this.
	LandingRollEndKt float64
	// ClimbVSFpm, DescentVSFpm: climbing and descending from these
	// (magnitudes); a climb or descent holds down to a third of it.
	ClimbVSFpm   float64
	DescentVSFpm float64
	// TurnBankDeg: a turn from this bank; it holds down to TurnExitBankDeg.
	TurnBankDeg     float64
	TurnExitBankDeg float64
	// ApproachAGLFt: descending below this (above the ground) is the
	// approach; with runways also within ApproachNM of a threshold.
	ApproachAGLFt float64
	ApproachNM    float64
	// Final with runways: within FinalNM before a landing threshold, below
	// FinalAGLFt, heading within FinalAlignDeg of the end's, inside a cone
	// of FinalConeDeg either side of the extended centreline (at least
	// FinalMinHalfM wide), descending at least FinalVSFpm. Without runways:
	// descending below NoRunwayFinalAGLFt after the approach or a descent.
	FinalNM            float64
	FinalAGLFt         float64
	FinalAlignDeg      float64
	FinalConeDeg       float64
	FinalMinHalfM      float64
	FinalVSFpm         float64
	NoRunwayFinalAGLFt float64
	// GoAroundVSFpm: climbing at least this from the approach or the final
	// with a throttle lever at least GoAroundThrottlePct (the climb alone
	// when the sample has no engines) is a go-around; it lasts until
	// GoAroundEndFt above where it began, or it stops climbing.
	GoAroundVSFpm       float64
	GoAroundThrottlePct float64
	GoAroundEndFt       float64
	// DwellS: a new phase must hold this long (sample time) before it is
	// reported; TurnDwellS for turns, GroundDwellS between the ground and
	// the air (a bounce shorter than it is no new phase).
	DwellS       float64
	TurnDwellS   float64
	GroundDwellS float64
	// SmoothS: the vertical speed and the bank are smoothed over about
	// this long (a first-order filter) before they are judged.
	SmoothS float64
}

// DefaultPhaseConfig is the PhaseConfig a zero field takes its value from
// (estimates, see PhaseConfig).
var DefaultPhaseConfig = PhaseConfig{
	ParkedMaxKt: 1, ParkedAfterS: 30,
	LineupMaxKt: 10, AlignDeg: 10, RunwayMarginM: 5,
	TakeoffRollKt: 30, TakeoffThrottlePct: 70, LandingRollEndKt: 20,
	ClimbVSFpm: 300, DescentVSFpm: 300,
	TurnBankDeg: 10, TurnExitBankDeg: 5,
	ApproachAGLFt: 3000, ApproachNM: 10,
	FinalNM: 5, FinalAGLFt: 2000, FinalAlignDeg: 15, FinalConeDeg: 6, FinalMinHalfM: 150, FinalVSFpm: 150,
	NoRunwayFinalAGLFt: 700,
	GoAroundVSFpm:      300, GoAroundThrottlePct: 75, GoAroundEndFt: 1000,
	DwellS: 2, TurnDwellS: 3, GroundDwellS: 1, SmoothS: 1,
}

// PhaseWhere is where a PhaseTracker's last sample was among its runways
// (all "" without runways): OnRunway the runway ("06/24") it is on, on the
// ground; AlignedEnd the end ("24") it is aligned with there; FinalEnd the
// end it is on final to, airborne; NearestM the distance to the nearest
// landing threshold (0 without runways).
type PhaseWhere struct {
	OnRunway   string  `json:"onRunway,omitempty"`
	AlignedEnd string  `json:"alignedEnd,omitempty"`
	FinalEnd   string  `json:"finalEnd,omitempty"`
	NearestM   float64 `json:"nearestM,omitempty"`
}

// PhaseChange is a phase change a PhaseTracker reported: From, To, at
// sample s (its T the simulation time).
type PhaseChange struct {
	From, To Phase
	Sample   Sample
}

// PhaseTracker reads the live flight phase of an aircraft (the user's)
// from its samples (a Recorder's OnSample or Listen, or a replayed
// Track). A phase is reported only once its conditions held for the
// dwell time, and leaving a phase takes a smaller margin than entering it,
// so noise does not make it flicker. Runways (SetRunways, a pkg/airport
// layout's) are optional: with them it knows the runway it is on, the end
// it is aligned with and the final it flies; without them there is no
// line-up and the final is judged by height alone. Not safe for
// concurrent use.
type PhaseTracker struct {
	Config PhaseConfig

	runways   []airport.Runway
	phase     Phase
	base      Phase
	pending   Phase
	pendingT  float64
	still     bool
	stillT    float64
	rolledOut bool
	gaStart   float64
	where     PhaseWhere
	smoothed  bool
	vs, bank  float64 // smoothed
	lastT     float64
	listeners map[int]func(PhaseChange)
	nextL     int
}

// NewPhaseTracker returns a PhaseTracker tuned by cfg (zero fields take
// DefaultPhaseConfig's) knowing runways (nil: none).
func NewPhaseTracker(cfg PhaseConfig, runways []airport.Runway) *PhaseTracker {
	return &PhaseTracker{Config: cfg, runways: runways}
}

// SetRunways sets the runways the tracker knows (nil: none), e.g. the
// departure airport's and, later, the destination's.
func (t *PhaseTracker) SetRunways(rs []airport.Runway) { t.runways = rs }

// Phase is the phase reported last.
func (t *PhaseTracker) Phase() Phase { return t.phase }

// Base is the last phase reported that is not a turn: the climb, cruise,
// descent or approach a turn is flown in.
func (t *PhaseTracker) Base() Phase { return t.base }

// Where is where the last sample was among the runways.
func (t *PhaseTracker) Where() PhaseWhere { return t.where }

// Reset forgets the flight: the next sample sets the phase at once.
func (t *PhaseTracker) Reset() {
	t.phase, t.base, t.pending, t.still, t.rolledOut, t.where = PhaseUnknown, PhaseUnknown, PhaseUnknown, false, false, PhaseWhere{}
	t.smoothed = false
}

// smooth returns s with its vertical speed and bank smoothed.
func (t *PhaseTracker) smooth(s Sample) Sample {
	dt := s.T - t.lastT
	t.lastT = s.T
	if !t.smoothed || dt < 0 || dt > 10 {
		t.vs, t.bank, t.smoothed = s.VS, s.Bank, true
		return s
	}
	a := dt / (t.cfg(func(c PhaseConfig) float64 { return c.SmoothS }) + dt)
	t.vs += a * (s.VS - t.vs)
	t.bank += a * (s.Bank - t.bank)
	s.VS, s.Bank = t.vs, t.bank
	return s
}

// Listen calls f on each phase change (after the change); the function it
// returns removes f.
func (t *PhaseTracker) Listen(f func(PhaseChange)) (remove func()) {
	if t.listeners == nil {
		t.listeners = map[int]func(PhaseChange){}
	}
	id := t.nextL
	t.nextL++
	t.listeners[id] = f
	return func() { delete(t.listeners, id) }
}

func (t *PhaseTracker) cfg(v func(PhaseConfig) float64) float64 {
	if x := v(t.Config); x > 0 {
		return x
	}
	return v(DefaultPhaseConfig)
}

// Update reads sample s (in time order) and returns the phase and whether
// it changed at s. The first sample sets the phase at once.
func (t *PhaseTracker) Update(sample Sample) (Phase, bool) {
	s := t.smooth(sample)
	if s.OnGround && s.GS < t.cfg(func(c PhaseConfig) float64 { return c.ParkedMaxKt }) {
		if !t.still {
			t.still, t.stillT = true, s.T
		}
	} else {
		t.still = false
	}
	cand := t.classify(s)
	if t.phase == PhaseUnknown {
		t.commit(cand, sample)
		return t.phase, true
	}
	if cand == t.phase {
		t.pending = PhaseUnknown
		return t.phase, false
	}
	if cand != t.pending || s.T < t.pendingT {
		t.pending, t.pendingT = cand, s.T
	}
	if s.T-t.pendingT >= t.dwell(cand) {
		t.commit(cand, sample)
		return t.phase, true
	}
	return t.phase, false
}

func (t *PhaseTracker) dwell(p Phase) float64 {
	switch {
	case p.Airborne() != t.phase.Airborne():
		return t.cfg(func(c PhaseConfig) float64 { return c.GroundDwellS })
	case p.Turn():
		return t.cfg(func(c PhaseConfig) float64 { return c.TurnDwellS })
	}
	return t.cfg(func(c PhaseConfig) float64 { return c.DwellS })
}

func (t *PhaseTracker) commit(p Phase, s Sample) {
	from := t.phase
	if from == PhaseLandingRoll && !p.Airborne() {
		t.rolledOut = true
	}
	if p == PhaseGoAround {
		t.gaStart = s.AltFt - s.GroundFt
	}
	t.phase, t.pending = p, PhaseUnknown
	if !p.Turn() {
		t.base = p
	}
	for _, f := range t.listeners {
		f(PhaseChange{From: from, To: p, Sample: s})
	}
}

// power is the most advanced throttle lever, and whether the sample has
// engines to tell.
func power(s Sample) (float64, bool) {
	n := min(max(s.EngineCount, 0), Engines)
	if n == 0 {
		return 0, false
	}
	m := 0.0
	for i := range n {
		m = math.Max(m, s.Throttle[i])
	}
	return m, true
}

func (t *PhaseTracker) classify(s Sample) Phase {
	c := func(v func(PhaseConfig) float64) float64 { return t.cfg(v) }
	agl := s.AltFt - s.GroundFt
	t.locate(s, agl)
	cur, base := t.phase, t.base
	thr, known := power(s)
	if s.OnGround {
		if t.where.OnRunway == "" {
			t.rolledOut = false
		}
		onRwy, aligned := t.where.OnRunway != "", t.where.AlignedEnd != ""
		roll := c(func(c PhaseConfig) float64 { return c.LandingRollEndKt })
		toPower := known && thr >= c(func(c PhaseConfig) float64 { return c.TakeoffThrottlePct })
		switch {
		case cur == PhaseLandingRoll && toPower && (aligned || len(t.runways) == 0):
			return PhaseTakeoffRoll // a touch-and-go
		case (cur == PhaseLandingRoll || cur.Airborne()) && s.GS >= roll && (cur.Airborne() || onRwy || len(t.runways) == 0):
			return PhaseLandingRoll
		case cur == PhaseTakeoffRoll && (s.GS >= roll || toPower):
			return PhaseTakeoffRoll
		case cur != PhaseLandingRoll && s.GS >= c(func(c PhaseConfig) float64 { return c.TakeoffRollKt }):
			return PhaseTakeoffRoll
		case onRwy && aligned && toPower && !t.rolledOut:
			return PhaseTakeoffRoll
		case onRwy && aligned && !t.rolledOut && s.GS <= c(func(c PhaseConfig) float64 { return c.LineupMaxKt }):
			return PhaseLineup
		case t.still && !onRwy && (s.ParkingBrake || cur == PhaseParked || cur == PhaseUnknown ||
			s.T-t.stillT >= c(func(c PhaseConfig) float64 { return c.ParkedAfterS })):
			return PhaseParked
		}
		return PhaseTaxi
	}
	t.rolledOut = false
	climbVS := c(func(c PhaseConfig) float64 { return c.ClimbVSFpm })
	descVS := c(func(c PhaseConfig) float64 { return c.DescentVSFpm })
	gaVS := c(func(c PhaseConfig) float64 { return c.GoAroundVSFpm })
	if cur == PhaseTakeoffRoll || cur == PhaseLineup {
		return PhaseClimb // just lifted off
	}
	if cur == PhaseGoAround && s.VS > 0 && agl < t.gaStart+c(func(c PhaseConfig) float64 { return c.GoAroundEndFt }) {
		return PhaseGoAround
	}
	gaPower := !known || thr >= c(func(c PhaseConfig) float64 { return c.GoAroundThrottlePct })
	onApproach := cur == PhaseFinal || cur == PhaseApproach || (cur.Turn() && (base == PhaseApproach || base == PhaseFinal))
	if onApproach && s.VS >= gaVS && gaPower {
		return PhaseGoAround
	}
	finalVS := c(func(c PhaseConfig) float64 { return c.FinalVSFpm })
	wasFinal := cur == PhaseFinal || (cur.Turn() && base == PhaseFinal)
	if len(t.runways) > 0 {
		if t.where.FinalEnd != "" && (s.VS <= -finalVS || (wasFinal && s.VS < gaVS)) {
			return PhaseFinal
		}
	} else if agl <= c(func(c PhaseConfig) float64 { return c.NoRunwayFinalAGLFt }) &&
		(s.VS <= -finalVS || (wasFinal && s.VS < gaVS)) &&
		(wasFinal || base == PhaseApproach || base == PhaseDescent) {
		return PhaseFinal
	}
	bank := c(func(c PhaseConfig) float64 { return c.TurnBankDeg })
	exit := c(func(c PhaseConfig) float64 { return c.TurnExitBankDeg })
	switch {
	case s.Bank >= bank || (cur == PhaseTurnRight && s.Bank >= exit):
		return PhaseTurnRight
	case s.Bank <= -bank || (cur == PhaseTurnLeft && s.Bank <= -exit):
		return PhaseTurnLeft
	}
	near := len(t.runways) == 0 || t.where.NearestM <= c(func(c PhaseConfig) float64 { return c.ApproachNM })*1852
	if agl <= c(func(c PhaseConfig) float64 { return c.ApproachAGLFt }) && near &&
		(s.VS <= -descVS || ((base == PhaseApproach || base == PhaseFinal) && s.VS < climbVS)) {
		return PhaseApproach
	}
	switch {
	case s.VS >= climbVS || (base == PhaseClimb || base == PhaseGoAround) && s.VS >= climbVS/3:
		return PhaseClimb
	case s.VS <= -descVS || base == PhaseDescent && s.VS <= -descVS/3:
		return PhaseDescent
	}
	return PhaseCruise
}

// locate sets t.where for s.
func (t *PhaseTracker) locate(s Sample, agl float64) {
	t.where = PhaseWhere{}
	c := func(v func(PhaseConfig) float64) float64 { return t.cfg(v) }
	margin := c(func(c PhaseConfig) float64 { return c.RunwayMarginM })
	bestFinal := math.Inf(1)
	for _, r := range t.runways {
		along, right := offsets(r.Center, r.Heading, s.Lat, s.Lon)
		ends := [2]airport.RunwayEnd{r.Primary, r.Secondary}
		if s.OnGround && math.Abs(along) <= r.Length/2+margin && math.Abs(right) <= r.Width/2+margin {
			if t.where.OnRunway == "" {
				t.where.OnRunway = r.Name()
				for _, e := range ends {
					if math.Abs(angleOff(s.Heading, e.Heading)) <= c(func(c PhaseConfig) float64 { return c.AlignDeg }) {
						t.where.AlignedEnd = e.Name
					}
				}
			}
		}
		for _, e := range ends {
			thr := e.LandingThreshold()
			past, side := offsets(thr, e.Heading, s.Lat, s.Lon)
			d := math.Hypot(past, side)
			if t.where.NearestM == 0 || d < t.where.NearestM {
				t.where.NearestM = d
			}
			if s.OnGround {
				continue
			}
			before := -past
			cone := math.Max(c(func(c PhaseConfig) float64 { return c.FinalMinHalfM }),
				math.Max(before, 0)*math.Tan(c(func(c PhaseConfig) float64 { return c.FinalConeDeg })*math.Pi/180))
			if before <= c(func(c PhaseConfig) float64 { return c.FinalNM })*1852 && past <= r.Length-e.DisplacedM &&
				math.Abs(side) <= cone && agl <= c(func(c PhaseConfig) float64 { return c.FinalAGLFt }) &&
				math.Abs(angleOff(s.Heading, e.Heading)) <= c(func(c PhaseConfig) float64 { return c.FinalAlignDeg }) &&
				math.Abs(side) < bestFinal {
				t.where.FinalEnd, bestFinal = e.Name, math.Abs(side)
			}
		}
	}
}

// offsets is (lat, lon) from p along heading h (degrees true): metres
// ahead and metres right (flat, exact enough within a few kilometres).
func offsets(p airport.LatLon, h, lat, lon float64) (ahead, right float64) {
	x, z := convert.LatLonToOffset(p.Lat, p.Lon, lat, lon)
	r := h * math.Pi / 180
	return x*math.Sin(r) + z*math.Cos(r), x*math.Cos(r) - z*math.Sin(r)
}

// angleOff is a less b in degrees, −180…180.
func angleOff(a, b float64) float64 {
	d := math.Mod(a-b+540, 360)
	if d < 0 {
		d += 360
	}
	return d - 180
}
