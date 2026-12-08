package worldtest

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestGameDepartureBoardsUntilCleared (VECTOR.PRO #117): a Game-mode
// departure at LKPR with the player's Delivery holding its IFR clearance 3
// minutes reads turnaround "boarding" all that time, with no off-block and
// no push call; once cleared, "closing" for traffic.DoorsCloseTime, then
// "ready" as its crew calls for the push. Before (v0.211.0), every Game
// departure read "closing" from its spawn and "ready" 5 s later, minutes
// before its crew called, and a client closed the doors at the spawn.
func TestGameDepartureBoardsUntilCleared(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.World.SetStaffed([]world.StaffedStation{{ICAO: "LKPR", Position: "delivery", Mode: "silent"}})
	// One departure of the game, as its spawner draws it.
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "intervalSec": 600}); err != nil {
		t.Fatal(err)
	}
	var dep world.ControlView
	if !h.Until(2*time.Minute, func() bool {
		for _, v := range h.World.Snapshot().Aircraft {
			if v.Kind == "departure" && v.State == traffic.TaxiAwaitingPushback.String() {
				dep = v
				return true
			}
		}
		return false
	}) {
		b, _ := h.World.Do(http.MethodGet, "/api/game", nil)
		t.Fatalf("the game spawned no departure on a stand: %s", b)
	}
	// Delivery holds the clearance 3 minutes: boarding all the time.
	var steps []string
	h.Until(3*time.Minute, func() bool {
		v, _ := h.Aircraft(dep.Tail)
		if v.Turnaround != "boarding" && len(steps) < 3 {
			steps = append(steps, v.State+": "+v.Turnaround)
		}
		if v.Request != "" && len(steps) < 3 {
			steps = append(steps, "request "+v.Request)
		}
		return false
	})
	if len(steps) > 0 {
		t.Errorf("%s, its clearance held by delivery: %q, want boarding all the time", dep.Tail, steps)
	}
	v, _ := h.Aircraft(dep.Tail)
	if !slices.Contains(v.Actions, "clearance") {
		t.Fatalf("%s: no clearance offered (%v)", dep.Tail, v.Actions)
	}
	if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/clearance", dep.ID), nil); err != nil {
		t.Fatal(err)
	}
	// Cleared: closing, then ready as the crew calls.
	var closingAt, readyAt, callAt time.Time
	if !h.Until(5*time.Minute, func() bool {
		v, _ := h.Aircraft(dep.Tail)
		now := h.Clock.Now()
		if v.Turnaround == "closing" && closingAt.IsZero() {
			closingAt = now
		}
		if v.Turnaround == "ready" && readyAt.IsZero() {
			readyAt = now
		}
		// Its crew's first call: for the push, or on a stand it leaves
		// under its own power (LKPR N55 in CI's data, nightly race run
		// 47931588340) for start-up.
		if v.Request != "" && callAt.IsZero() {
			callAt = now
		}
		return !readyAt.IsZero() && !callAt.IsZero()
	}) {
		t.Fatalf("%s: closing at %v, ready at %v, push call at %v", dep.Tail, closingAt, readyAt, callAt)
	}
	if closingAt.IsZero() || readyAt.Sub(closingAt) < traffic.DoorsCloseTime-5*time.Second {
		t.Errorf("%s: closing %v before ready, want about %v", dep.Tail, readyAt.Sub(closingAt), traffic.DoorsCloseTime)
	}
	if d := callAt.Sub(readyAt); d < -2*time.Second {
		t.Errorf("%s: the push call %v before ready", dep.Tail, -d)
	}
}
