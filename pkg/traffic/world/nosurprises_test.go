package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestNoSurprisesDrawsNothing: a flight spawned with NoSurprises never
// rolls the dice for a crew event (a delay on the stand, an intersection
// or another runway asked for, the weather asked): none is drawn, so none
// can happen. Without it each is drawn as before.
func TestNoSurprisesDrawsNothing(t *testing.T) {
	cc, _, _, g := askBed(t)
	mk := func(calm bool) *controlled {
		it := &controlled{ID: 1, Tail: "TVS1255", ICAO: "LKPR", Kind: "departure", cc: cc, dep: &askDep{}, graph: g,
			atc: traffic.PosDelivery, spoken: map[string]bool{}, removed: make(chan struct{}), calm: calm}
		it.view = ControlView{ID: 1, Tail: "TVS1255", ICAO: "LKPR", Kind: "departure", Runway: "24", Procedure: "VENO5A", Model: "A320"}
		return it
	}
	events := map[string]func(it *controlled){
		"stand delay":  func(it *controlled) { it.maybeStandDelay() },
		"intersection": func(it *controlled) { it.crewEntry() },
		"weather":      func(it *controlled) { it.askWeather(traffic.PosGround) },
	}
	for name, ev := range events {
		traffic.SetRandomSeed(7)
		want := traffic.RandomFloat64()
		traffic.SetRandomSeed(7)
		ev(mk(true))
		if got := traffic.RandomFloat64(); got != want {
			t.Errorf("%s: drawn with NoSurprises", name)
		}
		traffic.SetRandomSeed(7)
		ev(mk(false))
		if got := traffic.RandomFloat64(); got == want {
			t.Errorf("%s: not drawn without NoSurprises (the test proves nothing)", name)
		}
	}
	if cc.procedures != nil {
		traffic.SetRandomSeed(7)
		want := traffic.RandomFloat64()
		traffic.SetRandomSeed(7)
		mk(true).crewRunway()
		if got := traffic.RandomFloat64(); got != want {
			t.Errorf("other runway: drawn with NoSurprises")
		}
	}
}
