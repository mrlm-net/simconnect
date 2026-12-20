package worldtest

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestGameFlightOnRequest (VECTOR.PRO #130): POST /api/game/flight spawns
// one flight of the game's now, as VECTOR.PRO's tutorial asks for it: an
// arrival of the given model and call sign 15 NM out on final, counted as
// the game's (spawned, its event, the player's to clear); a departure
// asking for a call sign already flying gets one of its own. Refused with
// no game, for a kind that is not one, and for a departure's spawnNm.
func TestGameFlightOnRequest(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	const model, tail = "FSLTL_SBAI_BCS3_CSA-Lines", "CSA42T"
	arrival := map[string]any{"kind": "arrival", "model": model, "tail": tail, "spawnNm": 15}
	if _, err := h.World.Do(http.MethodPost, "/api/game/flight", arrival); err == nil || !strings.Contains(err.Error(), "409") {
		t.Errorf("no game: %v, want 409", err)
	}
	// The tutorial's game: none of its own flights.
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "intervalSec": 0}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]any{{"kind": "overflight"}, {"kind": "departure", "spawnNm": 15}, {"kind": "arrival", "spawnNm": -1}} {
		if _, err := h.World.Do(http.MethodPost, "/api/game/flight", bad); err == nil || !strings.Contains(err.Error(), "400") {
			t.Errorf("%v: %v, want 400", bad, err)
		}
	}
	b, err := h.World.Do(http.MethodPost, "/api/game/flight", arrival)
	if err != nil {
		t.Fatal(err)
	}
	var v world.ControlView
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if v.Tail != tail || v.Kind != "arrival" || !strings.HasPrefix(v.Model, model) || !v.Manual {
		t.Errorf("spawned %s %s %s manual %v, want arrival %s %s, the player's", v.Kind, v.Tail, v.Model, v.Manual, tail, model)
	}
	h.Advance(2 * time.Second)
	a, ok := h.Aircraft(tail)
	if !ok {
		t.Fatalf("%s not flying", tail)
	}
	_, end, _ := h.Layout.RunwayEnd(a.Runway)
	thr := end.LandingThreshold()
	if d := calc.HaversineNM(a.Position.Lat, a.Position.Lon, thr.Lat, thr.Lon); math.Abs(d-15) > 1.5 {
		t.Errorf("%s %.1f NM from the threshold of %s, want about 15", tail, d, a.Runway)
	}
	// A departure asking for a call sign already flying: its own.
	b, err = h.World.Do(http.MethodPost, "/api/game/flight", map[string]any{"kind": "departure", "tail": tail})
	if err != nil {
		t.Fatal(err)
	}
	var d world.ControlView
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	if d.Kind != "departure" || d.Tail == "" || d.Tail == tail {
		t.Errorf("departure asking for %s: %s %s", tail, d.Kind, d.Tail)
	}
	var g struct {
		Spawned  int               `json:"spawned"`
		EventLog []world.GameEvent `json:"eventLog"`
	}
	if err := h.World.Get("/api/game", &g); err != nil {
		t.Fatal(err)
	}
	spawned := func(who string) bool {
		return slices.ContainsFunc(g.EventLog, func(e world.GameEvent) bool {
			return e.Kind == world.GameEventSpawned && slices.Equal(e.Tails, []string{who})
		})
	}
	if g.Spawned != 2 || !spawned(tail) || !spawned(d.Tail) {
		t.Errorf("spawned %d, events %+v: want 2, %s and %s", g.Spawned, g.EventLog, tail, d.Tail)
	}
	// Game over: its flights back to automatic control, as the game's own.
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": false}); err != nil {
		t.Fatal(err)
	}
	h.Advance(2 * time.Second)
	if a, _ := h.Aircraft(tail); a.Manual {
		t.Errorf("%s still the player's after game over", tail)
	}
}
