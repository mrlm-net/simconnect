package vfr

import (
	"math"
	"time"
)

// Sample is one reading of the aircraft for the TouchdownDetector.
type Sample struct {
	Time time.Time `json:"time"`
	Lat  float64   `json:"lat"`
	Lon  float64   `json:"lon"`
	// OnGround: the simulator's on-ground flag (SIM ON GROUND).
	OnGround bool `json:"onGround"`
	// AGLFt: the wheels' height above the ground, feet (PLANE ALT ABOVE
	// GROUND MINUS CG); used only with TouchdownDetector.ContactAGLFt.
	AGLFt float64 `json:"aglFt,omitempty"`
	// VSFPM: vertical speed, feet per minute, climbing positive.
	VSFPM    float64 `json:"vsFpm"`
	BankDeg  float64 `json:"bankDeg"`  // right wing down positive
	PitchDeg float64 `json:"pitchDeg"` // nose up positive
	IASKt    float64 `json:"iasKt"`
	GSKt     float64 `json:"gsKt"`
}

// Touchdown is a landing's first touch of the ground.
type Touchdown struct {
	At time.Time `json:"at"`
	// RateFPM: the sink rate just before the touch, feet per minute,
	// positive down (the last airborne sample's, or the touching one's if
	// that sinks faster).
	RateFPM float64 `json:"rateFpm"`
	// CentrelineM: metres right of the centreline (left negative);
	// PastThresholdM: metres past the landing threshold (short negative).
	CentrelineM    float64 `json:"centrelineM"`
	PastThresholdM float64 `json:"pastThresholdM"`
	// OnRunway: within the runway's width and length.
	OnRunway bool `json:"onRunway"`
	// SpeedKt: the indicated airspeed at the touch (the ground speed when
	// the sample has no IAS).
	SpeedKt  float64 `json:"speedKt"`
	BankDeg  float64 `json:"bankDeg"`
	PitchDeg float64 `json:"pitchDeg"`
	// Bounced: airborne again within the bounce window; Bounces how often.
	Bounced bool `json:"bounced"`
	Bounces int  `json:"bounces,omitempty"`
}

// Event is what a sample fed to a TouchdownDetector brought.
type Event int

const (
	EventNone      Event = iota
	EventTouchdown       // the first touch: Touchdown known, bounces not yet
	EventFinal           // the result is final: the bounce window is over
)

// Detector defaults.
const (
	// DefaultBounceWindow: airborne again within this after the touch is a
	// bounce (pkg/flight's Assess uses the same 5 s).
	DefaultBounceWindow = 5 * time.Second
	// DefaultAirborneFor: how long the aircraft must be off the ground to
	// count as airborne (arming, a bounce), so a flickering on-ground flag
	// is not a bounce.
	DefaultAirborneFor = 250 * time.Millisecond
)

// TouchdownDetector finds a landing's touchdown in samples fed in order,
// against Runway. It arms once the aircraft is airborne (for AirborneFor),
// so a take-off roll is not a touchdown; reports the first touch
// (EventTouchdown); counts bounces, airborne again for AirborneFor within
// BounceWindow of the last touch; and reports the result final
// (EventFinal) when BounceWindow has passed since the last touch with the
// aircraft on the ground. It runs on fed data only.
type TouchdownDetector struct {
	Runway Runway
	// ContactAGLFt: when above 0, a sample at or below this height counts
	// as on the ground too (a source without an on-ground flag).
	ContactAGLFt float64
	// BounceWindow and AirborneFor: 0 the defaults.
	BounceWindow time.Duration
	AirborneFor  time.Duration

	armed     bool
	offSince  time.Time // the first sample of the current airborne stretch
	off       bool
	last      Sample
	haveLast  bool
	touched   bool
	lastTouch time.Time
	final     bool
	result    Touchdown
	inBounce  bool
}

// NewTouchdownDetector returns a detector for landings on rwy.
func NewTouchdownDetector(rwy Runway) *TouchdownDetector {
	return &TouchdownDetector{Runway: rwy}
}

// Reset arms the detector again for the next landing.
func (d *TouchdownDetector) Reset() {
	*d = TouchdownDetector{Runway: d.Runway, ContactAGLFt: d.ContactAGLFt, BounceWindow: d.BounceWindow, AirborneFor: d.AirborneFor}
}

// Result is the touchdown so far; ok false before the first touch. final
// says whether bounces can still change it.
func (d *TouchdownDetector) Result() (td Touchdown, ok, final bool) {
	return d.result, d.touched, d.final
}

func (d *TouchdownDetector) contact(s Sample) bool {
	return s.OnGround || (d.ContactAGLFt > 0 && s.AGLFt <= d.ContactAGLFt)
}

// Feed takes the next sample.
func (d *TouchdownDetector) Feed(s Sample) Event {
	window, airFor := d.BounceWindow, d.AirborneFor
	if window <= 0 {
		window = DefaultBounceWindow
	}
	if airFor <= 0 {
		airFor = DefaultAirborneFor
	}
	prev, hadPrev := d.last, d.haveLast
	d.last, d.haveLast = s, true
	ground := d.contact(s)
	if !ground && !d.off {
		d.off, d.offSince = true, s.Time
	} else if ground {
		d.off = false
	}
	airborne := d.off && s.Time.Sub(d.offSince) >= airFor
	if d.final {
		return EventNone
	}
	if !d.touched {
		if airborne {
			d.armed = true
		}
		if !d.armed || !ground {
			return EventNone
		}
		d.touched, d.lastTouch = true, s.Time
		d.result = d.measure(s, prev, hadPrev)
		return EventTouchdown
	}
	switch {
	case ground && d.inBounce:
		d.inBounce, d.lastTouch = false, s.Time
	case airborne && !d.inBounce && d.offSince.Sub(d.lastTouch) <= window:
		d.inBounce = true
		d.result.Bounces++
		d.result.Bounced = true
	}
	if ground && s.Time.Sub(d.lastTouch) >= window {
		d.final = true
		return EventFinal
	}
	return EventNone
}

// measure is the touchdown at sample s, prev the one before.
func (d *TouchdownDetector) measure(s, prev Sample, hadPrev bool) Touchdown {
	rate := -s.VSFPM
	if hadPrev && -prev.VSFPM > rate {
		rate = -prev.VSFPM
	}
	speed := s.IASKt
	if speed == 0 {
		speed = s.GSKt
	}
	td := Touchdown{At: s.Time, RateFPM: math.Round(rate), SpeedKt: speed, BankDeg: s.BankDeg, PitchDeg: s.PitchDeg}
	r := d.Runway
	past, right := r.Offsets(s.Lat, s.Lon)
	td.PastThresholdM, td.CentrelineM = math.Round(past*10)/10, math.Round(right*10)/10
	td.OnRunway = past >= 0 && past <= r.LengthM && math.Abs(right) <= r.WidthM/2
	return td
}
