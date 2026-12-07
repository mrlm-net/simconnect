package traffic

import (
	"strings"
	"testing"
	"time"
)

// TestBreakWaitCycle (VECTOR.PRO #112): movers each stopped for the next
// are a wait cycle once it has lasted WaitCycleAfter; one soft wait in it
// is released, the next one if it lasts again, and a cycle of hard waits
// only is named but not released.
func TestBreakWaitCycle(t *testing.T) {
	t0 := time.Now()
	const aal, ual, swa = 11, 12, 13
	p := NewGroundPicture()
	// KLAX: AAL holding for oncoming UAL, UAL for oncoming SWA, SWA behind AAL.
	p.ReportWait(aal, ual, WaitOncoming, t0)
	p.ReportWait(ual, swa, WaitOncoming, t0)
	p.ReportWait(swa, aal, WaitBehind, t0)
	if said, _ := p.BreakWaitCycle(aal, t0.Add(WaitCycleAfter/2)); said != "" {
		t.Fatalf("a cycle before WaitCycleAfter: %s", said)
	}
	at := t0.Add(WaitCycleAfter)
	said, rel := p.BreakWaitCycle(swa, at)
	// AAL first: it holds for UAL, which only holds itself; UAL holds for
	// SWA, blocked behind AAL.
	if rel != aal || !p.Released(aal, ual, at) || p.Released(ual, swa, at) {
		t.Fatalf("released #%d (%s), want #%d", rel, said, aal)
	}
	if !strings.Contains(said, "#13 behind #11") || !strings.Contains(said, "#11 goes first") {
		t.Errorf("said %q", said)
	}
	if s, _ := p.BreakWaitCycle(ual, at); s != "" {
		t.Errorf("broken twice at once: %s", s)
	}
	// Still a cycle WaitCycleAfter later: the next one goes.
	at = at.Add(WaitCycleAfter)
	if _, rel := p.BreakWaitCycle(aal, at); rel != ual {
		t.Errorf("second time released #%d, want #%d", rel, ual)
	}
	if p.Released(aal, ual, at.Add(WaitCycleReleaseFor)) {
		t.Error("a release lasting past WaitCycleReleaseFor")
	}
	// One moving again: no cycle.
	p.ReportWait(swa, 0, WaitNone, at)
	if s, _ := p.BreakWaitCycle(aal, at.Add(2*WaitCycleAfter)); s != "" {
		t.Errorf("a cycle with SWA moving: %s", s)
	}

	// LOWI: EZY886 holding for oncoming EZY590, which gives way to it: the
	// one giving way goes first, the other holds clear for it.
	const e886, e590, e1203 = 21, 22, 23
	q := NewGroundPicture()
	q.ReportWait(e886, e590, WaitOncoming, t0)
	q.ReportWait(e590, e886, WaitGiveWay, t0)
	q.ReportWait(e1203, e886, WaitBehind, t0)
	if _, rel := q.BreakWaitCycle(e1203, t0.Add(WaitCycleAfter)); rel != 0 {
		t.Errorf("EZY1203 behind the cycle, not in it: released #%d", rel)
	}
	if _, rel := q.BreakWaitCycle(e886, t0.Add(WaitCycleAfter)); rel != e590 {
		t.Errorf("released #%d, want the one giving way #%d", rel, e590)
	}

	// Nose to nose, each behind the other: named, none released.
	r := NewGroundPicture()
	r.ReportWait(1, 2, WaitBehind, t0)
	r.ReportWait(2, 1, WaitBehind, t0)
	if said, rel := r.BreakWaitCycle(1, t0.Add(WaitCycleAfter)); rel != 0 || !strings.Contains(said, "none can go first") {
		t.Errorf("hard cycle: %q released #%d", said, rel)
	}
	r.Forget(2)
	if s, _ := r.BreakWaitCycle(1, t0.Add(3*WaitCycleAfter)); s != "" {
		t.Errorf("a cycle after one was forgotten: %s", s)
	}
}
