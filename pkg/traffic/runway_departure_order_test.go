package traffic

import (
	"testing"
	"time"
)

// TestRunwayDepartureOrder: the departure order (VECTOR.PRO ask #96): lined up first, then the
// holding points first come first; each behind the one before it with the
// interval it needs and why (a medium behind a heavy: wake, 2 min); the
// first behind the last to roll, with the time still to run; a crossing is
// no departure.
func TestRunwayDepartureOrder(t *testing.T) {
	r := NewRunwayController(RunwayControllerOptions{})
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	a := RunwayUser{Callsign: "CSA1", Wake: WakeFor("A320"), Phase: RunwayHoldingShort, Route: "VENO5A"}
	b := RunwayUser{Callsign: "QTR2", Wake: WakeFor("B77W"), Phase: RunwayHoldingShort, Route: "ARTU6M"}
	c := RunwayUser{Callsign: "TVS3", Wake: WakeFor("B738"), Phase: RunwayHoldingShort, Route: "DOBE4A"}
	x := RunwayUser{Callsign: "OKX", Phase: RunwayHoldingShort, Crossing: true}
	r.Decide(t0, []RunwayUser{a})
	r.Decide(t0.Add(10*time.Second), []RunwayUser{a, b})
	d := r.Decide(t0.Add(20*time.Second), []RunwayUser{c, x, b, a})
	got := d.Departures
	if len(got) != 3 || got[0].Callsign != "CSA1" || got[1].Callsign != "QTR2" || got[2].Callsign != "TVS3" {
		t.Fatalf("order %+v, want CSA1, QTR2, TVS3 (first come first, no crossing)", got)
	}
	for i, s := range got {
		if s.Number != i+1 || s.Phase != "holding short" {
			t.Errorf("%s: number %d phase %q", s.Callsign, s.Number, s.Phase)
		}
	}
	if s := got[1]; s.Behind != "CSA1" || s.GapSec != 60 || s.GapFor != "" {
		t.Errorf("QTR2 behind a medium on another route: %+v", s)
	}
	if s := got[2]; s.Behind != "QTR2" || s.GapSec != WakeDepartureInterval.Seconds() || s.GapFor != "wake" {
		t.Errorf("TVS3 behind the heavy: %+v, want wake %v", s, WakeDepartureInterval)
	}

	// CSA1 lines up and rolls: QTR2 is the first, behind it, the time left.
	a.Phase = RunwayRolling
	d = r.Decide(t0.Add(30*time.Second), []RunwayUser{a, b, c})
	got = d.Departures
	if len(got) != 2 || got[0].Callsign != "QTR2" || got[0].Behind != "CSA1" || got[0].LeftSec <= 0 || got[0].LeftSec > 60 {
		t.Errorf("with CSA1 rolling: %+v", got)
	}
}
