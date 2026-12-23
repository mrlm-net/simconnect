package traffic

import (
	"testing"
	"time"
)

// TestLineUpBehindRollPast: told to line up at B behind one starting its
// roll from the threshold, a departure lines up only once that one has
// rolled past B; the room before the next arrival counts that wait (live,
// OKSZG at B waited 31 s for CSA813, lined up 75 s, CSA236 sent around
// with it on the runway). Far enough out, it lines up behind it still:
// past the runway end before the arrival's threshold, as the one rule for
// a departure ahead of an arrival has it.
func TestLineUpBehindRollPast(t *testing.T) {
	csa := dep("CSA813", "A320", RunwayRolling)
	csa.AlongM, csa.GroundKts = 50, 20
	ok := dep("OKSZG", "PC12", RunwayHoldingShort)
	ok.AlongM, ok.Route = 700, "DOBE4A" // another SID: a 1 min interval
	now := time.Now()
	// Past the runway end before the arrival's threshold (ICAO runway
	// separation, the user's decision 2026-12-22): its wait for CSA813 to
	// roll past B, its line-up, the call and its own roll to the end.
	probe := NewRunwayController(RunwayControllerOptions{})
	probe.Decide(now, []RunwayUser{csa}) // its roll started 10 s ago: 50 s of the interval left
	start := max(probe.intervalLeft(now.Add(10*time.Second), ok), RollPastIn(ok.AlongM+IntersectionPassed(ok.Callsign)-csa.AlongM, csa.GroundKts)+probe.opts.LineUpTime) + takeoffSaidIn
	need := start + probe.rollToEnd(ok)
	for _, c := range []struct {
		at     time.Duration
		lineUp bool
	}{{need - 10*time.Second, false}, {need + 10*time.Second, true}} {
		r := NewRunwayController(RunwayControllerOptions{})
		r.Decide(now, []RunwayUser{csa})
		nm := c.at.Hours() * 140
		got := r.Decide(now.Add(10*time.Second), []RunwayUser{csa, ok, dep("AFR634", "A320", RunwayHoldingShort), final("CSA236", nm)})
		if lined := got.LineUpBehindDeparting["OKSZG"] != ""; lined != c.lineUp {
			t.Errorf("arrival %.1f NM out (%v, %v needed): line up behind %v, want %v (waits %q)", nm, c.at.Round(time.Second), need.Round(time.Second), got.LineUpBehindDeparting, c.lineUp, got.Waiting["OKSZG"])
		}
	}
}

func TestRollPastIn(t *testing.T) {
	if d := RollPastIn(1300, 20); d < 25*time.Second || d > 40*time.Second {
		t.Errorf("1300 m from 20 kt: %v", d)
	}
	if RollPastIn(-5, 100) != 0 {
		t.Error("passed: want 0")
	}
}
