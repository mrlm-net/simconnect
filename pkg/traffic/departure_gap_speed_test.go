package traffic

import (
	"testing"
	"time"
)

// A departure gap behind a slower leader is set up wider by the closing
// the speeds make, as the normal spacing is: it must still be there at the
// threshold (live, CSA814 6.3 NM behind a Citation at 110 kt down to
// 4.6 NM at 7 NM to go, sent around).
func TestDepartureGapCompression(t *testing.T) {
	s := NewApproachSequencer("24", SequencerOptions{})
	a320 := ApproachAircraft{Callsign: "CSA814", Wake: Wake{WakeMedium, RecatD}, FinalKts: 140}
	same := ApproachAircraft{Callsign: "CSA1", Wake: Wake{WakeMedium, RecatD}, FinalKts: 140}
	citation := ApproachAircraft{Callsign: "OKXIT", Wake: Wake{WakeLight, RecatF}, FinalKts: 110}
	_, even := s.departureGap(same, a320, ApproachConditions{}, 1)
	_, slow := s.departureGap(citation, a320, ApproachConditions{}, 1)
	cmp := s.compressionNM(citation, a320)
	if want := DefaultDepartureGapNM + cmp; cmp < 0.5 || slow < want-0.05 || slow <= even {
		t.Errorf("departure gap behind the Citation %.1f NM (closing %.1f), behind an A320 %.1f: want %.1f and more than behind the A320", slow, cmp, even, want)
	}
}

// TestDepartureGapUnderTenMiles: a gap for one departure between two
// A320s is under 8.5 NM on final, not 10: the tower lets the departure go
// with the arrival still LandingClearanceNM (2 NM) out once airborne; the
// rest is its line-up behind the leader (LineUpBehindReady)
// (offline LKPR: 10 NM gaps before nearly every arrival held the runway to
// 14 arrivals an hour, every arrival 15–25 min late at 10 an hour).
func TestDepartureGapUnderTenMiles(t *testing.T) {
	s := NewApproachSequencer("24", SequencerOptions{})
	a := ApproachAircraft{Callsign: "CSA1", Wake: Wake{WakeMedium, RecatD}, FinalKts: 140}
	b := ApproachAircraft{Callsign: "CSA2", Wake: Wake{WakeMedium, RecatD}, FinalKts: 140}
	if _, nm := s.departureGap(a, b, ApproachConditions{}, 1); nm > 8.5 {
		t.Errorf("departure gap between two A320s %.1f NM", nm)
	}
}

// TestDepartureGapBacktrack (VECTOR.PRO #133): a gap for a departure that
// backtracks counts the leader off the runway and then the departure's
// whole line-up (SetDepartureBacktrack), at least what the tower then
// needs to let it go (its line-up, its take-off run, the clearance said
// and the margin, before the follower lands); it never lines up behind a
// landing arrival (#1680). Before, the gap counted LineUpBehindReady, the
// tower the backtrack (about 1m45s at LOWI 26, v0.214.1), and no gap was
// ever wide enough: at LOWI WZZ1228 held short 31 minutes with arrivals
// landing in every gap made for it. Without one that backtracks the gap
// is as before.
func TestDepartureGapBacktrack(t *testing.T) {
	a := ApproachAircraft{Callsign: "EZY1", Wake: Wake{WakeMedium, RecatD}, FinalKts: 140}
	b := ApproachAircraft{Callsign: "EZY2", Wake: Wake{WakeMedium, RecatD}, FinalKts: 140}
	dep := Wake{WakeMedium, RecatD}
	const back = 105 * time.Second // LOWI 26's backtrack as the tower counted it (CHANGELOG 0.214.1)
	plain := NewApproachSequencer("26", SequencerOptions{})
	g0, nm0 := plain.departureGap(a, b, ApproachConditions{}, 1)
	s := NewApproachSequencer("26", SequencerOptions{})
	s.SetDepartureBacktrack(back)
	g, nm := s.departureGap(a, b, ApproachConditions{}, 1)
	tower := NewRunwayController(RunwayControllerOptions{})
	need := a.occupancy(RunwaySurface(0)) + max(tower.opts.LineUpWaitTime, back) + RunwayOccupancyIn(dep, false, RunwaySurface(0)) + takeoffSaidIn + tower.opts.Margin
	if g < need {
		t.Errorf("gap for a backtracking departure %v (%.1f NM), the tower needs %v", g, nm, need)
	}
	if g <= g0 {
		t.Errorf("gap for a backtracking departure %v not wider than for one lining up behind %v", g, g0)
	}
	s.SetDepartureBacktrack(0)
	if g1, nm1 := s.departureGap(a, b, ApproachConditions{}, 1); g1 != g0 || nm1 != nm0 {
		t.Errorf("none backtracking: gap %v (%.1f NM), want as before %v (%.1f NM)", g1, nm1, g0, nm0)
	}
}
