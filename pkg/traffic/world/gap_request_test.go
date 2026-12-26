package world

import (
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestGapDesk (#1780): an AI approach answers tower's request with the
// first departure gap of the sequence (behind whom, when, after how many
// arrivals), names it on the departure (ControlView.Gap), and settles it
// used once the departure went, or unused once the arrival after it
// landed without it; with no gap it can make, it refuses with why. A
// player approach answers itself; a refusal while an arrival could lose
// the time is reported for the score.
func TestGapDesk(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	seq := []traffic.SequenceEntry{
		{Callsign: "CSA1", Landing: now.Add(2 * time.Minute)},
		{Callsign: "DLH2", Leader: "CSA1", Landing: now.Add(4 * time.Minute)},
		{Callsign: "AFR3", Leader: "DLH2", Landing: now.Add(8 * time.Minute), SpacingWhy: "departure gap for ROT301"},
	}
	list := []traffic.ApproachAircraft{{Callsign: "CSA1"}, {Callsign: "DLH2"}, {Callsign: "AFR3"}}
	went := map[string]bool{}
	pass := func(seq []traffic.SequenceEntry) gapPass {
		return gapPass{icao: "LROP", rwy: "08R", seq: seq, list: list, waiting: []string{"ROT301", "WZZ2"}, gone: func(t string) bool { return went[t] }}
	}
	var d gapDesk
	r := d.ask(GapRequestView{ICAO: "LROP", Runway: "08R", Count: 1, By: "tower", At: now})
	if n := d.requested("LROP", "08R", 0); n != 1 {
		t.Errorf("requested %d, want 1", n)
	}
	if u := d.note(now, pass(seq)); u != nil {
		t.Fatalf("settled at once: %+v", u)
	}
	got := d.list("LROP", now)[0]
	if got.ID != r.ID || got.State != GapOpen || got.Behind != "DLH2" || got.Follow != "AFR3" || got.Expect == nil || !got.Expect.Equal(seq[1].Landing) || got.Why != "after 2 arrivals" {
		t.Fatalf("answer %+v", got)
	}
	if len(got.For) != 1 || got.For[0] != "ROT301" {
		t.Errorf("for %v, want the first waiting", got.For)
	}
	if g := d.departure("LROP", "ROT301"); g == nil || g.Behind != "DLH2" || g.Follow != "AFR3" {
		t.Errorf("departure's gap %+v", g)
	}
	// AFR3 landed, ROT301 still on its stand: unused.
	if u := d.note(now.Add(9*time.Minute), pass(seq[:0])); u == nil || u.State != GapUnused {
		t.Fatalf("not unused: %+v", u)
	}
	// Asked again: the departure goes, used.
	d.ask(GapRequestView{ICAO: "LROP", Runway: "08R", Count: 1, At: now})
	d.note(now, pass(seq))
	went["ROT301"] = true
	if u := d.note(now.Add(5*time.Minute), pass(seq)); u != nil {
		t.Fatalf("charged a gap used: %+v", u)
	}
	if l := d.list("LROP", now.Add(5*time.Minute)); l[len(l)-1].State != GapUsed {
		t.Errorf("not used: %+v", l[len(l)-1])
	}
	delete(went, "ROT301") // the next cases: still waiting
	// No gap in the sequence: unable.
	d.ask(GapRequestView{ICAO: "LROP", Runway: "08R", Count: 1, At: now})
	d.note(now, pass(seq[:2]))
	if l := d.list("LROP", now); l[len(l)-1].State != GapUnable {
		t.Errorf("no gap: %+v, want unable", l[len(l)-1])
	}
	// A player approach: asked until answered; its refusal reported.
	p := d.ask(GapRequestView{ICAO: "LROP", Runway: "08R", Count: 1, At: now, ApproachPlayer: true})
	if n := d.requested("LROP", "08R", 0); n != 0 {
		t.Errorf("the AI opens %d for a player approach", n)
	}
	d.note(now, pass(seq))
	if l := d.list("LROP", now); l[len(l)-1].State != GapAsked {
		t.Fatalf("answered for the player: %+v", l[len(l)-1])
	}
	if _, charge, err := d.answer(p.ID, "unable", "", true, now); err != nil || !charge {
		t.Errorf("refusal: charge %v, %v", charge, err)
	}
	if _, _, err := d.answer(p.ID, "open", "", false, now); err == nil {
		t.Error("answered twice")
	}
}
