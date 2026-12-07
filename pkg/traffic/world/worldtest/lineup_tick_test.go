package worldtest

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestLineUpPairOneTick (VECTOR.PRO #118, the hole 0.212.0 left): two
// departures of the player's at XBAK, one from each apron, so each holds
// short at its own way on (C and D), are cleared to line up while they
// still taxi, held the same way short of their holding points, and let go
// in the same frame, at the playthrough bot's simulation rate of 16 (a
// tick of the line-up guard is then 16 s of the traffic's time). They
// reach their holding points within a tick of each other. Only one may
// enter the runway; the other holds short until the first has gone, then
// lines up. Before (0.212.0), the guard looked once a tick and let both
// go, neither holding short at its look: both entered in the same tick
// (TFFJ WIA1486 and WIA1297 on 10, "-100 runway incursion", twice in the
// full sweep). Whether the guard looks between the two arrivals turns on
// the crews' random timing: run on fixed seeds (each the same every run);
// on 0.212.0 seeds 4 and 8 let both enter every run (3 in some).
func TestLineUpPairOneTick(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	for seed := uint64(1); seed <= lineUpTickSeeds; seed++ {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) { lineUpPairOneTick(t, seed) })
	}
}

// lineUpTickSeeds: how many seeds TestLineUpPairOneTick runs.
const lineUpTickSeeds = 8

func lineUpPairOneTick(t *testing.T, seed uint64) {
	at := meetXBAK
	log := &lockedBuf{}
	o := Options{DataDir: backtrackFieldDir(t), ICAO: at.icao, Manual: true, FrameRate: 10, Seed: seed,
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
	tails := []string{first, second}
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
	view := func(tail string) world.ControlView {
		v, _ := h.Aircraft(tail)
		return v
	}
	onRunway := func(tail string) bool {
		v := view(tail)
		return v.OnGround && (v.State == "lining up" || v.State == "lined up" || v.State == "departing")
	}
	// How far it is from the nearest runway holding point.
	holds := h.Layout.HoldShortPoints()
	if len(holds) < 2 {
		t.Fatalf("XBAK: %d holding points", len(holds))
	}
	toHold := func(tail string) float64 {
		p := view(tail).Position
		d := math.Inf(1)
		for _, hp := range holds {
			d = min(d, calc.HaversineMeters(p.Lat, p.Lon, hp.Position.Lat, hp.Position.Lon))
		}
		return d
	}
	const holdAtM = 60.0
	// North apron (C) and south (D).
	for i, tail := range tails {
		r := world.SpawnRequest{Kind: "departure", Tail: tail, Stand: []int{1, 4}[i], ICAO: at.icao, Runway: at.runway, Model: at.title}
		if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
			t.Fatalf("%s: %v", tail, err)
		}
	}
	h.Sim.SetSimRate(16)
	given := map[string]bool{}
	ready := func(tail string) bool {
		v := view(tail)
		return given[tail+" lineup"] && given[tail+" hold"] && v.State == "taxiing" && v.GroundSpeed < 0.5
	}
	if !h.Until(20*time.Minute, func() bool {
		for _, tail := range tails {
			v := view(tail)
			switch {
			case !given[tail+" taxi"]:
				if v.State == "taxiing" {
					give(tail, "taxi")
					given[tail+" taxi"] = true
				}
			case !given[tail+" lineup"]:
				if slices.Contains(v.Actions, "lineup") {
					give(tail, "lineup")
					given[tail+" lineup"] = true
				}
			case !given[tail+" hold"]:
				if v.State == "taxiing" && toHold(tail) <= holdAtM {
					give(tail, "hold")
					given[tail+" hold"] = true
				}
			}
		}
		return ready(first) && ready(second)
	}) {
		t.Fatalf("not both held short of their holding points, cleared to line up: %s %s %.0f m, %s %s %.0f m (%v)",
			first, view(first).State, toHold(first), second, view(second).State, toHold(second), given)
	}
	t.Logf("held %.0f m and %.0f m from their holding points", toHold(first), toHold(second))
	give(first, "taxi")
	give(second, "taxi")
	var both []string
	took := map[string]bool{}
	done := func(tail string) bool {
		v := view(tail)
		return !v.OnGround || v.Done
	}
	gone := h.Until(10*time.Minute, func() bool {
		if onRunway(first) && onRunway(second) && len(both) < 3 {
			both = append(both, fmt.Sprintf("%s %s with %s %s", first, view(first).State, second, view(second).State))
		}
		// Each, lined up, is cleared for take-off.
		for _, tail := range tails {
			if !took[tail] && view(tail).State == "lined up" && slices.Contains(view(tail).Actions, "takeoff") {
				give(tail, "takeoff")
				took[tail] = true
			}
		}
		return done(first) && done(second)
	})
	if len(both) > 0 {
		t.Errorf("two on the runway at once: %q", both)
	}
	if !gone {
		a, b := view(first), view(second)
		t.Errorf("not both airborne: %s %s (held %q), %s %s (held %q)", first, a.State, a.DepartHeld, second, b.State, b.DepartHeld)
	}
	if t.Failed() {
		for _, l := range strings.Split(log.String(), "\n") {
			if strings.Contains(l, first) || strings.Contains(l, second) {
				t.Log(l)
			}
		}
	}
}
