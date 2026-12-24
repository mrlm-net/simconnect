package world

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestFinalSpacingOnlyAfterApproach (#1764): with the player on approach at
// a field without an approach station, arrivals that came straight onto
// the tower are not charged spacing on final; one approach has worked is charged.
func TestFinalSpacingOnlyAfterApproach(t *testing.T) {
	b, err := os.ReadFile("../../airport/testdata/LROP-layout.json")
	if err != nil {
		t.Fatal(err)
	}
	var l airport.Layout
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	l.Frequencies = []airport.Frequency{{Kind: airport.FreqTower, MHz: 120.9, Name: "OTOPENI"}, {Kind: airport.FreqGround, MHz: 121.85, Name: "OTOPENI"}}
	g, err := airport.BuildGraph(&l)
	if err != nil {
		t.Fatal(err)
	}
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	cc.graph = func(string) (*airport.Graph, error) { return g, nil }
	w.SetStaffed([]StaffedStation{{ICAO: "LROP", Position: "approach"}})
	var holds []bool
	mk := func(id int, tail string) *controlled {
		it := &controlled{ID: id, Tail: tail, ICAO: "LROP", Kind: "arrival", cc: cc, graph: g, spoken: map[string]bool{}, removed: make(chan struct{})}
		it.arr = holdArr{holds: &holds}
		it.atc = traffic.PosTower
		return it
	}
	lead, behind := mk(1, "WIA970"), mk(2, "WIA520")
	cc.sequencesAt = func(string) map[string][]traffic.SequenceEntry {
		return map[string][]traffic.SequenceEntry{"08R": {
			{Callsign: "WIA970", DistanceToGoNM: 2, SpacingNM: 5},
			{Callsign: "WIA520", DistanceToGoNM: 6, SpacingNM: 5},
		}}
	}
	items := []*controlled{lead, behind}
	gm := &game{log: cc.game.log, Rules: DefaultGameRules(), conflicts: map[string]time.Time{}}
	now := time.Now()
	gm.finalSpacing(cc, "LROP", items, now)
	if len(gm.eventLog) != 0 {
		t.Fatalf("straight onto the tower, charged: %+v", gm.eventLog)
	}
	behind.hadApproach = true
	gm.finalSpacing(cc, "LROP", items, now.Add(time.Second))
	if len(gm.eventLog) != 1 || gm.eventLog[0].Kind != GameEventSpacing {
		t.Fatalf("worked by approach 4 NM behind, events %+v, want one spacing event", gm.eventLog)
	}
}
