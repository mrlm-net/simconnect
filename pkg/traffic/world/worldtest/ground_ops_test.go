package worldtest

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// startGround starts icao on the manual clock with seed, runway end the
// runway in use, the wind windFrom° 6 kt, the log kept.
func startGround(t *testing.T, icao, runway string, windFrom float64, seed uint64) (*Harness, *lockedBuf) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the World")
	}
	d := dataDir(t)
	if icao == "LKPR" {
		d = withATC(t)
	}
	if _, err := os.Stat(filepath.Join(d, icao, "layout.json")); err != nil {
		t.Skipf("no %s data", icao)
	}
	log := &lockedBuf{}
	o := Options{DataDir: d, ICAO: icao, Manual: true, FrameRate: 10, Seed: seed}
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
	// The ground disruptions need a tower: none in this data (no
	// frequencies), nothing to test.
	if !h.Layout.Controlled() {
		t.Skipf("%s has no tower in this data: no ground disruptions", icao)
	}
	wx := nav.StaticWeather(windFrom, 6, 9999, 12, 8, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway(icao, runway)
	h.Advance(2 * time.Second)
	return h, log
}

// spawnDepartureAt spawns departure tail (an A320) from runway at icao.
func spawnDepartureAt(t *testing.T, h *Harness, icao, tail, runway string) {
	t.Helper()
	if _, err := h.World.Do(http.MethodPost, "/api/control", map[string]any{"kind": "departure", "icao": icao, "tail": tail, "runway": runway, "stand": -1, "model": "A320"}); err != nil {
		t.Fatal(err)
	}
}

// groundIntents are the ground disruptions' calls.
var groundIntents = []traffic.Intent{traffic.IntentInspectionRequest, traffic.IntentInspectionEnter, traffic.IntentDebrisFound,
	traffic.IntentRunwayVacatedVehicle, traffic.IntentDebrisReport, traffic.IntentBirdReport, traffic.IntentBirdCaution, traffic.IntentVehicleAck}

// groundHeard is what was heard of the ground disruptions and of cs's
// take-off clearances, stops and cancellations (cs "" none), in order.
func groundHeard(h *Harness, cs ...string) []traffic.Transmission {
	var out []traffic.Transmission
	for _, tx := range h.Heard() {
		switch {
		case slices.Contains(groundIntents, tx.Intent),
			tx.Intent == traffic.IntentReadback && tx.Params[traffic.ParamIntent] == string(traffic.IntentInspectionEnter),
			slices.Contains(cs, tx.Callsign) && !tx.Pilot && (tx.Intent == traffic.IntentTakeoff || tx.Intent == traffic.IntentStop || tx.Intent == traffic.IntentCancelTakeoff || tx.Intent == traffic.IntentLanding):
			out = append(out, tx)
		}
	}
	return out
}

func texts(txs []traffic.Transmission) []string {
	var out []string
	for _, tx := range txs {
		out = append(out, tx.Text)
	}
	return out
}

// indexOf is the first of txs with text containing sub, from from on; -1
// none.
func indexOf(txs []traffic.Transmission, from int, sub string) int {
	for i := max(from, 0); i < len(txs); i++ {
		if strings.Contains(txs[i].Text, sub) {
			return i
		}
	}
	return -1
}

// indexOfIntent is the first of txs to cs (ATC's) of intent in, from from
// on; -1 none.
func indexOfIntent(txs []traffic.Transmission, from int, cs string, in traffic.Intent) int {
	for i := max(from, 0); i < len(txs); i++ {
		if txs[i].Callsign == cs && !txs[i].Pilot && txs[i].Intent == in {
			return i
		}
	}
	return -1
}

// rollTo waits for cs on its take-off roll at fromKts to toKts.
func rollTo(t *testing.T, h *Harness, cs string, fromKts, toKts float64, within time.Duration) world.ControlView {
	t.Helper()
	var v world.ControlView
	if !h.Until(within, func() bool {
		var ok bool
		v, ok = h.Aircraft(cs)
		return ok && v.State == traffic.TaxiDeparting.String() && v.OnGround && v.GroundSpeed >= fromKts && v.GroundSpeed <= toKts
	}) {
		v, _ := h.Aircraft(cs)
		t.Fatalf("%s not rolling at %.0f–%.0f kt in %s: %s %.0f kt", cs, fromKts, toKts, within, v.State, v.GroundSpeed)
	}
	return v
}

// airborne reports cs off the ground on its departure (or gone).
func airborne(h *Harness, cs string) bool {
	v, ok := h.Aircraft(cs)
	return !ok || !v.OnGround && v.State == traffic.TaxiDeparting.String() || v.State == traffic.TaxiComplete.String()
}

// TestGroundInspectionAfterReject: at LKPR on each runway, ground
// disruptions on, a departure rejects its take-off on the roll: the runway
// is held, once it is free the inspection vehicle asks to enter and is let
// on in CAP 413 §4.133's words, reports vacated after the inspection
// (§4.134), and only then is the next departure cleared for take-off (CAP
// 493 S2 Ch1 §30.2). The rejected one is the user's from the abort on
// (World.Clear). No jump, no conflict watch.
func TestGroundInspectionAfterReject(t *testing.T) {
	for _, c := range []struct{ runway string }{{"24"}, {"06"}} {
		t.Run(c.runway, func(t *testing.T) {
			wind := 240.0
			if c.runway == "06" {
				wind = 60
			}
			h, log := startGround(t, "LKPR", c.runway, wind, 11)
			zero := 0.0
			if err := h.World.SetGroundOps(&world.GroundOps{Mode: traffic.GroundScripted, InspectionMin: 2, DebrisShare: &zero}); err != nil {
				t.Fatal(err)
			}
			jumps := len(h.Sim.Jumps())
			tails := []string{"GRJ1", "GRJ2"}
			spawnDepartureAt(t, h, "LKPR", tails[0], c.runway)
			h.Advance(60 * time.Second)
			spawnDepartureAt(t, h, "LKPR", tails[1], c.runway)
			v := rollTo(t, h, tails[0], 30, 70, 30*time.Minute)
			if err := h.World.Clear(v.ID, "abort"); err != nil {
				t.Fatalf("abort at %.0f kt: %v", v.GroundSpeed, err)
			}
			h.Advance(5 * time.Second)
			if n := h.World.GroundOpsNow().Inspections; len(n) != 1 || n[0].Runway != "06/24" || !strings.HasPrefix(n[0].Reason, "rejected take-off GRJ1") {
				t.Fatalf("inspections %+v", n)
			}
			if held := h.World.ClosedRunways("LKPR"); len(held) != 0 {
				t.Errorf("closed %v: an inspection holds, it does not close", held)
			}
			if !h.Until(45*time.Minute, func() bool { return airborne(h, tails[1]) }) {
				t.Fatalf("%s not airborne in 45 minutes: %q", tails[1], texts(groundHeard(h, tails...)))
			}
			said := groundHeard(h, tails...)
			rej := indexOfIntent(said, 0, tails[0], traffic.IntentStop)
			req := indexOf(said, rej, "Checker 1, ")
			if rej < 0 || req < 0 || said[req].Intent != traffic.IntentInspectionRequest || !strings.HasSuffix(said[req].Text, "request enter runway "+c.runway+" for surface inspection") {
				t.Fatalf("no reject and request: %q", texts(said))
			}
			enter := indexOf(said, req+1, "enter runway "+c.runway+", report vacated")
			rb := indexOf(said, enter+1, "enter runway "+c.runway+", wilco, Checker 1")
			vac := indexOf(said, rb+1, "Checker 1, runway "+c.runway+" vacated")
			if enter < 0 || rb < 0 || vac < 0 || vac+1 >= len(said) || said[vac+1].Text != "Checker 1" {
				t.Fatalf("the inspection's calls out of order: %q", texts(said))
			}
			for _, tx := range said[rej:vac] {
				if tx.Intent == traffic.IntentTakeoff {
					t.Errorf("%s cleared for take-off before the runway was inspected: %q", tx.Callsign, texts(said))
				}
			}
			if indexOfIntent(said, vac, tails[1], traffic.IntentTakeoff) < 0 {
				t.Errorf("%s not cleared after the inspection: %q", tails[1], texts(said))
			}
			if n := h.World.GroundOpsNow(); len(n.Inspections) != 0 || len(n.Recent) != 1 || n.Recent[0].Phase != "vacated" {
				t.Errorf("after: %+v", n)
			}
			checkClean(t, h, log, tails, jumps)
		})
	}
}

// TestGroundDebrisStops: at EDDF, debris reported on the runway while a
// departure rolls below 80 kt: it is told to stop (CAP 413 §4.40; CAP 493
// S2 Ch1 §16.4), the runway held and inspected, the debris found and
// removed ("debris on runway"), vacated; then the departure goes. At LKPR
// one rolling faster than 80 kt goes on, not stopped, the inspection
// after it. No jump, no conflict watch.
func TestGroundDebrisStops(t *testing.T) {
	for _, c := range []struct {
		icao, runway string
		wind         float64
		from, to     float64
		stops        bool
	}{{"EDDF", "25C", 250, 30, 70, true}, {"LKPR", "24", 240, 95, 130, false}} {
		t.Run(c.icao, func(t *testing.T) {
			h, log := startGround(t, c.icao, c.runway, c.wind, 22)
			if err := h.World.SetGroundOps(&world.GroundOps{Mode: traffic.GroundScripted, InspectionMin: 2, DebrisExtraMin: 1}); err != nil {
				t.Fatal(err)
			}
			jumps := len(h.Sim.Jumps())
			tails := []string{"GDB1"}
			spawnDepartureAt(t, h, c.icao, tails[0], c.runway)
			rollTo(t, h, tails[0], c.from, c.to, 30*time.Minute)
			if err := h.World.ReportGround(traffic.GroundEvent{Kind: traffic.GroundDebris, ICAO: c.icao}); err != nil {
				t.Fatal(err)
			}
			if !h.Until(40*time.Minute, func() bool {
				return airborne(h, tails[0]) && len(h.World.GroundOpsNow().Inspections) == 0 && len(h.World.GroundOpsNow().Recent) > 0
			}) {
				t.Fatalf("not airborne and inspected in 40 minutes: %q", texts(groundHeard(h, tails...)))
			}
			said := groundHeard(h, tails...)
			stop := indexOfIntent(said, 0, tails[0], traffic.IntentStop)
			if c.stops != (stop >= 0) {
				t.Fatalf("stopped %v, want %v: %q", stop >= 0, c.stops, texts(said))
			}
			rep := indexOf(said, 0, "Ops 1, debris on runway "+c.runway)
			found := indexOf(said, rep, "Checker 1, debris on runway "+c.runway+", removing")
			vac := indexOf(said, found, "Checker 1, runway "+c.runway+" vacated")
			if rep < 0 || found < 0 || vac < 0 {
				t.Fatalf("the debris calls out of order: %q", texts(said))
			}
			if c.stops && indexOfIntent(said, vac, tails[0], traffic.IntentTakeoff) < 0 {
				t.Errorf("not cleared again after the inspection: %q", texts(said))
			}
			if r := h.World.GroundOpsNow().Recent; len(r) != 1 || !r[0].DebrisFound {
				t.Errorf("recent %+v", r)
			}
			checkClean(t, h, log, tails, jumps)
		})
	}
}

// TestGroundBirds: at LKPR a flock reported north of 24 (CAP 413 §4.140):
// the runway held for the dispersal (standard: a minute), no take-off
// clearance meanwhile; each departure and arrival afterwards cautioned
// once, before its take-off or landing clearance (CAP 413 §4.69; CAP 493
// S2 Ch1, essential aerodrome information item (8)). No jump, no conflict
// watch.
func TestGroundBirds(t *testing.T) {
	h, log := startGround(t, "LKPR", "24", 240, 33)
	if err := h.World.SetGroundOps(&world.GroundOps{Mode: traffic.GroundScripted}); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	deps, arrs := []string{"GBD1", "GBD2"}, []string{"GBA1"}
	spawnDepartureAt(t, h, "LKPR", deps[0], "24")
	spawnOnSTAR(t, h, arrs[0], "A320", "LOMK8S")
	h.Advance(60 * time.Second)
	if err := h.World.ReportGround(traffic.GroundEvent{Kind: traffic.GroundBirds, ICAO: "LKPR", Side: "north"}); err != nil {
		t.Fatal(err)
	}
	h.Advance(3 * time.Second)
	b := h.World.GroundOpsNow().Birds
	if len(b) != 1 || b[0].DispersalUntil.Sub(b[0].Since) != time.Minute {
		t.Fatalf("birds %+v", b)
	}
	dispersalEnd := b[0].DispersalUntil
	spawnDepartureAt(t, h, "LKPR", deps[1], "24")
	tails := append(slices.Clone(deps), arrs...)
	if !h.Until(45*time.Minute, func() bool {
		return airborne(h, deps[0]) && airborne(h, deps[1]) && wxLanded(h, arrs[0])
	}) {
		t.Fatalf("not all gone in 45 minutes: %q", texts(groundHeard(h, tails...)))
	}
	said := groundHeard(h, tails...)
	if indexOf(said, 0, "Ops 1, large flock of birds on grass north of runway 24") < 0 {
		t.Errorf("no report: %q", texts(said))
	}
	for _, tx := range said {
		if (tx.Intent == traffic.IntentTakeoff || tx.Intent == traffic.IntentLanding) && tx.At.After(b[0].Since) && tx.At.Before(dispersalEnd) {
			t.Errorf("%s cleared during the dispersal: %q", tx.Callsign, tx.Text)
		}
	}
	for _, cs := range tails {
		var mine []traffic.Transmission
		for _, tx := range said {
			if tx.Callsign == cs {
				mine = append(mine, tx)
			}
		}
		warn := 0
		for i, tx := range mine {
			if tx.Intent != traffic.IntentBirdCaution {
				continue
			}
			warn++
			if !strings.HasSuffix(tx.Text, ", caution large flock of birds north of runway 24") {
				t.Errorf("%s: %q", cs, tx.Text)
			}
			if i+1 >= len(mine) || mine[i+1].Intent != traffic.IntentTakeoff && mine[i+1].Intent != traffic.IntentLanding {
				t.Errorf("%s: the caution not before its clearance: %q", cs, texts(mine))
			}
		}
		if warn != 1 {
			t.Errorf("%s cautioned %d times: %q", cs, warn, texts(mine))
		}
	}
	checkClean(t, h, log, tails, jumps)
}

// TestGroundOffNothing: without ground disruptions (nil, or mode off with
// events set) a rejected take-off at LKPR is not inspected: no vehicle on
// the radio, no runway held, nothing pending; the next departure goes as
// before.
func TestGroundOffNothing(t *testing.T) {
	h, log := startGround(t, "LKPR", "24", 240, 11)
	if err := h.World.SetGroundOps(&world.GroundOps{Mode: traffic.GroundOff, Events: []traffic.GroundEvent{{Kind: traffic.GroundBirds, ICAO: "LKPR"}}}); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	tails := []string{"GOF1", "GOF2"}
	spawnDepartureAt(t, h, "LKPR", tails[0], "24")
	h.Advance(60 * time.Second)
	spawnDepartureAt(t, h, "LKPR", tails[1], "24")
	v := rollTo(t, h, tails[0], 30, 70, 30*time.Minute)
	if err := h.World.Clear(v.ID, "abort"); err != nil {
		t.Fatalf("abort: %v", err)
	}
	h.Advance(5 * time.Second)
	if n := h.World.GroundOpsNow(); n.Mode != traffic.GroundOff || len(n.Inspections) != 0 || len(n.Pending) != 0 || len(n.Birds) != 0 {
		t.Fatalf("off: %+v", n)
	}
	if !h.Until(45*time.Minute, func() bool { return airborne(h, tails[1]) }) {
		t.Fatalf("%s not airborne in 45 minutes", tails[1])
	}
	for _, tx := range h.Heard() {
		if slices.Contains(groundIntents, tx.Intent) || strings.HasPrefix(tx.Callsign, "Checker") {
			t.Errorf("heard with none set: %q", tx.Text)
		}
	}
	if strings.Contains(log.String(), "ground ops LKPR") {
		t.Error("ground ops logged with none set")
	}
	checkClean(t, h, log, tails, jumps)
}

// TestGroundRandom: mode random at LKPR, birds at 12 an hour (set over the
// level's) and no debris: the generated flocks come as planned, the same
// for the same seed, each reported and its dispersal held and ended.
func TestGroundRandom(t *testing.T) {
	plan := func() ([]world.GroundPendingView, *Harness, *lockedBuf) {
		h, log := startGround(t, "LKPR", "24", 240, 44)
		spawnDepartureAt(t, h, "LKPR", "GRN1", "24") // traffic of ours there
		birds, debris := 12.0, 0.0
		if err := h.World.SetGroundOps(&world.GroundOps{Mode: traffic.GroundRandom, Seed: 5, BirdsPerHour: &birds, DebrisPerHour: &debris, ReturnsPerHour: &debris}); err != nil {
			t.Fatal(err)
		}
		h.Advance(2 * time.Second)
		return h.World.GroundOpsNow().Pending, h, log
	}
	a, _, _ := plan()
	b, h, log := plan()
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("planned %d and %d", len(a), len(b))
	}
	for i := range a {
		if a[i].Kind != traffic.GroundBirds || a[i].AtMin != b[i].AtMin {
			t.Errorf("%d: %+v and %+v", i, a[i], b[i])
		}
	}
	first := a[0].At
	h.Advance(first.Sub(h.Clock.Now()) + 5*time.Second)
	if !strings.Contains(log.String(), "ground ops LKPR: large flock of birds") || !strings.Contains(log.String(), "(random)") {
		t.Errorf("no generated flock by %s", first)
	}
	h.Advance(2 * time.Minute)
	if !strings.Contains(log.String(), "bird dispersal over, runway 06/24 no longer held") {
		t.Error("the dispersal not ended")
	}
}
