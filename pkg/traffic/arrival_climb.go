package traffic

import (
	"errors"
	"fmt"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// ClimbTo has an arrival on its procedure climb to altFt (feet MSL) and
// maintain it (Doc 4444 12.3.1.2 a, "climb to 5000 feet"): a controller
// stopping a descent for separation, or taking an arrival up again after
// its go-around. Its points ahead before the final are flown at altFt, the
// way up planned at climbOnFPM from fromFt (the level it is at, 0 not
// known) at kts; a re-plan on the way up keeps altFt (climbCap). The align
// and join points of the final are never touched: a descent later
// (DescendTo) takes it down to them. ErrNotOnProcedure on the final,
// ErrHolding in the hold.
func (c *ArrivalController) ClimbTo(fromFt, altFt, kts float64) error {
	return c.ClimbExpedited(fromFt, altFt, 0, kts)
}

// ClimbExpedited is ClimbTo at expeditedFPM as far as throughFt (altFt for
// the whole climb, 0 not expedited), at climbOnFPM from there (#1331).
func (c *ArrivalController) ClimbExpedited(fromFt, altFt, throughFt, kts float64) error {
	if altFt <= 0 {
		return errors.New("traffic: climb: a level in feet")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || len(c.proc.Waypoints) < 2 {
		return ErrNotOnProcedure
	}
	if c.holding != nil {
		return ErrHolding
	}
	wps := c.proc.Waypoints
	final := len(wps) - 2
	next := c.procWaypoint(wps[:final])
	pos := c.last.Position
	if pos == (airport.LatLon{}) {
		return ErrNotOnProcedure
	}
	if next >= final {
		// Only the final ahead, still short of it (#97): up to the level,
		// then down to the final.
		if err := c.levelBeforeFinal(fromFt, altFt, throughFt, kts); err != nil {
			return err
		}
		c.climbFt = altFt
		c.note(fmt.Sprintf("climb to %.0f ft", altFt), nil)
		return nil
	}
	level := func(chain []types.SIMCONNECT_DATA_WAYPOINT, end int) []types.SIMCONNECT_DATA_WAYPOINT {
		out := append([]types.SIMCONNECT_DATA_WAYPOINT(nil), chain...)
		for i := range out[:end] {
			out[i].Altitude = altFt
		}
		return out
	}
	out := level(wps[next:], final-next)
	// The way up: expedited as far as throughFt, then at climbOnFPM to
	// altFt, each a point where it is reached on the way to the next
	// waypoint (not by it: a leg of tens of miles made the climb a few
	// hundred feet a minute, as a departure's, #1096).
	var up []types.SIMCONNECT_DATA_WAYPOINT
	from, at := fromFt, pos
	first := out[0]
	to := airport.LatLon{Lat: first.Latitude, Lon: first.Longitude}
	if throughFt > from && throughFt < altFt {
		if p, ok := expeditePoint(at, to, from, throughFt, kts); ok {
			w := first
			w.Latitude, w.Longitude, w.Altitude = p.Lat, p.Lon, throughFt
			up = append(up, w)
			from, at = throughFt, p
		}
	} else if throughFt >= altFt && from > 0 {
		if p, ok := expeditePoint(at, to, from, altFt, kts); ok {
			w := first
			w.Latitude, w.Longitude, w.Altitude = p.Lat, p.Lon, altFt
			up = append(up, w)
			from = altFt
		}
	}
	if from > 0 && from < altFt && kts > 0 {
		d := (altFt - from) / climbOnFPM * kts * 1852 / 60
		if d < calc.HaversineMeters(at.Lat, at.Lon, to.Lat, to.Lon) {
			lat, lon := calc.DisplaceByHeading(at.Lat, at.Lon, calc.BearingDegrees(at.Lat, at.Lon, to.Lat, to.Lon), d)
			w := first
			w.Latitude, w.Longitude, w.Altitude = lat, lon, altFt
			up = append(up, w)
		}
	}
	out = append(up, out...)
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, c.airWaypoints(out)); err != nil {
		return err
	}
	c.proc.Waypoints, c.procNext = out, 0
	if len(c.corners) >= 3 {
		if k := c.cornerAhead(); k < len(c.corners)-2 {
			c.corners = append(append([]types.SIMCONNECT_DATA_WAYPOINT(nil), c.corners[:k]...), level(c.corners[k:], len(c.corners)-2-k)...)
		}
	}
	c.climbFt = altFt
	c.note(fmt.Sprintf("climb to %.0f ft", altFt), nil)
	return nil
}
