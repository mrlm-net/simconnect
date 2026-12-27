//go:build windows

package vfr

import (
	"math"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/systems"
)

// APControls is what the Autopilot needs to operate the aircraft:
// pkg/systems' Controls, which sends each generic control the way the
// aircraft's profile says (HEADING_BUG_SET, AP_ALT_VAR_SET_ENGLISH,
// AP_HDG_HOLD_ON, AP_ALT_HOLD_ON, AUTOPILOT_ON by default).
type APControls interface {
	SetValue(name string, v float64, now systems.State) error
	Set(name string, on bool, now systems.State) error
}

// Autopilot steering defaults.
const (
	// DefaultMaxInterceptDeg: the largest intercept angle to the course.
	DefaultMaxInterceptDeg = 30.0
	// DefaultCaptureNM: the cross-track at which the full intercept angle
	// is flown; inside it the angle shrinks in proportion, to 0 on course.
	DefaultCaptureNM = 0.5
	// DefaultBugRateDeg: the heading bug moves at most this many degrees
	// per second.
	DefaultBugRateDeg = 3.0
	// maxDriftDeg caps the wind drift allowed for; driftAlpha is the
	// smoothing of its estimate per update; driftMinKt the ground speed
	// below which no drift is estimated.
	maxDriftDeg = 25.0
	driftAlpha  = 0.2
	driftMinKt  = 30.0
	// maxDt caps the time between updates the rate limit allows for.
	maxDt = 2 * time.Second
)

// Steer is what the Autopilot asked for at one update.
type Steer struct {
	// TrackTrue: the track wanted (the course with the intercept);
	// HeadingMag the heading bug set (the track less the drift, magnetic,
	// rate limited); AltFt the altitude selected (0 none).
	TrackTrue  float64 `json:"trackTrue"`
	HeadingMag float64 `json:"headingMag"`
	AltFt      float64 `json:"altFt,omitempty"`
	// Sent: a heading or altitude was sent this update.
	Sent bool `json:"sent,omitempty"`
}

// Autopilot steers the aircraft along a Navigator's guidance on its
// autopilot in heading and altitude hold: the heading bug toward the
// course with a cross-track intercept (up to MaxInterceptDeg, in
// proportion inside CaptureNM so it settles on course without weaving),
// corrected for the wind drift seen (track − heading), moved at most
// BugRateDeg per second from the aircraft's heading (so a big change
// turns the short way round from where it points); the selected altitude
// the waypoint's (rounded to 100 ft) when it has one. The bug is sent
// only when it moved a whole degree, the altitude when it changed.
//
// Engaging: after the bug and altitude are sent, the autopilot master,
// heading hold and (with an altitude) altitude hold are switched on when the State given says they are off,
// or once when it does not read the autopilot. That the default
// autopilot's altitude hold climbs or descends to a new selected altitude
// in the stock Cessna 172 is not verified live.
type Autopilot struct {
	Controls APControls
	// MaxInterceptDeg, CaptureNM, BugRateDeg: 0 the defaults.
	MaxInterceptDeg float64
	CaptureNM       float64
	BugRateDeg      float64
	// Off: steering not allowed (Assists.APSteer false): Update sends
	// nothing and only returns the track wanted; the autopilot is left as
	// it is. Turned on again, it starts afresh from the aircraft's heading.
	Off bool

	started  bool
	at       time.Time
	bug      float64 // magnetic, unrounded
	sentBug  float64
	sentAlt  float64
	drift    float64
	engaged  bool
	altHeld  bool
	haveBug  bool
	haveDrft bool
}

// NewAutopilot returns an Autopilot on c.
func NewAutopilot(c APControls) *Autopilot { return &Autopilot{Controls: c} }

// Reset forgets the steering (a new route, the autopilot off by the
// player): the next Update starts from the aircraft's heading and engages
// again.
func (a *Autopilot) Reset() {
	*a = Autopilot{Controls: a.Controls, MaxInterceptDeg: a.MaxInterceptDeg, CaptureNM: a.CaptureNM, BugRateDeg: a.BugRateDeg, Off: a.Off}
}

// ApplyToAutopilot sets ap's intercept cap (0 keeps ap's) and Off from the
// assists.
func (as Assists) ApplyToAutopilot(ap *Autopilot) {
	if as.MaxInterceptDeg > 0 {
		ap.MaxInterceptDeg = as.MaxInterceptDeg
	}
	ap.Off = !as.APSteer
}

// TrackFor is the track to fly for guidance g: the course less the
// intercept, maxIntercept degrees at captureNM or more off course (right
// of course turns left).
func TrackFor(g Guidance, maxIntercept, captureNM float64) float64 {
	if maxIntercept <= 0 {
		maxIntercept = DefaultMaxInterceptDeg
	}
	if captureNM <= 0 {
		captureNM = DefaultCaptureNM
	}
	f := math.Max(-1, math.Min(1, g.XTKNM/captureNM))
	return norm360(g.CourseTrue - f*maxIntercept)
}

// Update steers by g at position p and time at; now is the aircraft's
// systems state (a systems.Reader's), or a zero State.
func (a *Autopilot) Update(g Guidance, p Position, now systems.State, at time.Time) (Steer, error) {
	if a.Off {
		a.Reset()
		return Steer{TrackTrue: TrackFor(g, a.MaxInterceptDeg, a.CaptureNM)}, nil
	}
	rate := a.BugRateDeg
	if rate <= 0 {
		rate = DefaultBugRateDeg
	}
	if p.GSKt >= driftMinKt {
		d := math.Max(-maxDriftDeg, math.Min(maxDriftDeg, angleDiff(p.TrackTrue, p.HeadingTrue)))
		if a.haveDrft {
			a.drift += driftAlpha * (d - a.drift)
		} else {
			a.drift, a.haveDrft = d, true
		}
	}
	track := TrackFor(g, a.MaxInterceptDeg, a.CaptureNM)
	want := calc.TrueToMagnetic(track-a.drift, p.MagVar)
	if !a.started {
		a.started, a.at = true, at
		a.bug = calc.TrueToMagnetic(p.HeadingTrue, p.MagVar)
	}
	dt := at.Sub(a.at)
	if dt > maxDt {
		dt = maxDt
	}
	if dt < 0 {
		dt = 0
	}
	a.at = at
	step := rate * dt.Seconds()
	diff := angleDiff(want, a.bug)
	a.bug = norm360(a.bug + math.Max(-step, math.Min(step, diff)))

	s := Steer{TrackTrue: track, HeadingMag: a.bug}
	if g.To.AltFt > 0 {
		s.AltFt = math.Round(g.To.AltFt/100) * 100
	}
	bug := norm360(math.Round(a.bug))
	if !a.haveBug || math.Abs(angleDiff(bug, a.sentBug)) >= 1 {
		if err := a.Controls.SetValue(systems.APHeadingSel, bug, now); err != nil {
			return s, err
		}
		a.sentBug, a.haveBug, s.Sent = bug, true, true
	}
	if s.AltFt > 0 && s.AltFt != a.sentAlt {
		if err := a.Controls.SetValue(systems.APAltitudeSel, s.AltFt, now); err != nil {
			return s, err
		}
		a.sentAlt, s.Sent = s.AltFt, true
	}
	// Engaged after the bug and altitude are set, so the holds take the
	// new values, not stale ones.
	return s, a.engage(now, s.AltFt > 0)
}

// engage switches the master, heading hold and, with alt, altitude hold
// on: by now's autopilot when it is read, else once.
func (a *Autopilot) engage(now systems.State, alt bool) error {
	ap := now.AP
	on := func(name string) error { return a.Controls.Set(name, true, now) }
	if ap.Has {
		if !ap.Master {
			if err := on(systems.APMaster); err != nil {
				return err
			}
		}
		if !ap.HeadingHold {
			if err := on(systems.APHeadingHold); err != nil {
				return err
			}
		}
		if alt && !ap.AltitudeHold {
			return on(systems.APAltitudeHold)
		}
		return nil
	}
	if !a.engaged {
		if err := on(systems.APMaster); err != nil {
			return err
		}
		if err := on(systems.APHeadingHold); err != nil {
			return err
		}
		a.engaged = true
	}
	if alt && !a.altHeld {
		if err := on(systems.APAltitudeHold); err != nil {
			return err
		}
		a.altHeld = true
	}
	return nil
}
