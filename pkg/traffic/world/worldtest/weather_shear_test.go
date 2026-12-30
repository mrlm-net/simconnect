package worldtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// shearHeard is the index in h.Heard() of each of cs's transmissions of
// intent in (in order).
func shearHeard(h *Harness, cs string, in ...traffic.Intent) []traffic.Transmission {
	var out []traffic.Transmission
	for _, tx := range h.Heard() {
		if tx.Callsign == cs && slices.Contains(in, tx.Intent) {
			out = append(out, tx)
		}
	}
	return out
}

// spawnDeparture spawns departure tail (an A320) from LKPR 24, a stand
// assigned.
func spawnDeparture(t *testing.T, h *Harness, tail, runway string) {
	t.Helper()
	if _, err := h.World.Do(http.MethodPost, "/api/control", map[string]any{"kind": "departure", "icao": "LKPR", "tail": tail, "runway": runway, "stand": -1, "model": "A320"}); err != nil {
		t.Fatal(err)
	}
}

// shearGoArounds are the wind-shear go-around calls heard, by call sign.
func shearGoArounds(h *Harness) map[string]int {
	n := map[string]int{}
	for _, tx := range h.Heard() {
		if tx.Intent == traffic.IntentPilotGoAround && strings.HasSuffix(tx.Text, "windshear") {
			n[tx.Callsign]++
		}
	}
	return n
}

// atisLetter is an ATIS's letter ("" none found).
func atisLetter(s string) string {
	if _, after, ok := strings.Cut(s, "information "); ok && after != "" {
		return after[:1]
	}
	return ""
}

// lkprATCFreqs is LKPR's radio frequencies as in simconnect-data
// (layout.json "frequencies"): delivery, ground, tower, approach, ATIS.
const lkprATCFreqs = `[{"type":8,"hz":118310000,"name":"RUZYNE"},{"type":8,"hz":119010000,"name":"RUZYNE"},{"type":8,"hz":120530000,"name":"PRAGUE"},{"type":8,"hz":127580000,"name":"PRAGUE"},{"type":1,"hz":122160000,"name":"LKPR"},{"type":7,"hz":120060000,"name":"RUZYNE"},{"type":5,"hz":121910000,"name":"RUZYNE"},{"type":5,"hz":131950000,"name":"RUZYNE"},{"type":6,"hz":134560000,"name":"RUZYNE"},{"type":3,"hz":126100000,"name":"PRAGUE INFORMATION"},{"type":3,"hz":136175000,"name":"PRAGUE INFORMATION"}]`

// withATC is a data directory whose LKPR has its ATC: dataDir when its
// layout has the frequencies, else a copy of LKPR's files with them put in.
// The CI's LKPR (the repository's older test layout) has none: an
// uncontrolled field, where no tower relays wind shear or clears a
// take-off, and no crew calls one (the tests' words never come).
func withATC(t *testing.T) string {
	t.Helper()
	d := dataDir(t)
	b, err := os.ReadFile(filepath.Join(d, "LKPR", "layout.json"))
	if err != nil {
		t.Fatal(err)
	}
	var l map[string]json.RawMessage
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	if len(l["frequencies"]) > 2 {
		return d
	}
	l["frequencies"] = json.RawMessage(lkprATCFreqs)
	out := lkprOnly(t)
	if b, err = json.Marshal(l); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "LKPR", "layout.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return out
}

func atisNow(h *Harness) string {
	s, _ := h.World.ATISText("LKPR")
	return s
}

// TestWeatherShearRelay: a wind-shear report on LKPR 24 (the API) is on
// the ATIS with a new letter, and each later arrival and departure of 24
// is told it once, before its landing or take-off clearance (UK CAA CAP
// 493 S2 Ch4 §5.2, §5.3); WxShearReportFor after the last report the ATIS
// line goes, a new letter again. No jump, no conflict watch.
func TestWeatherShearRelay(t *testing.T) {
	h, log := startWxIn(t, 11, 9999, withATC(t))
	if err := h.World.ReportWindShear("LKPR", traffic.WxShear{Runway: "24"}); err == nil {
		t.Error("a report taken without weather operations")
	}
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxScripted, Level: traffic.WxFun}); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Second)
	before := atisNow(h)
	// Reported again every 10 minutes while the traffic comes (as by the
	// crews before them), so it stands for all.
	var said time.Time
	report := func() {
		if !said.IsZero() && h.Clock.Now().Sub(said) < 10*time.Minute {
			return
		}
		said = h.Clock.Now()
		if err := h.World.ReportWindShear("LKPR", traffic.WxShear{Runway: "24", LossKts: 20, AtFt: 500, Type: "A320"}); err != nil {
			t.Fatal(err)
		}
	}
	report()
	h.Advance(5 * time.Second)
	if a := atisNow(h); a == before || !strings.Contains(a, "windshear reported on final runway 24") {
		t.Errorf("ATIS %q (before %q)", a, before)
	}
	jumps := len(h.Sim.Jumps())
	arrs, deps := []string{"WSA1", "WSA2"}, []string{"WSD1", "WSD2"}
	spawnOnSTAR(t, h, arrs[0], "A320", "LOMK8S")
	spawnDeparture(t, h, deps[0], "24")
	h.Advance(90 * time.Second)
	spawnOnSTAR(t, h, arrs[1], "B738", "VLM5S")
	spawnDeparture(t, h, deps[1], "24")
	tails := append(slices.Clone(arrs), deps...)
	cleared := func(cs string) []traffic.Transmission {
		return shearHeard(h, cs, traffic.IntentLanding, traffic.IntentTakeoff)
	}
	if !h.Until(45*time.Minute, func() bool {
		report()
		for _, c := range arrs {
			if !wxLanded(h, c) {
				return false
			}
		}
		for _, c := range deps {
			if len(cleared(c)) == 0 {
				return false
			}
		}
		return true
	}) {
		t.Fatal("not all landed and departed in 45 minutes")
	}
	for _, c := range tails {
		said := shearHeard(h, c, traffic.IntentWindShearWarning, traffic.IntentLanding, traffic.IntentTakeoff)
		warn := 0
		for _, tx := range said {
			if tx.Intent == traffic.IntentWindShearWarning {
				warn++
			}
		}
		own := len(shearHeard(h, c, traffic.IntentWindShearReport)) > 0
		switch {
		case own && warn > 1, !own && warn != 1:
			t.Errorf("%s told %d times: %v", c, warn, intentsOf(said))
		case !own && said[0].Intent != traffic.IntentWindShearWarning:
			t.Errorf("%s: %v, want the warning before its clearance", c, intentsOf(said))
		}
		if warn > 0 {
			w := shearHeard(h, c, traffic.IntentWindShearWarning)[0]
			if !strings.Contains(w.Text, "windshear warning, A320 reported windshear on final runway 24 at ") || !strings.HasSuffix(w.Text, "loss of 20 knots at 500 feet") {
				t.Errorf("%s: %q", c, w.Text)
			}
		}
	}
	// The window after the last report (a crew's go-around one included).
	var until time.Time
	for _, r := range h.World.WeatherOpsNow().WindShearNow {
		if r.Until.After(until) {
			until = r.Until
		}
	}
	if until.IsZero() {
		t.Fatal("no report standing")
	}
	with := atisNow(h)
	if d := until.Sub(h.Clock.Now()); d > 0 {
		h.Advance(d - 30*time.Second)
		if a := atisNow(h); !strings.Contains(a, "windshear") {
			t.Errorf("gone before its %s: %q", traffic.WxShearReportFor, a)
		}
	}
	if !h.Until(2*time.Minute, func() bool { return !strings.Contains(atisNow(h), "windshear") }) {
		t.Fatalf("ATIS still %q", atisNow(h))
	}
	if a := atisNow(h); atisLetter(a) == atisLetter(with) {
		t.Errorf("the same letter after the report went: %q, %q", a, with)
	}
	if n := len(h.World.WeatherOpsNow().WindShearNow); n != 0 {
		t.Errorf("%d reports still standing", n)
	}
	checkClean(t, h, log, tails, jumps)
}

// TestWeatherShearGoArounds: wind shear set on LKPR 24 at simulation
// level: of the arrivals, about WxShearGoAroundShare go around for it, each
// once, report it, and climb above the go-around level
// (WxShearOvershootFt), the rejoin planned with it: no conflict watch, no
// jump. The runway stays: 06 has a 10 kt tailwind (and 24 is the host's).
// Three seeds; the counts by seed are the same every run.
func TestWeatherShearGoArounds(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	dataDir(t) // skips without data, as its seeds would
	total, approaches := 0, 0
	for _, seed := range []uint64{11, 22, 33} {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			n, a := weatherShearGoArounds(t, seed)
			total, approaches = total+n, approaches+a
		})
	}
	if t.Failed() {
		return
	}
	// 12 approaches at 0.4: a band, the rolls fixed by the seeds.
	if total < 1 || total > 9 {
		t.Errorf("%d windshear go-arounds of %d approaches, want 1 to 9", total, approaches)
	}
	t.Logf("%d windshear go-arounds of %d approaches", total, approaches)
}

func weatherShearGoArounds(t *testing.T, seed uint64) (int, int) {
	h, log := startWxIn(t, seed, 9999, withATC(t))
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxScripted, Level: traffic.WxSimulation, Seed: seed,
		WindShear: []traffic.WxShear{{Runway: "LKPR 24", LossKts: 20, AtFt: 400}}}); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Second)
	jumps := len(h.Sim.Jumps())
	tails := []string{"WSG1", "WSG2", "WSG3", "WSG4"}
	stars := []string{"LOMK8S", "VLM5S", "APRA2S", "LOMK8S"}
	for i, c := range tails {
		spawnOnSTAR(t, h, c, "A320", stars[i])
		h.Advance(90 * time.Second)
	}
	if a := atisNow(h); !strings.Contains(a, "windshear reported on final runway 24") {
		t.Errorf("set, ATIS %q", a)
	}
	top := map[string]float64{}
	if !h.Until(60*time.Minute, func() bool {
		ga := shearGoArounds(h)
		done := true
		for _, c := range tails {
			if v, ok := h.Aircraft(c); ok && ga[c] > 0 && !v.OnGround {
				top[c] = max(top[c], v.AltFt)
			}
			if !wxLanded(h, c) {
				done = false
			}
		}
		return done
	}) {
		t.Fatal("not all landed in 60 minutes")
	}
	ga := shearGoArounds(h)
	n := 0
	for _, c := range tails {
		switch {
		case ga[c] > 1:
			t.Errorf("%s went around %d times for it", c, ga[c])
		case ga[c] == 1:
			n++
			if r := shearHeard(h, c, traffic.IntentWindShearReport); len(r) != 1 || !strings.Contains(r[0].Text, "windshear on final runway 24 at ") || !strings.HasSuffix(r[0].Text, "loss of 20 knots at 400 feet") {
				t.Errorf("%s report %v", c, r)
			}
			// LKPR's go-around level 5000 ft: planned above it on the climb
			// ahead (the rejoin planned with it), flown up to it at least
			// (the test sim climbs at 3000 fpm: the climb ahead may be
			// passed before the overshoot is reached).
			if want := fmt.Sprintf("%-6s go-around: planned up to %.0f ft", c, 5000+traffic.WxShearOvershootFt); !strings.Contains(log.String(), want) {
				t.Errorf("%s: no %q", c, want)
			}
			if top[c] < 4950 {
				t.Errorf("%s at %.0f ft at most after its go-around, want 5000 or more", c, top[c])
			}
		}
	}
	v := h.World.WeatherOpsNow().Airports["LKPR"]
	if v.ShearGoArounds != n || v.ShearMovedTo != "" {
		t.Errorf("view %d go-arounds moved %q, want %d and none", v.ShearGoArounds, v.ShearMovedTo, n)
	}
	t.Logf("seed %d: %v, tops %v", seed, ga, top)
	checkClean(t, h, log, tails, jumps)
	return n, len(tails)
}

// TestWeatherShearRunwayChange: wind 240/4, the runway by the wind (24),
// wind shear set on 24 at simulation level, the arrivals one after another:
// after WxShearChangeAfter windshear go-arounds the arrivals go to 06 (its
// 4 kt tailwind within the limits), each told "tailwind 4 knots, report
// your intentions?" once (CAP 493 S2 Ch1 §24.2) and accepting; the shear
// taken out, 24 again once its last report has gone. No jump, no
// conflict watch.
func TestWeatherShearRunwayChange(t *testing.T) {
	h, log := startWxIn(t, 22, 9999, withATC(t))
	h.World.UseRunway("LKPR", "")
	wx := nav.StaticWeather(240, 4, 9999, 12, 8, 1013)
	h.World.SetWeather(&wx)
	ops := world.WeatherOps{Mode: traffic.WxScripted, Level: traffic.WxSimulation, Seed: 22, WindShear: []traffic.WxShear{{Runway: "24", LossKts: 25, AtFt: 300}}}
	if err := h.World.SetWeatherOps(&ops); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Second)
	jumps := len(h.Sim.Jumps())
	moved := func() string { return h.World.WeatherOpsNow().Airports["LKPR"].ShearMovedTo }
	spawn := func(tail, runway, star string) {
		t.Helper()
		if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", ICAO: "LKPR", Tail: tail, Runway: runway, Stand: -1,
			Model: "A320", InjectApproach: true, Procedure: true, ProcName: star}); err != nil {
			t.Fatal(err)
		}
		if !h.Until(time.Minute, func() bool { v, ok := h.Aircraft(tail); return ok && v.Position.Lat != 0 }) {
			t.Fatalf("%s not spawned", tail)
		}
	}
	// One after another: the next once the one before has landed or gone
	// around for the shear.
	var tails []string
	stars := []string{"LOMK8S", "VLM5S", "APRA2S"}
	for i := 0; i < 8 && moved() == ""; i++ {
		c := fmt.Sprintf("WSR%d", i+1)
		tails = append(tails, c)
		spawn(c, "24", stars[i%len(stars)])
		if !h.Until(30*time.Minute, func() bool { return wxLanded(h, c) || shearGoArounds(h)[c] > 0 }) {
			t.Fatalf("%s neither landed nor went around", c)
		}
	}
	if !h.Until(2*time.Minute, func() bool { return moved() != "" }) {
		t.Fatalf("not moved: %v go-arounds", shearGoArounds(h))
	}
	if m := moved(); m != "06" {
		t.Fatalf("moved to %q, want 06", m)
	}
	if !h.Until(30*time.Minute, func() bool {
		for _, c := range tails {
			if !wxLanded(h, c) {
				return false
			}
		}
		return true
	}) {
		t.Fatal("the first arrivals never landed")
	}
	// The next arrivals, to 06: told of the tailwind once, accepting.
	late := []string{"WSR10", "WSR11"}
	for i, c := range late {
		spawn(c, "06", []string{"LOMK8T", "VLM6T"}[i])
		h.Advance(3 * time.Minute)
	}
	tails = append(tails, late...)
	if !h.Until(45*time.Minute, func() bool { return wxLanded(h, late[0]) && wxLanded(h, late[1]) }) {
		t.Fatal("the late arrivals never landed")
	}
	for _, c := range late {
		tw := shearHeard(h, c, traffic.IntentTailwind)
		acc := shearHeard(h, c, traffic.IntentTailwindAccept)
		if len(tw) != 1 || tw[0].Text != c+", tailwind 4 knots, report your intentions?" || len(acc) != 1 || acc[0].Text != c+", we can accept runway 06" {
			t.Errorf("%s: tailwind %v, accept %v", c, tw, acc)
		}
	}
	// Taken out: back to 24 once the reports have gone.
	ops.WindShear = nil
	if err := h.World.SetWeatherOps(&ops); err != nil {
		t.Fatal(err)
	}
	if !h.Until(traffic.WxShearReportFor+3*time.Minute, func() bool { return moved() == "" }) {
		t.Fatalf("still moved to %s", moved())
	}
	if !strings.Contains(log.String(), "windshear on 24 gone") {
		t.Error("no line for the shear gone")
	}
	checkClean(t, h, log, tails, jumps)
}

// TestWeatherShearOff: without weather operations nothing of it: no
// report taken, no warning, tailwind or gust additive, gusty or not.
func TestWeatherShearOff(t *testing.T) {
	h, log := startWxIn(t, 11, 9999, withATC(t))
	h.World.UseRunway("LKPR", "06")
	wx := nav.StaticWeather(240, 4, 9999, 12, 8, 1013)
	wx.GustKts = 30
	h.World.SetWeather(&wx)
	if err := h.World.ReportWindShear("LKPR", traffic.WxShear{Runway: "06"}); err == nil {
		t.Error("a report taken without weather operations")
	}
	h.Advance(40 * time.Second)
	jumps := len(h.Sim.Jumps())
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", ICAO: "LKPR", Tail: "WSO1", Runway: "06", Stand: -1,
		Model: "A320", InjectApproach: true}); err != nil {
		t.Fatal(err)
	}
	spawnDeparture(t, h, "WSO2", "06")
	if !h.Until(30*time.Minute, func() bool {
		return wxLanded(h, "WSO1") && len(shearHeard(h, "WSO2", traffic.IntentTakeoff)) > 0
	}) {
		t.Fatal("not landed and departed")
	}
	for _, c := range []string{"WSO1", "WSO2"} {
		if s := shearHeard(h, c, traffic.IntentWindShearWarning, traffic.IntentWindShearReport, traffic.IntentTailwind, traffic.IntentTailwindAccept); len(s) > 0 {
			t.Errorf("%s: %v", c, intentsOf(s))
		}
	}
	if strings.Contains(log.String(), "approach speed +") || strings.Contains(atisNow(h), "windshear") {
		t.Error("gust additive or ATIS line without weather operations")
	}
	checkClean(t, h, log, []string{"WSO1", "WSO2"}, jumps)
}

// TestWeatherGustsInTrail: wind 240/10 gusting 30, weather operations on:
// four arrivals in trail to LKPR 24 each fly the approach 10 kt faster
// (WxGustAdd), and the sequencer and the tower space them at that speed
// (FinalKts): all land, none goes around, no conflict watch, no jump.
func TestWeatherGustsInTrail(t *testing.T) {
	h, log := startWx(t, 11, 9999)
	wx := nav.StaticWeather(240, 10, 9999, 12, 8, 1013)
	wx.GustKts = 30
	h.World.SetWeather(&wx)
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxScripted}); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Second)
	jumps := len(h.Sim.Jumps())
	tails := []string{"WGT1", "WGT2", "WGT3", "WGT4"}
	stars := []string{"LOMK8S", "VLM5S", "APRA2S", "LOMK8S"}
	for i, c := range tails {
		spawnOnSTAR(t, h, c, "A320", stars[i])
		h.Advance(90 * time.Second)
	}
	// Behind each as it lands, the next on its final: how far out.
	_, end24, _ := h.Layout.RunwayEnd("24")
	thr := end24.LandingThreshold()
	down := map[string]bool{}
	behind := map[string]float64{}
	if !h.Until(45*time.Minute, func() bool {
		all := true
		for _, c := range tails {
			if !wxLanded(h, c) {
				all = false
				continue
			}
			if down[c] {
				continue
			}
			down[c] = true
			for _, o := range tails {
				if w, ok := h.Aircraft(o); ok && o != c && !w.OnGround && w.State == "approaching" {
					nm := calc.HaversineNM(w.Position.Lat, w.Position.Lon, thr.Lat, thr.Lon)
					if b, ok := behind[c]; !ok || nm < b {
						behind[c] = nm
					}
				}
			}
		}
		return all
	}) {
		t.Fatal("not all landed in 45 minutes")
	}
	t.Logf("next out as each landed: %v", behind)
	for c, nm := range behind {
		if nm < traffic.MinRadarSeparationNM {
			t.Errorf("%.1f NM out behind %s as it landed", nm, c)
		}
	}
	for _, c := range tails {
		if !strings.Contains(log.String(), fmt.Sprintf("%-6s gusts 10/30 kt: approach speed +10 kt", c)) {
			t.Errorf("%s: no gust additive", c)
		}
		if ga := shearHeard(h, c, traffic.IntentPilotGoAround, traffic.IntentGoAround); len(ga) > 0 {
			t.Errorf("%s went around: %v", c, ga[0].Text)
		}
	}
	checkClean(t, h, log, tails, jumps)
}

// TestWeatherGustsMixedTrail: the gusts go up and down through the stream
// (240/10 gusting 14, then 30, 14, 30), so the arrivals fly +2, +10, +2,
// +10 kt (WxGustAdd), each faster one closing on a slower one ahead. The
// sequencer plans each at the speed it flies (FinalKts with its additive):
// as each lands the next is out by its planned minimum or more, none goes
// around, no conflict watch, no jump.
func TestWeatherGustsMixedTrail(t *testing.T) {
	h, log := startWx(t, 11, 9999)
	wx := nav.StaticWeather(240, 10, 9999, 12, 8, 1013)
	wx.GustKts = 14
	h.World.SetWeather(&wx)
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxScripted}); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Second)
	jumps := len(h.Sim.Jumps())
	tails := []string{"WGM1", "WGM2", "WGM3", "WGM4"}
	stars := []string{"LOMK8S", "VLM5S", "APRA2S", "LOMK8S"}
	adds := []int{2, 10, 2, 10}
	gusts := []float64{14, 30, 14, 30}
	for i, c := range tails {
		if wx.GustKts != gusts[i] {
			wx.GustKts = gusts[i]
			h.World.SetWeather(&wx)
		}
		spawnOnSTAR(t, h, c, "A320", stars[i])
		h.Advance(90 * time.Second)
	}
	_, end24, _ := h.Layout.RunwayEnd("24")
	thr := end24.LandingThreshold()
	type gap struct {
		next string
		nm   float64
	}
	down := map[string]bool{}
	behind := map[string]gap{}
	// Each one's place behind its leader as last sequenced: its minimum
	// at the threshold (MinimumNM: the spacing without the compression
	// buffer a faster follower closes).
	type place struct {
		leader       string
		min, spacing float64
	}
	seq := map[string]place{}
	if !h.Until(45*time.Minute, func() bool {
		all := true
		for _, c := range tails {
			if v, ok := h.Aircraft(c); ok && !v.OnGround && v.Sequence != nil && v.Sequence.Leader != "" {
				seq[c] = place{v.Sequence.Leader, v.Sequence.MinimumNM, v.Sequence.SpacingNM}
			}
			if !wxLanded(h, c) {
				all = false
				continue
			}
			if down[c] {
				continue
			}
			down[c] = true
			for _, o := range tails {
				if w, ok := h.Aircraft(o); ok && o != c && !w.OnGround && w.State == "approaching" {
					nm := calc.HaversineNM(w.Position.Lat, w.Position.Lon, thr.Lat, thr.Lon)
					if b, ok := behind[c]; !ok || nm < b.nm {
						behind[c] = gap{o, nm}
					}
				}
			}
		}
		return all
	}) {
		t.Fatal("not all landed in 45 minutes")
	}
	addOf := map[string]int{}
	for i, c := range tails {
		addOf[c] = adds[i]
	}
	checked := 0
	for c, g := range behind {
		p := seq[g.next]
		t.Logf("%s landed, %s %.2f NM out (sequenced behind %s, minimum %.1f, spacing %.2f)", c, g.next, g.nm, p.leader, p.min, p.spacing)
		if p.leader != c || p.min == 0 {
			continue // not in trail behind it
		}
		checked++
		if g.nm < p.min-wxTrailSlackNM {
			t.Errorf("%s %.2f NM out as %s landed, its minimum %.1f", g.next, g.nm, c, p.min)
		}
		// Faster than its leader by the gusts: spaced with the buffer it
		// closes by the threshold (CompressionNMPer30Kts per 30 kt), so the
		// sequencer saw the speed it flies.
		if d := float64(addOf[g.next] - addOf[c]); d >= 3 {
			if want := p.min + d/30*traffic.CompressionNMPer30Kts; p.spacing < want-0.05 {
				t.Errorf("%s +%.0f kt faster than %s: spaced %.2f NM, want %.2f with its compression buffer", g.next, d, c, p.spacing, want)
			}
		}
	}
	if checked < 2 {
		t.Errorf("%d pairs in trail checked, want 2 or more: %v", checked, behind)
	}
	for i, c := range tails {
		if !strings.Contains(log.String(), fmt.Sprintf("%-6s gusts %.0f/%.0f kt: approach speed +%d kt", c, 10.0, gusts[i], adds[i])) {
			t.Errorf("%s: no +%d kt", c, adds[i])
		}
		if ga := shearHeard(h, c, traffic.IntentPilotGoAround, traffic.IntentGoAround); len(ga) > 0 {
			t.Errorf("%s went around: %v", c, ga[0].Text)
		}
	}
	checkClean(t, h, log, tails, jumps)
}

// wxTrailSlackNM: a trail measured at the leader's touchdown may be this
// short of its planned minimum (the minimum is planned at the threshold,
// measured here a sample late).
const wxTrailSlackNM = 0.1
