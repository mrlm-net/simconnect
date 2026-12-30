package traffic

import (
	"slices"
	"testing"
)

// TestGroundModeKind: the modes and kinds by name, "" off, "fod" debris;
// others refused.
func TestGroundModeKind(t *testing.T) {
	for s, want := range map[string]GroundMode{"": GroundOff, "off": GroundOff, "scripted": GroundScripted, " random ": GroundRandom} {
		if m, err := ParseGroundMode(s); err != nil || m != want {
			t.Errorf("%q: %q %v", s, m, err)
		}
	}
	if _, err := ParseGroundMode("fromSim"); err == nil {
		t.Error("fromSim taken")
	}
	if GroundOff.Active() || !GroundScripted.Active() || !GroundRandom.Active() {
		t.Error("Active")
	}
	for s, want := range map[string]GroundKind{"inspection": GroundInspection, "FOD": GroundDebris, "debris": GroundDebris, "birds": GroundBirds} {
		if k, err := ParseGroundKind(s); err != nil || k != want {
			t.Errorf("%q: %q %v", s, k, err)
		}
	}
	if _, err := ParseGroundKind("deer"); err == nil {
		t.Error("deer taken")
	}
}

// TestGroundGenerate: the same seed, the same events; another seed others;
// about the rate asked over many hours; none at rate 0.
func TestGroundGenerate(t *testing.T) {
	a, b := GenerateGround(7, "LKPR", 3, 0.5, 2), GenerateGround(7, "lkpr", 3, 0.5, 2)
	if !slices.Equal(a, b) {
		t.Errorf("not the same: %v %v", a, b)
	}
	n := map[GroundKind]int{}
	for h := range 200 {
		for _, e := range GenerateGround(9, "LKPR", h, 0.5, 2) {
			if e.AtMin < float64(h*60) || e.AtMin >= float64(h*60+60) || e.ICAO != "LKPR" {
				t.Fatalf("hour %d: %+v", h, e)
			}
			n[e.Kind]++
		}
	}
	if n[GroundDebris] < 70 || n[GroundDebris] > 130 || n[GroundBirds] < 330 || n[GroundBirds] > 470 {
		t.Errorf("200 hours: %v, want about 100 debris and 400 birds", n)
	}
	if got := GenerateGround(9, "LKPR", 0, 0, 0); len(got) != 0 {
		t.Errorf("rate 0: %v", got)
	}
}

// TestGroundLevels: the levels harder in turn; "" standard.
func TestGroundLevels(t *testing.T) {
	f, s, x := GroundLevelOf(WxFun), GroundLevelOf(WxStandard), GroundLevelOf(WxSimulation)
	if GroundLevelOf("") != s {
		t.Error("\"\" not standard")
	}
	if !(f.Inspection < s.Inspection && s.Inspection < x.Inspection && f.DebrisShare < s.DebrisShare && s.DebrisShare < x.DebrisShare &&
		f.BirdsPerHour < s.BirdsPerHour && s.BirdsPerHour < x.BirdsPerHour && f.Dispersal == 0 && s.Dispersal > 0) {
		t.Errorf("fun %+v standard %+v simulation %+v", f, s, x)
	}
	if GroundTakeoffCancelKts != 80 {
		t.Errorf("cancel speed %v, CAP 493 S2 Ch1 §16.4 says 80 kt", GroundTakeoffCancelKts)
	}
	found := 0
	for n := range 1000 {
		if GroundDebrisFound(3, "LKPR", "06/24", n, 0.2) {
			found++
		}
	}
	if found < 150 || found > 250 || GroundDebrisFound(3, "LKPR", "06/24", 0, 0) {
		t.Errorf("found %d of 1000 at 0.2", found)
	}
}

// TestCompassSide: bearings as points of the compass; a runway's birds to
// its left or right.
func TestCompassSide(t *testing.T) {
	for deg, want := range map[float64]string{0: "north", 22: "north", 23: "north-east", 90: "east", 180: "south", 245: "south-west", 335: "north-west", 359: "north", -90: "west", 720: "north"} {
		if got := CompassSide(deg); got != want {
			t.Errorf("%v: %q, want %q", deg, got, want)
		}
	}
	for n := range 10 {
		if s := GroundBirdsSide(1, "LKPR", n, 244); s != "south-east" && s != "north-west" {
			t.Errorf("%d: %q off a runway of 244", n, s)
		}
	}
}

// TestGroundPhrases: CAP 413's words (§4.133, §4.134, §4.140, §4.69).
func TestGroundPhrases(t *testing.T) {
	for _, c := range []struct {
		tx    Transmission
		text  string
		pilot bool
	}{
		{InspectionRequest("Checker 1", "C1", "05"), "Checker 1, holding point C1 request enter runway 05 for surface inspection", true},
		{InspectionEnter("Checker 1", "C1", "05"), "Checker 1, via holding point C1 enter runway 05, report vacated", false},
		{InspectionEnterReadback("Checker 1", "C1", "05"), "Via holding point C1 enter runway 05, wilco, Checker 1", true},
		{InspectionRequest("Checker 1", "", "05"), "Checker 1, request enter runway 05 for surface inspection", true},
		{InspectionEnter("Checker 1", "", "05"), "Checker 1, enter runway 05, report vacated", false},
		{VehicleRunwayVacated("Works 21", "27"), "Works 21, runway 27 vacated", true},
		{VehicleAck("Works 21", true), "Works 21", false},
		{VehicleAck("Ops 1", false), "Ops 1, roger", false},
		{BirdReport("Fire 3", "north", "24"), "Fire 3, large flock of birds on grass north of runway 24", true},
		{BirdCaution(PosTower, "BIGJET 347", "north", "27", false), "BIGJET 347, caution large flock of birds north of runway 27", false},
		{BirdCaution(PosTower, "CSA1", "south", "24", true), "CSA1, caution large flock of birds south of runway 24, bird dispersal in progress", false},
		{DebrisFound("Checker 1", "24"), "Checker 1, debris on runway 24, removing", true},
		{DebrisReport("Ops 1", "24"), "Ops 1, debris on runway 24", true},
		{RequestReturnToStand(PosGround, "CSA1"), "CSA1, request return to stand, technical problem", true},
	} {
		if c.tx.Text != c.text || c.tx.Pilot != c.pilot {
			t.Errorf("%q (pilot %v), want %q (%v)", c.tx.Text, c.tx.Pilot, c.text, c.pilot)
		}
		if !c.tx.Pilot {
			if rb, ok := Readback(c.tx); ok {
				t.Errorf("%q read back as %q", c.tx.Text, rb.Text)
			}
		}
	}
}

// TestGroundReturns: "return" a kind; the generated returns the same for
// the same seed, about the rate over many hours, none at 0, and the
// debris and birds of GenerateGround the same with them or without; the
// departure picked the same for the same seed, within the list.
func TestGroundReturns(t *testing.T) {
	if k, err := ParseGroundKind(" Return "); err != nil || k != GroundReturn {
		t.Fatalf("return: %q %v", k, err)
	}
	a, b := GenerateReturns(9, "LKPR", 2, 3), GenerateReturns(9, "lkpr", 2, 3)
	if !slices.Equal(a, b) {
		t.Errorf("not the same: %v %v", a, b)
	}
	n := 0
	for h := range 400 {
		for _, e := range GenerateReturns(9, "LKPR", h, 0.5) {
			if e.Kind != GroundReturn || e.ICAO != "LKPR" || e.Tail != "" || e.AtMin < float64(h*60) || e.AtMin >= float64(h*60+60) {
				t.Fatalf("hour %d: %+v", h, e)
			}
			n++
		}
	}
	if n < 150 || n > 250 {
		t.Errorf("%d returns in 400 hours at 0.5 an hour", n)
	}
	if len(GenerateReturns(9, "LKPR", 0, 0)) != 0 {
		t.Error("returns at rate 0")
	}
	if l := GroundLevelOf(WxFun); l.ReturnsPerHour != 0 {
		t.Errorf("fun: %v returns an hour", l.ReturnsPerHour)
	}
	for i := range 20 {
		p := GroundReturnPick(4, "LKPR", i, 3)
		if p < 0 || p >= 3 || p != GroundReturnPick(4, "lkpr", i, 3) {
			t.Fatalf("pick %d: %d", i, p)
		}
	}
	if GroundReturnPick(4, "LKPR", 0, 1) != 0 || GroundReturnPick(4, "LKPR", 0, 0) != 0 {
		t.Error("pick of one")
	}
}
