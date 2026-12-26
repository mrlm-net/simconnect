package traffic

import (
	"testing"
	"time"
)

// TestDepartureGapForReady (#1780): a departure held on its stand for a
// stream of arrivals gets a departure gap, named for it, behind the first
// arrival landing once it can be at the runway, not before; none asked,
// none opened.
func TestDepartureGapForReady(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	list := []ApproachAircraft{arr("CSA1", "A320", 40), arr("DLH2", "A320", 44), arr("AFR3", "A320", 48), arr("KLM4", "A320", 52)}
	plain := NewApproachSequencer("08R", SequencerOptions{}).Update(now, list)
	for _, e := range plain {
		if e.SpacingWhy == "departure gap" {
			t.Fatalf("a gap with no departure: %+v", e)
		}
	}
	s := NewApproachSequencer("08R", SequencerOptions{})
	// Ready once DLH2 has landed: the gap behind it, in front of AFR3.
	ready := plain[1].Landing.Add(-30 * time.Second)
	s.SetDepartureReady([]DepartureReady{{Callsign: "ROT301", At: ready}})
	seq := s.Update(now, list)
	for i, e := range seq {
		want := ""
		if e.Callsign == "AFR3" {
			want = "departure gap for ROT301"
		}
		if e.SpacingWhy != want && (want != "" || e.SpacingWhy == "departure gap for ROT301") {
			t.Errorf("%d %s: spacing why %q, want %q", i, e.Callsign, e.SpacingWhy, want)
		}
	}
	if seq[2].Callsign != "AFR3" || seq[2].Landing.Sub(seq[1].Landing) <= plain[2].Landing.Sub(plain[1].Landing) {
		t.Errorf("AFR3 %v behind DLH2, before %v: no wider gap", seq[2].Landing.Sub(seq[1].Landing), plain[2].Landing.Sub(plain[1].Landing))
	}
}
