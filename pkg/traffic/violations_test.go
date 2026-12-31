package traffic

import (
	"math"
	"strings"
	"testing"
	"time"
)

// TestViolationModesAndShares: the modes and kinds parse; the AI errors'
// shares grow fun → standard → simulation; a draw is the same for the
// same seed; the speed limit's exemptions (CAP 493 S1 Ch2 §3A.5 (1), (2)).
func TestViolationModesAndShares(t *testing.T) {
	for in, want := range map[string]ViolationMode{"": ViolationsOff, "off": ViolationsOff, "scripted": ViolationsScripted, "random": ViolationsRandom} {
		if m, err := ParseViolationMode(in); err != nil || m != want {
			t.Errorf("%q: %v %v", in, m, err)
		}
	}
	if _, err := ParseViolationMode("often"); err == nil {
		t.Error("an unknown mode taken")
	}
	if _, err := ParseViolationKind("LEVEL_BUST"); err != nil {
		t.Error(err)
	}
	if _, err := ParseViolationKind("loitering"); err == nil {
		t.Error("an unknown kind taken")
	}
	for _, k := range AIErrorKinds {
		f, s, m := AIErrorShare(k, WxFun), AIErrorShare(k, WxStandard), AIErrorShare(k, WxSimulation)
		if !(0 < f && f < s && s < m && m < 1) {
			t.Errorf("%s: %v %v %v", k, f, s, m)
		}
	}
	if AIErrorShare(ViolationSpeed, WxStandard) != 0 {
		t.Error("a player check has an AI share")
	}
	n := 0
	for i := range 1000 {
		cs := "CSA" + string(rune('A'+i%26)) + string(rune('A'+i/26))
		if ViolationRoll(7, ViolationWrongTurn, cs, 0, 0.1) {
			n++
		}
		if ViolationRoll(7, ViolationWrongTurn, cs, 0, 0.1) != ViolationRoll(7, ViolationWrongTurn, cs, 0, 0.1) {
			t.Fatal("not the same for the same seed")
		}
	}
	if n < 60 || n > 140 {
		t.Errorf("%d of 1000 at 0.1", n)
	}
	if ViolationRoll(7, ViolationWrongTurn, "CSA1", 0, 0) {
		t.Error("a share of 0 drew")
	}
	for _, c := range []struct {
		cl    AirspaceClass
		rules string
		want  bool
	}{{"A", "IFR", false}, {"B", "VFR", false}, {ClassC, "IFR", false}, {ClassC, "VFR", true}, {ClassD, "IFR", true}, {ClassG, "", true}} {
		if got := SpeedLimitApplies(c.cl, c.rules); got != c.want {
			t.Errorf("class %s %s: %v", c.cl, c.rules, got)
		}
	}
	if d := PressureAltitudeFt(5000, 1003.25) - 5270; math.Abs(d) > 1 {
		t.Errorf("pressure altitude off by %v", d)
	}
	if ias := IASFromGround(300, 10000); ias < 245 || ias > 255 {
		t.Errorf("IAS %v at 300 kt GS, 10000 ft", ias)
	}
}

// TestViolationCalls: the controllers' words and the crews' readbacks.
func TestViolationCalls(t *testing.T) {
	if tx := IncursionHold(PosTower, "CSA1"); tx.Text != "CSA1, hold position" || tx.Params[ParamViolation] != string(ViolationRunwayIncursion) {
		t.Errorf("%+v", tx)
	}
	cl := CheckLevel(PosDeparture, "CSA1", "flight level 240")
	if cl.Text != "CSA1, confirm level, cleared level is flight level 240" {
		t.Errorf("%q", cl.Text)
	}
	if rb, ok := Readback(cl); !ok || rb.Text != "Flight level 240, CSA1" {
		t.Errorf("readback %q %v", rb.Text, ok)
	}
	if z := ZoneInfringement(PosTower, "OKABC", "Ruzyne"); z.Text != "OKABC, caution, traffic believed to be you in the Ruzyne control zone without clearance, confirm intentions" {
		t.Errorf("%q", z.Text)
	}
	if _, ok := Readback(ZoneInfringement(PosTower, "OKABC", "")); ok {
		t.Error("the infringement call read back")
	}
	if _, ok := Readback(ReadBackRequest(PosGround, "CSA1")); ok {
		t.Error("read back read back")
	}
}

// slipRadio is blockRadio with slips s.
func slipRadio(at time.Time, s *RadioSlips) (*Radio, *[]Transmission) {
	r, heard := blockRadio(at, nil)
	r.SetSlips(s)
	return r, heard
}

// TestReadbackSlips: a squawk read back wrong (share 1) is corrected:
// "negative" and the right code (CAP 413 §2.71), then read back right; on a
// player's station (Correct false) the wrong readback stands. A missed
// readback: after a silence "read back" (§2.69) and the readback; on a
// player's station the readback comes late, unasked. Each is reported.
// None set: the readback as ever.
func TestReadbackSlips(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	one := func(Transmission) float64 { return 1 }
	var got []ViolationKind
	var fixed []bool
	on := func(k ViolationKind, _, _ Transmission, corrected bool) {
		got, fixed = append(got, k), append(fixed, corrected)
	}
	sq := Squawk(PosApproach, "CSA1", "4521")

	r, heard := slipRadio(t0, &RadioSlips{Seed: 1, Wrong: one, OnSlip: on})
	r.Transmit("LKPR", sq)
	want := []string{"CSA1, squawk 4521", "Squawk 4531, CSA1", "CSA1, negative, squawk 4521", "Squawk 4521, CSA1"}
	if h := texts(*heard); strings.Join(h, "|") != strings.Join(want, "|") {
		t.Errorf("wrong readback: %q, want %q", h, want)
	}
	r, heard = slipRadio(t0, &RadioSlips{Seed: 1, Wrong: one, OnSlip: on, Correct: func(Transmission) bool { return false }})
	r.Transmit("LKPR", sq)
	if h := texts(*heard); strings.Join(h, "|") != "CSA1, squawk 4521|Squawk 4531, CSA1" {
		t.Errorf("on a player's station: %q", h)
	}
	r, heard = slipRadio(t0, &RadioSlips{Seed: 1, Missed: one, OnSlip: on})
	r.Transmit("LKPR", sq)
	h := *heard
	if len(h) != 3 || h[1].Text != "CSA1, read back" || h[2].Text != "Squawk 4521, CSA1" || h[1].At.Sub(h[0].At) < slipSilence {
		t.Errorf("missed readback: %q", texts(h))
	}
	r, heard = slipRadio(t0, &RadioSlips{Seed: 1, Missed: one, OnSlip: on, Correct: func(Transmission) bool { return false }})
	r.Transmit("LKPR", sq)
	if h := *heard; len(h) != 2 || h[1].Text != "Squawk 4521, CSA1" || h[1].At.Sub(h[0].At) < slipLate {
		t.Errorf("missed on a player's station: %q", texts(h))
	}
	if len(got) != 4 || got[0] != ViolationReadback || got[2] != ViolationMissedReadback || !fixed[0] || fixed[1] || !fixed[2] || fixed[3] {
		t.Errorf("reported %v %v", got, fixed)
	}
	// None: as ever; share 0: as ever.
	for _, s := range []*RadioSlips{nil, {Seed: 1, Wrong: func(Transmission) float64 { return 0 }}} {
		r, heard = slipRadio(t0, s)
		r.Transmit("LKPR", sq)
		if h := texts(*heard); strings.Join(h, "|") != "CSA1, squawk 4521|Squawk 4521, CSA1" {
			t.Errorf("no slips: %q", h)
		}
	}
}
