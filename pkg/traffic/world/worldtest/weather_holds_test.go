package worldtest

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// spawnOnSTAR spawns arrival tail (model) on star to LKPR 24 and waits for
// it to fly it.
func spawnOnSTAR(t *testing.T, h *Harness, tail, model, star string) {
	t.Helper()
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", ICAO: "LKPR", Tail: tail, Runway: "24", Stand: -1,
		Model: model, InjectApproach: true, Procedure: true, ProcName: star}); err != nil {
		t.Fatal(err)
	}
	if !h.Until(time.Minute, func() bool {
		v, ok := h.Aircraft(tail)
		return ok && v.Position.Lat != 0 && len(v.AirFixes) > 0
	}) {
		t.Fatalf("%s not on %s", tail, star)
	}
}

// wxSaid is cs's transmissions of the weather holds and fuel, in order.
func wxSaid(h *Harness, cs string) []traffic.Transmission {
	var out []traffic.Transmission
	for _, tx := range h.Heard() {
		if tx.Callsign != cs || tx.Intent == traffic.IntentReadback {
			continue
		}
		switch tx.Intent {
		case traffic.IntentRequestWeatherHold, traffic.IntentHold, traffic.IntentRequestDelay, traffic.IntentDelay, traffic.IntentMinimumFuel,
			traffic.IntentRequestDiversion, traffic.IntentDivert, traffic.IntentWeatherApproach, traffic.IntentLeaveHold, traffic.IntentApproachTime, traffic.IntentEmergency:
			out = append(out, tx)
		}
	}
	return out
}

func intentsOf(txs []traffic.Transmission) []traffic.Intent {
	var out []traffic.Intent
	for _, tx := range txs {
		out = append(out, tx.Intent)
	}
	return out
}

// wxLanded reports tail down (on the ground past its approach, or gone).
func wxLanded(h *Harness, tail string) bool {
	v, ok := h.Aircraft(tail)
	return !ok || v.OnGround && v.State != "approaching"
}

// TestWeatherHoldMinima: RVR 150 m on LKPR 24 (scripted), the A320s CAT I
// and the B738s CAT III (capabilities): the A320s elect to hold, are held
// at their STAR's fix with the lowest level vacant, the first "no traffic
// delay expected", the next "delay not determined, 1 aircraft holding";
// the B738s land. The RVR up to 800 m, the A320s ask for their approach
// and are released from the bottom, WxReleaseGap apart, and land spaced;
// no conflict watch, no jump. Two seeds.
func TestWeatherHoldMinima(t *testing.T) {
	for _, seed := range []uint64{11, 22} {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) { weatherHoldMinima(t, seed) })
	}
}

func weatherHoldMinima(t *testing.T, seed uint64) {
	h, log := startWx(t, seed, 9999)
	ops := world.WeatherOps{Mode: traffic.WxScripted, RVR: map[string]float64{"LKPR 24": 150},
		Capabilities:   map[string]traffic.ApproachCat{"A320": traffic.CatI, "B738": "III"},
		HoldingFuelMin: map[string]float64{"*": 120}}
	if err := h.World.SetWeatherOps(&ops); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Second) // the airport worked out
	jumps := len(h.Sim.Jumps())
	spawnOnSTAR(t, h, "WXA1", "A320", "LOMK8S")
	h.Advance(60 * time.Second)
	spawnOnSTAR(t, h, "WXB1", "B738", "VLM5S")
	h.Advance(60 * time.Second)
	spawnOnSTAR(t, h, "WXA2", "A320", "APRA2S")
	h.Advance(60 * time.Second)
	spawnOnSTAR(t, h, "WXB2", "B738", "LOMK8S")
	held, cat3 := []string{"WXA1", "WXA2"}, []string{"WXB1", "WXB2"}
	tails := append(slices.Clone(held), cat3...)
	if !h.Until(40*time.Minute, func() bool { return wxLanded(h, "WXB1") && wxLanded(h, "WXB2") }) {
		t.Fatal("the CAT III B738s never landed in 150 m")
	}
	for _, c := range held {
		v, ok := h.Aircraft(c)
		if !ok || v.Hold == nil {
			t.Fatalf("%s not holding: %+v", c, v.State)
		}
		if v.Hold.AltFt < 7000 {
			t.Errorf("%s holds at %.0f ft: the lowest level (6000) kept vacant", c, v.Hold.AltFt)
		}
	}
	now := h.World.WeatherOpsNow()
	if len(now.Holds) != len(held) {
		t.Errorf("holds %+v, want %v only", now.Holds, held)
	}
	for _, c := range cat3 {
		if n := len(wxSaid(h, c)); n > 0 {
			t.Errorf("%s (CAT III) said %v", c, intentsOf(wxSaid(h, c)))
		}
	}
	// The words, in order: the first at the airport told no traffic delay,
	// the second the delay not determined.
	first, second := wxSaid(h, "WXA1"), wxSaid(h, "WXA2")
	if len(first) < 2 || first[0].Intent != traffic.IntentRequestWeatherHold || first[1].Intent != traffic.IntentHold || !strings.HasSuffix(first[1].Text, "no traffic delay expected") {
		t.Errorf("WXA1: %v", first)
	}
	if len(second) < 2 || second[0].Intent != traffic.IntentRequestWeatherHold || !strings.Contains(second[1].Text, "delay not determined, 1 aircraft holding for weather improvement") {
		t.Errorf("WXA2: %v", second)
	}
	// Better (the config set again, its RVR raised): released from the
	// bottom, spaced; nothing before WxClearHold.
	alts := map[string]float64{}
	for _, c := range held {
		v, _ := h.Aircraft(c)
		alts[c] = v.Hold.AltFt
	}
	better := h.Clock.Now()
	ops.RVR = map[string]float64{"LKPR 24": 800}
	if err := h.World.SetWeatherOps(&ops); err != nil {
		t.Fatal(err)
	}
	_, end24, _ := h.Layout.RunwayEnd("24")
	thr := end24.LandingThreshold()
	var gaps []string
	down := map[string]bool{}
	if !h.Until(60*time.Minute, func() bool {
		for _, c := range held {
			v, ok := h.Aircraft(c)
			if down[c] || !(!ok || v.OnGround && v.State != "approaching") {
				continue
			}
			down[c] = true
			for _, o := range held {
				if w, ok := h.Aircraft(o); ok && o != c && !w.OnGround && w.Hold == nil && w.State == "approaching" {
					if nm := calc.HaversineNM(w.Position.Lat, w.Position.Lon, thr.Lat, thr.Lon); nm < traffic.LVPSpacingNM-0.3 {
						gaps = append(gaps, fmt.Sprintf("%s %.1f NM out as %s landed", o, nm, c))
					}
				}
			}
		}
		return down["WXA1"] && down["WXA2"]
	}) {
		t.Fatal("the A320s never landed after the RVR rose")
	}
	if len(gaps) > 0 {
		t.Errorf("landing gaps: %s", strings.Join(gaps, "; "))
	}
	type out struct {
		cs     string
		at     time.Time
		asked  bool
		altFt  float64
		leaveN int
	}
	var outs []out
	for _, c := range held {
		o := out{cs: c, altFt: alts[c]}
		for _, tx := range wxSaid(h, c) {
			if tx.Intent == traffic.IntentWeatherApproach && tx.At.After(better) {
				o.asked = true
			}
			if tx.Intent == traffic.IntentLeaveHold {
				o.leaveN++
				if o.at.IsZero() {
					o.at = tx.At
				}
			}
		}
		outs = append(outs, o)
	}
	sort.Slice(outs, func(i, j int) bool { return outs[i].at.Before(outs[j].at) })
	for i, o := range outs {
		t.Logf("%s released %s after the RVR rose (held at %.0f ft)", o.cs, o.at.Sub(better).Round(time.Second), o.altFt)
		if !o.asked || o.leaveN != 1 {
			t.Errorf("%s: asked for its approach %v, told to leave %d times: want once after asking", o.cs, o.asked, o.leaveN)
		}
		if d := o.at.Sub(better); i == 0 && d < traffic.WxClearHold {
			t.Errorf("%s released %s after the RVR rose, before %s", o.cs, d, traffic.WxClearHold)
		}
		if i > 0 {
			if o.altFt < outs[i-1].altFt {
				t.Errorf("%s (%.0f ft) released after %s (%.0f ft): not from the bottom", o.cs, o.altFt, outs[i-1].cs, outs[i-1].altFt)
			}
			if d := o.at.Sub(outs[i-1].at); d < traffic.WxReleaseGap-2*time.Second {
				t.Errorf("%s released %s after %s, want ≥ %s", o.cs, d, outs[i-1].cs, traffic.WxReleaseGap)
			}
		}
	}
	if n := len(h.World.WeatherOpsNow().Holds); n != 0 {
		t.Errorf("%d holds left", n)
	}
	checkClean(t, h, log, tails, jumps)
}

// checkClean: no conflict watch line and no jump for tails.
func checkClean(t *testing.T, h *Harness, log *lockedBuf, tails []string, jumps int) {
	t.Helper()
	for _, j := range h.Sim.Jumps()[jumps:] {
		if slices.Contains(tails, j.Tail) {
			t.Errorf("%s jumped: %+v", j.Tail, j)
		}
	}
	for _, c := range tails {
		if lines := conflictLines(log.String(), c); len(lines) > 0 {
			t.Errorf("conflict watch:\n%s", strings.Join(lines, "\n"))
		}
	}
}

// TestWeatherHoldFuel: a CAT I A320 holding in 150 m with 14 minutes of
// holding fuel asks for the delay at 10 minutes left (told "delay not
// determined"). At the end of it, with an alternate in the data, it asks
// to divert and is cleared there in the weather's words, then leaves the
// area. With none (the data of LKPR alone, as in CI) it declares MINIMUM
// FUEL, is told the delay, declares MAYDAY FUEL, gets priority, leaves the
// hold and lands below its minima (a MAYDAY fuel crew lands; never held
// again). Nothing else said, the words in order.
func TestWeatherHoldFuel(t *testing.T) {
	t.Run("divert", func(t *testing.T) {
		d := dataDir(t)
		if _, err := os.Stat(filepath.Join(d, "airports.json")); err != nil {
			t.Skipf("no airports besides LKPR in %s: no alternate to divert to", d)
		}
		weatherHoldFuel(t, d, true)
	})
	t.Run("minimumFuel", func(t *testing.T) {
		weatherHoldFuel(t, lkprOnly(t), false)
	})
}

// lkprOnly is a data directory with LKPR's own files alone (as in CI): no
// other airport, so no alternate.
func lkprOnly(t *testing.T) string {
	t.Helper()
	src := filepath.Join(dataDir(t), "LKPR")
	dst := filepath.Join(t.TempDir(), "LKPR")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(src, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, f.Name()), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Dir(dst)
}

func weatherHoldFuel(t *testing.T, data string, divert bool) {
	h, log := startWxIn(t, 7, 9999, data)
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxScripted, RVR: map[string]float64{"24": 150},
		Capabilities: map[string]traffic.ApproachCat{"*": traffic.CatI}, HoldingFuelMin: map[string]float64{"WXF1": 14}}); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Second)
	jumps := len(h.Sim.Jumps())
	spawnOnSTAR(t, h, "WXF1", "A320", "LOMK8S")
	if !h.Until(5*time.Minute, func() bool { return len(h.World.WeatherOpsNow().Holds) == 1 }) {
		t.Fatal("WXF1 never held")
	}
	since := h.World.WeatherOpsNow().Holds[0].Since
	done := func() bool { _, ok := h.Aircraft("WXF1"); return !ok }
	if !divert {
		done = func() bool { return wxLanded(h, "WXF1") }
	}
	if !h.Until(60*time.Minute, done) {
		v, _ := h.Aircraft("WXF1")
		t.Fatalf("WXF1 still here: %s, said %v", v.State, intentsOf(wxSaid(h, "WXF1")))
	}
	said := wxSaid(h, "WXF1")
	want := []traffic.Intent{traffic.IntentRequestWeatherHold, traffic.IntentHold, traffic.IntentRequestDelay, traffic.IntentDelay, traffic.IntentRequestDiversion, traffic.IntentDivert}
	if !divert {
		want = []traffic.Intent{traffic.IntentRequestWeatherHold, traffic.IntentHold, traffic.IntentRequestDelay, traffic.IntentDelay,
			traffic.IntentMinimumFuel, traffic.IntentDelay, traffic.IntentEmergency, traffic.IntentLeaveHold}
	}
	if !slices.Equal(intentsOf(said), want) {
		t.Fatalf("said %v, want %v", intentsOf(said), want)
	}
	for _, tx := range said {
		t.Logf("%s %s", tx.At.Sub(since).Round(time.Second), tx.Text)
	}
	if d := said[2].At.Sub(since); d < 4*time.Minute-5*time.Second || d > 5*time.Minute {
		t.Errorf("asked for the delay %s into the hold, want 4 min (10 of 14 left)", d)
	}
	if !strings.Contains(said[3].Text, "delay not determined, 1 aircraft holding for weather improvement") {
		t.Errorf("delay: %q", said[3].Text)
	}
	if d := said[4].At.Sub(since); d < 14*time.Minute-5*time.Second || d > 15*time.Minute {
		t.Errorf("%s %s into the hold, want 14 min", said[4].Intent, d)
	}
	if divert {
		alt := said[4].Params[traffic.ParamAlternate]
		if alt == "" || alt == "LKPR" || said[5].Text != "WXF1, cleared to "+alt+", proceed direct" {
			t.Errorf("divert: %q (asked for %q)", said[5].Text, alt)
		}
		checkClean(t, h, log, []string{"WXF1"}, jumps)
		return
	}
	// No alternate (CAP 493 S1 Ch4 §10A): MINIMUM FUEL, the delay, MAYDAY
	// FUEL with priority and out of the hold at once, then landed on 24
	// in 150 m, never held again.
	if said[4].Text != "WXF1, MINIMUM FUEL" || !strings.HasPrefix(said[5].Text, "WXF1, roger, expect ") || !strings.HasSuffix(said[5].Text, " minutes delay") {
		t.Errorf("minimum fuel: %q, %q", said[4].Text, said[5].Text)
	}
	if !strings.HasPrefix(said[6].Text, "MAYDAY MAYDAY MAYDAY FUEL") || said[6].At.Sub(said[5].At) < 25*time.Second {
		t.Errorf("mayday %q %s after the answer", said[6].Text, said[6].At.Sub(said[5].At))
	}
	if d := said[7].At.Sub(said[6].At); d < 0 || d > time.Minute {
		t.Errorf("left the hold %s after its MAYDAY, want at once", d)
	}
	if !strings.Contains(log.String(), "WXF1   weather: MAYDAY FUEL, priority") {
		t.Error("no priority logged")
	}
	if v, _ := h.Aircraft("WXF1"); v.Runway != "24" || len(h.World.WeatherOpsNow().Holds) != 0 {
		t.Errorf("landed on %q, holds %+v", v.Runway, h.World.WeatherOpsNow().Holds)
	}
	checkClean(t, h, log, []string{"WXF1"}, jumps)
}

// TestWeatherDivertIn: two arrivals diverting to LKPR from LKKV (DivertIn)
// spawn within its window, call "diverting to LKPR due weather at LKKV" on
// their first call, and land, sequenced as any; LKKV is never an
// alternate.
func TestWeatherDivertIn(t *testing.T) {
	h, log := startWx(t, 5, 9999)
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxScripted, Seed: 5,
		DivertIn: &world.WxDivertIn{From: []string{"LKKV"}, To: "LKPR", Count: 2, WindowMin: 4}}); err != nil {
		t.Fatal(err)
	}
	var div []world.WxDivertInView
	if !h.Until(10*time.Minute, func() bool {
		div = h.World.WeatherOpsNow().DivertIns
		n := 0
		for _, d := range div {
			if _, ok := h.Aircraft(d.Callsign); ok {
				n++
			}
		}
		return len(div) == 2 && n == 2
	}) {
		t.Fatalf("diversions: %+v", div)
	}
	jumps := len(h.Sim.Jumps())
	var tails []string
	for _, d := range div {
		tails = append(tails, d.Callsign)
		if d.Error != "" || d.From != "LKKV" || d.To != "LKPR" {
			t.Errorf("%+v", d)
		}
	}
	if !h.Until(60*time.Minute, func() bool { return wxLanded(h, tails[0]) && wxLanded(h, tails[1]) }) {
		t.Fatalf("%v never landed", tails)
	}
	for _, cs := range tails {
		called := false
		for _, tx := range h.Heard() {
			if tx.Callsign == cs && tx.Intent == traffic.IntentCheckIn && strings.Contains(tx.Text, "diverting to LKPR due weather at LKKV") {
				called = true
				t.Log(tx.Text)
			}
		}
		if !called {
			t.Errorf("%s never said it was diverting", cs)
		}
		if n := len(wxSaid(h, cs)); n > 0 {
			t.Errorf("%s held: %v", cs, intentsOf(wxSaid(h, cs)))
		}
	}
	checkClean(t, h, log, tails, jumps)
}

// TestWeatherHoldsOff: without weather operations 150 m holds nothing (the
// old rule: low visibility spacing, every arrival lands); with them and a
// CAT I capability it holds, and turned off the sequence releases it as
// from any hold and it lands.
func TestWeatherHoldsOff(t *testing.T) {
	h, log := startWx(t, 3, 150)
	jumps := len(h.Sim.Jumps())
	spawnOnSTAR(t, h, "WXN1", "A320", "LOMK8S")
	if !h.Until(40*time.Minute, func() bool { return wxLanded(h, "WXN1") }) {
		t.Fatal("WXN1 never landed without weather operations")
	}
	if n := len(wxSaid(h, "WXN1")); n > 0 || len(h.World.WeatherOpsNow().Holds) > 0 {
		t.Errorf("weather holds without weather operations: %v", intentsOf(wxSaid(h, "WXN1")))
	}
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxFromSim, Capabilities: map[string]traffic.ApproachCat{"A320": traffic.CatI}}); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Second)
	spawnOnSTAR(t, h, "WXN2", "A320", "VLM5S")
	if !h.Until(5*time.Minute, func() bool { v, ok := h.Aircraft("WXN2"); return ok && v.Hold != nil }) {
		t.Fatal("WXN2 never held with weather operations")
	}
	h.Advance(3 * time.Minute)
	if err := h.World.SetWeatherOps(nil); err != nil {
		t.Fatal(err)
	}
	if !h.Until(40*time.Minute, func() bool { return wxLanded(h, "WXN2") }) {
		v, _ := h.Aircraft("WXN2")
		t.Fatalf("WXN2 never landed with weather operations off: %s, holding %v", v.State, v.Hold != nil)
	}
	if n := len(h.World.WeatherOpsNow().Holds); n > 0 {
		t.Errorf("%d holds with weather operations off", n)
	}
	checkClean(t, h, log, []string{"WXN1", "WXN2"}, jumps)
}

// TestWeatherHoldCell: a storm cell on runway 24's final holds an arrival
// ("request holding for weather"), the airport unlandable by it; the cell
// drifting off the final, the arrival asks for its approach, is released
// and lands; no conflict watch, no jump.
func TestWeatherHoldCell(t *testing.T) {
	h, log := startWx(t, 4, 9999)
	_, end24, _ := h.Layout.RunwayEnd("24")
	thr := end24.LandingThreshold()
	lat, lon := calc.DisplaceByHeading(thr.Lat, thr.Lon, end24.Heading+180, 8*1852)
	cell := traffic.WxCell{ID: "CB1", RadiusNM: 2, TopFt: 30000, Intensity: 3, MoveDirTrue: end24.Heading + 90, MoveKts: 40}
	cell.Center.Lat, cell.Center.Lon = lat, lon
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxScripted, Cells: []traffic.WxCell{cell}}); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	spawnOnSTAR(t, h, "WXC1", "A320", "LOMK8S")
	if !h.Until(5*time.Minute, func() bool { v, ok := h.Aircraft("WXC1"); return ok && v.Hold != nil }) {
		t.Fatalf("WXC1 never held: %v", intentsOf(wxSaid(h, "WXC1")))
	}
	// Worked out for the airport of our traffic.
	if a := h.World.WeatherOpsNow().Airports["LKPR"]; a.Unlandable != traffic.WxHoldCell || a.CellOver["24"] != "CB1" {
		t.Errorf("LKPR: %+v", a)
	}
	if !h.Until(60*time.Minute, func() bool { return wxLanded(h, "WXC1") }) {
		t.Fatalf("WXC1 never landed: %v", intentsOf(wxSaid(h, "WXC1")))
	}
	said := wxSaid(h, "WXC1")
	want := []traffic.Intent{traffic.IntentRequestWeatherHold, traffic.IntentHold, traffic.IntentWeatherApproach, traffic.IntentLeaveHold}
	if !slices.Equal(intentsOf(said), want) {
		t.Errorf("said %v, want %v", intentsOf(said), want)
	}
	if len(said) > 0 && said[0].Text != "WXC1, request holding for weather" {
		t.Errorf("%q", said[0].Text)
	}
	for _, tx := range said {
		t.Logf("%s %s", tx.At.Format("15:04:05"), tx.Text)
	}
	checkClean(t, h, log, []string{"WXC1"}, jumps)
}

// TestWeatherLVPKeptThroughReset: setting the weather operations again
// (another mode, capabilities) mid-LVP keeps each airport's phase: no drop
// to preparing, nothing more said; turned off, the cancellation is said
// once on each frequency.
func TestWeatherLVPKeptThroughReset(t *testing.T) {
	h, log := startWx(t, 0, 300)
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxFromSim}); err != nil {
		t.Fatal(err)
	}
	no := false
	if err := h.World.SetSchedule(world.ScheduleSettings{Enabled: true, Airports: []string{"LKPR"}, Density: 3, MaxAircraft: 6, VFR: &no}); err != nil {
		t.Fatal(err)
	}
	towers := 0
	if h.Layout.Controlled() {
		towers = 1
	}
	phase := func() traffic.LVPPhase { return h.World.WeatherOpsNow().Airports["LKPR"].LVP }
	lvpSaid := func(v string) map[traffic.Position]int {
		n := map[traffic.Position]int{}
		for _, tx := range h.Heard() {
			if tx.Intent == traffic.IntentLVP && tx.Params[traffic.ParamLVP] == v {
				n[tx.Position]++
			}
		}
		return n
	}
	if !h.Until(3*time.Minute, func() bool { return phase() == traffic.LVPInForce }) {
		t.Fatalf("300 m: %s, want in force", phase())
	}
	h.Advance(30 * time.Second)
	on := lvpSaid("on")
	if on[traffic.PosApproach] != 1 || on[traffic.PosTower] != towers {
		t.Fatalf("in force said %v", on)
	}
	for _, o := range []*world.WeatherOps{
		{Mode: traffic.WxFromSim, Capabilities: map[string]traffic.ApproachCat{"*": traffic.CatIIIB}},
		{Mode: traffic.WxScripted, RVR: map[string]float64{"LKPR 24": 300, "LKPR 06": 300}},
	} {
		if err := h.World.SetWeatherOps(o); err != nil {
			t.Fatal(err)
		}
		if p := phase(); p != traffic.LVPInForce {
			t.Errorf("re-set to %s: %s at once, want in force", o.Mode, p)
		}
		for i := 0; i < 4; i++ {
			h.Advance(30 * time.Second)
			if p := phase(); p != traffic.LVPInForce {
				t.Errorf("re-set to %s: %s after %ds", o.Mode, p, 30*(i+1))
			}
		}
	}
	if n := lvpSaid("on"); n[traffic.PosApproach] != 1 || n[traffic.PosTower] != towers {
		t.Errorf("in force said %v after the re-sets, want once", n)
	}
	if n := lvpSaid("off"); len(n) > 0 {
		t.Errorf("cancelled on a re-set: %v", n)
	}
	if err := h.World.SetWeatherOps(nil); err != nil {
		t.Fatal(err)
	}
	h.Advance(2 * time.Minute)
	if n := lvpSaid("off"); n[traffic.PosApproach] != 1 || n[traffic.PosTower] != towers {
		t.Errorf("off said %v, want once on approach and %d on tower", n, towers)
	}
	if s, _ := h.World.ATISText("LKPR"); strings.Contains(s, "low visibility procedures in operation") {
		t.Errorf("ATIS after off: %q", s)
	}
	if err := h.World.SetWeatherOps(nil); err != nil {
		t.Fatal(err)
	}
	h.Advance(time.Minute)
	if n := lvpSaid("off"); n[traffic.PosApproach] != 1 {
		t.Errorf("off twice said %v", n)
	}
	checkClean(t, h, log, nil, len(h.Sim.Jumps()))
}
