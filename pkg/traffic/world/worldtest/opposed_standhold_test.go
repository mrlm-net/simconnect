package worldtest

import (
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// lropData is the data directory when LROP's layout and procedures are in
// it (VECTOR.PRO's data, not the repository's test data), else the test
// skips.
func lropData(t *testing.T) string {
	t.Helper()
	d := dataDir(t)
	if !fileExists(filepath.Join(d, "LROP", "layout.json")) || !fileExists(filepath.Join(d, "LROP", "procedures.json")) {
		t.Skip("no LROP data")
	}
	return d
}

// opposedRun is what TestOpposedStandHoldStream saw.
type opposedRun struct {
	arrivals    int
	called      time.Duration // the departure's first call, from the start
	pushed      time.Duration // off its stand (pushback under way), -1 never
	atRunway    time.Duration // holding short at its runway, -1 never
	airborne    time.Duration // -1 never
	minGap      float64       // nearest the departure and an arrival came, both on the ground off the runway, once it moved
	minGapWho   string
	exitHeld    map[string]time.Duration // each arrival's time stopped, landed, before it parked
	standOffs   int
	goArounds   int
	seen        []string
	heldShortBy []string // arrivals told to hold short for the departure
}

// runOpposedStream is LROP landing and departing 26R: arrivals on their
// STARs every every, each removed once parked; departure BAW619 on stand
// 112 calls once the stream is in full flow (callAt). Every arrival's way
// in from 26R comes the other way along the departure's way out (K, E, M,
// S, N), with no way round (VECTOR.PRO #151).
func runOpposedStream(t *testing.T, every, callAt, within time.Duration) opposedRun {
	t.Helper()
	data := lropData(t)
	const (
		icao, rwy, stand = "LROP", "26R", "112"
		title            = "FSLTL A320 Air France SL"
	)
	log := &lockedBuf{}
	o := Options{DataDir: data, ICAO: icao, Manual: true, FrameRate: 10, Seed: 151}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.SetUser(func(u *Object) { u.Lat, u.AltFt, u.OnGround, u.GroundKts = u.Lat+1.5, 35000, false, 450 })
	_, end, ok := h.Layout.RunwayEnd(rwy)
	if !ok {
		t.Fatalf("no runway %s at %s", rwy, icao)
	}
	wx := nav.StaticWeather(math.Mod(end.Heading+360, 360), 5, 9999, 100, 25, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway(icao, rwy)
	h.Advance(2 * time.Second)
	idx, err := h.Layout.ParkingIndex(stand)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "departure", ICAO: icao, Tail: "BAW619", Runway: rwy, Stand: idx, Model: title, PushInMin: callAt.Minutes(), Procedure: true}); err != nil {
		t.Fatal(err)
	}
	run := opposedRun{called: -1, pushed: -1, atRunway: -1, airborne: -1, minGap: math.Inf(1), exitHeld: map[string]time.Duration{}}
	start := h.Clock.Now()
	next := start
	last := ""
	stoppedFrom := map[string]time.Time{}
	h.Until(callAt+within, func() bool {
		now := h.Clock.Now()
		if !now.Before(next) {
			r := world.SpawnRequest{Kind: "arrival", ICAO: icao, Tail: fmt.Sprintf("TAR%d", 100+run.arrivals), Runway: rwy, Stand: -1, Model: title, InjectApproach: true, Procedure: true}
			if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
				next = next.Add(10 * time.Second) // its spawn point in use: a moment later
			} else {
				run.arrivals++
				next = next.Add(every)
			}
		}
		snap := h.World.Snapshot()
		dep, haveDep := h.Aircraft("BAW619")
		for _, a := range snap.Aircraft {
			if a.Kind != "arrival" {
				continue
			}
			if a.State == "parked" {
				if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/remove", a.ID), nil); err != nil {
					t.Fatalf("remove %s: %v", a.Tail, err)
				}
				continue
			}
			landed := a.OnGround && (a.State == "awaiting taxi" || a.State == "taxiing" || a.State == "vacating" || a.State == "parking" || a.State == "holding short")
			if landed && a.GroundSpeed < 0.5 {
				if stoppedFrom[a.Tail].IsZero() {
					stoppedFrom[a.Tail] = now
				}
				if d := now.Sub(stoppedFrom[a.Tail]); d > run.exitHeld[a.Tail] {
					run.exitHeld[a.Tail] = d
				}
			} else {
				delete(stoppedFrom, a.Tail)
			}
			if haveDep && run.pushed >= 0 && dep.OnGround && landed && (a.State != "vacating") {
				if d := calc.HaversineMeters(dep.Position.Lat, dep.Position.Lon, a.Position.Lat, a.Position.Lon); d < run.minGap {
					run.minGap, run.minGapWho = d, fmt.Sprintf("%s %s / BAW619 %s", a.Tail, a.State, dep.State)
				}
			}
		}
		if !haveDep {
			return false
		}
		if run.called < 0 && dep.Request != "" {
			run.called = now.Sub(start)
		}
		if run.pushed < 0 && dep.State != "awaiting pushback" && dep.State != "" {
			run.pushed = now.Sub(start)
		}
		if run.atRunway < 0 && (dep.State == "holding short" || dep.State == "lining up") {
			run.atRunway = now.Sub(start)
		}
		if s := fmt.Sprintf("%s/%s", dep.State, dep.GroundHeld); s != last {
			last = s
			run.seen = append(run.seen, fmt.Sprintf("%.1f min %s", now.Sub(start).Minutes(), s))
		}
		if !dep.OnGround && (dep.State == "departing" || dep.State == "complete") {
			run.airborne = now.Sub(start)
			return true
		}
		return false
	})
	out := log.String()
	run.standOffs = strings.Count(out, "stand-off")
	run.goArounds = strings.Count(out, "going around")
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "hold short for BAW619") || strings.Contains(line, "held at its exit for BAW619") {
			run.heldShortBy = append(run.heldShortBy, strings.TrimSpace(line))
		}
	}
	if os.Getenv("WORLDTEST_LOG") != "" {
		t.Log(out)
	}
	return run
}

func (r opposedRun) String() string {
	var held []string
	for k, v := range r.exitHeld {
		if v >= 30*time.Second {
			held = append(held, fmt.Sprintf("%s %s", k, v.Round(time.Second)))
		}
	}
	sort.Strings(held)
	at := func(d time.Duration) string {
		if d < 0 {
			return "never"
		}
		return d.Round(time.Second).String()
	}
	return fmt.Sprintf("arrivals %d, called %s, pushed %s, at its runway %s, airborne %s, nearest %.0f m (%s), stand-offs %d, go-arounds %d\narrivals stopped landed >= 30 s: %v\nheld short: %v\n%s",
		r.arrivals, at(r.called), at(r.pushed), at(r.atRunway), at(r.airborne), r.minGap, r.minGapWho, r.standOffs, r.goArounds,
		held, r.heldShortBy, strings.Join(r.seen, "\n"))
}

// TestOpposedStandHoldStream (VECTOR.PRO #151): at LROP stand 112 for
// 26R, every arrival's way in comes the other way along the departure's
// way out. With arrivals every 3 minutes, the departure calls 25 minutes
// into the stream; ground holds the arrivals short at their exit while it
// taxis out along that way, so it pushes within its own bounded window
// (not for the stream's whole length) and is airborne; it never meets an
// arrival head-on on the shared way (no stand-off, never nearer than two
// half spans and a margin). On v0.219.0 it stayed on its stand for the
// whole stream (the #150 agent's run, 2026-12-25).
func TestOpposedStandHoldStream(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	const callAt, within = 25 * time.Minute, 45 * time.Minute
	r := runOpposedStream(t, 3*time.Minute, callAt, within)
	t.Logf("%v", r)
	if r.called < 0 {
		t.Fatalf("BAW619 never called")
	}
	if r.pushed < 0 {
		t.Fatalf("BAW619 never pushed in %s after its call", within)
	}
	if w := r.pushed - r.called; w > 8*time.Minute {
		t.Errorf("BAW619 held on its stand %s: not a bounded window", w.Round(time.Second))
	}
	if r.airborne < 0 {
		t.Errorf("BAW619 not airborne within %s", within)
	}
	if r.standOffs > 0 {
		t.Errorf("%d stand-offs", r.standOffs)
	}
	if r.minGap < 45 {
		t.Errorf("BAW619 and an arrival %.0f m apart on the ground (%s)", r.minGap, r.minGapWho)
	}
}

// TestOpposedStandHoldDenseStream is TestOpposedStandHoldStream with
// arrivals every 90 s (the playbot's LROP traffic): still pushed within
// its bounded window, at its runway's holding point within 20 minutes of
// its call, and never head-on with an arrival. Airborne is not asked:
// with arrivals on its runway every 90 s no gap fits the tower's rule
// (ask #150), and it is airborne only where a go-around opens one.
func TestOpposedStandHoldDenseStream(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	const callAt, within = 25 * time.Minute, 45 * time.Minute
	r := runOpposedStream(t, 90*time.Second, callAt, within)
	t.Logf("%v", r)
	if r.called < 0 || r.pushed < 0 {
		t.Fatalf("BAW619 never called or never pushed")
	}
	if w := r.pushed - r.called; w > 8*time.Minute {
		t.Errorf("BAW619 held on its stand %s: not a bounded window", w.Round(time.Second))
	}
	if r.atRunway < 0 || r.atRunway-r.called > 20*time.Minute {
		t.Errorf("BAW619 not at its runway within 20 minutes of its call")
	}
	if r.standOffs > 0 {
		t.Errorf("%d stand-offs", r.standOffs)
	}
	if r.minGap < 45 {
		t.Errorf("BAW619 and an arrival %.0f m apart on the ground (%s)", r.minGap, r.minGapWho)
	}
}
