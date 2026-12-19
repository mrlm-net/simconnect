package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// pushAskDep is a departure on its stand asking for its push: no push
// area and no route (nothing passing, no arrival paired).
type pushAskDep struct{ departureCtl }

func (pushAskDep) PushArea() (airport.Occupied, bool) { return airport.Occupied{}, false }
func (pushAskDep) Route() *airport.Route              { return nil }
func (pushAskDep) State() traffic.TaxiState           { return traffic.TaxiAwaitingPushback }
func (pushAskDep) HoldPushback(bool)                  {}

// TestGroundSaysWhyPushHeld (VECTOR.PRO #122 b): the AI's ground holding
// a requested push says why in ControlView.GroundHeld: a ground stop with
// the schedule's reason. Before, only a push held for a backtracking
// arrival said so; TNCM KLM217 and LOWI LOT1844 asked for 10 minutes and
// more with no reason shown.
func TestGroundSaysWhyPushHeld(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	it := &controlled{ID: 1, Tail: "KLM217", ICAO: "TNCM", cc: cc, dep: pushAskDep{}, delivered: true, spoken: map[string]bool{}, removed: make(chan struct{})}
	cc.items[1] = it
	it.request, it.groundStop, it.groundStopWhy = "pushback", true, "departure queue 6"
	it.answer("pushback")
	it.mu.Lock()
	got := it.view.GroundHeld
	it.mu.Unlock()
	if got != "ground stop: departure queue 6" {
		t.Errorf("held by the ground stop: groundHeld %q", got)
	}
	// Released: no reason left.
	s := &scheduler{cc: cc}
	s.Hold(traffic.ManagedFlight{Flight: traffic.Flight{Callsign: "KLM217"}}, false)
	it.mu.Lock()
	got = it.view.GroundHeld
	it.mu.Unlock()
	if got != "" {
		t.Errorf("ground stop lifted: groundHeld %q", got)
	}
}
