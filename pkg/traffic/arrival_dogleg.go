package traffic

import (
	"fmt"
	"math"
	"time"
)

// DogLegFinalEndNM: a dog-leg off an injected final is back on it this far
// out at the latest, outside where arrivals join the final and its final
// approach fix (finalAreaNM).
const DogLegFinalEndNM = finalAreaNM

// DogLegOnFinal has an arrival on its injected straight-in final lose
// delay on one vector off the final and back on (#1728): a dog-leg sized
// to the time, out for MinDogLegOut at least, its turns rounded at a
// standard turn's bank (MaxBankDeg at most), back on the final
// DogLegFinalEndNM out at the latest. Once an approach, given early; no
// orbit, no hold. The absorption is the track it adds and what it does
// not take (Left); v the heading out, said with it ("fly heading …, for
// spacing"), the turn back after (FinalVectorDue). ErrNotApplicable when
// it is not on an injected final or had its dog-leg; ErrTooLate inside
// DogLegFinalEndNM. Nothing to lose by a leg that long (or no room): a
// zero vector and all of it Left.
func (c *ArrivalController) DogLegOnFinal(delay time.Duration) (a Absorption, v Vector, err error) {
	return c.DogLegOnFinalBack(delay, DogLegFinalEndNM)
}

// DogLegOnFinalBack is DogLegOnFinal back on the final backNM out at the
// latest (at least DogLegBackMinNM): a break-off inside DogLegFinalEndNM
// where no other arrival joins the final, as for the user aircraft coming
// in to the other end of a one-runway field (TFFJ). ErrTooLate inside
// backNM.
func (c *ArrivalController) DogLegOnFinalBack(delay time.Duration, backNM float64) (a Absorption, v Vector, err error) {
	backNM = math.Max(backNM, DogLegBackMinNM)
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.approach
	if m == nil || c.flyingProc || c.req.Circuit != nil || m.dog != nil {
		return Absorption{}, Vector{}, ErrNotApplicable
	}
	p := m.Pose()
	if p.Phase != ApproachFinal || p.OnGround {
		return Absorption{}, Vector{}, ErrNotApplicable
	}
	avail := -p.Distance - backNM*1852
	if avail <= 0 {
		return Absorption{}, Vector{}, ErrTooLate
	}
	end := c.plan.End
	side := 1.0
	if headingDiff(end.Heading, c.goAroundCircuitSide(end.LandingThreshold(), end.Heading, -p.Distance/1852)) < 0 {
		side = -1 // clear of the streams coming in, as its circuit would be
	}
	before := m.timeToGo()
	kts := p.GroundSpeedKts
	if !m.planDogLeg(delay.Seconds()*kts*ktsToMS, kts, MaxBankDeg(*c.aircraft()), avail, side, MinDogLegOut) {
		return Absorption{Left: delay}, Vector{}, nil
	}
	gained := m.timeToGo() - before
	a = Absorption{ExtraNM: m.dogExtra() / 1852, Left: max(0, delay-gained)}
	v = Vector{HeadingDeg: math.Mod(end.Heading+side*m.dog.theta*180/math.Pi+360, 360), For: "spacing"}
	c.note(fmt.Sprintf("dog-leg off the final: %.0f° %s, +%.1f NM, %s", m.dog.theta*180/math.Pi, map[bool]string{true: "right", false: "left"}[side > 0], a.ExtraNM, gained.Round(time.Second)), nil)
	return a, v, nil
}

// DogLegBackMinNM: a dog-leg off an injected final is back on it at least
// this far out, stable on the final before landing (an estimate; at TFFJ
// the published arrivals to 28 join a short final off a base leg from
// FREGATE or COCO at 1000 ft, AD 2 TFFJ 22.3.2).
const DogLegBackMinNM = 2.0

// CancelDogLeg drops a dog-leg off the final not begun yet (planned, then
// found to meet traffic): it flies straight in as before, nothing moved.
// False: none, or begun.
func (c *ArrivalController) CancelDogLeg() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.approach
	if m == nil || m.dog == nil || m.dog.s > 0 {
		return false
	}
	m.dog = nil
	return true
}

// dogLegPlanStepM: a dog-leg off the final is predicted by a point this
// often along it.
const dogLegPlanStepM = 1852.0

// dogLegPlan is the rest of the dog-leg off its injected final m flies,
// as ProcedurePlan gives it (on the glide path, at its speeds): nil none,
// straight in. c.mu held.
func (c *ArrivalController) dogLegPlan(m *ApproachMover) []RoutePoint {
	pts := m.dogAhead(dogLegPlanStepM)
	if len(pts) == 0 {
		return nil
	}
	fieldFt := c.plan.Runway.Altitude / 0.3048
	tan := math.Tan(m.p.GlideSlopeDeg * math.Pi / 180)
	aim := m.aimNow()
	out := make([]RoutePoint, 0, len(pts))
	for _, p := range pts {
		at := offsetHeading(offsetHeading(m.thr, m.heading, p[0]+aim), m.heading+90, p[1])
		alt := fieldFt + m.p.ThresholdHeightFt + math.Max(0, -p[0])*tan/0.3048
		out = append(out, RoutePoint{Position: at, AltFt: alt, Kts: m.speedAt(p[0]) / ktsToMS})
	}
	return out
}

// FinalVectorDue is the turn back onto the final of a dog-leg off an
// injected final (DogLegOnFinal), once, as it starts: "turn left heading
// …"; false none due.
func (c *ArrivalController) FinalVectorDue() (Vector, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.approach
	if m == nil || m.dog == nil || m.dog.backSaid || m.dogStage() != 2 {
		return Vector{}, false
	}
	m.dog.backSaid = true
	end := c.plan.End
	h := math.Mod(end.Heading-m.dog.side*m.dog.theta*180/math.Pi+360, 360)
	return Vector{HeadingDeg: h, Turn: TurnTo(c.last.Heading, h)}, true
}
