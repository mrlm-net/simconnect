package world

import (
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// heldArr is an arrival on its final.
type heldArr struct{ arrivalCtl }

func (heldArr) State() traffic.ArrivalState { return traffic.ArrivalApproaching }

// TestCrewNoClearanceHeldForTraffic (VECTOR.PRO #107): KLAX VOI124 on the
// player's tower, its "cleared to land" pressed 1 s before the decision
// point and held for AAL1893 on its take-off roll (landHeld): the crew goes
// around for the runway occupied, not charged -50 "no landing clearance".
// With the one it was held for gone, the clearance is the player's to give
// again: not given, it is charged as before.
func TestCrewNoClearanceHeldForTraffic(t *testing.T) {
	for _, c := range []struct {
		name    string
		rolling bool
		charged bool
	}{
		{"held for one still on its roll", true, false},
		{"held for one gone since", false, true},
	} {
		w := New(Options{DataDir: t.TempDir()})
		cc := newControlCenter(nil, w.st.core)
		cc.game.On, cc.game.ICAO = true, "KLAX"
		tw := newTowers(cc, nil)
		it := &controlled{ID: 1, Tail: "VOI124", ICAO: "KLAX", cc: cc, arr: heldArr{}, spoken: map[string]bool{}, removed: make(chan struct{})}
		it.gates.Store(true) // the player's tower
		it.landHeld = "AAL1893"
		cc.items[1] = it
		list := []traffic.RunwayUser{{Callsign: "VOI124", Arrival: true, Phase: traffic.RunwayFinal, Established: true, DistanceNM: 0.5, End: "24R"}}
		if c.rolling {
			list = append(list, traffic.RunwayUser{Callsign: "AAL1893", Phase: traffic.RunwayRolling, GroundKts: 120, End: "24R"})
		}
		tw.crewDecides("KLAX", list, map[string]*controlled{"VOI124": it})
		cc.game.mu.Lock()
		events := strings.Join(cc.game.Events, "\n")
		cc.game.mu.Unlock()
		charged := strings.Contains(events, "VOI124 went around: no landing clearance")
		if charged != c.charged {
			t.Errorf("%s: charged %v, want %v (%q)", c.name, charged, c.charged, events)
		}
		tw.mu.Lock()
		round := tw.given["VOI124 goaround"]
		tw.mu.Unlock()
		if !round {
			t.Errorf("%s: no go-around", c.name)
		}
	}
}
