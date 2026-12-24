package traffic

import (
	"slices"
	"testing"
	"time"
)

// TestNoLineUpBehindLongInterval: a jet behind a slow aircraft cleared for
// take-off at an intersection, on the same route, does not line up behind it
// with an arrival due before its own interval runs out (live, LKPR: TVS1109
// lined up behind OKNRF, a Citation at E, waited 2 minutes 13 lined up, and
// LOT1058 went around).
func TestNoLineUpBehindLongInterval(t *testing.T) {
	now := time.Now()
	r := NewRunwayController(RunwayControllerOptions{})
	c25 := dep("OKNRF", "C25C", RunwayHoldingShort)
	c25.AlongM, c25.ClimbKts = 800, 160
	if c := r.Decide(now, []RunwayUser{c25}); len(c.Takeoff) != 1 {
		t.Fatalf("OKNRF alone: %+v, want cleared for take-off", c)
	}
	c25.Phase = RunwayLinedUp
	jet := dep("TVS1109", "B738", RunwayHoldingShort)
	jet.ClimbKts = 250
	rush := dep("CSA986", "A320", RunwayHoldingShort)
	iv := DepartureIntervalSpeeds(c25.Wake, jet.Wake, true, c25.ClimbKts, jet.ClimbKts)
	if iv < 90*time.Second {
		t.Fatalf("interval %s behind the Citation: the case needs a long one", iv)
	}
	for _, nm := range []float64{5, 6, 7, 8} {
		c := r.Decide(now.Add(5*time.Second), []RunwayUser{c25, jet, rush, final("LOT1058", nm)})
		if c.LineUpBehindDeparting["TVS1109"] != "" {
			t.Errorf("arrival on a %.0f NM final, %s to wait behind OKNRF: TVS1109 lined up behind it", nm, iv.Round(time.Second))
		}
	}
}

// TestNoLineUpWaitShortOfBacktrack (VECTOR.PRO #132 a, c): a departure
// that backtracks to its threshold (LOWI 26) is told to line up and wait
// only with the time its own line-up takes (RunwayUser.LineUpIn) before
// the next arrival, not the plain LineUpWaitTime: lined up with too little
// time, it could not go before the arrival, and the arrival could not be
// cleared to land (SWR794 and EZY1972; AFR1371 lined up for 10 minutes).
func TestNoLineUpWaitShortOfBacktrack(t *testing.T) {
	now := time.Now()
	given := 0
	for nm := 6.0; nm <= 14; nm += 0.25 {
		r := NewRunwayController(RunwayControllerOptions{})
		// One just off before it, on another way out: its short interval
		// runs, so it may only line up and wait.
		ahead := dep("AUA1", "A320", RunwayRolling)
		ahead.Route = "RTT2J"
		r.Decide(now, []RunwayUser{ahead})
		back := dep("SWR794", "BCS3", RunwayHoldingShort)
		back.Backtracks, back.LineUpIn = true, 150*time.Second // a long backtrack
		arr := final("EZY1972", nm)
		c := r.Decide(now.Add(5*time.Second), []RunwayUser{back, arr})
		if !slices.Contains(c.LineUp, "SWR794") || slices.Contains(c.Takeoff, "SWR794") {
			continue
		}
		given++
		// Past the runway end before the arrival's threshold (ICAO runway
		// separation, the user's decision 2026-12-22; before, a landing
		// margin besides).
		need := back.LineUpIn + r.rollToEnd(back) + takeoffSaidIn
		if arr.LandsIn() < need {
			t.Errorf("EZY1972 on a %.2f NM final, landing in %s: SWR794 told to line up and wait, its backtrack and roll to the end %s", nm, arr.LandsIn().Round(time.Second), need.Round(time.Second))
		}
	}
	if given == 0 {
		t.Fatal("never told to line up and wait: the case is not tested")
	}
}
