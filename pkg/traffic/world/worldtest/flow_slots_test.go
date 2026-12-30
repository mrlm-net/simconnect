package worldtest

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// startFlow starts icao on the manual clock (seed 0: WORLDTEST_SEED or
// new) with the wind from windDir at 8 kt and runway end rwy in use, the
// log kept.
func startFlow(t *testing.T, icao, rwy string, windDir float64) (*Harness, *lockedBuf) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the World")
	}
	dir := dataDir(t)
	if _, err := os.Stat(filepath.Join(dir, icao, "layout.json")); err != nil {
		t.Skipf("no %s in %s", icao, dir)
	}
	log := &lockedBuf{}
	o := Options{DataDir: dir, ICAO: icao, Manual: true, FrameRate: 10}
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
	wx := nav.StaticWeather(windDir, 8, 9999, 12, 8, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway(icao, rwy)
	h.Advance(2 * time.Second)
	return h, log
}

// spawnFlowDeparture spawns departure tail (an A320) from icao's runway
// end rwy, a stand assigned, due to push in pushMin.
func spawnFlowDeparture(t *testing.T, h *Harness, icao, tail, rwy string, pushMin float64) {
	t.Helper()
	if _, err := h.World.Do(http.MethodPost, "/api/control", map[string]any{"kind": "departure", "icao": icao, "tail": tail, "runway": rwy, "stand": -1, "model": "A320", "pushInMin": pushMin}); err != nil {
		t.Fatal(err)
	}
	h.Advance(30 * time.Second) // one stand search, one delivery at a time
}

// flowFlights is the flow view by call sign.
func flowFlights(h *Harness) map[string]world.FlowFlightView {
	m := map[string]world.FlowFlightView{}
	for _, f := range h.World.FlowOpsNow().Flights {
		m[f.Callsign] = f
	}
	return m
}

// allAirborne waits up to max for every tail to have taken off.
func allAirborne(h *Harness, tails []string, max time.Duration) bool {
	return h.Until(max, func() bool {
		m := flowFlights(h)
		for _, cs := range tails {
			if m[cs].TookOffAt.IsZero() {
				return false
			}
		}
		return true
	})
}

// heardBy is what ground said to cs, in order.
func heardBy(h *Harness, cs string, in ...traffic.Intent) []traffic.Transmission {
	var out []traffic.Transmission
	for _, tx := range h.Heard() {
		if tx.Callsign != cs {
			continue
		}
		for _, i := range in {
			if tx.Intent == i {
				out = append(out, tx)
			}
		}
	}
	return out
}

// approvedAt is when ground approved cs's start-up (or its pushback, a
// stand it pushes from: the approval covers both), zero none.
func approvedAt(h *Harness, cs string) time.Time {
	for _, tx := range heardBy(h, cs, traffic.IntentPushback, traffic.IntentStartUp) {
		if tx.Position == traffic.PosGround {
			return tx.At
		}
	}
	return time.Time{}
}

// towered reports whether cs's airport has ATC in the data: its departure
// clearance heard. The CI's older LKPR data has none: an uncontrolled
// field, its crews keeping their slots themselves (ATFCM Users Manual
// 8.2.1), nothing said of them.
func towered(h *Harness, cs string) bool {
	return len(heardBy(h, cs, traffic.IntentDepartureClearance)) > 0
}

// checkSlotKept: tail took off inside its CTOT's window (the view's and the
// take-off time's own check), approved (off its stand, uncontrolled) no
// sooner than its COBT, and, held, told "expect start up at time" (CAP 413
// §4.10) once, before its COBT.
func checkSlotKept(t *testing.T, h *Harness, f world.FlowFlightView) {
	t.Helper()
	if f.CTOT.IsZero() {
		t.Errorf("%s: no CTOT (%s)", f.Callsign, f.State)
		return
	}
	if f.Window != "in" || traffic.SlotCompliance(f.CTOT, f.TookOffAt) != "in" {
		t.Errorf("%s: took off at %s, CTOT %s: %s the window", f.Callsign, f.TookOffAt.Format("15:04:05"), traffic.SlotSaid(f.CTOT), f.Window)
	}
	if !towered(h, f.Callsign) {
		if f.OffBlockAt.IsZero() || f.OffBlockAt.Before(f.COBT) {
			t.Errorf("%s: off its stand at %s, COBT %s", f.Callsign, f.OffBlockAt.Format("15:04:05"), f.COBT.Format("15:04"))
		}
		return
	}
	app := approvedAt(h, f.Callsign)
	if app.IsZero() || app.Before(f.COBT) {
		t.Errorf("%s: start-up approved at %s, COBT %s", f.Callsign, app.Format("15:04:05"), f.COBT.Format("15:04"))
	}
	told := heardBy(h, f.Callsign, traffic.IntentExpectStartUp, traffic.IntentSlotRevised)
	if f.COBT.After(f.EOBT) && len(told) == 0 {
		t.Errorf("%s: held from EOBT %s to COBT %s, never told its start-up time", f.Callsign, f.EOBT.Format("15:04"), f.COBT.Format("15:04"))
	}
	for _, tx := range told {
		if !tx.At.Before(f.COBT) {
			t.Errorf("%s: %q at %s, not before its COBT", f.Callsign, tx.Text, tx.At.Format("15:04:05"))
		}
	}
	if len(heardBy(h, f.Callsign, traffic.IntentExpectStartUp)) > 1 {
		t.Errorf("%s: start-up time told %d times", f.Callsign, len(heardBy(h, f.Callsign, traffic.IntentExpectStartUp)))
	}
}

// TestFlowSlots: departures regulated at 10 an hour (scripted) from LKPR
// 24 and at 12 an hour from EDDF 25C, and regulated at random (level
// simulation) from LKPR 06: each gets a slot in its clearance, one of the
// list apart from the others; ground holds each on its stand till its
// COBT ("expect start up at time 35", once), approves it then, and it
// takes off inside −5/+10 of its CTOT. The unregulated go as without
// slots. Nothing jumps or sets off the conflict watch.
func TestFlowSlots(t *testing.T) {
	t.Run("LKPR 24 regulation", func(t *testing.T) {
		flowRegulated(t, "LKPR", "24", 240, 10, []string{"FLA1", "FLA2", "FLA3", "FLA4"})
	})
	t.Run("EDDF 25C regulation", func(t *testing.T) {
		flowRegulated(t, "EDDF", "25C", 250, 12, []string{"FLE1", "FLE2", "FLE3"})
	})
	t.Run("LKPR 06 random", flowRandom)
}

func flowRegulated(t *testing.T, icao, rwy string, wind float64, rate int, tails []string) {
	h, log := startFlow(t, icao, rwy, wind)
	if err := h.World.SetFlowOps(&world.FlowOps{Mode: traffic.FlowScripted, Regulations: []world.FlowRegulation{
		{ID: icao + "D1", Airport: icao, RatePerHour: rate, Reason: traffic.FlowReasonAerodromeCapacity}}}); err != nil {
		t.Fatal(err)
	}
	for _, cs := range tails {
		spawnFlowDeparture(t, h, icao, cs, rwy, 1)
	}
	if !allAirborne(h, tails, 90*time.Minute) {
		t.Fatalf("not all airborne: %+v", h.World.FlowOpsNow().Flights)
	}
	m := flowFlights(h)
	var ctots []time.Time
	for _, cs := range tails {
		f := m[cs]
		t.Logf("%s: EOBT %s taxi %.1f CTOT %s COBT %s off %s airborne %s %s", cs, f.EOBT.Format("15:04:05"), f.TaxiMin, traffic.SlotSaid(f.CTOT), f.COBT.Format("15:04"),
			f.OffBlockAt.Format("15:04:05"), f.TookOffAt.Format("15:04:05"), f.Window)
		if f.Regulation != icao+"D1" || f.Source != "regulation" {
			t.Errorf("%s: regulation %q source %q", cs, f.Regulation, f.Source)
		}
		checkSlotKept(t, h, f)
		if towered(h, cs) && !h.Said(cs, "slot time "+traffic.SlotSaid(f.CTOT)) {
			t.Errorf("%s: no slot time %s in its clearance", cs, traffic.SlotSaid(f.CTOT))
		}
		ctots = append(ctots, f.CTOT)
	}
	sort.Slice(ctots, func(i, j int) bool { return ctots[i].Before(ctots[j]) })
	for i := 1; i < len(ctots); i++ {
		if d := ctots[i].Sub(ctots[i-1]); d < traffic.SlotInterval(rate)-time.Minute {
			t.Errorf("slots %s and %s %v apart, rate %d an hour", traffic.SlotSaid(ctots[i-1]), traffic.SlotSaid(ctots[i]), d, rate)
		}
	}
	checkClean(t, h, log, tails, 0)
}

func flowRandom(t *testing.T) {
	const seed = 5
	var reg, free []string
	for i := 1; len(reg) < 2 || len(free) < 2; i++ {
		cs := fmt.Sprintf("FLR%d", i)
		if r, _, _ := traffic.FlowRoll(seed, cs, traffic.WxSimulation); r && len(reg) < 2 {
			reg = append(reg, cs)
		} else if !r && len(free) < 2 {
			free = append(free, cs)
		}
	}
	h, log := startFlow(t, "LKPR", "06", 60)
	if err := h.World.SetFlowOps(&world.FlowOps{Mode: traffic.FlowRandom, Level: traffic.WxSimulation, Seed: seed}); err != nil {
		t.Fatal(err)
	}
	tails := append(append([]string{}, reg...), free...)
	for _, cs := range tails {
		spawnFlowDeparture(t, h, "LKPR", cs, "06", 1)
	}
	if !allAirborne(h, tails, 90*time.Minute) {
		t.Fatalf("not all airborne: %+v", h.World.FlowOpsNow().Flights)
	}
	m := flowFlights(h)
	for _, cs := range reg {
		f := m[cs]
		t.Logf("%s: CTOT %s COBT %s airborne %s %s (%s)", cs, traffic.SlotSaid(f.CTOT), f.COBT.Format("15:04"), f.TookOffAt.Format("15:04:05"), f.Window, f.Reason)
		if f.Source != "random" || f.Reason == "" {
			t.Errorf("%s: source %q reason %q", cs, f.Source, f.Reason)
		}
		checkSlotKept(t, h, f)
	}
	for _, cs := range free {
		f := m[cs]
		if !f.CTOT.IsZero() || f.State != "airborne" {
			t.Errorf("%s: unregulated with CTOT %v, state %s", cs, f.CTOT, f.State)
		}
		if n := len(heardBy(h, cs, traffic.IntentExpectStartUp, traffic.IntentSlotRevised, traffic.IntentSlotCancelled)); n > 0 {
			t.Errorf("%s: unregulated, told of a slot %d times", cs, n)
		}
		if h.Said(cs, "slot time") {
			t.Errorf("%s: unregulated, a slot time said", cs)
		}
	}
	checkClean(t, h, log, tails, 0)
}

// TestFlowMissedSlot (LKPR 24): FLM1's CTOT already past when it asks for
// start-up is revised (an SRM: "slot revised, new slot time …, expect
// start up at time …") and it takes off inside the new one's window;
// FLM2's (missed "slc") is cancelled ("slot cancelled") and it is approved
// at once; FLM3, held for its regulation, is told "slot cancelled" when
// the regulation is lifted and approved. Then flow operations off: a
// departure is told nothing of slots. Nothing jumps or sets off the
// conflict watch.
func TestFlowMissedSlot(t *testing.T) {
	h, log := startFlow(t, "LKPR", "24", 240)
	past := h.World.Now().Add(-10 * time.Minute) // its COBT and 10 minutes gone before it calls
	if err := h.World.SetFlowOps(&world.FlowOps{Mode: traffic.FlowScripted,
		Flights: map[string]world.FlowFlight{"FLM1": {CTOT: past}, "FLM2": {CTOT: past, Missed: "slc"}},
		// The list starts in an hour: FLM3's slot is far off.
		Regulations: []world.FlowRegulation{{ID: "LKPRX", Airport: "LKPR", To: nil, RatePerHour: 6, From: h.World.Now().Add(time.Hour)}}}); err != nil {
		t.Fatal(err)
	}
	tails := []string{"FLM1", "FLM2", "FLM3"}
	for _, cs := range tails {
		spawnFlowDeparture(t, h, "LKPR", cs, "24", 1)
	}
	// FLM3 held for its slot (told its start-up time): the regulation lifted.
	if !h.Until(10*time.Minute, func() bool { return flowFlights(h)["FLM3"].State == "held" }) {
		t.Fatalf("FLM3 never held: %+v", flowFlights(h)["FLM3"])
	}
	if !h.World.CancelRegulation("LKPRX") {
		t.Fatal("no regulation LKPRX")
	}
	if !allAirborne(h, tails, 60*time.Minute) {
		t.Fatalf("not all airborne: %+v", h.World.FlowOpsNow().Flights)
	}
	m := flowFlights(h)
	f1 := m["FLM1"]
	t.Logf("FLM1: CTOT %s COBT %s airborne %s %s, %d revisions", traffic.SlotSaid(f1.CTOT), f1.COBT.Format("15:04"), f1.TookOffAt.Format("15:04:05"), f1.Window, f1.Revisions)
	if f1.Revisions < 1 || f1.Misses < 1 || !f1.CTOT.After(past) {
		t.Errorf("FLM1 not re-slotted: %+v", f1)
	}
	if rev := heardBy(h, "FLM1", traffic.IntentSlotRevised); towered(h, "FLM1") && (len(rev) != 1 || !strings.Contains(rev[0].Text, "new slot time "+traffic.SlotSaid(f1.CTOT))) {
		t.Errorf("FLM1 told %v, want its new slot %s once", rev, traffic.SlotSaid(f1.CTOT))
	}
	checkSlotKept(t, h, f1)
	for _, cs := range []string{"FLM2", "FLM3"} {
		f := m[cs]
		if f.State != "cancelled" || !f.CTOT.IsZero() {
			t.Errorf("%s: state %s CTOT %v, want cancelled", cs, f.State, f.CTOT)
		}
		c := heardBy(h, cs, traffic.IntentSlotCancelled)
		app := approvedAt(h, cs)
		if towered(h, cs) && (len(c) != 1 || app.IsZero() || app.Before(c[0].At)) {
			t.Errorf("%s: slot cancelled %d times, approved at %s", cs, len(c), app.Format("15:04:05"))
		}
	}
	if err := h.World.SetFlowOps(nil); err != nil {
		t.Fatal(err)
	}
	if v := h.World.FlowOpsNow(); v.Mode != traffic.FlowOff || len(v.Flights) != 0 {
		t.Errorf("off: %+v", v)
	}
	spawnFlowDeparture(t, h, "LKPR", "FLM4", "24", 1)
	if !h.Until(20*time.Minute, func() bool { v, ok := h.Aircraft("FLM4"); return ok && v.State == traffic.TaxiDeparting.String() }) {
		t.Fatal("FLM4 not departing")
	}
	if n := len(heardBy(h, "FLM4", traffic.IntentExpectStartUp, traffic.IntentSlotRevised, traffic.IntentSlotCancelled)); n > 0 || h.Said("FLM4", "slot time") {
		t.Errorf("FLM4, flow operations off, told of a slot")
	}
	checkClean(t, h, log, append(tails, "FLM4"), 0)
}
