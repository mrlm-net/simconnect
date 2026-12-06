package traffic

import (
	"testing"
	"time"
)

// TestEarlyPushbackWaitsForDoors (VECTOR.PRO #104): a pushback given
// mid-boarding, the tug at the nose, is acted on (beacon, push) only once
// the crew is ready; the turnaround reads boarding, then closing
// DoorsCloseTime before that, then ready. Before, the beacon came at the
// clearance and the push 2 to 4 s later, its doors still closing.
func TestEarlyPushbackWaitsForDoors(t *testing.T) {
	ctl, _, run, now := injectedDeparture(t, TaxiRequest{HoldForClearances: true, PushbackAt: time.Now().Add(5 * time.Minute)})
	run(TaxiPushback, 60*30) // settled on the stand
	if ctl.State() != TaxiAwaitingPushback || ctl.last.Turnaround != TurnaroundBoarding {
		t.Fatalf("state %v, turnaround %q: want boarding", ctl.State(), ctl.last.Turnaround)
	}
	ready := ctl.last.ReadyAt
	if ready.IsZero() || !ready.After(*now) {
		t.Fatalf("ready at %v, now %v", ready, *now)
	}
	ctl.ClearPushback() // early: mid-boarding
	var closing time.Time
	for !now.After(ready) && ctl.State() == TaxiAwaitingPushback {
		run(TaxiPushback, 30)
		if ctl.last.Turnaround == TurnaroundClosing && closing.IsZero() {
			closing = *now
		}
		if ctl.lights.Beacon && now.Before(ready) {
			t.Fatalf("beacon on %v before the crew is ready", ready.Sub(*now).Round(time.Second))
		}
	}
	if ctl.State() != TaxiAwaitingPushback {
		t.Fatalf("state %v before the crew is ready", ctl.State())
	}
	if closing.IsZero() || ready.Sub(closing) < DoorsCloseTime-2*time.Second || ready.Sub(closing) > DoorsCloseTime+2*time.Second {
		t.Errorf("closing began %v before ready, want %v", ready.Sub(closing), DoorsCloseTime)
	}
	if !run(TaxiPushback, 60*120) {
		t.Fatalf("no push after the crew was ready: %v, turnaround %q", ctl.State(), ctl.last.Turnaround)
	}
	if ctl.last.Turnaround != "" {
		t.Errorf("turnaround %q pushing", ctl.last.Turnaround)
	}
}
