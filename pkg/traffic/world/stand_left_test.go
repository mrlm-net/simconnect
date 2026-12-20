package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestStandKeptTillLeft (VECTOR.PRO #133, #122 d): a departure's stand is
// given up once it taxis away from it (onStandM), or once it is done; not
// as it starts to taxi, still on it. At TFFJ one taxiing out of 7W, a stand
// it faced out of, stopped at its mouth giving way; the next departure was
// spawned on 7W on top of it, and each stood behind the other for good.
func TestStandKeptTillLeft(t *testing.T) {
	g, err := airport.BuildGraph(lkprLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	const model = "FSLTL_A320_LYX"
	half := traffic.MotionProfileFor(model).SpanMeters / 2
	stand := g.Layout.Parking[0]
	away := func(m float64) airport.LatLon {
		return airport.LatLon{Lat: stand.Position.Lat + m/111195, Lon: stand.Position.Lon}
	}
	for _, tc := range []struct {
		name  string
		state traffic.TaxiState
		at    airport.LatLon
		freed bool
	}{
		{"pushed back on its stand", traffic.TaxiAwaitingTaxi, away(10), false},
		{"taxiing, still on its stand", traffic.TaxiTaxiing, away(10), false},
		{"taxiing, away from it", traffic.TaxiTaxiing, away(onStandM + 10), true},
		{"holding short, away from it", traffic.TaxiHoldingShort, away(onStandM + 200), true},
		{"cancelled on its stand", traffic.TaxiCancelled, away(0), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := New(Options{DataDir: t.TempDir()})
			cc := newControlCenter(nil, w.st.core)
			stands := traffic.NewStandAllocator(nil, g)
			if err := stands.Occupy(0, "TST1", half); err != nil {
				t.Fatal(err)
			}
			it := &controlled{ID: 1, Tail: "TST1", ICAO: "LKPR", Kind: "departure", cc: cc, dep: &traffic.TaxiController{}, graph: g, stands: stands, stand: 0, removed: make(chan struct{})}
			it.view.Model, it.view.Stand, it.view.Kind = model, stand.Label(), "departure"
			it.update(TaxiOrArrival{dep: &traffic.TaxiEvent{State: tc.state, Position: tc.at, OnGround: true}})
			if free := stands.Free(0, half); free != tc.freed {
				t.Errorf("stand free %v, want %v", free, tc.freed)
			}
		})
	}
}
