package traffic

import (
	"math"

	"github.com/mrlm-net/simconnect/pkg/calc"
)

// A runway incursion by one of our crews (violations.go): a departure
// holding short of its runway, not cleared onto it, rolls on past the
// holding point's line and stops. It stops short of the runway strip
// (IncursionRunwayClearM outside the runway's edge, RunwayClearMeters on
// top): no collision is ever forced, the tower stops it and it lines up
// from there once cleared, on along the same path (no jump).

// Creep has an injected departure holding short of its departure runway,
// not cleared onto it, roll on m metres past the holding point's line
// along its way onto the runway and stop there, its nose clear of the
// runway strip. It returns how far past the line it will stop: less than m
// where the strip is nearer. ErrNotApplicable when it is not so holding,
// is cleared, backtracks, has traffic on its way on, or has no room past
// the line.
func (c *TaxiController) Creep(m float64) (float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inj == nil {
		return 0, ErrNotInjected
	}
	if c.mover == nil || c.state != TaxiHoldingShort || c.holdingCrossing || c.lineUpCleared || c.takeoffCleared || c.crept || c.lineUpHeld != "" || m <= 0 {
		return 0, ErrNotApplicable
	}
	if c.Backtracks() || c.entryTraffic(c.now()) != 0 {
		return 0, ErrNotApplicable
	}
	prof := c.profile()
	pose := c.mover.Pose()
	if !pose.Stopped {
		return 0, ErrNotApplicable
	}
	keep := c.alignDist
	path, err := c.lineUpPath(pose, prof, LineUpSpeedKts)
	align := c.alignDist
	c.alignDist = keep
	if err != nil {
		return 0, ErrNotApplicable
	}
	// The nose's stop: m past the line (HoldShortStopMeters short of it
	// now), no nearer the centreline than the strip's edge.
	clear := c.runway.Width/2 + RunwayClearMeters + IncursionRunwayClearM
	a, b := c.runway.Primary.Threshold, c.runway.Secondary.Threshold
	limit := path.Length()
	for s := 0.0; s < path.Length(); s += 0.5 {
		p := path.PointAt(s)
		if math.Abs(calc.CrossTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon)) < clear {
			limit = s
			break
		}
	}
	stop := math.Min(HoldShortStopMeters+m, limit)
	if stop < HoldShortStopMeters+IncursionPastLineM+1 {
		return 0, ErrNotApplicable
	}
	c.mover = NewGroundMoverFrom(path, moverGear(prof, c.req.Model), pose.Heading, 0)
	c.mover.HoldAt(stop)
	c.lastStep = c.now()
	// Its crossings are behind it: none ahead on the new path.
	c.crossZones, c.nextCross = nil, 0
	c.crept, c.creepAlign = true, align
	c.note("crew: past the holding point without a clearance", nil)
	c.emit(nil, true)
	return stop - HoldShortStopMeters, nil
}

// Crept reports a departure past its holding point by Creep, not lined up
// yet.
func (c *TaxiController) Crept() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.crept && c.state == TaxiHoldingShort
}

// lineUpFromCreep lines a crept departure up on along the path it stands
// on (startLineUp). c.mu is held.
func (c *TaxiController) lineUpFromCreep() {
	c.crept = false
	c.alignDist = c.creepAlign
	if c.takeoffCleared {
		c.mover.ClearHold()
	} else {
		c.mover.HoldAt(c.alignDist)
	}
	c.ignoreRunway = c.runway.Index // the phase lights cover the runway now
	c.last.HoldingShortOf = ""
	c.setInjectedLights(lightsLineUp, "lights line-up (strobes)")
	c.setState(TaxiLiningUp, nil)
}
