package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestLineUpHeldFor (VECTOR.PRO #132 c): the AI's tower holds short a
// departure whose take-off it would hold for an arrival its way out
// meets, as it does for priority traffic and an arrival to the other
// end; a climb restriction that clears it lets it line up.
func TestLineUpHeldFor(t *testing.T) {
	none := func() string { return "" }
	who := func(cs string) func() string { return func() string { return cs } }
	yes, no := func() bool { return true }, func() bool { return false }
	for _, c := range []struct {
		name                      string
		priority, opposite, meets func() string
		capClears                 func() bool
		want                      string
	}{
		{"nothing", none, none, none, no, ""},
		{"priority", who("AFR1"), none, none, no, "priority traffic AFR1"},
		{"opposite", none, who("DLH2"), none, no, "DLH2 landing on the other end"},
		{"its way out meets an arrival", none, none, who("DLH1665 / JBU1354"), no, "DLH1665 / JBU1354 on its way in"},
		{"met, a climb restriction clears it", none, none, who("DLH1665"), yes, ""},
	} {
		if got := lineUpHeldFor(c.priority, c.opposite, c.meets, c.capClears); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestShowTowerHeld (VECTOR.PRO #132 c): a departure of ours lined up on
// the AI's tower and not cleared for take-off says what the tower holds
// it for (ControlView.DepartHeld); once cleared, or the player's, nothing;
// the player's own held clearance is shown before it.
func TestShowTowerHeld(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	tw := newTowers(cc, nil)
	var released []string
	dep := &controlled{ID: 1, Tail: "DAL576", ICAO: "KJFK", cc: cc, dep: lineUpHoldDep{held: &released}, removed: make(chan struct{})}
	ours := map[string]*controlled{"DAL576": dep}
	list := []traffic.RunwayUser{{Callsign: "DAL576", Phase: traffic.RunwayLinedUp, End: "22L"}}
	c := traffic.RunwayClearances{Waiting: map[string]string{"DAL576": "DLH1665 / JBU1354 on its way in"}}
	tw.showTowerHeld(list, c, ours)
	if dep.view.DepartHeld != "DLH1665 / JBU1354 on its way in" {
		t.Fatalf("lined up and held: departHeld %q", dep.view.DepartHeld)
	}
	tw.mu.Lock()
	tw.given["DAL576 takeoff"] = true
	tw.mu.Unlock()
	tw.showTowerHeld(list, c, ours)
	if dep.view.DepartHeld != "" {
		t.Errorf("cleared for take-off: departHeld %q", dep.view.DepartHeld)
	}
	// Lining up still: not held lined up yet.
	tw.mu.Lock()
	delete(tw.given, "DAL576 takeoff")
	tw.mu.Unlock()
	lining := []traffic.RunwayUser{{Callsign: "DAL576", Phase: traffic.RunwayLinedUp, LiningUp: true, End: "22L"}}
	tw.showTowerHeld(lining, c, ours)
	if dep.view.DepartHeld != "" {
		t.Errorf("lining up: departHeld %q", dep.view.DepartHeld)
	}
	// The player's: theirs to clear, nothing of the AI's.
	dep.gates.Store(true)
	tw.showTowerHeld(list, c, ours)
	if dep.view.DepartHeld != "" {
		t.Errorf("the player's: departHeld %q", dep.view.DepartHeld)
	}
	// The player's take-off held for traffic shows, not overwritten.
	dep.gates.Store(false)
	dep.departHeld, dep.view.DepartHeld = "AUA1752", "AUA1752"
	tw.showTowerHeld(list, c, ours)
	if dep.view.DepartHeld != "AUA1752" {
		t.Errorf("the player's hold overwritten: departHeld %q", dep.view.DepartHeld)
	}
}
