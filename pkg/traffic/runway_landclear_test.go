package traffic

import (
	"slices"
	"testing"
	"time"
)

// TestTakeoffLeavesTheArrivalItsLandingClearance: a take-off ahead of an
// arrival goes only when the departure is past the end of the runway in
// use before the arrival crosses the threshold (ICAO runway separation,
// the user's decision 2026-12-22; before, LandingClearanceNM after its
// take-off besides), one still lining up counted with its line-up too
// (live LKPR: OKJTX cleared 36 s into an 80 s line-up with CSA1312 close
// behind).
func TestTakeoffLeavesTheArrivalItsLandingClearance(t *testing.T) {
	rot := RunwayOccupancyIn(WakeFor("A320"), false, RunwayDry)
	nm := func(d time.Duration) float64 { return d.Hours() * 140 }

	r := NewRunwayController(RunwayControllerOptions{})
	tight := nm(takeoffSaidIn + rot - 5*time.Second)
	c := r.Decide(time.Now(), []RunwayUser{dep("CSA1", "A320", RunwayLinedUp), final("KLM1", tight)})
	if slices.Contains(c.Takeoff, "CSA1") {
		t.Fatalf("take-off with the arrival %.1f NM out: the arrival at the threshold before it is past the end", tight)
	}
	room := nm(takeoffSaidIn + rot + 5*time.Second)
	c = r.Decide(time.Now(), []RunwayUser{dep("CSA1", "A320", RunwayLinedUp), final("KLM1", room)})
	if !slices.Contains(c.Takeoff, "CSA1") {
		t.Fatalf("not cleared with the arrival %.1f NM out: %s", room, c.Waiting["CSA1"])
	}

	r = NewRunwayController(RunwayControllerOptions{})
	ok := dep("OKJTX", "A320", RunwayLinedUp)
	ok.LiningUp, ok.LineUpIn = true, 80*time.Second
	c = r.Decide(time.Now(), []RunwayUser{ok, final("CSA1312", 5)})
	if slices.Contains(c.Takeoff, "OKJTX") {
		t.Fatal("one still lining up 80 s cleared for take-off with the arrival 5 NM out")
	}
}
