package world

import (
	"strings"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// heldArr is an arrival on its final.
type heldArr struct{ arrivalCtl }

func (heldArr) State() traffic.ArrivalState { return traffic.ArrivalApproaching }

// Plan: none yet (phrase, a held clearance given).
func (heldArr) Plan() *traffic.ArrivalPlan { return nil }

// TestCrewNoClearanceHeldForTraffic (VECTOR.PRO #107): KLAX VOI124 on the
// player's tower, its "cleared to land" pressed 1 s before the decision
// point and held for AAL1893 on its take-off roll (landHeld): the crew goes
// around for the runway occupied, not charged -50 "no landing clearance".
// With the one it was held for gone, the held clearance is given (#1762 d:
// LOWI, charged -50 once the departure it was held for had left): it lands,
// no go-around and nothing charged.
func TestCrewNoClearanceHeldForTraffic(t *testing.T) {
	for _, c := range []struct {
		name    string
		rolling bool
		charged bool
		round   bool
	}{
		{"held for one still on its roll", true, false, true},
		{"held for one gone since", false, false, false},
	} {
		w := New(Options{DataDir: t.TempDir()})
		cc := newControlCenter(nil, w.st.core)
		cc.game.On, cc.game.ICAO = true, "KLAX"
		w.SetStaffed([]StaffedStation{{ICAO: "KLAX", Position: "tower"}}) // the player's tower (#132 a)
		tw := newTowers(cc, nil)
		it := &controlled{ID: 1, Tail: "VOI124", ICAO: "KLAX", cc: cc, arr: heldArr{}, spoken: map[string]bool{}, removed: make(chan struct{})}
		it.gates.Store(true) // the player's tower
		it.landHeld = "AAL1893"
		cc.items[1] = it
		list := []traffic.RunwayUser{{Callsign: "VOI124", Arrival: true, Phase: traffic.RunwayFinal, Established: true, DistanceNM: 0.5, End: "24R"}}
		if c.rolling {
			list = append(list, traffic.RunwayUser{Callsign: "AAL1893", Phase: traffic.RunwayRolling, GroundKts: 120, End: "24R"})
		}
		tw.given["VOI124 crew"] = true // its stability judged already: no draw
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
		if round != c.round {
			t.Errorf("%s: go-around %v, want %v", c.name, round, c.round)
		}
		it.mu.Lock()
		cleared, held := it.landCleared, it.landHeld
		it.mu.Unlock()
		if want := !c.rolling; cleared != want || (held == "") != want {
			t.Errorf("%s: cleared %v held %q, want cleared %v", c.name, cleared, held, want)
		}
	}
}

// TestCrewNoClearanceAITower (VECTOR.PRO #132 a): a go-around for want of
// a landing clearance is the player's to pay for only with the tower
// working it staffed. LOWI, the player on approach alone: EZY1972 handed
// to the AI's tower, never cleared to land, goes around uncharged; with
// the player on tower the same go-around is charged as before.
func TestCrewNoClearanceAITower(t *testing.T) {
	for _, c := range []struct {
		name    string
		staffed []StaffedStation
		charged bool
	}{
		{"the AI's tower, the player on approach", []StaffedStation{{ICAO: "LOWI", Position: "approach"}}, false},
		{"nobody staffed", nil, false},
		{"the player's tower", []StaffedStation{{ICAO: "LOWI", Position: "tower"}}, true},
	} {
		w := New(Options{DataDir: t.TempDir()})
		cc := newControlCenter(nil, w.st.core)
		cc.game.On, cc.game.ICAO = true, "LOWI"
		w.SetStaffed(c.staffed)
		tw := newTowers(cc, nil)
		it := &controlled{ID: 1, Tail: "EZY1972", ICAO: "LOWI", cc: cc, arr: heldArr{}, spoken: map[string]bool{}, removed: make(chan struct{})}
		it.gates.Store(c.charged) // on a staffed tower, the player's (checkStaffed)
		cc.items[1] = it
		list := []traffic.RunwayUser{{Callsign: "EZY1972", Arrival: true, Phase: traffic.RunwayFinal, Established: true, DistanceNM: 0.5, End: "26"}}
		tw.crewDecides("LOWI", list, map[string]*controlled{"EZY1972": it})
		cc.game.mu.Lock()
		events := strings.Join(cc.game.Events, "\n")
		cc.game.mu.Unlock()
		if charged := strings.Contains(events, "EZY1972 went around: no landing clearance"); charged != c.charged {
			t.Errorf("%s: charged %v, want %v (%q)", c.name, charged, c.charged, events)
		}
		tw.mu.Lock()
		round := tw.given["EZY1972 goaround"]
		tw.mu.Unlock()
		if !round {
			t.Errorf("%s: no go-around", c.name)
		}
	}
}
