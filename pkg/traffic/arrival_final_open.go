package traffic

import (
	"fmt"
	"math"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// FinalOpenNM: an arrival with only its final's align and join points
// ahead (a STAR that ends where it is joined, EDDM LAND2A at MIQ; one sent
// direct to the final) is still short of its final while more than this
// from the align point: approach may vector it, change its speed and its
// level, as on a STAR (VECTOR.PRO ask #97: every instruction refused, "not
// flying the STAR", on an arrival the engine sequences).
const FinalOpenNM = 3.0

// beforeFinal reports whether an arrival at pos, its next corner k, is
// short of its final: a STAR corner ahead, or only the final's two points
// ahead (or the align point counted passed: the join point nearer, as from
// MIQ at EDDM) and more than FinalOpenNM from the align point, off the
// final's centreline (finalFixOffNM) or outside the align point. k is then
// the corner it flies to: at most the align point. c.mu held.
func (c *ArrivalController) beforeFinal(pos airport.LatLon, k int) (int, bool) {
	n := len(c.corners)
	if n < 2 {
		return k, false
	}
	final := n - 2
	if k < final {
		return k, true
	}
	a := c.corners[final]
	if calc.HaversineNM(pos.Lat, pos.Lon, a.Latitude, a.Longitude) <= FinalOpenNM || c.plan == nil {
		return k, false
	}
	t := c.plan.End.LandingThreshold()
	fLat, fLon := calc.DisplaceByHeading(t.Lat, t.Lon, math.Mod(c.plan.End.Heading+180, 360), 30*1852)
	cross := math.Abs(calc.CrossTrackMeters(t.Lat, t.Lon, fLat, fLon, pos.Lat, pos.Lon)) / 1852
	along := calc.AlongTrackMeters(t.Lat, t.Lon, fLat, fLon, pos.Lat, pos.Lon) / 1852
	alignNM := calc.AlongTrackMeters(t.Lat, t.Lon, fLat, fLon, a.Latitude, a.Longitude) / 1852
	if cross > finalFixOffNM || along > alignNM+0.5 {
		return final, true
	}
	return k, false
}

// levelToFinal is the way to the final's align and join points (wps, the
// two) for an arrival at pos and fromFt told a level altFt with nothing of
// its STAR left: straight toward the align point, at altFt from where it
// reaches it (at fpm, kts), held to where a ProcedureDescentFtPerNm descent
// meets the align point's height, then the final as planned. An error when
// that does not fit before the align point, or altFt is below it.
func levelToFinal(pos airport.LatLon, fromFt, altFt, fpm, kts float64, wps []types.SIMCONNECT_DATA_WAYPOINT) ([]types.SIMCONNECT_DATA_WAYPOINT, error) {
	align := wps[0]
	if altFt < align.Altitude-50 {
		return nil, fmt.Errorf("%.0f ft is below the final's %.0f ft where it is joined", altFt, align.Altitude)
	}
	if kts <= 0 {
		kts = ProcedureSpeedKts
	}
	at := airport.LatLon{Lat: align.Latitude, Lon: align.Longitude}
	toAlign := calc.HaversineNM(pos.Lat, pos.Lon, at.Lat, at.Lon)
	brg := calc.BearingDegrees(pos.Lat, pos.Lon, at.Lat, at.Lon)
	reach := 0.0
	if fromFt > 0 {
		reach = math.Abs(altFt-fromFt) / (fpm * 60 / kts)
	}
	down := math.Max(0, (altFt-align.Altitude)/ProcedureDescentFtPerNm)
	if reach+down > toAlign-0.5 {
		return nil, fmt.Errorf("%.1f NM from the final: no room to level at %.0f ft and descend to it", toAlign, altFt)
	}
	point := func(nm float64) types.SIMCONNECT_DATA_WAYPOINT {
		lat, lon := calc.DisplaceByHeading(pos.Lat, pos.Lon, brg, nm*1852)
		return procedureWaypoint(airport.LatLon{Lat: lat, Lon: lon}, altFt, align.KtsSpeed)
	}
	var out []types.SIMCONNECT_DATA_WAYPOINT
	if reach > 0.1 {
		out = append(out, point(reach))
	}
	if down > 0.5 {
		out = append(out, point(toAlign-down))
	}
	return append(out, wps...), nil
}

// levelBeforeFinal flies an arrival with only its final ahead to altFt
// (levelToFinal): ErrNotOnProcedure within FinalOpenNM of it. Expedited
// (throughFt > 0) at expeditedFPM, else climbOnFPM. c.mu held.
func (c *ArrivalController) levelBeforeFinal(fromFt, altFt, throughFt, kts float64) error {
	pos := c.last.Position
	if _, ok := c.beforeFinal(pos, c.cornerAhead()); !ok {
		return ErrNotOnProcedure
	}
	wps := c.proc.Waypoints
	fpm := climbOnFPM
	if throughFt > 0 {
		fpm = expeditedFPM
	}
	out, err := levelToFinal(pos, fromFt, altFt, fpm, kts, wps[len(wps)-2:])
	if err != nil {
		return err
	}
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, c.airWaypoints(out)); err != nil {
		return err
	}
	c.proc.Waypoints, c.procNext = out, 0
	return nil
}
