package worldtest

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// startWx starts LKPR on the manual clock with seed (0: WORLDTEST_SEED or
// new), runway 24, the wind 240° 10 kt and visibility vis, the log kept.
func startWx(t *testing.T, seed uint64, vis float64) (*Harness, *lockedBuf) {
	t.Helper()
	return startWxIn(t, seed, vis, "")
}

// startWxIn is startWx on the data in dir ("": dataDir).
func startWxIn(t *testing.T, seed uint64, vis float64, dir string) (*Harness, *lockedBuf) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the World")
	}
	log := &lockedBuf{}
	if dir == "" {
		dir = dataDir(t)
	}
	o := Options{DataDir: dir, ICAO: "LKPR", Manual: true, FrameRate: 10, Seed: seed}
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
	wx := nav.StaticWeather(240, 10, vis, 12, 8, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway("LKPR", "24")
	h.Advance(2 * time.Second)
	return h, log
}

// saidIntents counts cs's transmissions by intent (cs "" all).
func saidIntents(h *Harness, cs string) map[traffic.Intent]int {
	n := map[traffic.Intent]int{}
	for _, tx := range h.Heard() {
		if cs == "" || tx.Callsign == cs {
			n[tx.Intent]++
		}
	}
	return n
}

// TestWeatherCellOnSTAR: a storm cell on a STAR to LKPR 24 about 30 NM out
// (weather operations, scripted): the arrival on it asks to deviate, is
// approved, flies round and, clear of weather, rejoins: each said once; no
// track comes within the cell's radius and margin; the landings keep their
// spacing; nothing holds, jumps or sets off the conflict watch. Three seeds.
func TestWeatherCellOnSTAR(t *testing.T) {
	for _, seed := range []uint64{11, 22, 33} {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) { weatherCellOnSTAR(t, seed) })
	}
}

func weatherCellOnSTAR(t *testing.T, seed uint64) {
	h, log := startWx(t, seed, 9999)
	field := airport.LatLon{Lat: h.Layout.Latitude, Lon: h.Layout.Longitude}
	_, end24, ok := h.Layout.RunwayEnd("24")
	if !ok {
		t.Fatal("no runway 24")
	}
	thr := end24.LandingThreshold()
	spawn := func(tail, star string) world.ControlView {
		t.Helper()
		if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", ICAO: "LKPR", Tail: tail, Runway: "24", Stand: -1,
			Model: "A320", InjectApproach: true, Procedure: true, ProcName: star}); err != nil {
			t.Fatal(err)
		}
		var v world.ControlView
		if !h.Until(time.Minute, func() bool {
			var ok bool
			v, ok = h.Aircraft(tail)
			return ok && v.Position.Lat != 0 && len(v.AirFixes) > 0
		}) {
			t.Fatalf("%s not on %s", tail, star)
		}
		return v
	}
	// WX1 on LOMK8S from LOMKI (41 NM out): the cell on its leg PR511 →
	// PR512, 30 NM from the field.
	first := spawn("WX1", "LOMK8S")
	var a, b airport.LatLon
	for _, f := range first.AirFixes {
		switch f.Ident {
		case "PR511":
			a = f.LatLon
		case "PR512":
			b = f.LatLon
		}
	}
	if a.Lat == 0 || b.Lat == 0 {
		t.Fatalf("WX1's fixes %v: no PR511, PR512", first.AirFixes)
	}
	var center airport.LatLon
	for f := 0.0; f <= 1; f += 0.005 {
		p := airport.LatLon{Lat: a.Lat + (b.Lat-a.Lat)*f, Lon: a.Lon + (b.Lon-a.Lon)*f}
		if calc.HaversineNM(p.Lat, p.Lon, field.Lat, field.Lon) <= 30 {
			center = p
			break
		}
	}
	const radius = 3.0
	clearNM := radius + traffic.WxTerminalMarginNM // within 40 NM of the field
	t.Logf("the cell at %.4f,%.4f, %.1f NM out, %.1f NM ahead of WX1", center.Lat, center.Lon,
		calc.HaversineNM(center.Lat, center.Lon, field.Lat, field.Lon), calc.HaversineNM(center.Lat, center.Lon, first.Position.Lat, first.Position.Lon))
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxScripted, Cells: []traffic.WxCell{{ID: "CB1", Center: center, RadiusNM: radius, TopFt: 38000, Intensity: 3}}}); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	// Two more behind, on other STARs to 24.
	h.Advance(90 * time.Second)
	spawn("WX2", "VLM5S")
	h.Advance(90 * time.Second)
	spawn("WX3", "APRA2S")
	tails := []string{"WX1", "WX2", "WX3"}
	closest := map[string]float64{}
	landedAt := map[string]time.Time{}
	var gaps []string
	for range 60 * 6 {
		h.Advance(10 * time.Second)
		down := 0
		for _, c := range tails {
			v, ok := h.Aircraft(c)
			if !ok {
				if _, was := landedAt[c]; was {
					down++
				}
				continue
			}
			if v.Position.Lat != 0 && !v.OnGround {
				d := calc.HaversineNM(v.Position.Lat, v.Position.Lon, center.Lat, center.Lon)
				if old, seen := closest[c]; !seen || d < old {
					closest[c] = d
				}
			}
			if _, was := landedAt[c]; !was && v.OnGround && v.State != "approaching" {
				landedAt[c] = h.Clock.Now()
				// The next one in: at least the reduced spacing from the
				// threshold as this one lands.
				for _, o := range tails {
					if w, ok := h.Aircraft(o); ok && o != c && !w.OnGround && w.State == "approaching" && w.Runway == v.Runway {
						if nm := calc.HaversineNM(w.Position.Lat, w.Position.Lon, thr.Lat, thr.Lon); nm < traffic.ReducedRadarSeparationNM-0.2 {
							gaps = append(gaps, fmt.Sprintf("%s %.1f NM out as %s landed", o, nm, c))
						}
					}
				}
			}
			if _, was := landedAt[c]; was {
				down++
			}
		}
		if down == len(tails) {
			break
		}
	}
	for _, c := range tails {
		if _, ok := landedAt[c]; !ok {
			v, _ := h.Aircraft(c)
			t.Errorf("%s never landed: %s", c, v.State)
		}
		if d, ok := closest[c]; ok && d < clearNM {
			t.Errorf("%s came %.1f NM from the cell's centre, want ≥ %.1f", c, d, clearNM)
		}
	}
	if len(gaps) > 0 {
		t.Errorf("landing gaps: %s", strings.Join(gaps, "; "))
	}
	deviated := 0
	for _, c := range tails {
		n := saidIntents(h, c)
		if n[traffic.IntentRequestDeviation] == 0 {
			continue
		}
		deviated++
		direct := 0
		for _, tx := range h.Heard() {
			if tx.Callsign == c && (tx.Intent == traffic.IntentDeviation && tx.Params[traffic.ParamFix] != "" || tx.Intent == traffic.IntentWeatherDirect) {
				direct++
			}
		}
		if n[traffic.IntentRequestDeviation] != 1 || n[traffic.IntentDeviation] != 1 || n[traffic.IntentClearOfWeather] != 1 || direct != 1 {
			t.Errorf("%s: asked %d, answered %d, clear %d, direct %d: want once each", c, n[traffic.IntentRequestDeviation], n[traffic.IntentDeviation], n[traffic.IntentClearOfWeather], direct)
		}
		for _, tx := range h.Heard() {
			if tx.Callsign == c && strings.Contains(tx.Text, "weather") {
				t.Logf("%s %s", tx.At.Format("15:04:05"), tx.Text)
			}
		}
	}
	if deviated == 0 {
		t.Errorf("no crew deviated round the cell on %s's STAR; closest %v", first.Tail, closest)
	}
	if n := saidIntents(h, ""); n[traffic.IntentHold] > 0 {
		t.Errorf("%d holds", n[traffic.IntentHold])
	}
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

// TestWeatherLVP: with weather operations from the simulator's weather,
// visibility 900 m prepares the low visibility procedures (CAAP 44 §8.4:
// not announced); 300 m puts them in force, said once on tower and
// approach, on the ATIS with a new letter, the spacing on final 6 NM and a
// departure taxied to an ILS holding point; an RVR hovering about 600 m
// changes nothing; 2000 m cancels them after the hold, said once; no
// flapping.
func TestWeatherLVP(t *testing.T) {
	h, log := startWx(t, 0, 3000)
	setVis := func(m float64) {
		wx := nav.StaticWeather(240, 10, m, 12, 8, 1013)
		h.World.SetWeather(&wx)
	}
	if err := h.World.SetWeatherOps(&world.WeatherOps{Mode: traffic.WxFromSim}); err != nil {
		t.Fatal(err)
	}
	no := false
	if err := h.World.SetSchedule(world.ScheduleSettings{Enabled: true, Airports: []string{"LKPR"}, Density: 3, MaxAircraft: 6, VFR: &no}); err != nil {
		t.Fatal(err)
	}
	// Tower says it too where the field has one (offline data with no
	// frequencies is an uncontrolled field: its tower calls self-announced).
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
	h.Advance(time.Minute)
	if p := phase(); p != traffic.LVPNone {
		t.Fatalf("3000 m: %s", p)
	}
	setVis(900)
	if !h.Until(2*time.Minute, func() bool { return phase() == traffic.LVPPreparing }) {
		t.Fatalf("900 m: %s, want preparing", phase())
	}
	if n := lvpSaid("on"); len(n) > 0 {
		t.Errorf("preparation announced: %v", n)
	}
	letter := func() string {
		s, _ := h.World.ATISText("LKPR")
		return s
	}
	before := letter()
	setVis(300)
	if !h.Until(2*time.Minute, func() bool { return phase() == traffic.LVPInForce }) {
		t.Fatalf("300 m: %s, want in force", phase())
	}
	h.Advance(30 * time.Second)
	if n := lvpSaid("on"); n[traffic.PosTower] != towers || n[traffic.PosApproach] != 1 {
		t.Errorf("in force said %v, want once on approach and %d on tower", n, towers)
	}
	if a := letter(); a == before || !strings.Contains(a, "low visibility procedures in operation") || !strings.Contains(a, "RVR runway") {
		t.Errorf("ATIS %q (before %q)", a, before)
	}
	// A departure taxied out now: to an ILS holding point where 24 has one.
	g, err := airport.BuildGraph(h.Layout)
	if err != nil {
		t.Fatal(err)
	}
	ils := false
	for _, n := range g.Nodes {
		if n.Kind == airport.NodeHoldShort && n.HoldShort != nil && n.HoldShort.ILS && n.HoldShort.Name == "06/24" {
			ils = true
		}
	}
	// A stand assigned (-1): the schedule may hold any one stand.
	if _, err := h.World.Do(http.MethodPost, "/api/control", map[string]any{"kind": "departure", "icao": "LKPR", "tail": "LVP1", "runway": "24", "stand": -1, "model": "A320"}); err != nil {
		t.Fatal(err)
	}
	var dep world.ControlView
	cleared := map[string]bool{}
	if !h.Until(20*time.Minute, func() bool {
		v, ok := h.Aircraft("LVP1")
		if !ok {
			return false
		}
		dep = v
		if v.State == traffic.TaxiTaxiing.String() && len(v.Nodes) > 0 {
			return true
		}
		for _, a := range []string{"clearance", "pushstart", "pushback", "startup", "taxi"} {
			if slices.Contains(v.Actions, a) && !cleared[a] {
				cleared[a] = true
				h.World.Clear(v.ID, a)
				break
			}
		}
		return false
	}) {
		t.Fatalf("LVP1 never taxiing: %s %v", dep.State, dep.Actions)
	}
	if last := g.Nodes[dep.Nodes[len(dep.Nodes)-1]]; ils && (last.HoldShort == nil || !last.HoldShort.ILS) {
		t.Errorf("LVP1 taxies to node %d %+v, not an ILS holding point", last.ID, last.HoldShort)
	} else if !ils {
		t.Log("runway 06/24 has no ILS holding point in the data")
	}
	// The spacing on final: 6 NM behind a leader.
	h.Advance(5 * time.Minute)
	for _, v := range h.World.Snapshot().Aircraft {
		if v.Kind == "arrival" && v.Sequence != nil && v.Sequence.Leader != "" && v.Sequence.SpacingNM < traffic.LVPSpacingNM {
			t.Errorf("%s spaced %.1f NM behind %s in LVP", v.Tail, v.Sequence.SpacingNM, v.Sequence.Leader)
		}
	}
	// Hovering about 600 m: nothing more said.
	for _, m := range []float64{650, 580, 700, 590, 750} {
		setVis(m)
		h.Advance(time.Minute)
	}
	setVis(2000)
	h.Advance(5 * time.Minute)
	if phase() != traffic.LVPInForce {
		t.Errorf("cancelled 5 min into better weather: %s", phase())
	}
	if !h.Until(10*time.Minute, func() bool { return phase() == traffic.LVPNone }) {
		t.Fatalf("2000 m: %s, want none", phase())
	}
	h.Advance(30 * time.Second)
	if n := lvpSaid("off"); n[traffic.PosTower] != towers || n[traffic.PosApproach] != 1 {
		t.Errorf("cancelled said %v, want once on approach and %d on tower", n, towers)
	}
	if n := lvpSaid("on"); n[traffic.PosTower] != towers || n[traffic.PosApproach] != 1 {
		t.Errorf("in force said %v in all, want once on approach and %d on tower", n, towers)
	}
	if a := letter(); strings.Contains(a, "low visibility procedures") {
		t.Errorf("ATIS still says LVP: %q", a)
	}
	var lines []string
	for _, l := range strings.Split(log.String(), "\n") {
		if strings.Contains(l, "weather ops LKPR: LVP ") && strings.Contains(l, "→") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 3 {
		t.Errorf("LVP changes logged:\n%s\nwant 3 (preparing, in force, none)", strings.Join(lines, "\n"))
	}
}
