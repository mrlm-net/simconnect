package traffic

import (
	"strings"
	"testing"
	"time"
)

// TestSequencerProtection: a VIP with priority and a protected landing
// keeps its own time; the arrivals not yet established due within its
// window land after it, its After on, their SpacingWhy the protection's.
// One due well before it is left alone. Without the protection (priority
// only) the one behind is spaced by the wake alone.
func TestSequencerProtection(t *testing.T) {
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	list := []ApproachAircraft{
		{Callsign: "EARLY1", Wake: WakeFor("A320"), DistanceToGoNM: 24, GroundKts: 220},
		{Callsign: "CEF001", Wake: WakeFor("A319"), DistanceToGoNM: 50, GroundKts: 220},
		{Callsign: "CSA2", Wake: WakeFor("A320"), DistanceToGoNM: 52, GroundKts: 220},
	}
	run := func(protect bool) []SequenceEntry {
		s := NewApproachSequencer("24", SequencerOptions{TacticalSwapGain: -1})
		s.SetPriority("CEF001", true)
		if protect {
			s.SetProtections(map[string]Protection{"CEF001": {Before: 3 * time.Minute, After: 3 * time.Minute, Why: "special flight CEF001"}})
		}
		return s.Update(now, list)
	}
	by := func(seq []SequenceEntry) map[string]SequenceEntry {
		m := map[string]SequenceEntry{}
		for _, e := range seq {
			m[e.Callsign] = e
		}
		return m
	}
	plain, prot := by(run(false)), by(run(true))
	vip := prot["CEF001"]
	if vip.Delay > time.Second || !vip.Landing.Equal(plain["CEF001"].Landing) {
		t.Fatalf("VIP: delay %s, landing %v (without %v): want its own time", vip.Delay, vip.Landing, plain["CEF001"].Landing)
	}
	c := prot["CSA2"]
	if c.Landing.Before(vip.Landing.Add(3*time.Minute)) || !strings.HasPrefix(c.SpacingWhy, "special flight") {
		t.Errorf("CSA2 lands %s after the VIP (%q), want at least 3m", c.Landing.Sub(vip.Landing), c.SpacingWhy)
	}
	if d := plain["CSA2"].Landing.Sub(vip.Landing); d >= 3*time.Minute {
		t.Fatalf("without protection CSA2 already %s behind: the test proves nothing", d)
	}
	if e := prot["EARLY1"]; e.Delay > time.Second || e.Number != 1 {
		t.Errorf("EARLY1 (well before the window): number %d, delay %s", e.Number, e.Delay)
	}
}

// TestSequencerClosedWindow: no arrival not yet established lands in a
// closed window (a VIP's departure); one due in it lands at its end.
func TestSequencerClosedWindow(t *testing.T) {
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	s := NewApproachSequencer("24", SequencerOptions{TacticalSwapGain: -1})
	list := []ApproachAircraft{{Callsign: "CSA1", Wake: WakeFor("A320"), DistanceToGoNM: 40, GroundKts: 220}}
	base := s.Update(now, list)[0].Landing
	w := TimeWindow{From: base.Add(-time.Minute), To: base.Add(4 * time.Minute), Why: "special flight"}
	s.SetClosedWindows([]TimeWindow{w})
	e := s.Update(now.Add(time.Second), list)[0]
	if e.Landing.Before(w.To) {
		t.Errorf("landing %v, window to %v", e.Landing, w.To)
	}
	s.SetClosedWindows(nil)
	if again := s.Update(now.Add(2*time.Second), list)[0]; again.Landing.After(base.Add(30 * time.Second)) {
		t.Errorf("window gone: landing %v, want about %v", again.Landing, base)
	}
}

// TestSpecialWords: the words of the special flights.
func TestSpecialWords(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{SpecialHeld("CSA1", 4, SpecialReason).Text, "CSA1, negative. Expect 4 minutes delay due special flight"},
		{SpecialHeld("CSA1", 1, SpecialReason).Text, "CSA1, negative. Expect one minute delay due special flight"},
		{SpecialDelay(PosApproach, "CSA1", 3, SpecialReason).Text, "CSA1, expect 3 minutes delay due special flight"},
		{FormationCall(PosApproach, "Prague Approach", "CEF21", 4).Text, "Prague Approach, CEF21 flight, formation of 4 aircraft"},
		{FormationAck(PosApproach, "CEF21", 2).Text, "CEF21 flight, roger, formation of 2 aircraft"},
		{FormationElementLanding("CEF21", 2).Text, "CEF21 2, cleared to land in turn"},
		{FastJetTraffic(PosApproach, "CSA1", 2, 8, "crossing left to right", 2, 2100).Text,
			"CSA1, traffic, 2 o'clock, 8 miles, crossing left to right, formation of 2 fast jets, 2 thousand feet above, fast moving"},
		{FastJetTraffic(PosTower, "CSA1", 10, 5, "opposite direction", 1, -3000).Text,
			"CSA1, traffic, 10 o'clock, 5 miles, opposite direction, fast jet, 3 thousand feet below, fast moving"},
	} {
		if c.got != c.want {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
	if d := StateDesignator("LKPR"); d != "CEF" {
		t.Errorf("LKPR designator %q", d)
	}
	if cs := SpecialCallsign("EDDF", false, 10); cs != "GAF21" {
		t.Errorf("EDDF military %q", cs)
	}
	if cs := SpecialCallsign("KJFK", true, 0); cs != "" {
		t.Errorf("KJFK %q: none known", cs)
	}
	if m, err := ParseSpecialMode(""); err != nil || m.Active() {
		t.Errorf("'' %v %v", m, err)
	}
	if _, err := ParseSpecialMode("sometimes"); err == nil {
		t.Error("a mode not known taken")
	}
}

// TestSpecialModel: a VIP flies a VIP/BBJ/ACJ title of its type where one
// is installed, else the type's generic one; a military one a title named
// MILITARY or AIR FORCE, else the stand-in's.
func TestSpecialModel(t *testing.T) {
	models := []string{"FSLTL A319 Air France SL", "FSLTL A319 ACJ VIP", "FSLTL C25C Generic", "FSLTL A320 DLH Lufthansa"}
	if m, fb := SpecialModel(models, "A319", true); m != "FSLTL A319 ACJ VIP" || fb != "" {
		t.Errorf("VIP: %q %q", m, fb)
	}
	if m, fb := SpecialModel(models[:1], "A319", true); m != "FSLTL A319 Air France SL" || fb != "generic" {
		t.Errorf("VIP none installed: %q %q", m, fb)
	}
	if m, fb := SpecialModel(models, FastJetStandIn, false); m != "FSLTL C25C Generic" || fb != "generic" {
		t.Errorf("military: %q %q", m, fb)
	}
	if m, fb := SpecialModel(nil, FastJetStandIn, false); m != FastJetStandIn || fb != "type" {
		t.Errorf("nothing listed: %q %q", m, fb)
	}
}
