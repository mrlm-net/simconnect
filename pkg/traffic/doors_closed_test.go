package traffic

import (
	"testing"
	"time"
)

// TestEarlyPushbackWaitsForDoors (VECTOR.PRO #104): a pushback given
// mid-boarding, the tug at the nose, starts the doors closing: the
// turnaround reads closing, the beacon and the push come no sooner than
// DoorsCloseTime after the clearance, and before it the turnaround read
// boarding. Before, the beacon came at the clearance and the push 2 to 4 s
// later, its doors still closing.
func TestEarlyPushbackWaitsForDoors(t *testing.T) {
	ctl, _, run, now := injectedDeparture(t, TaxiRequest{HoldForClearances: true, PushbackAt: time.Now().Add(5 * time.Minute)})
	run(TaxiPushback, 60*30) // settled on the stand
	if ctl.State() != TaxiAwaitingPushback || ctl.last.Turnaround != TurnaroundBoarding {
		t.Fatalf("state %v, turnaround %q: want boarding", ctl.State(), ctl.last.Turnaround)
	}
	if ctl.last.ReadyAt.Sub(*now) < 2*DoorsCloseTime {
		t.Fatalf("ready in %v: the test wants the clearance well before", ctl.last.ReadyAt.Sub(*now))
	}
	ctl.ClearPushback() // early: mid-boarding
	given := *now
	run(TaxiPushback, 2)
	if ctl.last.Turnaround != TurnaroundClosing {
		t.Errorf("turnaround %q after the early clearance, want closing", ctl.last.Turnaround)
	}
	var beacon time.Time
	for ctl.State() == TaxiAwaitingPushback && now.Sub(given) < 10*time.Minute {
		run(TaxiPushback, 30)
		if ctl.lights.Beacon && beacon.IsZero() {
			beacon = *now
		}
	}
	if ctl.State() != TaxiPushback {
		t.Fatalf("no push %v after the clearance: %v, turnaround %q", now.Sub(given), ctl.State(), ctl.last.Turnaround)
	}
	if d := beacon.Sub(given); beacon.IsZero() || d < DoorsCloseTime-time.Second {
		t.Errorf("beacon %v after the clearance, want %v at least", d, DoorsCloseTime)
	}
	if d := now.Sub(given); d < DoorsCloseTime {
		t.Errorf("pushing %v after the clearance, want %v at least", d, DoorsCloseTime)
	}
	if ctl.last.Turnaround != "" {
		t.Errorf("turnaround %q pushing", ctl.last.Turnaround)
	}
}
