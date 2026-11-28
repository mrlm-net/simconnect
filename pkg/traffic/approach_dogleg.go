package traffic

import (
	"math"
	"time"
)

// finalDogLeg is a vector off an injected final and back on (#1728): a
// turn out to theta off the runway heading, a straight leg, a turn back
// through the centreline's heading to theta the other way, the same leg
// back, and a turn onto the final again. Each turn eases its heading in
// and out (smoothstep), so the bank rolls in and out with no step, at a
// standard turn's bank at most. s is how far along it the aircraft has
// flown, y how far right of the centreline it is.
type finalDogLeg struct {
	side  float64 // +1 right of the final, -1 left
	theta float64 // rad off the runway heading
	turn  float64 // m of each turn out and in; the turn back is twice it
	leg   float64 // m of each straight leg
	span  float64 // m along the centreline it takes
	s, y  float64
	// res: what was left across at its end (the steps' sum), faded out
	// over dogLegFadeM after it.
	res float64
	// backSaid: the turn back told (FinalVectorDue).
	backSaid bool
}

// dogLegFadeM: past a dog-leg's end, what is left across of it fades out
// over this much (centimetres from summing the steps).
const dogLegFadeM = 1000.0

// dogLegRollDegS: the most a dog-leg's turns roll the bank by a second.
const dogLegRollDegS = 3.0

// The dog-leg's angles off the final: the least that fits, in steps.
const (
	dogLegMinDeg  = 20.0
	dogLegMaxDeg  = 60.0
	dogLegStepDeg = 5.0
)

func (d *finalDogLeg) total() float64 { return 4*d.turn + 2*d.leg }

// phi is the heading off the runway's at s along it (rad, + right), and
// its rate (rad/m): the curvature the bank flies.
func (d *finalDogLeg) phi(s float64) (float64, float64) {
	t, l, th := d.turn, d.leg, d.theta
	ease := func(u, span float64) (float64, float64) {
		u = math.Max(0, math.Min(1, u))
		return u * u * (3 - 2*u), 6 * u * (1 - u) / span
	}
	var p, k float64
	switch b1, b2, b3, b4 := t, t+l, 3*t+l, 3*t+2*l; {
	case s < 0:
	case s < b1:
		f, df := ease(s/t, t)
		p, k = th*f, th*df
	case s < b2:
		p = th
	case s < b3:
		f, df := ease((s-b2)/(2*t), 2*t)
		p, k = th-2*th*f, -2*th*df
	case s < b4:
		p = -th
	case s < b4+t:
		f, df := ease((s-b4)/t, t)
		p, k = -th+th*f, th*df
	}
	return d.side * p, d.side * k
}

// alongOf is how far along the centreline the path up to s goes.
func (d *finalDogLeg) alongOf(s float64) float64 {
	const step = 2.0
	x := 0.0
	for a := 0.0; a < s; a += step {
		ds := math.Min(step, s-a)
		p, _ := d.phi(a + ds/2)
		x += math.Cos(p) * ds
	}
	return x
}

// planDogLeg plans a dog-leg from here adding extraM of path at kts, with
// turns of at most maxBank, back on the final within availM along it and
// out for minOut at least on each leg: the least angle that fits, else
// the most that fits at dogLegMaxDeg (less than asked); false none (too
// little to lose for a leg of minOut, or no room).
func (m *ApproachMover) planDogLeg(extraM, kts, maxBank, availM, side float64, minOut time.Duration) bool {
	if extraM <= 0 || availM <= 0 || m.dog != nil {
		return false
	}
	r := turnRadiusMeters(kts, StandardBankDeg(kts, maxBank))
	minLeg := kts * ktsToMS * minOut.Seconds()
	for deg := dogLegMinDeg; deg <= dogLegMaxDeg; deg += dogLegStepDeg {
		th := deg * math.Pi / 180
		// Long enough for the bank's limit, and for its roll rate: eased
		// in, the bank's rate is greatest as the turn starts.
		v := kts * ktsToMS
		roll := dogLegRollDegS * math.Pi / 180
		d := &finalDogLeg{side: side, theta: th, turn: math.Max(1.5*th*r, math.Sqrt(6*th*v*v*v/(9.81*roll)))}
		turnsSpan := d.alongOf(d.total())
		turnsExtra := d.total() - turnsSpan
		cos := math.Cos(th)
		d.leg = (extraM - turnsExtra) / (2 * (1 - cos))
		if d.leg < minLeg {
			if deg == dogLegMinDeg {
				return false // less than a leg's worth to lose
			}
			continue
		}
		d.span = turnsSpan + 2*d.leg*cos
		if d.span <= availM {
			m.dog = d
			return true
		}
		if deg+dogLegStepDeg > dogLegMaxDeg {
			// The most that fits: a shorter leg at the widest angle.
			d.leg = (availM - turnsSpan) / (2 * cos)
			if d.leg < minLeg {
				return false
			}
			d.span = turnsSpan + 2*d.leg*cos
			m.dog = d
			return true
		}
	}
	return false
}

// dogExtra is the path a dog-leg still adds to the centreline (m).
func (m *ApproachMover) dogExtra() float64 {
	d := m.dog
	if d == nil || d.s >= d.total() {
		return 0
	}
	return (d.total() - d.s) - (d.alongOf(d.total()) - d.alongOf(d.s))
}

// dogAdvance flies ds of path (m), and returns how far along the
// centreline that goes and the share of it along (the glide path's
// descent per metre of path).
func (m *ApproachMover) dogAdvance(ds float64) (float64, float64) {
	d := m.dog
	if d == nil {
		return ds, 1
	}
	if d.s >= d.total() {
		d.s += ds
		return ds, 1
	}
	p, _ := d.phi(d.s + ds/2)
	d.s += ds
	d.y += math.Sin(p) * ds
	if d.s >= d.total() {
		d.res, d.y = d.y, 0
	}
	return math.Cos(p) * ds, math.Cos(p)
}

// dogPose is how far right of the centreline the aircraft is, its
// heading off the runway's (deg) and its bank in the turns (deg, right
// wing down positive) at speed v (m/s).
func (m *ApproachMover) dogPose(v float64) (float64, float64, float64) {
	d := m.dog
	if d == nil {
		return 0, 0, 0
	}
	if d.s >= d.total() {
		return d.res * (1 - smoothstep((d.s-d.total())/dogLegFadeM)), 0, 0
	}
	p, k := d.phi(d.s)
	return d.y, p * 180 / math.Pi, math.Atan(v*v*k/9.81) * 180 / math.Pi
}

// dogAhead is the rest of a dog-leg as flown, every stepM of path from
// here to its end back on the centreline: each point's metres past the
// threshold along the centreline and right of it; nil none.
func (m *ApproachMover) dogAhead(stepM float64) [][2]float64 {
	d := m.dog
	if d == nil || d.s >= d.total() {
		return nil
	}
	const ds = 2.0
	x, y, next := m.x, d.y, d.s+stepM
	var out [][2]float64
	for s := d.s; s < d.total(); s += ds {
		h := math.Min(ds, d.total()-s)
		p, _ := d.phi(s + h/2)
		x += math.Cos(p) * h
		y += math.Sin(p) * h
		if s+h >= next || s+h >= d.total() {
			out = append(out, [2]float64{x, y})
			next += stepM
		}
	}
	return out
}

// dogStage is where on its dog-leg the aircraft is: 0 none or done, 1
// out, 2 turning back or back, 3 turning in.
func (m *ApproachMover) dogStage() int {
	d := m.dog
	switch {
	case d == nil || d.s >= d.total():
		return 0
	case d.s < d.turn+d.leg:
		return 1
	case d.s < 3*d.turn+2*d.leg:
		return 2
	}
	return 3
}
