package world

import (
	"context"
	"math"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/airspace"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
)

// VFR flight plans (PlanRequest.Rules "VFR"): nav's VFR plan, told what
// the World knows of the way.

const (
	// vfrCorridorNM: the airports this close to the way count for its
	// highest ground. An estimate.
	vfrCorridorNM = 5.0
	// vfrCeilingStepNM: the way is sampled this often for the controlled
	// airspace over it.
	vfrCeilingStepNM = 1.0
	// vfrSurfaceM: an airspace whose floor is this close to the ground is
	// a control zone the flight enters or leaves (at its ends), not a base
	// to stay under. An estimate.
	vfrSurfaceM = 100.0
)

// planVFRFlight plans dep → arr under VFR: planned once (nav.Plan with
// RulesVFR; no airways read), then again over what the World knows along
// that way when it adds anything: the highest airport within
// vfrCorridorNM (its elevation raises VFROptions.TerrainFt; the World has
// no terrain data, so this is a lower bound of the ground) and, with
// Options.Airspaces and no CeilingFt given, the lowest base of a class B,
// C or D airspace over the way that does not reach down to the ground
// (vfrCeiling).
func (w *World) planVFRFlight(ctx context.Context, dep, arr string, r PlanRequest) (*nav.FlightPlan, error) {
	plan := func(o nav.VFROptions) (*nav.FlightPlan, error) {
		return planBetween(ctx, w.st, dep, arr, r.DepartureRunway, r.ArrivalRunway, r.Type, "", func(q *nav.FlightPlanRequest) {
			q.Rules, q.VFR, q.CruiseFL = nav.RulesVFR, o, r.CruiseFL
			q.SID, q.STAR, q.Approach, q.Route = r.SID, r.STAR, r.Approach, r.Route
		})
	}
	fp, err := plan(r.VFR)
	if err != nil {
		return nil, err
	}
	o := r.VFR
	w.st.mu.Lock()
	refs := w.st.airportRefs
	w.st.mu.Unlock()
	path := make([]airport.LatLon, 0, len(fp.Waypoints))
	for _, p := range fp.Waypoints {
		path = append(path, p.Position)
	}
	for _, a := range refs {
		if ft := a.AltM / 0.3048; ft > o.TerrainFt && nearPath(path, a.Position, vfrCorridorNM) {
			o.TerrainFt = ft
		}
	}
	if s := w.st.core.hooks.Airspaces; s != nil && o.CeilingFt == 0 {
		groundM := o.TerrainFt * 0.3048
		for _, p := range fp.Waypoints {
			if p.Kind == nav.PointAirport || p.Kind == nav.PointRunway {
				groundM = math.Max(groundM, p.AltFt*0.3048)
			}
		}
		o.CeilingFt, o.CeilingName = vfrCeiling(s, path, groundM)
	}
	if o == r.VFR {
		return fp, nil
	}
	return plan(o)
}

// nearPath reports whether p is within nm of the polyline path.
func nearPath(path []airport.LatLon, p airport.LatLon, nm float64) bool {
	for i := 1; i < len(path); i++ {
		a, b := path[i-1], path[i]
		legM := calc.HaversineMeters(a.Lat, a.Lon, b.Lat, b.Lon)
		at := calc.AlongTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon)
		var d float64
		switch {
		case at <= 0 || legM < 1:
			d = calc.HaversineNM(a.Lat, a.Lon, p.Lat, p.Lon)
		case at >= legM:
			d = calc.HaversineNM(b.Lat, b.Lon, p.Lat, p.Lon)
		default:
			d = math.Abs(calc.CrossTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon)) / 1852
		}
		if d <= nm {
			return true
		}
	}
	return len(path) == 1 && calc.HaversineNM(path[0].Lat, path[0].Lon, p.Lat, p.Lon) <= nm
}

// vfrCeiling is the lowest floor, feet MSL, of the airspaces a VFR flight
// needs a clearance for (airspace.VFRNeeds: classes B, C, D) over path,
// sampled every vfrCeilingStepNM, with the ground at groundM for AGL
// floors; those reaching down to within vfrSurfaceM of it (control zones)
// are left out. 0 and "" when there is none.
func vfrCeiling(s *airspace.Store, path []airport.LatLon, groundM float64) (float64, string) {
	needs := airspace.VFRNeeds()
	best, name := math.Inf(1), ""
	visit := func(lat, lon float64) {
		list, err := s.At(lat, lon)
		if err != nil {
			return
		}
		for _, a := range list {
			if a.NoLimits() || needs[a.Type] != airspace.NeedClearance {
				continue
			}
			if f := a.Floor(groundM); f > groundM+vfrSurfaceM && f < best {
				best, name = f, a.Name
			}
		}
	}
	for i := 1; i < len(path); i++ {
		a, b := path[i-1], path[i]
		n := max(1, int(math.Ceil(calc.HaversineNM(a.Lat, a.Lon, b.Lat, b.Lon)/vfrCeilingStepNM)))
		for k := 0; k <= n; k++ {
			lat, lon := calc.IntermediatePoint(a.Lat, a.Lon, b.Lat, b.Lon, float64(k)/float64(n))
			visit(lat, lon)
		}
	}
	if math.IsInf(best, 1) {
		return 0, ""
	}
	return math.Round(best / 0.3048), name
}
