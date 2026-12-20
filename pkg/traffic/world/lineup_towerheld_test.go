package world

import (
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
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

// entryDep is a departure cleared (or not) onto its runway, entering it
// from an intersection.
type entryDep struct {
	departureCtl
	at   time.Time
	held *[]string
}

func (d entryDep) LineUpClearedAt() time.Time { return d.at }
func (d entryDep) Backtracks() bool           { return false }
func (d entryDep) HoldLineUp(who string)      { *d.held = append(*d.held, who) }

// TestLineUpAgainstOneLiningUpNow (VECTOR.PRO #132 d, #118): LKPR 24,
// BAW503 cleared and lining up since the towers' last look (that look
// still saw it holding short), WZZ703 cleared to line up 2 s later: the
// player's line-up is held for BAW503, so is the AI's (preHold), and the
// crew's own look (guardLineUps) holds it short. Before, both lined up.
func TestLineUpAgainstOneLiningUpNow(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	g, err := airport.BuildGraph(lkprLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	cc.graph = func(string) (*airport.Graph, error) { return g, nil }
	tw := newTowers(cc, nil)
	cc.arrivalLanding = tw.arrivalLanding
	t0 := time.Date(2026, 12, 19, 8, 24, 41, 0, time.UTC)
	var held []string
	first := &controlled{ID: 1, Tail: "BAW503", ICAO: "LKPR", Kind: "departure", cc: cc, dep: entryDep{at: t0, held: &held}, removed: make(chan struct{})}
	first.view = ControlView{ID: 1, Tail: "BAW503", ICAO: "LKPR", Kind: "departure", Runway: "24", State: traffic.TaxiLiningUp.String(), OnGround: true}
	second := &controlled{ID: 2, Tail: "WZZ703", ICAO: "LKPR", Kind: "departure", cc: cc, dep: entryDep{held: &held}, removed: make(chan struct{})}
	second.view = ControlView{ID: 2, Tail: "WZZ703", ICAO: "LKPR", Kind: "departure", Runway: "24", State: traffic.TaxiHoldingShort.String(), OnGround: true, HoldingShortOf: "24"}
	cc.items[1], cc.items[2] = first, second
	// The towers' last look: BAW503 still at its holding point.
	stale := []traffic.RunwayUser{
		{Callsign: "BAW503", Phase: traffic.RunwayHoldingShort, End: "24", LineUpCleared: true},
		{Callsign: "WZZ703", Phase: traffic.RunwayHoldingShort, End: "24"},
	}
	r, _ := runwayOf(g.Layout, "24")
	tw.users = map[string][]traffic.RunwayUser{"LKPR " + r.Name(): stale}

	if who := tw.arrivalLanding("LKPR", "24", "WZZ703", false); who != "BAW503" {
		t.Errorf("the player's line-up of WZZ703: held for %q, want BAW503", who)
	}
	tw.preHold(second)
	if second.lineUpHeld != "BAW503" || second.view.DepartHeld != "BAW503" {
		t.Errorf("the AI's line-up of WZZ703: held for %q (view %q), want BAW503", second.lineUpHeld, second.view.DepartHeld)
	}
	// The crew's own look, cleared 2 s later, the users as last seen.
	second.lineUpHeld, second.view.DepartHeld = "", ""
	second.dep = entryDep{at: t0.Add(2 * time.Second), held: &held}
	tw.guardLineUps("LKPR", g.Layout, func(string) []traffic.RunwayUser { return stale })
	if second.lineUpHeld != "BAW503" {
		t.Errorf("WZZ703's crew: held short for %q, want BAW503", second.lineUpHeld)
	}
	// BAW503 gone onto its roll: WZZ703 lines up.
	first.view.State = traffic.TaxiDeparting.String()
	tw.guardLineUps("LKPR", g.Layout, func(string) []traffic.RunwayUser { return nil })
	if second.lineUpHeld != "" {
		t.Errorf("BAW503 rolling: WZZ703 still held short for %q", second.lineUpHeld)
	}
}
