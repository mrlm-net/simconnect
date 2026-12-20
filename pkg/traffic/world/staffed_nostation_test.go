package world

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestStaffedApproachNoStation (VECTOR.PRO #132 h): LROP has a tower,
// ground and delivery but no approach station. A player who picks APP
// there staffs approach (and departure) by position: the arrivals on
// approach and the departures climbing on departure are the player's,
// the arrivals on tower the AI's, as at a field with an approach station.
func TestStaffedApproachNoStation(t *testing.T) {
	b, err := os.ReadFile("../../airport/testdata/LROP-layout.json")
	if err != nil {
		t.Fatal(err)
	}
	var l airport.Layout
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	l.Frequencies = []airport.Frequency{{Kind: airport.FreqTower, MHz: 120.9, Name: "OTOPENI"}, {Kind: airport.FreqGround, MHz: 121.85, Name: "OTOPENI"}, {Kind: airport.FreqClearance, MHz: 121.75, Name: "OTOPENI"}}
	g, err := airport.BuildGraph(&l)
	if err != nil {
		t.Fatal(err)
	}
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	cc.graph = func(string) (*airport.Graph, error) { return g, nil }
	for _, s := range cc.stations("LROP") {
		if s.Position == traffic.PosApproach {
			t.Fatalf("the bed has an approach station: %+v", s)
		}
	}
	w.SetStaffed([]StaffedStation{{ICAO: "LROP", Position: "approach"}, {ICAO: "LROP", Position: "departure"}})
	var holds []bool
	mk := func(id int, tail string, pos traffic.Position, arr bool) *controlled {
		it := &controlled{ID: id, Tail: tail, ICAO: "LROP", cc: cc, graph: g, spoken: map[string]bool{}, removed: make(chan struct{})}
		if arr {
			it.Kind, it.arr = "arrival", holdArr{holds: &holds}
		} else {
			it.Kind, it.dep = "departure", &askDep{}
			it.view.State = traffic.TaxiComplete.String()
		}
		it.atc = pos
		cc.items[id] = it
		return it
	}
	onApp := mk(1, "TVS1103", traffic.PosApproach, true)
	onTwr := mk(2, "DLH1988", traffic.PosTower, true)
	climbing := mk(3, "AFR107", traffic.PosDeparture, false)
	cc.checkStaffed(time.Now())
	if !onApp.gates.Load() {
		t.Error("TVS1103 on approach: not the player's")
	}
	if onTwr.gates.Load() {
		t.Error("DLH1988 on tower: the player's")
	}
	if !climbing.gates.Load() {
		t.Error("AFR107 climbing on departure: not the player's")
	}
	// Leaving approach for tower, the player hands it over (no auto
	// handoff), as from an approach station.
	at, _ := onApp.station(traffic.PosApproach)
	if s, ok := cc.core.staffedAt("LROP", traffic.PosApproach, at); !ok || s.AutoHandoff {
		t.Errorf("approach %q at LROP: staffed %v (%+v), want the player's, handed over by the player", at, ok, s)
	}
}
