package traffic

import (
	"slices"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestTightRouteFewestLimits (VECTOR.PRO #131 a): at LKPR no taxi-in to
// C24-C31 fits a code D type since H1 is limited to 36 m (eAIP LKPR AD
// 2.20.4.7). The Tight route it is given from runway 06 breaks the fewest
// published span limits: B D J H H1 (H1 only), not B D J JO H H1 (JO too,
// past a mast VECTOR.PRO measured 1.0 m into the MD11's wingtip). Before,
// the Tight route was the shortest with no regard to the limits.
func TestTightRouteFewestLimits(t *testing.T) {
	g := lkprGraph(t)
	// Spans: Boeing MD-11 and 757-200 airport planning documents (51.97 m,
	// 38.05 m, as VECTOR.PRO's ask gives them); A320 Airbus AC 35.80 m.
	for _, ac := range []struct {
		name string
		half float64
	}{{"MD11", 51.97 / 2}, {"B752", 38.05 / 2}} {
		for _, p := range g.Layout.Parking {
			if l := p.Label(); l != "C24" && l != "C26" && l != "C31" {
				continue
			}
			plan, err := PlanArrival(g, "06", p.Index, ArrivalOptions{Route: airport.RouteOptions{HalfSpan: ac.half}})
			if err != nil {
				t.Fatalf("%s to %s from 06: %v", ac.name, p.Label(), err)
			}
			r := plan.Route
			if !r.Tight || slices.Contains(r.Taxiways, "JO") || !slices.Equal(r.Taxiways, []string{"B", "D", "J", "H", "H1"}) {
				t.Errorf("%s to %s from 06: %v (tight %v), want B D J H H1, tight", ac.name, p.Label(), r.Taxiways, r.Tight)
			}
		}
	}
	// One that fits keeps its route: an A320 by JO as before.
	for _, p := range g.Layout.Parking {
		if p.Label() != "C24" {
			continue
		}
		plan, err := PlanArrival(g, "06", p.Index, ArrivalOptions{Route: airport.RouteOptions{HalfSpan: 35.8 / 2}})
		if err != nil {
			t.Fatal(err)
		}
		if plan.Route.Tight {
			t.Errorf("A320 to C24: tight %v", plan.Route.Taxiways)
		}
		t.Logf("A320 to C24 from 06: %v", plan.Route.Taxiways)
	}
}
