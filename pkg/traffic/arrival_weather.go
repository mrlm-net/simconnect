package traffic

import (
	"fmt"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// DeviateVia has an arrival on its procedure fly round weather on its own
// navigation (a deviation approved, CAP 493 S1 Ch6 §17A.3): through via,
// then the named fix rejoin ahead on its route and on along it from there
// (weather_cells.go plans the way round; DirectToFix's rules for the fix).
// The points round are flown at heights from the next corner's down to
// the fix's, none climbing, at the next corner's speed: ProcedurePlan and
// ProcedureRoute then follow the new way, so whatever plans with them sees
// it. ErrFixNotAhead for a fix not ahead before the final,
// ErrNotOnProcedure on the final or in a circuit, ErrHolding in the hold.
func (c *ArrivalController) DeviateVia(via []airport.LatLon, rejoin string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.req.Circuit != nil || len(c.corners) < 2 {
		return ErrNotOnProcedure
	}
	if c.holding != nil {
		return ErrHolding
	}
	pos := c.last.Position
	final := len(c.corners) - 2 // align and join: the final, kept
	k, before := c.beforeFinal(pos, c.cornerAhead())
	if pos == (airport.LatLon{}) || !before {
		return ErrNotOnProcedure
	}
	j := -1
	for i := k; i < final; i++ {
		if n := c.cornerName(i); n != "" && strings.EqualFold(n, rejoin) {
			j = i
			break
		}
	}
	if j < 0 {
		return fmt.Errorf("%w: %s", ErrFixNotAhead, strings.ToUpper(rejoin))
	}
	from, to := c.corners[k], c.corners[j]
	// The heights down the way round in proportion to its length.
	total, prev := 0.0, pos
	for _, p := range append(append([]airport.LatLon(nil), via...), airport.LatLon{Lat: to.Latitude, Lon: to.Longitude}) {
		total += calc.HaversineNM(prev.Lat, prev.Lon, p.Lat, p.Lon)
		prev = p
	}
	plain := make([]types.SIMCONNECT_DATA_WAYPOINT, 0, len(via)+len(c.corners)-j)
	along := 0.0
	prev = pos
	for _, p := range via {
		along += calc.HaversineNM(prev.Lat, prev.Lon, p.Lat, p.Lon)
		prev = p
		alt := from.Altitude
		if total > 0 && to.Altitude < from.Altitude {
			alt = from.Altitude - (from.Altitude-to.Altitude)*along/total
		}
		plain = append(plain, procedureWaypoint(p, alt, from.KtsSpeed))
	}
	plain = append(plain, c.corners[j:]...)
	names := make([]string, len(via), len(plain))
	for i := j; i < len(c.corners); i++ {
		n := ""
		if i < len(c.cornerNames) {
			n = c.cornerNames[i]
		}
		if i == j {
			n = c.cornerName(j)
		}
		names = append(names, n)
	}
	if err := c.reroute(pos, plain, names); err != nil {
		return err
	}
	c.vectored = false // round the weather on its own navigation
	c.note("deviating round weather, rejoining at "+c.cornerName(j), nil)
	return nil
}
