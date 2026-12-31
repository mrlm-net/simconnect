//go:build windows

package checklist

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/systems"
)

// TestC172Set: the stock C172 G1000 gets its own lists (valid, the
// handbook's stages), matched by title as its systems profile is, with
// its checklist family's name; a C172 without the G1000 in its title gets
// none; checks read the profile's values: before take-off with the mixture
// rich, the selector on BOTH, flaps 10 and the strobes on is done, the
// mixture leaned or the flaps at 20 is not.
func TestC172Set(t *testing.T) {
	a := systems.Aircraft{Title: "C172SP G1000 Passengers"}
	set, ok := For(a)
	if !ok || set.Name != "Cessna 172S G1000" || !set.Matches(a) {
		t.Fatalf("C172 G1000: %v %q", ok, set.Name)
	}
	if err := set.Validate(); err != nil {
		t.Fatal(err)
	}
	if fam := systems.For(a).ChecklistFamily; fam != set.Name {
		t.Errorf("profile's family %q, set %q", fam, set.Name)
	}
	for _, name := range []string{"before-start", "after-start", "before-takeoff", "climb", "before-landing", "after-landing", "parking"} {
		if l, ok := set.List(name); !ok || len(l.Items) == 0 {
			t.Errorf("no %s list", name)
		}
	}
	if set.Matches(systems.Aircraft{Title: "Cessna 172", ATCType: "C172"}) {
		t.Error("a plain C172 matched the G1000's set")
	}
	l, _ := set.List("before-takeoff")
	ready := systems.State{Values: map[string]float64{
		systems.Mixture: 100, systems.FuelSelector: 1, systems.FlapsIndex: 1, systems.LightStrobe: 1,
		systems.ParkingBrake: 0, systems.FuelQty: 40, systems.XPDRState: 4, systems.APMaster: 0}}
	status := func(s systems.State, challenge string) Status {
		for _, it := range l.Items {
			if it.Challenge == challenge {
				return it.Verify(s)
			}
		}
		t.Fatalf("no item %s", challenge)
		return ""
	}
	for _, c := range []string{"MIXTURE CONTROL", "FUEL SELECTOR VALVE", "WING FLAPS", "STROBE LIGHTS SWITCH", "BRAKES", "FUEL QUANTITY", "XPDR", "AUTOPILOT"} {
		if st := status(ready, c); st != Done {
			t.Errorf("%s: %s", c, st)
		}
	}
	lean := systems.State{Values: map[string]float64{systems.Mixture: 60, systems.FlapsIndex: 2, systems.FuelSelector: 2}}
	for _, c := range []string{"MIXTURE CONTROL", "WING FLAPS", "FUEL SELECTOR VALVE"} {
		if st := status(lean, c); st != NotDone {
			t.Errorf("%s: %s, want not done", c, st)
		}
	}
	if st := status(ready, "ELEVATOR TRIM CONTROL"); st != CantCheck {
		t.Errorf("trim: %s, want the crew's", st)
	}
}
