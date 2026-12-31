package flight

import (
	"reflect"
	"slices"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/systems"
)

// c172Circuit is a light aircraft's circuit flown well by its own
// standards: a brisk rotation to 12° at 55 kt (an airliner's tail strike
// and fast rotation), the gear handle never down (fixed gear), up to
// 1000 ft, two turns banked bank°, the final at 65 kt with full flaps,
// 400 fpm. fast: from 450 ft to 150 ft 85 kt sinking 1000 fpm.
func c172Circuit(bank float64, fast bool) *Track {
	tr := &Track{Model: "C172"}
	t := 0.0
	add := func(s Sample) {
		s.T, s.GroundFt, s.CGFt, s.EngineCount = t, 300, 4, 1
		s.AltFt += 304
		s.Lights |= LightLanding | LightBeacon
		tr.Samples = append(tr.Samples, s)
		t += 0.2
	}
	ias, pitch := 0.0, 0.0
	for ias < 57 || pitch < 12 {
		ias += 0.5
		if ias >= 52 {
			pitch = min(12, pitch+1.5)
		}
		add(Sample{IAS: ias, GS: 20, Pitch: pitch, OnGround: true})
	}
	h := 0.0
	for h < 1000 {
		h += 700 * 0.2 / 60
		add(Sample{IAS: 74, Pitch: pitch, AltFt: h, VS: 700})
		pitch = max(8, pitch-0.2)
	}
	turn := func() {
		for range 100 {
			add(Sample{IAS: 85, Pitch: 2, AltFt: 1000, Bank: bank})
		}
	}
	turn()
	for range 300 {
		add(Sample{IAS: 90, Pitch: 2, AltFt: 1000})
	}
	turn()
	flaps := 1
	for h > 0 {
		vs := -400.0
		ias = 70
		if h < 700 {
			flaps, ias = 3, 65
		}
		if fast && h < 450 && h > 150 {
			ias, vs = 85, -1000
		}
		if h < 10 {
			vs, pitch = -150, 5
		}
		h += vs * 0.2 / 60
		add(Sample{IAS: ias, Pitch: pitch, AltFt: max(h, 0), VS: vs, FlapsIndex: flaps})
	}
	for ias = 55; ias > 20; ias -= 1 {
		add(Sample{IAS: ias, GS: 20, Pitch: 3, OnGround: true, FlapsIndex: flaps})
	}
	return tr
}

func c172VSpeeds() *systems.VSpeeds {
	return &systems.VSpeeds{VR: 55, ApproachFlapsUpMin: 65, ApproachFlapsUpMax: 75, ApproachFlapsFullMin: 60, ApproachFlapsFullMax: 70}
}

// TestAssessGAClean: the C172 circuit judged as an airliner has the
// airline's findings; with Class ga none of them, scoring 100.
func TestAssessGAClean(t *testing.T) {
	tr := c172Circuit(25, false)
	air := codes(Assess(tr, AssessOptions{}))
	for _, want := range []string{"tailstrike-risk", "fast-rotation", "unstable-500", "gear-late"} {
		if !slices.Contains(air, want) {
			t.Errorf("airline: no %s in %v", want, air)
		}
	}
	for _, o := range []AssessOptions{{Class: systems.ClassGA}, {Class: systems.ClassGA, VSpeeds: c172VSpeeds()}} {
		a := Assess(tr, o)
		if a.Score != 100 || len(a.Findings) != 0 {
			t.Errorf("ga (vspeeds %v): score %d, findings %v", o.VSpeeds != nil, a.Score, codes(a))
		}
	}
}

// TestAssessGAFaults: fast and sinking at the 300 ft gate is unstable,
// a 50° bank is a major steep bank; an override moves the gate.
func TestAssessGAFaults(t *testing.T) {
	a := Assess(c172Circuit(50, true), AssessOptions{Class: systems.ClassGA, VSpeeds: c172VSpeeds()})
	got := codes(a)
	for _, want := range []string{"unstable-300", "steep-bank"} {
		if !slices.Contains(got, want) {
			t.Errorf("no %s in %v", want, got)
		}
	}
	for _, f := range a.Findings {
		switch f.Code {
		case "steep-bank":
			if f.Severity != Major || f.Value != 50 {
				t.Errorf("steep-bank %s %v", f.Severity, f.Value)
			}
		case "unstable-300":
			if want := "Not stable at 300 ft (85 kt against 60–70 and sinking 1000 fpm) and landed: an unstable approach at 300 ft is a go-around."; f.Text != want {
				t.Errorf("text %q", f.Text)
			}
		case "tailstrike-risk", "fast-rotation", "gear-late", "speed-limit":
			t.Errorf("airline finding %s", f.Code)
		}
	}
	if want := 100 - 2*MajorPoints; a.Score != want {
		t.Errorf("score %d, want %d (%v)", a.Score, want, got)
	}
	// A 35° bank is minor; the bank and gate overridden.
	b := Assess(c172Circuit(35, false), AssessOptions{Class: systems.ClassGA})
	if f := b.Findings; len(f) != 1 || f[0].Code != "steep-bank" || f[0].Severity != Minor {
		t.Errorf("35°: %v", codes(b))
	}
	o := Assess(c172Circuit(35, true), AssessOptions{Class: systems.ClassGA, Standards: Standards{BankDeg: 40, GateFt: 400}})
	if got := codes(o); !reflect.DeepEqual(got, []string{"unstable-400"}) {
		t.Errorf("overridden: %v", got)
	}
}

// TestAssessAirlineUnchanged: Class airliner, or the airline preset
// given as the override, judges as before.
func TestAssessAirlineUnchanged(t *testing.T) {
	for _, tr := range []*Track{syntheticFlight(), lightsOn(syntheticFlight()), c172Circuit(50, true)} {
		want := Assess(tr, AssessOptions{})
		for _, o := range []AssessOptions{{Class: systems.ClassAirliner}, {Class: systems.ClassHelicopter}, {Standards: AirlineStandards}} {
			if got := Assess(tr, o); !reflect.DeepEqual(got, want) {
				t.Errorf("%+v: %v, want %v", o, codes(got), codes(want))
			}
		}
	}
}
