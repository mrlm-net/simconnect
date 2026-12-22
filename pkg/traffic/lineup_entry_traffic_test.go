package traffic

import "testing"

// TestLineUpWaitsForTrafficOnItsWayOn (VECTOR.PRO #134, TNCM): cleared to
// line up, a departure does not start onto the runway into an aircraft
// taxiing across its way from the holding point; it says whom it waits for
// and lines up once that one is by. Before, WIA682 lined up into WIA212
// taxiing past its holding point on H, 1-3 m apart.
func TestLineUpWaitsForTrafficOnItsWayOn(t *testing.T) {
	gp := NewGroundPicture()
	ctl, _, run, now := injectedDeparture(t, TaxiRequest{HoldForClearances: true}, TaxiWithGroundPicture(gp))
	go func() {
		for range ctl.Events() {
		}
	}()
	for _, gate := range []struct {
		state TaxiState
		clear func()
	}{{TaxiAwaitingPushback, ctl.ClearPushback}, {TaxiAwaitingTaxi, ctl.ClearToTaxi}} {
		if !run(gate.state, 60*900) {
			t.Fatalf("state %v", ctl.State())
		}
		gate.clear()
	}
	if !run(TaxiHoldingShort, 60*900) {
		t.Fatalf("state %v, want holding short", ctl.State())
	}
	ctl.mu.Lock()
	entry := ctl.entryPath()
	ctl.mu.Unlock()
	if len(entry) == 0 {
		t.Fatal("no way on")
	}
	across := entry[0]
	report := func() { gp.Report(99, across, ctl.end.Heading+90, MotionProfileFor("FSLTL DHC6 WIA Winair"), *now) }
	report()
	ctl.ClearToLineUp()
	for i := 0; i < 60*30; i++ {
		if i%60 == 0 {
			report() // still there
		}
		run(TaxiLiningUp, 1)
	}
	if s := ctl.State(); s != TaxiHoldingShort {
		t.Fatalf("one across its way on: %v, want holding short", s)
	}
	if by := ctl.last.StoppedBy; by != "traffic ahead #99" {
		t.Errorf("stopped by %q", by)
	}
	gp.Forget(99)
	if !run(TaxiLiningUp, 60*30) {
		t.Fatalf("the way on clear: %v, want lining up", ctl.State())
	}
}

// TestLineUpAtHold (VECTOR.PRO #134, TNCM H): on its stand a departure
// already tells the line-up it will take from the holding point its route
// ends at, as it tells it there (LineUpLeft), so ground can keep it off a
// holding point it would wait at.
func TestLineUpAtHold(t *testing.T) {
	ctl, _, run, _ := injectedDeparture(t, TaxiRequest{HoldForClearances: true})
	go func() {
		for range ctl.Events() {
		}
	}()
	if !run(TaxiAwaitingPushback, 600) {
		t.Fatalf("state %v", ctl.State())
	}
	before := ctl.LineUpAtHold()
	ctl.ClearPushback()
	if !run(TaxiAwaitingTaxi, 60*900) {
		t.Fatalf("state %v", ctl.State())
	}
	ctl.ClearToTaxi()
	if !run(TaxiHoldingShort, 60*900) {
		t.Fatalf("state %v", ctl.State())
	}
	there := ctl.LineUpLeft()
	if before <= 0 || before < there*2/3 || before > there*3/2 {
		t.Errorf("on its stand %v, at the holding point %v", before, there)
	}
}
