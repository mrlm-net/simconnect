package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// shortDep is a departure of ours holding short at the full length.
type shortDep struct{ liningUpDep }

func (shortDep) Route() *airport.Route { return nil }

// TestBehindTakenBackNamesTheNextArrival (VECTOR.PRO #134, TNCM: WIA957):
// a departure of the player's told to line up behind a landing aircraft,
// taken back by the tower once that one has passed for want of time
// before the arrival after it, names that arrival (departHeld): it waits
// on that one, not on the player, and is not charged the wait while it is
// landing (game.go, #107). Before, nothing named it, and the player was
// charged every 30 s for the line-up the tower had taken back.
func TestBehindTakenBackNamesTheNextArrival(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	g, err := airport.BuildGraph(lkprLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	cc.graph = func(string) (*airport.Graph, error) { return g, nil }
	tw := newTowers(cc, nil)
	dep := &controlled{ID: 1, Tail: "WIA957", ICAO: "LKPR", Kind: "departure", cc: cc, dep: shortDep{}, removed: make(chan struct{}), spoken: map[string]bool{}}
	dep.view = ControlView{ID: 1, Tail: "WIA957", ICAO: "LKPR", Kind: "departure", Model: "FSLTL DHC6 WIA Winair", Runway: "24", State: traffic.TaxiHoldingShort.String(), OnGround: true}
	dep.gates.Store(true)
	cc.items[1] = dep
	r, _ := runwayOf(g.Layout, "24")
	rc := traffic.NewRunwayController(traffic.RunwayControllerOptions{})
	tw.behind["WIA957"] = behindClearance{arrival: "DAL273", icao: "LKPR", rwy: r.Name()}
	list := []traffic.RunwayUser{
		{Callsign: "DAL273", Phase: traffic.RunwayRolling, Arrival: true, GroundKts: 60, End: "24"},
		{Callsign: "JBU1371", Phase: traffic.RunwayFinal, Arrival: true, Established: true, DistanceNM: 1, GroundKts: 140, FinalKts: 140, End: "24"},
	}
	tw.lineUpBehind(rc, "LKPR", r.Name(), list, map[string]*controlled{"WIA957": dep})
	if _, still := tw.behind["WIA957"]; still {
		t.Fatal("JBU1371 a mile out: the line-up behind not taken back (the test's premise)")
	}
	if dep.view.DepartHeld != "JBU1371" {
		t.Errorf("taken back for JBU1371: departHeld %q", dep.view.DepartHeld)
	}
}
