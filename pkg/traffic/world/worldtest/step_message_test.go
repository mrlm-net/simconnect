package worldtest

import (
	"math"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// A step waits for the message the World is handling, not only for its
// queue to empty (World.InFlight): the race detector's slow run moved the
// clock on during an arrival's frame ("TEX1 slow: its frame took 50ms"),
// and TestExitTurnSpeed read one frame's turn twice, 11°/s for 6 (nightly
// on v0.202.0, WORLDTEST_SEED=13504738277316711786). Each placement here
// takes longer than a step waits by itself; the clock must stand still
// through every one.
func TestStepWaitsForMessageWork(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 20})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.SetUser(func(u *Object) { u.Lat, u.AltFt, u.OnGround, u.GroundKts = u.Lat+1.5, 35000, false, 450 })
	_, end, ok := h.Layout.RunwayEnd("06")
	if !ok {
		t.Fatal("no runway 06 at LKPR")
	}
	wx := nav.StaticWeather(math.Mod(end.Heading+360, 360), 5, 9999, 100, 20, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway("LKPR", "06")
	h.Advance(2 * time.Second)

	const slowFor = 200
	var mu sync.Mutex
	calls, moved := 0, 0
	slow := func(tail string) {
		mu.Lock()
		look := tail == "TEX1" && calls < slowFor
		mu.Unlock()
		if !look {
			return
		}
		before := traffic.Now()
		time.Sleep(5 * time.Millisecond)
		after := traffic.Now()
		mu.Lock()
		calls++
		if !after.Equal(before) {
			moved++
		}
		mu.Unlock()
	}
	h.Sim.slowPlace.Store(&slow)
	defer h.Sim.slowPlace.Store(nil)

	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", ICAO: "LKPR", Tail: "TEX1", Runway: "06", Stand: -1, Model: "A320", InjectApproach: true}); err != nil {
		t.Fatal(err)
	}
	done := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return calls >= slowFor
	}
	if !h.Until(15*time.Minute, done) {
		t.Fatalf("TEX1 placed %d times, want %d", calls, slowFor)
	}
	mu.Lock()
	defer mu.Unlock()
	if moved > 0 {
		t.Errorf("the clock moved on during %d of %d placements of TEX1: the message being handled was not waited for", moved, calls)
	}
}
