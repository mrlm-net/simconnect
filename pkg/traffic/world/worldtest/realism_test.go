package worldtest

import (
	"io"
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

// startRealism starts icao from dir ("": dataDir) on the manual clock at
// start, the wind windDir/kts, no runway made the one in use (the wind's
// and the noise runways' choice), the log kept.
func startRealism(t *testing.T, dir, icao string, start time.Time, windDir, kts float64) (*Harness, *lockedBuf) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the World")
	}
	if dir == "" {
		dir = dataDir(t)
	}
	if _, err := os.Stat(filepath.Join(dir, icao, "layout.json")); err != nil {
		t.Skipf("no %s in %s", icao, dir)
	}
	log := &lockedBuf{}
	o := Options{DataDir: dir, ICAO: icao, Manual: true, FrameRate: 10, Start: start}
	var out io.Writer = log
	if testing.Verbose() {
		out = io.MultiWriter(log, os.Stderr)
	}
	o.World.Output = out
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	// The user aircraft high and away: not in a taxi route's way.
	h.SetUser(func(u *Object) { u.Lat, u.AltFt, u.OnGround, u.GroundKts = u.Lat+1.5, 35000, false, 450 })
	wx := nav.StaticWeather(windDir, kts, 9999, 12, 8, 1013)
	h.World.SetWeather(&wx)
	h.Advance(2 * time.Second)
	return h, log
}

// spawnRealismDep spawns departure tail of model from icao, its runway
// rwy ("" the World's), a stand assigned, due to push in a minute.
func spawnRealismDep(t *testing.T, h *Harness, icao, tail, model, rwy string) {
	t.Helper()
	body := map[string]any{"kind": "departure", "icao": icao, "tail": tail, "stand": -1, "model": model, "pushInMin": 1}
	if rwy != "" {
		body["runway"] = rwy
	}
	if _, err := h.World.Do(http.MethodPost, "/api/control", body); err != nil {
		t.Fatal(err)
	}
	h.Advance(30 * time.Second)
}

// allOffGround waits up to max for every tail to have been seen departing
// off the ground, or handed on (complete); the runway each took off from
// is kept in from.
func allOffGround(h *Harness, tails []string, max time.Duration) bool {
	seen := map[string]bool{}
	return h.Until(max, func() bool {
		all := true
		for _, cs := range tails {
			if seen[cs] {
				continue
			}
			v, ok := h.Aircraft(cs)
			if ok && (v.State == traffic.TaxiComplete.String() || v.State == traffic.TaxiDeparting.String() && !v.OnGround) {
				seen[cs], tookOffFrom[cs] = true, v.Runway
				continue
			}
			all = false
		}
		return all
	})
}

// tookOffFrom: by call sign, the runway it was seen airborne from
// (allOffGround).
var tookOffFrom = map[string]string{}

var (
	night = time.Date(2026, 12, 30, 23, 0, 0, 0, time.UTC)
	day   = time.Date(2026, 12, 30, 11, 0, 0, 0, time.UTC)
)

// TestNoiseRunwayAtNight (LKPR, preferred 24 then 06): with 06 nominated
// for noise abatement, at night in a 3 kt westerly (a 3 kt tailwind on
// 06) the runway in use becomes 06 and a departure takes off from it; by
// day the same settings change nothing (24); at night with an 18 kt
// crosswind on 06 (beyond CAP 493 §23A.3's 15 kt, within the 25 kt wind
// limit) noise is not a factor (24). Realism off again: back to 24. The
// same at EDDF: its noise runways 07 in a light westerly. Nothing jumps or
// sets off the conflict watch.
func TestNoiseRunwayAtNight(t *testing.T) {
	noise := func(icao string, ends ...string) *world.RealismOps {
		return &world.RealismOps{Mode: traffic.RealismScripted, Noise: map[string]world.NoiseRunways{icao: {Departure: ends, Arrival: ends}}}
	}
	inUse := func(h *Harness, icao string) string { return h.World.DepartureRunway(icao, "") }
	t.Run("LKPR night 06", func(t *testing.T) {
		h, log := startRealism(t, "", "LKPR", night, 240, 3)
		if r := inUse(h, "LKPR"); r != "24" {
			t.Fatalf("without noise runways: %s, want 24", r)
		}
		if err := h.World.SetRealismOps(noise("LKPR", "06")); err != nil {
			t.Fatal(err)
		}
		if v := h.World.RealismOpsNow(); len(v.NoiseNow) != 1 || !v.NoiseNow[0].Night {
			t.Fatalf("noise not in force at 23:00: %+v", v.NoiseNow)
		}
		if !h.Until(40*time.Minute, func() bool { return inUse(h, "LKPR") == "06" }) {
			t.Fatalf("runway in use %s, want 06 at night", inUse(h, "LKPR"))
		}
		spawnRealismDep(t, h, "LKPR", "NSE1", "A320", "")
		if v, _ := h.Aircraft("NSE1"); v.Runway != "06" {
			t.Errorf("NSE1 from %s, want 06", v.Runway)
		}
		if !allOffGround(h, []string{"NSE1"}, 30*time.Minute) {
			t.Fatal("NSE1 not airborne")
		}
		if err := h.World.SetRealismOps(nil); err != nil {
			t.Fatal(err)
		}
		if v := h.World.RealismOpsNow(); v.Mode != traffic.RealismOff || len(v.NoiseNow) != 0 {
			t.Errorf("off: %+v", v)
		}
		if !h.Until(90*time.Minute, func() bool { return inUse(h, "LKPR") == "24" }) {
			t.Errorf("realism off: %s, want 24 again", inUse(h, "LKPR"))
		}
		checkClean(t, h, log, []string{"NSE1"}, 0)
	})
	t.Run("LKPR day 24", func(t *testing.T) {
		h, _ := startRealism(t, "", "LKPR", day, 240, 3)
		if err := h.World.SetRealismOps(noise("LKPR", "06")); err != nil {
			t.Fatal(err)
		}
		h.Advance(30 * time.Minute)
		if r := inUse(h, "LKPR"); r != "24" {
			t.Errorf("by day: %s, want 24", r)
		}
		if v := h.World.RealismOpsNow(); len(v.NoiseNow) != 1 || v.NoiseNow[0].Night {
			t.Errorf("noise in force at 11:00: %+v", v.NoiseNow)
		}
	})
	t.Run("LKPR night crosswind 24", func(t *testing.T) {
		h, _ := startRealism(t, "", "LKPR", night, 240, 3)
		_, e06, _ := h.Layout.RunwayEnd("06")
		wx := nav.StaticWeather(e06.Heading+90, 18, 9999, 12, 8, 1013)
		h.World.SetWeather(&wx)
		if err := h.World.SetRealismOps(noise("LKPR", "06")); err != nil {
			t.Fatal(err)
		}
		h.Advance(30 * time.Minute)
		if r := inUse(h, "LKPR"); r != "24" {
			t.Errorf("18 kt crosswind on 06: %s, want 24", r)
		}
	})
	t.Run("EDDF night 07", func(t *testing.T) {
		h, log := startRealism(t, "", "EDDF", night, 250, 3)
		before := inUse(h, "EDDF")
		if !strings.HasPrefix(before, "25") {
			t.Skipf("EDDF in a light westerly uses %s", before)
		}
		if err := h.World.SetRealismOps(noise("EDDF", "07C", "07R", "07L")); err != nil {
			t.Fatal(err)
		}
		if !h.Until(40*time.Minute, func() bool { return strings.HasPrefix(inUse(h, "EDDF"), "07") }) {
			t.Fatalf("EDDF runway in use %s, want 07 at night", inUse(h, "EDDF"))
		}
		spawnRealismDep(t, h, "EDDF", "NSE2", "A320", "")
		if !allOffGround(h, []string{"NSE2"}, 30*time.Minute) {
			t.Fatal("NSE2 not airborne")
		}
		if r := tookOffFrom["NSE2"]; !strings.HasPrefix(r, "07") {
			t.Errorf("NSE2 from %s, want a 07", r)
		}
		checkClean(t, h, log, []string{"NSE2"}, 0)
	})
}

// TestBlockedTransmissions (LKPR with its ATC): every clearance blocked
// for its crew once ("Transmission blocked, Ruzyne Ground say again, …",
// CAP 413 §2.81), said again and read back; every crew call over another's
// blocked (§2.80), the controller's "Transmission blocked, say again" and
// both calls again after it. The departures still go, nothing jumps or
// sets off the conflict watch. Off: none blocked.
func TestBlockedTransmissions(t *testing.T) {
	one := 1.0
	h, log := startRealism(t, withATC(t), "LKPR", day, 240, 8)
	h.World.UseRunway("LKPR", "24")
	if err := h.World.SetRealismOps(&world.RealismOps{Mode: traffic.RealismRandom, Level: traffic.WxSimulation, Seed: 3,
		BlockedController: &one, BlockedCrews: &one}); err != nil {
		t.Fatal(err)
	}
	tails := []string{"BLK1", "BLK2", "BLK3"}
	// BLK1 and BLK2 at once: their first calls to delivery together.
	if _, err := h.World.Do(http.MethodPost, "/api/control", map[string]any{"kind": "departure", "icao": "LKPR", "tail": "BLK1", "stand": -1, "model": "A320", "pushInMin": 1}); err != nil {
		t.Fatal(err)
	}
	spawnRealismDep(t, h, "LKPR", "BLK2", "A320", "")
	spawnRealismDep(t, h, "LKPR", "BLK3", "A320", "")
	if !allOffGround(h, tails, 45*time.Minute) {
		t.Fatal("not all airborne")
	}
	heard := h.Heard()
	byCrew := map[string]int{}
	overCalls := 0
	for i, tx := range heard {
		switch {
		case tx.Intent == traffic.IntentPilotTransmissionBlocked:
			byCrew[tx.Callsign]++
			if !strings.HasPrefix(tx.Text, "Transmission blocked, ") || !strings.Contains(tx.Text, " say again, ") {
				t.Errorf("crew: %q", tx.Text)
			}
			// The clearance again, its readback after.
			again, rb := false, false
			for _, n := range heard[i+1:] {
				if n.Callsign != tx.Callsign {
					continue
				}
				if !again && !n.Pilot && n.Params[traffic.ParamRepeat] == "1" {
					again = true
				} else if again && n.Pilot && n.Intent == traffic.IntentReadback {
					rb = true
					break
				}
			}
			if !again || !rb {
				t.Errorf("%s at %s: said again %v, read back %v", tx.Callsign, tx.At.Format("15:04:05"), again, rb)
			}
		case tx.Blocked:
			overCalls++
			said := false
			for _, n := range heard[i+1:] {
				if n.Intent == traffic.IntentTransmissionBlocked && n.Frequency == tx.Frequency {
					said = true
					break
				}
			}
			if !said {
				t.Errorf("%q blocked, no \"Transmission blocked\" after", tx.Text)
			}
		}
	}
	t.Logf("clearances blocked for their crews %v, crew calls blocked %d", byCrew, overCalls)
	if overCalls == 0 {
		t.Error("BLK1 and BLK2 called delivery together, no call blocked at a share of 1")
	}
	for _, cs := range tails {
		if byCrew[cs] == 0 {
			t.Errorf("%s: no clearance blocked at a share of 1", cs)
		}
	}
	checkClean(t, h, log, tails, 0)
	if err := h.World.SetRealismOps(&world.RealismOps{Mode: traffic.RealismOff}); err != nil {
		t.Fatal(err)
	}
	n := len(h.Heard())
	spawnRealismDep(t, h, "LKPR", "BLK4", "A320", "")
	if !allOffGround(h, []string{"BLK4"}, 30*time.Minute) {
		t.Fatal("BLK4 not airborne")
	}
	for _, tx := range h.Heard()[n:] {
		if tx.Intent == traffic.IntentPilotTransmissionBlocked || tx.Intent == traffic.IntentTransmissionBlocked || tx.Blocked {
			t.Errorf("off: %q", tx.Text)
		}
	}
	checkClean(t, h, log, []string{"BLK4"}, 0)
}

// TestLongerRunway: a B77W (heavy) cleared for LKPR 30 asks for the longer
// 24 ("request runway 24 for departure, due to performance") and is told
// "unable, runway 30 in use" (24 crosses 30), taking off from 30; one
// cleared for 24, the longest, asks nothing; an A320 at a share of 0 asks
// nothing. At LFPG a B77W on the short 26L asks for a longer runway and is
// answered. Nothing jumps or sets off the conflict watch.
func TestLongerRunway(t *testing.T) {
	one := 1.0
	ops := &world.RealismOps{Mode: traffic.RealismRandom, Level: traffic.WxStandard, LongerRunway: &one}
	asks := func(h *Harness, cs string) []world.LongerRunwayAsk {
		var out []world.LongerRunwayAsk
		for _, a := range h.World.RealismOpsNow().LongerAsks {
			if a.Callsign == cs {
				out = append(out, a)
			}
		}
		return out
	}
	t.Run("LKPR 30", func(t *testing.T) {
		h, log := startRealism(t, withATC(t), "LKPR", day, 300, 8)
		h.World.UseRunway("LKPR", "30")
		if err := h.World.SetRealismOps(ops); err != nil {
			t.Fatal(err)
		}
		spawnRealismDep(t, h, "LKPR", "LRW1", "B77W", "30")
		if !allOffGround(h, []string{"LRW1"}, 40*time.Minute) {
			t.Fatal("LRW1 not airborne")
		}
		a := asks(h, "LRW1")
		if len(a) != 1 || (a[0].Runway != "24" && a[0].Runway != "06") || a[0].From != "30" || a[0].Reason != traffic.LongerRunwayHeavy {
			t.Fatalf("LRW1 asked %+v", a)
		}
		if towered := len(heardBy(h, "LRW1", traffic.IntentDepartureClearance)) > 0; towered {
			if !h.Said("LRW1", "request runway "+a[0].Runway+" for departure, due to performance") || !h.Said("LRW1", "unable, runway 30 in use") || a[0].Answer != "unable" {
				t.Errorf("LRW1: request or answer not heard: %+v", a[0])
			}
		}
		if r := tookOffFrom["LRW1"]; r != "30" {
			t.Errorf("LRW1 from %s, want 30", r)
		}
		checkClean(t, h, log, []string{"LRW1"}, 0)
	})
	t.Run("LKPR 24", func(t *testing.T) {
		h, log := startRealism(t, withATC(t), "LKPR", day, 240, 8)
		h.World.UseRunway("LKPR", "24")
		if err := h.World.SetRealismOps(ops); err != nil {
			t.Fatal(err)
		}
		spawnRealismDep(t, h, "LKPR", "LRW2", "B77W", "24")
		zero := 0.0
		if err := h.World.SetRealismOps(&world.RealismOps{Mode: traffic.RealismRandom, LongerRunway: &zero}); err != nil {
			t.Fatal(err)
		}
		spawnRealismDep(t, h, "LKPR", "LRW3", "A320", "30")
		if !allOffGround(h, []string{"LRW2", "LRW3"}, 40*time.Minute) {
			t.Fatal("not airborne")
		}
		if a := asks(h, "LRW2"); len(a) != 0 || h.Said("LRW2", "due to performance") {
			t.Errorf("LRW2 on the longest runway asked %+v", a)
		}
		if a := asks(h, "LRW3"); len(a) != 0 || h.Said("LRW3", "due to performance") {
			t.Errorf("LRW3 at a share of 0 asked %+v", a)
		}
		checkClean(t, h, log, []string{"LRW2", "LRW3"}, 0)
	})
	t.Run("LFPG 26L", func(t *testing.T) {
		h, log := startRealism(t, "", "LFPG", day, 260, 8)
		if err := h.World.SetRealismOps(ops); err != nil {
			t.Fatal(err)
		}
		spawnRealismDep(t, h, "LFPG", "LRW4", "B77W", "26L")
		v, ok := h.Aircraft("LRW4")
		if !ok || v.Runway == "" {
			t.Skip("LRW4 not spawned at LFPG")
		}
		if !allOffGround(h, []string{"LRW4"}, 50*time.Minute) {
			t.Fatal("LRW4 not airborne")
		}
		a := asks(h, "LRW4")
		t.Logf("LRW4: asked %+v", a)
		if len(a) != 1 || a[0].From != "26L" || a[0].Answer == "" {
			t.Fatalf("LRW4 asked %+v", a)
		}
		if want := map[string]string{"given": a[0].Runway, "unable": "26L"}[a[0].Answer]; tookOffFrom["LRW4"] != want {
			t.Errorf("LRW4 from %s, answered %s: want %s", tookOffFrom["LRW4"], a[0].Answer, want)
		}
		checkClean(t, h, log, []string{"LRW4"}, 0)
	})
}
