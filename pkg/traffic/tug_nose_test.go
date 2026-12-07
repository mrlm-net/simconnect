package traffic

import (
	"math"
	"testing"
)

// TestTugNoseGearPublished (VECTOR.PRO #101): the nose wheel the tug goes
// on is published, the model's own gear: an A320 11.37 m ahead of its
// reference point, a B738 13.02 m, not the mover's 11.6 and 14.6 m.
func TestTugNoseGearPublished(t *testing.T) {
	for model, want := range map[string]float64{"FSLTL_FAIB_A320_SmartWings": 11.37, "FSLTL_B738_KLM": 13.02} {
		nose, _, ok := TugNoseGear(model)
		if !ok || math.Abs(nose-want) > 0.01 {
			t.Errorf("%s: nose %.2f (%v), want %.2f", model, nose, ok, want)
		}
	}
	if _, _, ok := TugNoseGear("Some Unknown Jet"); ok {
		t.Error("a nose gear for an unknown model")
	}
}
