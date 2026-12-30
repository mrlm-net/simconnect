package vfr

import (
	"math"
	"time"
)

// RunwayKeeper steers an aircraft rolling on a runway along its
// centreline with the rudder (in a light aircraft the nose wheel follows
// it) and holds the aileron into a crosswind: for a take-off roll up to
// lift-off and a landing rollout after touchdown. It runs on samples the
// host reads (KeeperSample) and returns the controls to set
// (KeeperControls); sending them is the host's (RunwayKeeper.Send on
// Windows). It is active only on the ground, on the runway and between
// MinKt and lift-off.
//
// Rudder: the heading wanted points back at the centreline from the
// cross-track (an aim point LookaheadS seconds ahead at the ground speed,
// at least LookaheadMinM, the correction at most MaxCorrectionDeg), and
// the rudder is the heading error times HeadingGain, damped by the yaw
// rate times YawRateGain, plus a held rudder (TrimGain, at most MaxTrim)
// built up near the centreline for a crosswind's steady weathervaning.
// The rudder's authority grows with speed, so the gains are scaled down
// above GainRefKt and up below it (at most MaxGainScale). The rudder moves
// at most RudderRatePerS.
//
// Aileron: into the wind, in proportion to the crosswind up to
// FullCrosswindKt, full at or below AileronFullKt and eased off to none
// at AileronNoneKt (the usual crosswind technique: full into wind at the
// start of the roll, less as speed builds).
//
// The gains, speeds and limits are estimates, not from a read source:
// tuned against a simple offline model of a rolling light single (the
// tests' rollSim), not in the simulator. Live tuning for the C172 is open.
type RunwayKeeper struct {
	Runway Runway
	// MinKt: active from this ground speed (0: DefaultKeeperMinKt).
	MinKt float64
	// HeadingGain: rudder (−1…1) per degree of heading error; YawRateGain
	// per degree a second of yaw rate (0: the defaults).
	HeadingGain float64
	YawRateGain float64
	// TrimGain: the held rudder (a crosswind's weathervaning) built up per
	// degree-second of heading error, at most MaxTrim (0: the defaults).
	TrimGain float64
	MaxTrim  float64
	// GainRefKt: the speed the gains are for; MaxGainScale caps their
	// scaling below it (0: the defaults).
	GainRefKt    float64
	MaxGainScale float64
	// LookaheadS, LookaheadMinM: the aim point ahead on the centreline;
	// MaxCorrectionDeg: the largest heading off the runway's to regain it
	// (0: the defaults).
	LookaheadS       float64
	LookaheadMinM    float64
	MaxCorrectionDeg float64
	// RudderRatePerS: the most the rudder moves a second, of its full
	// travel 1 (0: the default).
	RudderRatePerS float64
	// AileronFullKt, AileronNoneKt: the airspeeds the into-wind aileron is
	// full at and gone at; FullCrosswindKt: the crosswind that gets full
	// aileron (0: the defaults). NoAileron: leave the aileron alone.
	AileronFullKt   float64
	AileronNoneKt   float64
	FullCrosswindKt float64
	NoAileron       bool
	// SideMarginM: how far beyond the runway's edge it still counts as on
	// the runway (0: the default).
	SideMarginM float64

	last     KeeperSample
	haveLast bool
	rudder   float64
	trim     float64
	active   bool
}

// RunwayKeeper defaults (estimates, untuned live).
const (
	DefaultKeeperMinKt       = 5.0
	DefaultHeadingGain       = 0.12 // full rudder at about 8° of heading error at GainRefKt
	DefaultYawRateGain       = 0.04
	DefaultTrimGain          = 0.03
	DefaultMaxTrim           = 0.6
	DefaultGainRefKt         = 30.0
	DefaultMaxGainScale      = 2.0
	DefaultLookaheadS        = 2.0
	DefaultLookaheadMinM     = 30.0
	DefaultMaxCorrectionDeg  = 10.0
	DefaultRudderRatePerS    = 2.0
	DefaultAileronFullKt     = 10.0
	DefaultAileronNoneKt     = 55.0
	DefaultFullCrosswindKt   = 15.0
	DefaultKeeperSideMarginM = 5.0
	// keeperMaxDt caps the time between samples the rate limit and the
	// yaw-rate estimate allow for.
	keeperMaxDt = time.Second
	// trimWithinM: the held rudder builds up only this close to the
	// centreline (not while regaining it, which would overshoot).
	trimWithinM = 3.0
)

// KeeperSample is one reading of the aircraft for the RunwayKeeper.
type KeeperSample struct {
	Time        time.Time `json:"time"`
	Lat         float64   `json:"lat"`
	Lon         float64   `json:"lon"`
	HeadingTrue float64   `json:"headingTrue"`
	GSKt        float64   `json:"gsKt"`
	IASKt       float64   `json:"iasKt"`
	OnGround    bool      `json:"onGround"`
	// YawRateDeg: degrees a second, nose right positive (ROTATION
	// VELOCITY BODY Y in degrees); with HaveYawRate false it is taken
	// from the heading change between samples.
	YawRateDeg  float64 `json:"yawRateDeg,omitempty"`
	HaveYawRate bool    `json:"haveYawRate,omitempty"`
	// WindDirTrue, WindKt: the wind at the aircraft, from (AMBIENT WIND
	// DIRECTION, AMBIENT WIND VELOCITY).
	WindDirTrue float64 `json:"windDirTrue"`
	WindKt      float64 `json:"windKt"`
}

// KeeperControls is what the RunwayKeeper asks for: Rudder right positive
// and Aileron right (stick right) positive, each −1…1. Active false: it is
// not steering (Rudder and Aileron 0); Released: it stopped steering at
// this sample, so the host centres the controls once.
type KeeperControls struct {
	Rudder   float64 `json:"rudder"`
	Aileron  float64 `json:"aileron"`
	Active   bool    `json:"active"`
	Released bool    `json:"released,omitempty"`
	// CrossTrackM: metres right of the centreline; HeadingErrDeg: the
	// heading less the one wanted; CrosswindKt: the wind from the right
	// positive. For display and tests.
	CrossTrackM   float64 `json:"crossTrackM"`
	HeadingErrDeg float64 `json:"headingErrDeg"`
	CrosswindKt   float64 `json:"crosswindKt"`
}

// NewRunwayKeeper returns a RunwayKeeper for runway end r.
func NewRunwayKeeper(r Runway) *RunwayKeeper { return &RunwayKeeper{Runway: r} }

// Reset forgets the steering: the next Update starts with the rudder
// centred.
func (k *RunwayKeeper) Reset() {
	k.last, k.haveLast, k.rudder, k.active, k.trim = KeeperSample{}, false, 0, false, 0
}

func orDefault(v, d float64) float64 {
	if v > 0 {
		return v
	}
	return d
}

// OnRunway reports whether s is on the runway: on the ground, from the
// threshold to the far end and within its half width plus SideMarginM.
func (k *RunwayKeeper) OnRunway(s KeeperSample) bool {
	if !s.OnGround {
		return false
	}
	past, right := k.Runway.Offsets(s.Lat, s.Lon)
	half := k.Runway.WidthM/2 + orDefault(k.SideMarginM, DefaultKeeperSideMarginM)
	return past >= 0 && past <= k.Runway.LengthM && math.Abs(right) <= half
}

// Update returns the controls for sample s.
func (k *RunwayKeeper) Update(s KeeperSample) KeeperControls {
	_, right := k.Runway.Offsets(s.Lat, s.Lon)
	cross := s.WindKt * math.Sin((s.WindDirTrue-k.Runway.HeadingTrue)*math.Pi/180)
	out := KeeperControls{CrossTrackM: right, CrosswindKt: cross}

	dt := 0.0
	if k.haveLast {
		dt = math.Min(s.Time.Sub(k.last.Time).Seconds(), keeperMaxDt.Seconds())
	}
	yaw := s.YawRateDeg
	if !s.HaveYawRate {
		yaw = 0
		if dt > 0 {
			yaw = angleDiff(s.HeadingTrue, k.last.HeadingTrue) / dt
		}
	}
	k.last, k.haveLast = s, true

	if !k.OnRunway(s) || s.GSKt < orDefault(k.MinKt, DefaultKeeperMinKt) {
		out.Released = k.active
		k.active, k.rudder, k.trim = false, 0, 0
		return out
	}

	gs := math.Max(s.GSKt, 0)
	look := math.Max(orDefault(k.LookaheadMinM, DefaultLookaheadMinM), gs*0.5144*orDefault(k.LookaheadS, DefaultLookaheadS))
	maxCorr := orDefault(k.MaxCorrectionDeg, DefaultMaxCorrectionDeg)
	corr := math.Max(-maxCorr, math.Min(maxCorr, -math.Atan2(right, look)*180/math.Pi))
	want := norm360(k.Runway.HeadingTrue + corr)
	errDeg := angleDiff(s.HeadingTrue, want)
	out.HeadingErrDeg = errDeg

	speed := math.Max(s.IASKt, gs)
	scale := math.Min(orDefault(k.MaxGainScale, DefaultMaxGainScale), orDefault(k.GainRefKt, DefaultGainRefKt)/math.Max(speed, 1))
	if k.active && dt > 0 && math.Abs(right) < trimWithinM && math.Abs(corr) < maxCorr {
		lim := orDefault(k.MaxTrim, DefaultMaxTrim)
		k.trim = math.Max(-lim, math.Min(lim, k.trim-orDefault(k.TrimGain, DefaultTrimGain)*errDeg*scale*dt))
	}
	cmd := k.trim - (orDefault(k.HeadingGain, DefaultHeadingGain)*errDeg+orDefault(k.YawRateGain, DefaultYawRateGain)*yaw)*scale
	cmd = math.Max(-1, math.Min(1, cmd))
	if k.active && dt > 0 {
		step := orDefault(k.RudderRatePerS, DefaultRudderRatePerS) * dt
		cmd = math.Max(k.rudder-step, math.Min(k.rudder+step, cmd))
	} else if !k.active {
		step := orDefault(k.RudderRatePerS, DefaultRudderRatePerS) * keeperMaxDt.Seconds() / 4
		cmd = math.Max(-step, math.Min(step, cmd))
	}
	k.rudder, k.active = cmd, true
	out.Rudder, out.Active = cmd, true

	if !k.NoAileron {
		full, none := orDefault(k.AileronFullKt, DefaultAileronFullKt), orDefault(k.AileronNoneKt, DefaultAileronNoneKt)
		ease := 1.0
		if none > full {
			ease = math.Max(0, math.Min(1, (none-s.IASKt)/(none-full)))
		}
		out.Aileron = math.Max(-1, math.Min(1, cross/orDefault(k.FullCrosswindKt, DefaultFullCrosswindKt))) * ease
	}
	return out
}
