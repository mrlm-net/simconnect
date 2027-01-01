package worldtest

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestLOWIBacktrackBeforeTakeoff: a departure off LOWI 26 from gate 8 has
// no entry at the threshold and backtracks. It is told "enter runway 26
// and backtrack, line up and wait" first and cleared for take-off only
// once lined up at the end, never at its holding point, with an arrival
// from 12 NM landing ahead of it (live, 2026-12-31: AUA907 cleared for
// take-off at the holding point, told to backtrack 11 s later).
func TestLOWIBacktrackBeforeTakeoff(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	d := dataDir(t)
	if _, err := os.Stat(filepath.Join(d, "LOWI", "layout.json")); err != nil {
		t.Skip("no LOWI data")
	}
	seeds := []uint64{1, 2, 3}
	if os.Getenv("WORLDTEST_SEED") != "" {
		seeds = []uint64{0}
	}
	for _, s := range seeds {
		t.Run(fmt.Sprintf("seed%d", s), func(t *testing.T) { lowiBacktrackRun(t, d, s) })
	}
}

func lowiBacktrackRun(t *testing.T, data string, seed uint64) {
	const depTail, arrTail = "AUA907", "DLH2EH"
	titles := []string{"FSLTL_FAIB_A320_AUA-Austrian", "FSLTL A20N DLH Lufthansa"}
	o := Options{DataDir: data, ICAO: "LOWI", Manual: true, FrameRate: 10, Seed: seed, AircraftTitles: titles}
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	stand := func(label string) int {
		for i, p := range h.Layout.Parking {
			if p.Label() == label {
				return i
			}
		}
		t.Fatalf("no LOWI stand %s", label)
		return -1
	}
	wx := nav.StaticWeather(260, 6, 9999, 8, 0, 1018)
	h.World.SetWeather(&wx)
	if _, err := h.World.Do(http.MethodPost, "/api/runway-use", map[string]string{"icao": "LOWI", "runway": "26"}); err != nil {
		t.Fatalf("runway-use 26: %v", err)
	}
	h.Advance(2 * time.Second)
	spawn := func(r world.SpawnRequest) {
		t.Helper()
		r.ICAO = "LOWI"
		if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
			t.Fatalf("spawn %s %s: %v", r.Kind, r.Tail, err)
		}
	}
	spawn(world.SpawnRequest{Kind: "departure", Tail: depTail, Model: titles[0], Stand: stand("8"), Runway: "26", PushInMin: 2, Procedure: true})
	arrSpawned := false
	state := func() string {
		for _, v := range h.World.Snapshot().Aircraft {
			if v.Tail == depTail {
				return v.State
			}
		}
		return ""
	}
	var calls []string
	seen := 0
	departing := false
	h.Until(60*time.Minute, func() bool {
		st := state()
		if !arrSpawned && (st == "taxiing" || st == "holding short") {
			spawn(world.SpawnRequest{Kind: "arrival", Tail: arrTail, Model: titles[1], Stand: stand("5"), Runway: "26", InjectApproach: true, SpawnNm: 12})
			arrSpawned = true
		}
		heard := h.Heard()
		for _, tx := range heard[seen:] {
			if tx.Callsign == depTail && !tx.Pilot && (tx.Intent == traffic.IntentLineUp || tx.Intent == traffic.IntentTakeoff) {
				calls = append(calls, fmt.Sprintf("%s [%s]: %s", tx.Intent, st, tx.Text))
			}
		}
		seen = len(heard)
		departing = departing || st == "departing" || st == "complete"
		return departing
	})
	t.Logf("calls to %s: %s", depTail, strings.Join(calls, " | "))
	if !departing {
		t.Fatalf("%s never departed", depTail)
	}
	backtrack, takeoff := -1, -1
	for i, c := range calls {
		if backtrack < 0 && strings.HasPrefix(c, string(traffic.IntentLineUp)) && strings.Contains(c, "backtrack") {
			backtrack = i
		}
		if takeoff < 0 && strings.HasPrefix(c, string(traffic.IntentTakeoff)) {
			takeoff = i
		}
	}
	switch {
	case backtrack < 0:
		t.Errorf("never told to enter and backtrack: %v", calls)
	case takeoff < 0:
		t.Errorf("never cleared for take-off: %v", calls)
	case takeoff < backtrack:
		t.Errorf("cleared for take-off before told to backtrack: %v", calls)
	case !strings.Contains(calls[takeoff], "[lined up]"):
		t.Errorf("cleared for take-off before lined up at the end: %s", calls[takeoff])
	}
}
