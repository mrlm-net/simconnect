package worldtest

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestGameEmergencies (VECTOR.PRO #125): a LKPR game started with
// emergencyMeanMin has one of its arrivals on its way in declare an
// emergency by itself: squawk 7700 and an "emergency" event naming it.
// Without it, none does in the same time.
func TestGameEmergencies(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	for _, c := range []struct {
		name string
		mean any
		want bool
	}{
		{"every minute on average", 1.0, true},
		{"absent", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			req := map[string]any{"on": true, "icao": "LKPR", "intervalSec": 30}
			if c.mean != nil {
				req["emergencyMeanMin"] = c.mean
			}
			if _, err := h.World.Do(http.MethodPost, "/api/game", req); err != nil {
				t.Fatal(err)
			}
			var g struct {
				EmergencyMeanMin float64           `json:"emergencyMeanMin"`
				EventLog         []world.GameEvent `json:"eventLog"`
			}
			declared := func() (world.GameEvent, bool) {
				if err := h.World.Get("/api/game", &g); err != nil {
					t.Fatal(err)
				}
				i := slices.IndexFunc(g.EventLog, func(e world.GameEvent) bool { return e.Kind == world.GameEventEmergency })
				if i < 0 {
					return world.GameEvent{}, false
				}
				return g.EventLog[i], true
			}
			h.Until(15*time.Minute, func() bool { _, ok := declared(); return ok })
			e, ok := declared()
			if want, _ := c.mean.(float64); g.EmergencyMeanMin != want {
				t.Errorf("emergencyMeanMin served %v, want %v", g.EmergencyMeanMin, want)
			}
			if ok != c.want {
				t.Fatalf("declared %v (%+v), want %v", ok, e, c.want)
			}
			if !ok {
				return
			}
			if len(e.Tails) != 1 {
				t.Fatalf("emergency event %+v: want one call sign", e)
			}
			v, _ := h.Aircraft(e.Tails[0])
			if v.Kind != "arrival" || v.Squawk != traffic.EmergencySquawk {
				t.Errorf("%s: %s squawking %q, want an arrival squawking 7700 (%+v)", e.Tails[0], v.Kind, v.Squawk, e)
			}
			if !h.Said(e.Tails[0], "mayday mayday mayday") && !h.Said(e.Tails[0], "pan pan, pan pan, pan pan") {
				t.Errorf("%s: no MAYDAY or PAN PAN heard", e.Tails[0])
			}
		})
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "emergencyMeanMin": -1}); err == nil {
		t.Error("emergencyMeanMin -1 taken")
	}
}
