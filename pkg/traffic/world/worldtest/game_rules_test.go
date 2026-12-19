package worldtest

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestGameRulesInForce (VECTOR.PRO #124): GET /api/game serves the rules
// in force, the defaults before any game; POST /api/game "rules"
// overrides some for the game it starts and the game plays by them: a
// LKPR departure waiting for its IFR clearance on the player's delivery
// is free for waitGraceSec 5 s, then charged waitPenalty 3; with
// maxActive 1 no second flight comes while it waits, however short the
// interval. A rule that is not one is refused, and the rules of a game
// running are not changed.
func TestGameRulesInForce(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	rules := func() world.GameRules {
		t.Helper()
		var g struct {
			Rules   world.GameRules `json:"rules"`
			Spawned int             `json:"spawned"`
		}
		if err := h.World.Get("/api/game", &g); err != nil {
			t.Fatal(err)
		}
		return g.Rules
	}
	if got := rules(); got != world.DefaultGameRules() {
		t.Errorf("no game: rules %+v, want the defaults %+v", got, world.DefaultGameRules())
	}
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "rules": map[string]any{"waitEverySec": 0}}); err == nil {
		t.Error("waitEverySec 0 taken")
	}
	h.World.SetStaffed([]world.StaffedStation{{ICAO: "LKPR", Position: "delivery", Mode: "silent"}})
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "intervalSec": 20,
		"rules": map[string]any{"waitGraceSec": 5, "waitEverySec": 10, "waitPenalty": 3, "maxActive": 1}}); err != nil {
		t.Fatal(err)
	}
	want := world.DefaultGameRules()
	want.WaitGraceSec, want.WaitEverySec, want.WaitPenalty, want.MaxActive = 5, 10, 3, 1
	if got := rules(); got != want {
		t.Errorf("rules in force %+v, want %+v", got, want)
	}
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "rules": map[string]any{"waitPenalty": 1}}); err == nil {
		t.Error("rules of a running game changed")
	}
	var dep world.ControlView
	if !h.Until(2*time.Minute, func() bool {
		for _, v := range h.World.Snapshot().Aircraft {
			if v.Kind == "departure" && v.State == traffic.TaxiAwaitingPushback.String() && slices.Contains(v.Actions, "clearance") {
				dep = v
				return true
			}
		}
		return false
	}) {
		b, _ := h.World.Do(http.MethodGet, "/api/game", nil)
		t.Fatalf("the game spawned no departure waiting for its clearance: %s", b)
	}
	var w gameWaitJSON
	if !h.Until(5*time.Second, func() bool {
		waits, _ := gameState(t, h)
		var ok bool
		w, ok = waitOf(waits, dep.Tail)
		return ok
	}) {
		t.Fatalf("%s not in waits", dep.Tail)
	}
	if d := rfc3339(t, "chargedFrom", w.ChargedFrom).Sub(rfc3339(t, "since", w.Since)); d != 5*time.Second {
		t.Errorf("chargedFrom %v after since, want waitGraceSec 5 s", d)
	}
	if !h.Until(20*time.Second, func() bool {
		_, events := gameState(t, h)
		return slices.ContainsFunc(events, func(e string) bool { return strings.Contains(e, "-3  "+dep.Tail+" waiting") })
	}) {
		_, events := gameState(t, h)
		t.Errorf("%s: no -3 wait charge within 20 s: %q", dep.Tail, events)
	}
	// maxActive 1: the departure waits, no other flight comes in 3 minutes
	// at an interval of 20 s.
	h.Advance(3 * time.Minute)
	var g struct {
		Spawned int `json:"spawned"`
	}
	if err := h.World.Get("/api/game", &g); err != nil {
		t.Fatal(err)
	}
	if g.Spawned != 1 {
		t.Errorf("spawned %d with maxActive 1 and one flight waiting, want 1", g.Spawned)
	}
}
