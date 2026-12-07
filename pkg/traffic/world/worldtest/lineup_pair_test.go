package worldtest

import (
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

// TestLineUpPairOneAtATime (VECTOR.PRO #118): two departures of the
// player's queue for one runway at XBAK. The player clears the second
// "line up and wait" while it still taxis behind the first, and the first,
// holding short, a second later; then each again a second apart. One lines
// up; the other stays off the runway (holding short, departHeld) while the
// first is on it, never the two on the runway at once and never each held
// for the other. The first takes off; the second then lines up. Before
// (v0.211.0), both clearances were taken, both lined up 20 m apart and each
// take-off was held for the other for good (LKPR EZY1391 and KLM276, TNCM,
// TFFJ: the runway closed for the rest of the session).
func TestLineUpPairOneAtATime(t *testing.T) {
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
	onRunway := func(tail string) bool {
		v, _ := h.Aircraft(tail)
		return v.OnGround && (v.State == "lining up" || v.State == "lined up" || v.State == "departing")
	}
	for i, tail := range []string{first, second} {
		r := world.SpawnRequest{Kind: "departure", Tail: tail, Stand: 3 + 2*i, ICAO: at.icao, Runway: at.runway, Model: at.title}
		if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
			t.Fatalf("%s: %v", tail, err)
		}
	}
	given := map[string]bool{}
	taxi := func() {
		for _, tail := range []string{first, second} {
			if s := state(tail); !given[tail] && s == "taxiing" {
				give(tail, "taxi")
				given[tail] = true
			}
		}
	}
	if !h.Until(20*time.Minute, func() bool {
		taxi()
		return state(first) == "holding short" && given[second]
	}) {
		t.Fatalf("not the case: %s %s, %s %s", first, state(first), second, state(second))
	}
	// The second's line-up while it taxis behind, the first's a second
	// later.
	give(second, "lineup")
	h.Advance(1300 * time.Millisecond)
	give(first, "lineup")
	var both []string
	lined := h.Until(3*time.Minute, func() bool {
		if onRunway(first) && onRunway(second) && len(both) < 3 {
			both = append(both, fmt.Sprintf("%s %s with %s %s", first, state(first), second, state(second)))
		}
		return state(first) == "lined up" || state(second) == "lined up"
	})
	if !lined {
		t.Fatalf("neither lined up: %s %s, %s %s", first, state(first), second, state(second))
	}
	up, other := first, second
	if state(second) == "lined up" {
		up, other = second, first
	}
	// Each given its take-off: the one lined up goes, the other is held.
	h.Advance(5 * time.Second)
	give(other, "takeoff")
	give(up, "takeoff")
	shown := false
	gone := h.Until(5*time.Minute, func() bool {
		if onRunway(first) && onRunway(second) && len(both) < 3 {
			both = append(both, fmt.Sprintf("%s %s with %s %s", first, state(first), second, state(second)))
		}
		if w, _ := h.Aircraft(other); w.DepartHeld == up && onRunway(up) {
			shown = true
		}
		v, _ := h.Aircraft(up)
		return !v.OnGround || v.Done
	})
	if len(both) > 0 {
		t.Errorf("two on the runway at once: %q", both)
	}
	if !gone {
		u, _ := h.Aircraft(up)
		w, _ := h.Aircraft(other)
		t.Fatalf("%s never took off (%s, held %q); %s %s held %q", up, u.State, u.DepartHeld, other, w.State, w.DepartHeld)
	}
	if !shown {
		t.Errorf("%s never shown held (departHeld) for %s on the runway", other, up)
	}
	// The runway free: the other lines up, on its clearance standing (or
	// given again where the player's was held, not given).
	h.Advance(20 * time.Second)
	if v, _ := h.Aircraft(other); (v.State == "holding short" || v.State == "taxiing") && slices.Contains(v.Actions, "lineup") {
		give(other, "lineup")
	}
	if !h.Until(4*time.Minute, func() bool {
		s := state(other)
		return s == "lining up" || s == "lined up" || s == "departing"
	}) {
		v, _ := h.Aircraft(other)
		t.Errorf("%s not lined up once the runway was free: %s (held %q)", other, v.State, v.DepartHeld)
	}
	if t.Failed() {
		for _, l := range strings.Split(log.String(), "\n") {
			if strings.Contains(l, first) || strings.Contains(l, second) {
				t.Log(l)
			}
		}
	}
}
