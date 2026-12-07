package worldtest

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestNoSecondLineUpOnRunway (VECTOR.PRO #108): at XBAK, where the way in
// at D backtracks to 09's threshold, the player lines up one departure and
// then gives the next, holding short at D, the line-up too. With the first
// still on the runway the second is told to hold position and stays
// holding short; once the first has gone, its line-up is taken. Before, it
// was taken and both were on the runway (LOWI 26: DLH359 and LOT1444, 23 m
// apart, a -100 runway incursion for the player).
func TestNoSecondLineUpOnRunway(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	at := meetXBAK
	log := &lockedBuf{}
	o := Options{DataDir: backtrackFieldDir(t), ICAO: at.icao, Manual: true, FrameRate: 10,
		AircraftTitles: append(slices.Clone(DefaultAircraftTitles), at.title)}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.SetUser(func(u *Object) { u.Lat, u.AltFt, u.OnGround, u.GroundKts = u.Lat+1.5, 35000, false, 450 })
	_, end, _ := h.Layout.RunwayEnd(at.runway)
	wx := nav.StaticWeather(math.Mod(end.Heading+360, 360), 5, 9999, 100, 25, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway(at.icao, at.runway)
	h.Advance(2 * time.Second)
	// The game scoring, spawning none: no wait charged for the held line-up.
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": at.icao, "intervalSec": 0}); err != nil {
		t.Fatal(err)
	}
	waits := func(tail string) int {
		var g struct {
			Events []string `json:"events"`
		}
		b, err := h.World.Do(http.MethodGet, "/api/game", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &g); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range g.Events {
			if strings.Contains(e, tail+" waiting") {
				n++
			}
		}
		return n
	}
	const first, second = "MTD1", "MTD2"
	give := func(tail, action string) {
		t.Helper()
		v, ok := h.Aircraft(tail)
		if !ok {
			t.Fatalf("%s: no %s", action, tail)
		}
		if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/%s", v.ID, action), nil); err != nil {
			t.Fatalf("%s %s: %v", tail, action, err)
		}
	}
	state := func(tail string) string {
		v, _ := h.Aircraft(tail)
		return v.State
	}
	for i, tail := range []string{first, second} {
		r := world.SpawnRequest{Kind: "departure", Tail: tail, Stand: 3 + 2*i, ICAO: at.icao, Runway: at.runway, Model: at.title}
		if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
			t.Fatalf("%s: %v", tail, err)
		}
	}
	// The player takes each over as it taxis, its taxi clearance in force.
	given := map[string]bool{}
	if !h.Until(20*time.Minute, func() bool {
		for _, tail := range []string{first, second} {
			if s := state(tail); !given[tail] && s == "taxiing" {
				give(tail, "taxi")
				given[tail] = true
			}
		}
		return state(first) == "holding short"
	}) {
		t.Fatalf("%s never held short (%s)", first, state(first))
	}
	give(first, "lineup")
	if !h.Until(3*time.Minute, func() bool {
		if s := state(second); !given[second] && s == "taxiing" {
			give(second, "taxi")
			given[second] = true
		}
		s := state(first)
		return (s == "lining up" || s == "lined up") && state(second) == "holding short"
	}) {
		t.Fatalf("not the case: %s %s, %s %s", first, state(first), second, state(second))
	}
	give(second, "lineup")
	before := waits(second)
	var both []string
	h.Until(90*time.Second, func() bool {
		if s := state(second); s != "holding short" && len(both) < 3 {
			both = append(both, fmt.Sprintf("%s %s with %s %s", second, s, first, state(first)))
		}
		return false
	})
	if len(both) > 0 {
		t.Errorf("onto the runway with %s on it: %q", first, both)
	}
	if !strings.Contains(log.String(), "lineup: "+first+" landing or on the runway, hold position") {
		t.Errorf("%s's line-up not held for %s", second, first)
	}
	if v, _ := h.Aircraft(second); v.DepartHeld != first {
		t.Errorf("departHeld %q, want %s", v.DepartHeld, first)
	}
	if n := waits(second) - before; n > 0 {
		t.Errorf("%d waits charged to %s while its line-up was held for %s on the runway", n, second, first)
	}
	// The first gone, the second's line-up is taken.
	give(first, "takeoff")
	if !h.Until(5*time.Minute, func() bool {
		v, _ := h.Aircraft(first)
		return !v.OnGround || v.Done
	}) {
		t.Fatalf("%s never took off (%s)", first, state(first))
	}
	h.Advance(20 * time.Second)
	give(second, "lineup")
	if !h.Until(3*time.Minute, func() bool {
		s := state(second)
		return s == "lining up" || s == "lined up"
	}) {
		t.Errorf("%s not lined up once the runway was free: %s", second, state(second))
	}
}
