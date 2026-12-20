package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// lineUpHoldDep is a departure whose crew is held short (HoldLineUp).
type lineUpHoldDep struct {
	departureCtl
	held *[]string
}

func (d lineUpHoldDep) HoldLineUp(who string) { *d.held = append(*d.held, who) }

// TestGoneLeavesHolds (VECTOR.PRO #122 a): an aircraft forgotten
// (removed, cancelled) leaves every hold it was in at once: the player's
// line-up held for it (departHeld) and landing held for it (landHeld)
// name nobody, a crew held short for it lines up, and it is off the
// runway's users the towers last saw. One held for another aircraft is
// still held.
func TestGoneLeavesHolds(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	tw := newTowers(cc, nil)
	cc.leftRunways = tw.leftRunways
	tw.users = map[string][]traffic.RunwayUser{"TFFJ 10/28": {{Callsign: "WIA1814", Arrival: true, Phase: traffic.RunwayRolling}, {Callsign: "WIA1815"}}}
	gone := &controlled{ID: 1, Tail: "WIA1814", ICAO: "TFFJ", cc: cc, removed: make(chan struct{})}
	var released []string
	dep := &controlled{ID: 2, Tail: "WIA1815", ICAO: "TFFJ", cc: cc, dep: lineUpHoldDep{held: &released}, removed: make(chan struct{})}
	dep.departHeld, dep.lineUpHeld, dep.view.DepartHeld = "WIA1814", "WIA1814", "WIA1814"
	other := &controlled{ID: 3, Tail: "WIA1340", ICAO: "TFFJ", cc: cc, dep: lineUpHoldDep{held: &released}, removed: make(chan struct{})}
	other.departHeld, other.view.DepartHeld = "WIA1317", "WIA1317"
	arr := &controlled{ID: 4, Tail: "WIA1108", ICAO: "TFFJ", cc: cc, removed: make(chan struct{})}
	arr.landHeld, arr.landHeldSaid, arr.view.LandHeld = "WIA1814", "WIA1814", "WIA1814"
	for _, it := range []*controlled{gone, dep, other, arr} {
		cc.items[it.ID] = it
	}
	cc.forget(gone)
	if dep.departHeld != "" || dep.lineUpHeld != "" || dep.view.DepartHeld != "" {
		t.Errorf("WIA1815 still held for WIA1814: departHeld %q, lineUpHeld %q, view %q", dep.departHeld, dep.lineUpHeld, dep.view.DepartHeld)
	}
	if len(released) != 1 || released[0] != "" {
		t.Errorf("WIA1815's crew: HoldLineUp %q, want released once", released)
	}
	if other.departHeld != "WIA1317" || other.view.DepartHeld != "WIA1317" {
		t.Errorf("WIA1340 held for WIA1317 let go: %q", other.view.DepartHeld)
	}
	if arr.landHeld != "" || arr.landHeldSaid != "" || arr.view.LandHeld != "" {
		t.Errorf("WIA1108's landing still held for WIA1814: %q", arr.view.LandHeld)
	}
	if u := tw.users["TFFJ 10/28"]; len(u) != 1 || u[0].Callsign != "WIA1815" {
		t.Errorf("runway users %+v, want WIA1815 only", u)
	}
}
