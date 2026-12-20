package world

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestReachableStand (VECTOR.PRO #132 f): KJFK, an arrival off 22L given a
// stand no runway has a way in to (its taxi-in planned later failed:
// "airport: no route") is given another its runway reaches.
func TestReachableStand(t *testing.T) {
	b, err := os.ReadFile("../../airport/testdata/KJFK.json")
	if err != nil {
		t.Fatal(err)
	}
	var raw airport.RawAirport
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	l, err := airport.BuildLayout(raw)
	if err != nil {
		t.Fatal(err)
	}
	g, err := airport.BuildGraph(l)
	if err != nil {
		t.Fatal(err)
	}
	alloc := traffic.NewStandAllocator(nil, g)
	const end = "22L"
	half := 18.0
	var cut []int
	for _, i := range l.SuitableStands(half) {
		if alloc.TaxiIn(end, i) < 0 {
			cut = append(cut, i)
		}
	}
	if len(cut) == 0 {
		t.Skip("every KJFK stand reachable from 22L in this layout: nothing to test")
	}
	// The allocator's first pick one with no way in to it.
	req := traffic.StandRequirements{Owner: "DAL817", HalfSpan: half, Runway: end, Prefer: cut[:1]}
	s, err := assignStand(alloc, req, standAirline)
	if err != nil {
		t.Fatal(err)
	}
	if s != cut[0] {
		t.Skipf("stand %s preferred, %s given: the bed does not pick one cut off", l.Parking[cut[0]].Label(), l.Parking[s].Label())
	}
	var skipped []int
	got, err := reachableStand(alloc, req, standAirline, s, end, func(i int) { skipped = append(skipped, i) })
	if err != nil {
		t.Fatal(err)
	}
	if alloc.TaxiIn(end, got) < 0 {
		t.Errorf("given stand %s, no way in to it from %s", l.Parking[got].Label(), end)
	}
	if !slices.Contains(skipped, cut[0]) {
		t.Errorf("stand %s, cut off, not skipped (%v)", l.Parking[cut[0]].Label(), skipped)
	}
	if o, ok := alloc.Occupant(cut[0]); ok && o.Owner == "DAL817" {
		t.Errorf("stand %s still held for DAL817", l.Parking[cut[0]].Label())
	}
	t.Logf("%d stands cut off from %s; %s skipped, %s given", len(cut), end, l.Parking[cut[0]].Label(), l.Parking[got].Label())
}
