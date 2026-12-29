package traffic

import (
	"strings"
	"testing"
	"time"
)

// TestLVPTrackerCAAP44: preparation at about 1000 m RVR, in force at 600 m
// or a 200 ft ceiling (GCAA CAAP 44 §8.4, §11.1), at once; out again only
// with the weather better for LVPCancelHold, so an RVR hovering at a
// threshold never switches them on and off.
func TestLVPTrackerCAAP44(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 6, 0, 0, 0, time.UTC)
	var tr LVPTracker
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }
	if tr.Update(at(0), 3000, 1500) || tr.Phase != LVPNone {
		t.Fatalf("3000 m: %s", tr.Phase)
	}
	if !tr.Update(at(1), 900, 1500) || tr.Phase != LVPPreparing {
		t.Fatalf("900 m: %s, want preparing", tr.Phase)
	}
	if !tr.Update(at(2), 550, 1500) || tr.Phase != LVPInForce {
		t.Fatalf("550 m: %s, want in force", tr.Phase)
	}
	// Hovering about 600 m: stays in force, no change reported.
	for i, rvr := range []float64{650, 590, 700, 610, 750, 580} {
		if tr.Update(at(3+i), rvr, 1500) {
			t.Fatalf("%v m: changed to %s", rvr, tr.Phase)
		}
	}
	// Better: only after the hold.
	if tr.Update(at(10), 2000, 1500) || tr.Phase != LVPInForce {
		t.Fatalf("2000 m at once: %s", tr.Phase)
	}
	if tr.Update(at(19), 2000, 1500) {
		t.Fatalf("2000 m after 9 min: %s", tr.Phase)
	}
	if !tr.Update(at(20), 2000, 1500) || tr.Phase != LVPNone {
		t.Fatalf("2000 m after 10 min: %s, want none", tr.Phase)
	}
	// A ceiling of 200 ft alone puts them in force.
	if !tr.Update(at(21), 5000, 200) || tr.Phase != LVPInForce {
		t.Fatalf("200 ft: %s", tr.Phase)
	}
	// A dip between the looks restarts the hold.
	tr.Update(at(22), 5000, 1000)
	tr.Update(at(28), 5000, 150)
	if tr.Update(at(33), 5000, 1000) || tr.Phase != LVPInForce {
		t.Fatalf("eased 5 min after a dip: %s", tr.Phase)
	}
	if tr.Set(LVPInForce) {
		t.Error("Set to the same phase reported a change")
	}
	if !tr.Set(LVPNone) || tr.Phase != LVPNone {
		t.Error("Set none")
	}
}

// TestLVPPhaseFor: the thresholds as CAAP 44 gives them; 0 unknown.
func TestLVPPhaseFor(t *testing.T) {
	for _, c := range []struct {
		rvr, ceil float64
		want      LVPPhase
	}{
		{0, 0, LVPNone}, {1001, 0, LVPNone}, {1000, 0, LVPPreparing}, {601, 0, LVPPreparing},
		{600, 0, LVPInForce}, {0, 200, LVPInForce}, {0, 300, LVPPreparing}, {0, 301, LVPNone},
	} {
		if got := LVPPhaseFor(c.rvr, c.ceil); got != c.want {
			t.Errorf("RVR %v ceiling %v: %s, want %s", c.rvr, c.ceil, got, c.want)
		}
	}
}

// TestDeclaredLVP: declared, the conditions' LVP is the declaration, not
// the 550 m threshold; not declared, as before.
func TestDeclaredLVP(t *testing.T) {
	c := ApproachConditions{VisibilityM: 500}
	if !c.LowVisibility() {
		t.Error("500 m undeclared: not LVP")
	}
	c.LVPDeclared = true
	if c.LowVisibility() {
		t.Error("declared not in force, still LVP")
	}
	c.VisibilityM, c.LVPInForce = 900, true
	if !c.LowVisibility() {
		t.Error("declared in force at 900 m: not LVP")
	}
	if nm, why := ArrivalSpacing(Wake{ICAO: WakeMedium}, Wake{ICAO: WakeMedium}, SchemeICAO, c, true); nm < LVPSpacingNM || why == "" {
		t.Errorf("spacing in declared LVP: %.1f NM (%q)", nm, why)
	}
}

// TestRunwayStateWords: the RCAM's braking words and surfaces (CAP 493 S2
// Ch7 Table 4), thirds in the direction of use, never "contaminated".
func TestRunwayStateWords(t *testing.T) {
	s := RunwayState{RWYCC: [3]int{5, 5, 2}, Descriptor: [3]string{"", "", "Standing Water"}}
	if got, want := s.Said("24"), "runway 24 condition code 5 5 2, wet, wet, standing water, braking action medium to poor"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := s.Reversed().Said("06"), "runway 06 condition code 2 5 5, standing water, wet, wet, braking action medium to poor"; got != want {
		t.Errorf("reversed: %q, want %q", got, want)
	}
	c := RunwayState{RWYCC: [3]int{3, 3, 3}, Descriptor: [3]string{"contaminated", "CONTAMINATED", ""}}
	if said := c.Said("24"); strings.Contains(said, "contaminat") || !strings.Contains(said, "slippery wet") {
		t.Errorf("contaminated said: %q", said)
	}
	if got := (RunwayState{RWYCC: [3]int{6, 6, 6}}).Said("24"); got != "runway 24 condition code 6 6 6, dry" {
		t.Errorf("dry: %q", got)
	}
	for code, want := range map[int]string{6: "", 5: "good", 4: "good to medium", 3: "medium", 2: "medium to poor", 1: "poor", 0: "less than poor"} {
		if got := RWYCCBraking(code); got != want {
			t.Errorf("braking %d: %q, want %q", code, got, want)
		}
	}
	for code, want := range map[int]RunwaySurface{6: RunwayDry, 5: RunwayWet, 4: RunwayContaminated, 1: RunwayContaminated} {
		if got := (RunwayState{RWYCC: [3]int{6, code, 6}}).Surface(); got != want {
			t.Errorf("surface of %d: %s, want %s", code, got, want)
		}
	}
	if !(RunwayState{RWYCC: [3]int{5, 0, 5}}).Closed() || (RunwayState{RWYCC: [3]int{1, 1, 1}}).Closed() {
		t.Error("closed: RWYCC 0 on a third, and only then")
	}
	if (RunwayState{RWYCC: [3]int{7, 5, 5}}).Valid() || !(RunwayState{RWYCC: [3]int{0, 6, 3}}).Valid() {
		t.Error("valid: codes 0 to 6")
	}
}

// TestWxModes: the names read, anything else refused.
func TestWxModes(t *testing.T) {
	for s, want := range map[string]WxMode{"": WxOff, "off": WxOff, "fromSim": WxFromSim, "scripted": WxScripted, "random": WxRandom} {
		if got, err := ParseWxMode(s); err != nil || got != want {
			t.Errorf("%q: %v %v", s, got, err)
		}
	}
	if _, err := ParseWxMode("storm"); err == nil {
		t.Error("storm taken")
	}
	if _, err := ParseWxLevel("hard"); err == nil {
		t.Error("hard taken")
	}
	if l, _ := ParseWxLevel(""); l != WxStandard {
		t.Errorf("default level %s", l)
	}
	if m, _ := ParseLVPMode(""); m != LVPAuto {
		t.Errorf("default lvp %s", m)
	}
	if WxOff.Active() || !WxRandom.Active() {
		t.Error("active")
	}
}
