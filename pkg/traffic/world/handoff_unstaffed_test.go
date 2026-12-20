package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestVFRDepartureLeavesTowerUnstaffed (VECTOR.PRO #132 g): at a field
// with no tower of its own and nobody staffed (TFFJ), a VFR departure
// done with the field leaves the tower as one does with a station
// staffed (to departure), said by nobody (#1314: no one to check in
// with). Before, it stayed the tower's for good.
func TestVFRDepartureLeavesTowerUnstaffed(t *testing.T) {
	for _, staffed := range []bool{false, true} {
		w := New(Options{DataDir: t.TempDir()})
		cc := newControlCenter(nil, w.st.core)
		l := *lkprLayout(t)
		l.Frequencies = nil // no tower: uncontrolled with nobody staffed
		g, err := airport.BuildGraph(&l)
		if err != nil {
			t.Fatal(err)
		}
		cc.graph = func(string) (*airport.Graph, error) { return g, nil }
		if staffed {
			w.SetStaffed([]StaffedStation{{ICAO: l.ICAO, Position: "delivery", AutoHandoff: true}})
		}
		it := &controlled{ID: 1, Tail: "WIA1570", ICAO: l.ICAO, Kind: "departure", cc: cc, dep: &askDep{}, graph: g, spoken: map[string]bool{}, removed: make(chan struct{})}
		it.view = ControlView{ID: 1, Tail: "WIA1570", ICAO: l.ICAO, Kind: "departure", Rules: "VFR", ATC: "tower", State: traffic.TaxiComplete.String()}
		it.atc = traffic.PosTower
		it.mu.Lock()
		it.handoff(TaxiOrArrival{dep: &traffic.TaxiEvent{State: traffic.TaxiComplete}})
		atc, view := it.atc, it.view.ATC
		it.mu.Unlock()
		if atc != traffic.PosDeparture || view != string(traffic.PosDeparture) {
			t.Errorf("staffed %v: airport done, with %q (view %q), want departure", staffed, atc, view)
		}
	}
}
