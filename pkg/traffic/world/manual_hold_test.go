package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// holdArr records SetHoldForClearance.
type holdArr struct {
	arrivalCtl
	holds *[]bool
}

func (a holdArr) SetHoldForClearance(hold bool) { *a.holds = append(*a.holds, hold) }

// TestSetManualHold (VECTOR.PRO #132 e): an arrival the game spawned gated
// and handed back to automatic control (POST /api/control/{id}/manual?on=0)
// no longer waits clear of the runway for a taxi clearance nobody gives:
// setManual sets the controller's hold as checkStaffed does. One not
// spawned gated is left as it is.
func TestSetManualHold(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	var holds []bool
	it := &controlled{ID: 1, Tail: "TVS1103", ICAO: "LROP", Kind: "arrival", cc: cc, arr: holdArr{holds: &holds}, gatedSpawn: true, spoken: map[string]bool{}, removed: make(chan struct{})}
	it.gates.Store(true)
	it.setManual(false)
	if len(holds) != 1 || holds[0] {
		t.Fatalf("handed back: holds %v, want [false]", holds)
	}
	it.setManual(true)
	if len(holds) != 2 || !holds[1] {
		t.Fatalf("taken again: holds %v, want [false true]", holds)
	}
	var none []bool
	ungated := &controlled{ID: 2, Tail: "DLH1988", ICAO: "LROP", Kind: "arrival", cc: cc, arr: holdArr{holds: &none}, spoken: map[string]bool{}, removed: make(chan struct{})}
	ungated.setManual(false)
	if len(none) != 0 {
		t.Errorf("not spawned gated: holds %v, want none", none)
	}
}

func (holdArr) State() traffic.ArrivalState { return traffic.ArrivalAwaitingTaxi }
