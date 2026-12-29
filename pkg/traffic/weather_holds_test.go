package traffic

import (
	"strings"
	"testing"
	"time"
)

// TestApproachCatMinima: the CAAP 44 minima by category, "III" taken as
// IIIB, "" as IIIC (no limit: nothing holds without capabilities).
func TestApproachCatMinima(t *testing.T) {
	for in, want := range map[string]float64{"I": 550, "CAT II": 300, "IIIa": 175, "3B": 50, "III": 50, "IIIC": 0, "": 0} {
		c, err := ParseApproachCat(in)
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if got := c.MinRVRM(); got != want {
			t.Errorf("%q (%s): %v m, want %v", in, c, got, want)
		}
	}
	if _, err := ParseApproachCat("IV"); err == nil {
		t.Error("IV parsed")
	}
	if !CatI.Below(150) || CatIIIB.Below(150) || CatI.Below(0) || CatIIIC.Below(10) {
		t.Error("Below: CAT I holds at 150 m, IIIB lands, an unknown RVR and IIIC never hold")
	}
}

// TestHoldingFuelMin: the same for the same seed and call sign, within
// its wake's range, different call signs not all the same.
func TestHoldingFuelMin(t *testing.T) {
	seen := map[float64]bool{}
	for _, cs := range []string{"CSA1", "CSA2", "DLH3", "BAW4", "AFR5", "KLM6"} {
		a, b := HoldingFuelMin(7, cs, "A320"), HoldingFuelMin(7, cs, "A320")
		if a != b {
			t.Errorf("%s: %v then %v", cs, a, b)
		}
		if a < 30 || a > 60 {
			t.Errorf("%s A320: %v min, want 30–60", cs, a)
		}
		if h := HoldingFuelMin(7, cs, "B77W"); h < 45 || h > 90 {
			t.Errorf("%s B77W: %v min, want 45–90", cs, h)
		}
		seen[a] = true
	}
	if len(seen) < 2 {
		t.Error("every call sign the same holding fuel")
	}
}

// TestWxFuelNext: ask the delay at WxAskDelayMin, divert at the end when
// it can, else MINIMUM FUEL (CAP 493 §10A.2), then MAYDAY FUEL when the
// committed fuel runs out or the delay told is longer (§10A.6).
func TestWxFuelNext(t *testing.T) {
	for _, c := range []struct {
		step            WxFuelStep
		left, committed float64
		divert          bool
		delay           float64
		want            WxFuelStep
	}{
		{WxFuelHolding, 30, 0, true, 0, WxFuelHolding},
		{WxFuelHolding, 10, 0, true, 0, WxFuelAsked},
		{WxFuelAsked, 5, 0, true, 0, WxFuelAsked},
		{WxFuelAsked, 0, 0, true, 0, WxFuelDiverted},
		{WxFuelHolding, -1, 0, true, 0, WxFuelDiverted},
		{WxFuelAsked, 0, 0, false, 0, WxFuelMinimum},
		{WxFuelMinimum, -5, 10, false, 15, WxFuelMinimum},
		{WxFuelMinimum, -5, 10, false, 30, WxFuelMayday},
		{WxFuelMinimum, -25, 0, false, 15, WxFuelMayday},
		{WxFuelMayday, -30, -10, false, 0, WxFuelMayday},
		{WxFuelDiverted, -30, 0, true, 0, WxFuelDiverted},
	} {
		if got := WxFuelNext(c.step, c.left, c.committed, c.divert, c.delay); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

// TestWeatherHoldPhrases: the words of CAP 493 S3 Ch1 §17.2, §17.3 and
// S1 Ch4 §10A, and the readbacks.
func TestWeatherHoldPhrases(t *testing.T) {
	eat := time.Date(2026, 12, 29, 14, 32, 0, 0, time.UTC)
	for _, c := range []struct {
		tx   Transmission
		want string
	}{
		{RequestWeatherHold(PosApproach, "CSA1", WxHoldMinima), "CSA1, RVR below our minima, request holding"},
		{RequestWeatherHold(PosApproach, "CSA1", WxHoldCell), "CSA1, request holding for weather"},
		{RequestWeatherHold(PosApproach, "CSA1", WxHoldWind), "CSA1, wind outside our limits, request holding"},
		{WeatherHold("CSA1", "OKLUK", EntryDirect, 7000, 7100, 0, 5000), "CSA1, hold at OKLUK as published, maintain flight level 070, no traffic delay expected"},
		{WeatherHold("CSA2", "OKLUK", EntryDirect, 12000, 9000, 2, 5000), "CSA2, hold at OKLUK as published, climb flight level 120, delay not determined, 2 aircraft holding for weather improvement"},
		{RequestDelay(PosApproach, "CSA1", 10), "CSA1, request estimated delay, able to hold 10 more minutes"},
		{DelayEstimate("CSA1", -1, 3, time.Time{}), "CSA1, delay not determined, 3 aircraft holding for weather improvement"},
		{DelayEstimate("CSA1", 0, 1, time.Time{}), "CSA1, no delay expected"},
		{DelayEstimate("CSA1", 12, 3, eat), "CSA1, expect 12 minutes delay"},
		{DelayEstimate("CSA1", 25, 9, eat), "CSA1, expect 25 minutes delay, expected approach time 1432"},
		{MinimumFuel(PosApproach, "CSA1"), "CSA1, MINIMUM FUEL"},
		{MinimumFuelAck("CSA1", 30), "CSA1, roger, expect 30 minutes delay"},
		{MaydayFuel(PosApproach, "Praha Approach", "CSA1", "24"), "MAYDAY MAYDAY MAYDAY FUEL, Praha Approach, CSA1, request priority landing runway 24"},
		{RequestDiversion(PosApproach, "CSA1", "LKTB"), "CSA1, request diversion to LKTB"},
		{WeatherDivert("CSA1", "LKPR", "LKTB", "RVR 1500 metres"), "CSA1, cleared to LKTB, proceed direct, LKTB RVR 1500 metres"},
		{WeatherDivert("CSA1", "LKPR", "LKTB", ""), "CSA1, cleared to LKTB, proceed direct"},
		{WeatherApproach(PosApproach, "CSA1"), "CSA1, request approach"},
		{ApproachTime("CSA1", eat), "CSA1, expected approach time 1432"},
	} {
		if c.tx.Text != c.want {
			t.Errorf("%q\nwant %q", c.tx.Text, c.want)
		}
	}
	if s := DivertingInSaid("LKPR", "LKMT"); s != "diverting to LKPR due weather at LKMT" {
		t.Errorf("%q", s)
	}
	for _, c := range []struct {
		tx   Transmission
		want string
	}{
		{WeatherHold("CSA1", "OKLUK", EntryDirect, 7000, 0, 0, 5000), "Hold at OKLUK as published, maintain flight level 070, CSA1"},
		{WeatherDivert("CSA1", "LKPR", "LKTB", ""), "Cleared to LKTB, proceed direct, CSA1"},
		{ApproachTime("CSA1", eat), "Expected approach time 1432, CSA1"},
	} {
		rb, ok := Readback(c.tx)
		if !ok || rb.Text != c.want {
			t.Errorf("readback of %q: %q %v, want %q", c.tx.Text, rb.Text, ok, c.want)
		}
	}
	if !strings.Contains(MaydayFuel(PosApproach, "", "CSA1", "").Text, "MAYDAY MAYDAY MAYDAY FUEL, CSA1") {
		t.Error("no station: the call sign after the MAYDAY")
	}
}
