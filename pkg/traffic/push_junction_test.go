package traffic

import (
	"errors"
	"testing"
)

// TestPlanPushJunction (VECTOR.PRO #131 b): at LKPR, a B752 (38.05 m,
// over the 36 m limit of B1, B2 and H1, eAIP LKPR AD 2.20.4.7) on gate
// B11 has no push pose that fits; PlanPush gives the push a live
// departure flies instead (planPushback's, to the stand's junction),
// marked Junction, from its stand, with its taxi-out from the junction.
// Before, ErrNoPushPose, as for a stand that faces out. An A320 there
// still gets its pose.
func TestPlanPushJunction(t *testing.T) {
	g := lkprGraph(t)
	for _, p := range g.Layout.Parking {
		if p.Label() != "B11" {
			continue
		}
		for _, rw := range []string{"06", "24"} {
			req := TaxiRequest{Graph: g, Parking: p.Index, Model: "B752", Runway: rw}
			req.Profile.SpanMeters = 38.05 // Boeing 757-200 airport planning document
			got, err := PlanPush(req)
			if errors.Is(err, ErrNoPushPose) || err != nil {
				t.Fatalf("B752 on B11 for %s: %v", rw, err)
			}
			if !got.Junction || len(got.Push) < 2 || len(got.Taxi) < 2 {
				t.Fatalf("B752 on B11 for %s: junction %v, %d push points, %d taxi points", rw, got.Junction, len(got.Push), len(got.Taxi))
			}
			// The live departure's own: the same request flown by a controller.
			c := &TaxiController{req: req, pushJunction: 1}
			c.req.resolveAircraft()
			c.req.Options = withSpan(c.req.Options, c.req.Profile)
			c.req.Options.OwnStands = []int{req.Parking}
			if c.route, err = g.RouteToRunwayEntry(req.Parking, rw, "", c.req.Options); err != nil {
				t.Fatal(err)
			}
			c.origRoute = c.route
			c.planPushback()
			path, err := c.pushPath()
			if err != nil {
				t.Fatal(err)
			}
			if d := localDist(path.PointAt(0), got.Push[0]); d > 0.5 {
				t.Errorf("B752 on B11 for %s: push starts %.1f m from the live one's", rw, d)
			}
			if d := localDist(path.PointAt(path.Length()), got.Push[len(got.Push)-1]); d > 0.5 {
				t.Errorf("B752 on B11 for %s: push ends %.1f m from the live one's", rw, d)
			}
			if got.Taxi[0] != c.route.Points[c.pushJunction] {
				t.Errorf("B752 on B11 for %s: taxi-out from %v, the junction is %v", rw, got.Taxi[0], c.route.Points[c.pushJunction])
			}
		}
		a, err := PlanPush(TaxiRequest{Graph: g, Parking: p.Index, Model: "A320", Runway: "24"})
		if err != nil || a.Junction {
			t.Errorf("A320 on B11: junction %v, %v; want its pose", a.Junction, err)
		}
		return
	}
	t.Fatal("LKPR has no B11")
}
