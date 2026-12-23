package traffic

import (
	"slices"
	"testing"
	"time"
)

// TestBacktrackEntersOutsideLandingWindow (#1680): a departure that
// backtracks to its threshold is on the landing path the whole way, so it
// enters only when, its whole backtrack and line-up counted (LineUpIn), it
// is past the end of the runway in use before the arrival crosses the
// threshold (ICAO runway separation, the user's decision 2026-12-22;
// before, never with an arrival inside ClearToLandNM, 6 NM); it waits at
// its holding point. A departure lining up at its threshold the same, its
// own line-up shorter.
func TestBacktrackEntersOutsideLandingWindow(t *testing.T) {
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	r0 := NewRunwayController(RunwayControllerOptions{})
	back := RunwayUser{Callsign: "DEP1", Phase: RunwayHoldingShort, End: "10", Backtracks: true, LineUpIn: 150 * time.Second}
	need := takeoffSaidIn + r0.lineUpFrom(back) + r0.rollToEnd(back)
	nm := func(d time.Duration) float64 { return d.Hours() * 100 } // LandsIn: at least 100 kt
	for _, c := range []struct {
		name   string
		lineUp time.Duration
		nm     float64
		enter  bool
	}{
		{"backtrack, the arrival at the threshold before it is past the end", 150 * time.Second, nm(need - 20*time.Second), false},
		{"backtrack, the arrival at the threshold just before", 150 * time.Second, nm(need - 5*time.Second), false},
		{"backtrack, past the end first", 150 * time.Second, nm(need + 20*time.Second), true},
		{"at the threshold, the same arrival", 40 * time.Second, nm(need - 20*time.Second), true},
	} {
		got := NewRunwayController(RunwayControllerOptions{}).Decide(now, []RunwayUser{
			{Callsign: "DEP1", Phase: RunwayHoldingShort, End: "10", Backtracks: c.lineUp > 60*time.Second, LineUpIn: c.lineUp},
			{Callsign: "ARR1", Phase: RunwayFinal, Arrival: true, End: "10", DistanceNM: c.nm, GroundKts: 90, Established: true},
		})
		entered := slices.Contains(got.LineUp, "DEP1") || slices.Contains(got.Takeoff, "DEP1") || got.LineUpBehind["DEP1"] != "" || got.LineUpBehindDeparting["DEP1"] != ""
		if entered != c.enter {
			t.Errorf("%s (%.1f NM): entered %v, want %v (waiting: %q)", c.name, c.nm, entered, c.enter, got.Waiting["DEP1"])
		}
	}
}
