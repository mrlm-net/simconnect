//go:build windows

package systems

import (
	"slices"
	"testing"
)

// TestStarterVolts: the C172 reads its starter battery (ELECTRICAL
// BATTERY VOLTAGE:2, live 2027-01-01) and calls it ready at 22 V or more;
// the flat 10.9 V seen live is not ready. A profile without the readings
// (the default, the Fenix) reads them as unknown, not as false.
func TestStarterVolts(t *testing.T) {
	p := For(c172)
	for _, k := range []string{StarterVolts, StarterReady} {
		if got := p.Values[k].Vars; !slices.Equal(got, []string{"ELECTRICAL BATTERY VOLTAGE:2"}) {
			t.Errorf("%s: %v", k, got)
		}
	}
	if !slices.Contains(p.vars(), varUnit{"ELECTRICAL BATTERY VOLTAGE:2", "volts"}) {
		t.Error("the reader does not read ELECTRICAL BATTERY VOLTAGE:2")
	}
	flat := resolveState(p, map[varUnit]float64{{"ELECTRICAL BATTERY VOLTAGE:2", "volts"}: 10.9})
	if !flat.HasStarterVolts || !flat.HasStarterReady || flat.StarterVolts != 10.9 || flat.StarterReady {
		t.Errorf("flat: has %v/%v, %v V, ready %v", flat.HasStarterVolts, flat.HasStarterReady, flat.StarterVolts, flat.StarterReady)
	}
	good := resolveState(p, map[varUnit]float64{{"ELECTRICAL BATTERY VOLTAGE:2", "volts"}: 24})
	if !good.StarterReady || good.StarterVolts != 24 {
		t.Errorf("24 V: %v V, ready %v", good.StarterVolts, good.StarterReady)
	}
	if edge := resolveState(p, map[varUnit]float64{{"ELECTRICAL BATTERY VOLTAGE:2", "volts"}: 22}); !edge.StarterReady {
		t.Error("22 V not ready")
	}
	for name, q := range map[string]Profile{"default": Default(), "Fenix": For(fenix)} {
		s := resolveState(q, nil)
		if s.HasStarterVolts || s.HasStarterReady {
			t.Errorf("%s: starter readings known (%v, %v)", name, s.HasStarterVolts, s.HasStarterReady)
		}
	}
}
