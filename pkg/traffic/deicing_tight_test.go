package traffic

import (
	"errors"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestDeicingPadTightStand: a departure whose only way off its stand is
// tight (an A320 off LKPR's C-apron stands the clearance check finds
// narrow) is taken Tight without icing, and the de-icing pad the engine
// puts on its way must not turn it into a refusal "aircraft does not fit"
// (VECTOR.PRO #106). A controller's own via point still is refused.
func TestDeicingPadTightStand(t *testing.T) {
	g := lkprGraph(t)
	const model = "FSLTL A320 Air France SL"
	found := 0
	for i, p := range g.Layout.Parking {
		if p.Radius < 15 {
			continue
		}
		ctl := NewTaxiController(NewFleet(&eventClient{}))
		plain := TaxiRequest{Graph: g, Parking: i, Runway: "24", Model: model, Tail: "CSA633"}
		if err := ctl.Start(plain); err != nil {
			continue
		}
		if !ctl.route.Tight {
			continue
		}
		found++
		route := ctl.route
		padAt := g.Nodes[route.Nodes[len(route.Nodes)*2/3]].Position
		pad := &airport.DeicingPad{Name: "DA2", Position: padAt}
		iced := plain
		iced.Deice = &Deicing{Pad: pad}
		if err := NewTaxiController(NewFleet(&eventClient{})).Start(iced); err != nil {
			t.Errorf("stand %s: tight without icing, refused with the pad: %v", p.Label(), err)
		}
		// The same via point asked by a controller stays refused.
		node, _ := g.NearestNode(padAt, 50)
		opts := ctl.req.Options
		opts.Via = []airport.NodeID{node}
		if _, err := g.RouteToRunway(i, "24", opts); !errors.Is(err, airport.ErrTooNarrow) {
			t.Errorf("stand %s, controller's via %d: %v, want ErrTooNarrow", p.Label(), node, err)
		}
		opts.EngineVia = true
		if r, err := g.RouteToRunway(i, "24", opts); err != nil || !r.Tight {
			t.Errorf("stand %s, engine's via %d: %v, want a Tight route", p.Label(), node, err)
		}
		if found >= 6 {
			break
		}
	}
	if found == 0 {
		t.Skip("no stand of the LKPR capture is left by a tight route only")
	}
}
