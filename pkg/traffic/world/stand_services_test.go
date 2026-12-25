package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestStandServicesListed (#1766): a departure's stairs, GPU and buses are
// on its vehicles with their kind and state, a bus with which of the
// flight's it is and whether it deboards.
func TestStandServicesListed(t *testing.T) {
	prof := traffic.ProfileFor("A320").Motion
	stairs := traffic.NewSimObjectStairs(nil, nil, "Stairs", 1, prof)
	gpu := traffic.NewSimObjectFuelTruck(nil, nil, "GPU", 2, prof)
	bus := func(n int) traffic.FuelService { return traffic.NewSimObjectBus(nil, nil, "Bus", 3, n, prof) }
	it := &controlled{Tail: "AAL895"}
	it.addServices(stairs, gpu, []traffic.FuelService{bus(0), bus(1)}, []traffic.FuelService{bus(0)})
	got := it.serviceViews()
	want := []struct {
		kind    string
		n       int
		deboard bool
	}{{"stairs", 0, false}, {"gpu", 0, false}, {"bus", 1, true}, {"bus", 1, false}, {"bus", 2, false}}
	if len(got) != len(want) {
		t.Fatalf("%d vehicles, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Kind != w.kind || g.N != w.n || g.Deboard != w.deboard || g.State != traffic.VehicleWaiting {
			t.Errorf("vehicle %d: %s n %d deboard %v %s, want %s n %d deboard %v waiting", i, g.Kind, g.N, g.Deboard, g.State, w.kind, w.n, w.deboard)
		}
	}
	it.addServices(nil, nil, nil, nil)
	if n := len(it.serviceViews()); n != len(want) {
		t.Errorf("none added: %d vehicles, want %d", n, len(want))
	}
}
