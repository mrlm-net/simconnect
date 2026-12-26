package world

import (
	"encoding/json"
	"testing"
)

// TestGameRulesOverride (VECTOR.PRO #124): POST /api/game "rules"
// overrides only the rules given, the rest keep the game's defaults
// (unchanged from the constants), and a rule that is not one is refused.
func TestGameRulesOverride(t *testing.T) {
	def := DefaultGameRules()
	if def != (GameRules{FlightPoints: 10, WaitGraceSec: 60, WaitEverySec: 30, WaitPenalty: 1, Separation: 50, Incursion: 100, Spacing: 25, NoLanding: 50, GapUnused: 25, GapRefused: 25, MaxActive: 8}) {
		t.Errorf("defaults changed: %+v", def)
	}
	var none *gameRulesOverride
	if r, err := none.over(def); err != nil || r != def {
		t.Errorf("no rules: %+v %v, want the defaults", r, err)
	}
	var o gameRulesOverride
	if err := json.Unmarshal([]byte(`{"waitPenalty": 3, "waitGraceSec": 0, "maxActive": 2, "incursion": 0}`), &o); err != nil {
		t.Fatal(err)
	}
	want := def
	want.WaitPenalty, want.WaitGraceSec, want.MaxActive, want.Incursion = 3, 0, 2, 0
	if r, err := o.over(def); err != nil || r != want {
		t.Errorf("override: %+v %v, want %+v", r, err, want)
	}
	for _, bad := range []string{`{"separation": -50}`, `{"waitGraceSec": -1}`, `{"waitEverySec": 0}`, `{"maxActive": 0}`, `{"flightPoints": -10}`} {
		var o gameRulesOverride
		if err := json.Unmarshal([]byte(bad), &o); err != nil {
			t.Fatal(err)
		}
		if r, err := o.over(def); err == nil {
			t.Errorf("%s: taken as %+v, want refused", bad, r)
		}
	}
}
