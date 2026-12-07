package traffic

import "testing"

// TestTowBarLimitDeg (VECTOR.PRO #102): the tow bar on a 737 turns no more
// than its 78° towing limit; an A320's 95° is wider than the tug's own
// TugMaxBarDeg, which then holds; an unknown type keeps TugMaxBarDeg.
func TestTowBarLimitDeg(t *testing.T) {
	for model, want := range map[string]float64{
		"FSLTL_B738_KLM":             78,
		"FSLTL_FAIB_B38M_TVS":        78,
		"FSLTL_FAIB_A320_SmartWings": TugMaxBarDeg,
		"Some Unknown Jet":           TugMaxBarDeg,
	} {
		if got := TowBarLimitDeg(model); got != want {
			t.Errorf("%s: %.0f°, want %.0f°", model, got, want)
		}
	}
}
