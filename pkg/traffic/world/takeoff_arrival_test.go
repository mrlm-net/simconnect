package world

import (
	"slices"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// liningUpDep is a departure of ours holding short or lining up, its
// line-up still to come (LineUpLeft), not cleared for take-off.
type liningUpDep struct {
	departureCtl
	left time.Duration
}

func (d liningUpDep) LineUpLeft() time.Duration  { return d.left }
func (d liningUpDep) Backtracks() bool           { return false }
func (d liningUpDep) Cleared(action string) bool { return false }
func (d liningUpDep) LineUpClearedAt() time.Time { return time.Time{} }
func (d liningUpDep) RollToEnd() time.Duration   { return 40 * time.Second } // its roll and climb-out to the runway end

// TestTakeoffNotOfferedLiningUpBeforeArrival (VECTOR.PRO #134 a): LKPR 24,
// TVS1292 lining up 52 s from its roll, CSA1416 cleared to land 70 s out:
// "takeoff" is not offered, and given anyway it is held for CSA1416 (the
// tower's own rule: airborne and the landing margin before the arrival).
// Before, it was offered and taken, its roll began as CSA1416 came to its
// decision point, and CSA1416 went around. With the arrival far out, or
// the departure lined up already, it is offered and given.
func TestTakeoffNotOfferedLiningUpBeforeArrival(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	g, err := airport.BuildGraph(lkprLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	cc.graph = func(string) (*airport.Graph, error) { return g, nil }
	tw := newTowers(cc, nil)
	cc.arrivalLanding = tw.arrivalLanding
	cc.departureArrival = func(it *controlled, action string) string { return tw.departureArrival(it, g.Layout, action) }
	dep := &controlled{ID: 1, Tail: "TVS1292", ICAO: "LKPR", Kind: "departure", cc: cc, dep: liningUpDep{left: 52 * time.Second}, removed: make(chan struct{})}
	dep.view = ControlView{ID: 1, Tail: "TVS1292", ICAO: "LKPR", Kind: "departure", Model: "FSLTL B738 TVS Smartwings", Runway: "24", State: traffic.TaxiLiningUp.String(), OnGround: true}
	cc.items[1] = dep
	r, _ := runwayOf(g.Layout, "24")
	k := "LKPR " + r.Name()
	tw.ctl[k] = traffic.NewRunwayController(traffic.RunwayControllerOptions{})
	arrival := func(nm float64) {
		tw.users = map[string][]traffic.RunwayUser{k: {
			{Callsign: "TVS1292", Phase: traffic.RunwayLinedUp, LiningUp: true, LineUpIn: 52 * time.Second, End: "24", Other: true},
			{Callsign: "CSA1416", Phase: traffic.RunwayFinal, Arrival: true, Established: true, DistanceNM: nm, GroundKts: 140, FinalKts: 140, End: "24"},
		}}
		tw.given["CSA1416 land"] = true
	}
	offeredOf := func(action string) bool {
		tw.takeoffArrivals([]*controlled{dep}, func(string) *airport.Layout { return g.Layout })
		return slices.Contains(dep.takeoffOffer([]string{"lineup", "lineupbehind", "takeoff", "abort"}), action)
	}
	offered := func() bool { return offeredOf("takeoff") }
	arrival(140 * 70 / 3600.0) // 70 s out
	if offered() {
		t.Errorf("lining up 52 s from its roll, the arrival cleared to land 70 s out: take-off offered")
	}
	if !dep.departureHeld("takeoff") || dep.view.DepartHeld != "CSA1416" {
		t.Errorf("the take-off given anyway: held %q, want CSA1416", dep.view.DepartHeld)
	}
	// Holding short, its whole line-up to come: neither.
	dep.view.State, dep.view.HoldingShortOf = traffic.TaxiHoldingShort.String(), r.Name()
	if offered() || !dep.departureHeld("takeoff") {
		t.Errorf("holding short, the arrival 70 s out: take-off offered or given")
	}
	// Nor a line-up that would leave it lined up in the arrival's way
	// (CSA1416 about 115 s out: its line-up done after CSA1416's decision
	// point, in the after sweep it went around so).
	arrival(140 * 115 / 3600.0)
	if offeredOf("lineup") || !dep.departureHeld("lineup") || dep.view.DepartHeld != "CSA1416" {
		t.Errorf("holding short, the arrival 115 s out: line-up offered or given (held %q)", dep.view.DepartHeld)
	}
	// The player's, held short by that rule: it waits on CSA1416, said so
	// (departHeld, not charged as a wait on the player), until it is no
	// longer in its way.
	dep.gates.Store(true)
	dep.departHeld, dep.view.DepartHeld = "KLM1573", "KLM1573" // held before for one long gone
	offeredOf("lineup")
	if dep.view.DepartHeld != "CSA1416" {
		t.Errorf("the player's, held short for CSA1416: departHeld %q", dep.view.DepartHeld)
	}
	arrival(12)
	offeredOf("lineup")
	if dep.view.DepartHeld != "" {
		t.Errorf("CSA1416 12 NM out: departHeld %q still", dep.view.DepartHeld)
	}
	// Told to line up behind CSA1416: that is not offered again, and it
	// waits for CSA1416 as told, not on the player.
	tw.behind["TVS1292"] = behindClearance{arrival: "CSA1416", icao: "LKPR", rwy: "24"}
	if offeredOf("lineupbehind") || dep.view.DepartHeld != "CSA1416" {
		t.Errorf("told to line up behind CSA1416: offered again %v, departHeld %q", offeredOf("lineupbehind"), dep.view.DepartHeld)
	}
	delete(tw.behind, "TVS1292")
	// Another of ours told to line up behind on that runway: not offered,
	// and given anyway, held for that one (TNCM: JBU436 and WIA558 both
	// lined up behind the 747, -100).
	tw.behind["WIA558"] = behindClearance{arrival: "CSA1416", icao: "LKPR", rwy: r.Name()}
	if offeredOf("lineupbehind") {
		t.Error("another told to line up behind on 24: offered to TVS1292 too")
	}
	dep.graph = g
	if err := tw.behindNext(dep); err != nil || dep.view.DepartHeld != "WIA558" {
		t.Errorf("given anyway: %v, departHeld %q", err, dep.view.DepartHeld)
	}
	if _, ok := tw.behind["TVS1292"]; ok {
		t.Error("given anyway: TVS1292 told to line up behind too")
	}
	delete(tw.behind, "WIA558")
	dep.departHeld, dep.view.DepartHeld = "", ""
	offeredOf("lineup")
	dep.gates.Store(false)
	if !offeredOf("lineup") || dep.departureHeld("lineup") {
		t.Errorf("holding short, the arrival 12 NM out: line-up not offered or held (%q)", dep.view.DepartHeld)
	}
	// The arrival 10 NM out: offered and given.
	dep.view.State, dep.view.HoldingShortOf = traffic.TaxiLiningUp.String(), ""
	arrival(10)
	if !offered() || dep.departureHeld("takeoff") {
		t.Errorf("the arrival 10 NM out: take-off not offered (%v) or held (%q)", offered(), dep.view.DepartHeld)
	}
	// Lined up already: in the landing's way, the take-off only clears it.
	arrival(140 * 70 / 3600.0)
	dep.view.State = traffic.TaxiLinedUp.String()
	if !offered() || dep.departureHeld("takeoff") {
		t.Errorf("lined up, the arrival 70 s out: take-off not offered or held (%q)", dep.view.DepartHeld)
	}
}
