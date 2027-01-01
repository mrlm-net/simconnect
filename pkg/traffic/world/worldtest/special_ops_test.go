package worldtest

import (
	"encoding/json"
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

// specialTol: a landing or take-off this near a VIP's window's edge is
// still kept clear of it (the sequencer plans by predicted times; the
// touchdown comes within this of them).
const specialTol = 45 * time.Second

// startSpecial starts LKPR (its ATC frequencies in: withATC) on the manual
// clock with seed, runway end rwy in use, the wind from wind at 8 kt, the
// special flights ops set, the log kept.
func startSpecial(t *testing.T, rwy string, wind float64, seed uint64, ops *world.SpecialOps) (*Harness, *lockedBuf) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the World")
	}
	log := &lockedBuf{}
	o := Options{DataDir: withATC(t), ICAO: "LKPR", Manual: true, FrameRate: 10, Seed: seed}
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
	wx := nav.StaticWeather(wind, 8, 9999, 12, 8, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway("LKPR", rwy)
	if err := h.World.SetSpecialOps(ops); err != nil {
		t.Fatal(err)
	}
	h.Advance(40 * time.Second) // the airport worked out
	return h, log
}

// starFor is LKPR's STAR from fix (LOMK, VLM, APRA, GOLO) to runway end
// rwy (24 or 06).
func starFor(fix, rwy string) string {
	m := map[string][2]string{"LOMK": {"LOMK8S", "LOMK8T"}, "VLM": {"VLM5S", "VLM6T"}, "APRA": {"APRA2S", "APRA2T"}, "GOLO": {"GOLO4S", "GOLO4T"}}[fix]
	if rwy == "06" {
		return m[1]
	}
	return m[0]
}

// spawnSTAR spawns arrival tail (model) on star to LKPR rwy, tried again
// every 20 s while its spawn point is in use.
func spawnSTAR(t *testing.T, h *Harness, tail, model, rwy, star string) {
	t.Helper()
	var err error
	for range 8 {
		if _, err = h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", ICAO: "LKPR", Tail: tail, Runway: rwy, Stand: -1,
			Model: model, InjectApproach: true, Procedure: true, ProcName: star}); err == nil {
			return
		}
		h.Advance(20 * time.Second)
	}
	t.Fatalf("%s on %s: %v", tail, star, err)
}

// moves are the touchdowns and take-off rolls seen, by call sign.
type moves struct{ touch, roll map[string]time.Time }

// watch lets time go by a second at a time, up to max, noting touchdowns
// (rollout) and take-off rolls (departing), each step calling each (nil
// none), until done holds.
func watch(h *Harness, m *moves, max time.Duration, each func(now time.Time), done func() bool) bool {
	if m.touch == nil {
		m.touch, m.roll = map[string]time.Time{}, map[string]time.Time{}
	}
	return h.Until(max, func() bool {
		now := h.Clock.Now()
		if now.Sub(h.Clock.Now().Truncate(time.Second)) >= h.frame {
			return false // a look a second
		}
		for _, v := range h.World.Snapshot().Aircraft {
			if _, ok := m.touch[v.Tail]; !ok && v.State == traffic.ArrivalRollout.String() {
				m.touch[v.Tail] = now
			}
			if _, ok := m.roll[v.Tail]; !ok && v.State == traffic.TaxiDeparting.String() && v.Kind == "departure" {
				m.roll[v.Tail] = now
			}
		}
		if each != nil {
			each(now)
		}
		return done()
	})
}

// eventOf is the special event of call sign cs now.
func eventOf(t *testing.T, h *Harness, cs string) world.SpecialEvent {
	t.Helper()
	for _, e := range h.World.SpecialEvents(0) {
		if e.Callsign == cs {
			return e
		}
	}
	t.Fatalf("no event of %s: %+v", cs, h.World.SpecialEvents(0))
	return world.SpecialEvent{}
}

// inWindow reports whether at falls inside [from, to] by more than
// specialTol at either end.
func inWindow(at, from, to time.Time) bool {
	return at.After(from.Add(specialTol)) && at.Before(to.Add(-specialTol))
}

// TestSpecialVIPArrival: at LKPR on each runway a VIP arrival (a head of
// state's flight, CAP 493 S1 Ch9) on the STAR the others fly too: it lands
// at its own time, ahead of the two spawned behind it, and no other lands
// within its window (3 minutes either side at level standard); those it
// delays are told "expect N minutes delay due special flight"; a departure
// whose take-off would fall in the window is held on its stand
// ("negative. Expect … delay due special flight", CAP 413 §4.11) and takes
// off after it. Its event: priority C, delays, ended. No jump, no
// conflict watch.
func TestSpecialVIPArrival(t *testing.T) {
	for _, c := range []struct {
		rwy  string
		wind float64
	}{{"24", 240}, {"06", 60}} {
		t.Run(c.rwy, func(t *testing.T) { vipArrival(t, c.rwy, c.wind) })
	}
}

func vipArrival(t *testing.T, rwy string, wind float64) {
	h, log := startSpecial(t, rwy, wind, 11, &world.SpecialOps{Mode: traffic.SpecialScripted})
	jumps := len(h.Sim.Jumps())
	star := starFor("VLM", rwy)
	spawnSTAR(t, h, "VPA1", "A320", rwy, star)
	h.Advance(4 * time.Minute)
	ev, err := h.World.VIPMovement(world.VIPMovement{Kind: "arrival", ICAO: "LKPR", Runway: rwy, Star: star})
	if err != nil {
		t.Fatal(err)
	}
	vip := ev.Callsign
	if vip != "CEF001" || ev.Priority != traffic.PriorityVIP || ev.Type != traffic.VIPType {
		t.Fatalf("event %+v", ev)
	}
	if v, ok := h.Aircraft(vip); !ok || v.Special != "vip" {
		t.Fatalf("%s not flagged VIP: %+v", vip, v)
	}
	h.Advance(60 * time.Second)
	spawnSTAR(t, h, "VPA2", "A320", rwy, star)
	h.Advance(60 * time.Second)
	spawnSTAR(t, h, "VPA3", "B738", rwy, starFor("LOMK", rwy))
	arrivals := []string{"VPA1", vip, "VPA2", "VPA3"}
	deps := []string{"VPD1", "VPD2"}
	tails := append(slices.Clone(arrivals), deps...)
	var m moves
	spawned := 0
	if !watch(h, &m, 70*time.Minute, func(now time.Time) {
		// Departures due to take off about its window (their taxi time
		// unknown here): spawned 12 and 6 minutes before it.
		e := eventOf(t, h, vip)
		if spawned < len(deps) && !e.WindowFrom.IsZero() && e.WindowFrom.Sub(now) <= time.Duration(12-6*spawned)*time.Minute {
			spawnDepartureAt(t, h, "LKPR", deps[spawned], rwy)
			spawned++
		}
	}, func() bool {
		for _, cs := range arrivals {
			if _, ok := m.touch[cs]; !ok {
				return false
			}
		}
		for _, cs := range deps {
			if _, ok := m.roll[cs]; !ok {
				return false
			}
		}
		return eventOf(t, h, vip).State == "ended"
	}) {
		t.Fatalf("not all down, rolled, the event ended in 70 min: %v %v %+v", m.touch, m.roll, eventOf(t, h, vip))
	}
	e := eventOf(t, h, vip)
	tv := m.touch[vip]
	from, to := tv.Add(-3*time.Minute), tv.Add(3*time.Minute)
	t.Logf("VIP down %s, window %s–%s; touchdowns %v, rolls %v; delays %+v", tv.Format("15:04:05"), from.Format("15:04:05"), to.Format("15:04:05"), m.touch, m.roll, e.Delays)
	for _, cs := range []string{"VPA1", "VPA2", "VPA3"} {
		if inWindow(m.touch[cs], from, to) {
			t.Errorf("%s down at %s, in the VIP's window", cs, m.touch[cs].Format("15:04:05"))
		}
	}
	for _, cs := range []string{"VPA2"} {
		if !m.touch[cs].After(tv) {
			t.Errorf("%s down at %s before the VIP (%s), spawned behind it", cs, m.touch[cs].Format("15:04:05"), tv.Format("15:04:05"))
		}
	}
	for _, cs := range deps {
		if inWindow(m.roll[cs], from, to) {
			t.Errorf("%s rolled at %s, in the VIP's window", cs, m.roll[cs].Format("15:04:05"))
		}
	}
	delayed := map[string]float64{}
	for _, d := range e.Delays {
		delayed[d.Callsign+" "+d.Where] = d.Sec
	}
	told, held := 0, 0
	for _, cs := range []string{"VPA1", "VPA2", "VPA3"} {
		if delayed[cs+" approach"] >= 60 && h.Said(cs, "delay due special flight") {
			told++
		}
	}
	for _, cs := range deps {
		if delayed[cs+" stand"] > 0 && h.Said(cs, "negative. Expect") && h.Said(cs, "delay due special flight") {
			held++
		}
	}
	if told == 0 {
		t.Errorf("no arrival delayed a minute for the VIP and told: %+v, %q", e.Delays, texts(heardAll(h, traffic.IntentSpecialDelay)))
	}
	if held == 0 {
		t.Errorf("no departure held on its stand for the VIP: %+v, %q", e.Delays, texts(heardAll(h, traffic.IntentSpecialDelay)))
	}
	if e.End == nil || e.WindowTo.IsZero() || e.ZoneFrom.IsZero() {
		t.Errorf("event %+v", e)
	}
	checkClean(t, h, log, tails, jumps)
}

// TestSpecialVIPDeparture: at LKPR on each runway a VIP departure: two
// departures due to take off with it are held on their stands (told the
// delay due special flight), arrivals streaming in are planned out of its
// window, and nobody else takes off or lands within 3 minutes of its
// take-off roll. No jump, no conflict watch. At EDDF (where its data is
// there: not in the CI's) the same with departures only, its call sign
// the German air force's.
func TestSpecialVIPDeparture(t *testing.T) {
	for _, c := range []struct {
		rwy  string
		wind float64
	}{{"24", 240}, {"06", 60}} {
		t.Run(c.rwy, func(t *testing.T) { vipDeparture(t, c.rwy, c.wind) })
	}
	t.Run("EDDF", func(t *testing.T) {
		h, log := startGround(t, "EDDF", "25C", 250, 55)
		if err := h.World.SetSpecialOps(&world.SpecialOps{Mode: traffic.SpecialScripted}); err != nil {
			t.Fatal(err)
		}
		h.Advance(40 * time.Second)
		jumps := len(h.Sim.Jumps())
		ev, err := h.World.VIPMovement(world.VIPMovement{Kind: "departure", ICAO: "EDDF", Runway: "25C", InMin: 8})
		if err != nil {
			t.Fatal(err)
		}
		if ev.Callsign != "GAF001" {
			t.Errorf("call sign %q, want the German air force's", ev.Callsign)
		}
		spawnFlowDeparture(t, h, "EDDF", "VED1", "25C", 7)
		spawnFlowDeparture(t, h, "EDDF", "VED2", "25C", 9)
		deps := []string{ev.Callsign, "VED1", "VED2"}
		var m moves
		if !watch(h, &m, 60*time.Minute, nil, func() bool {
			for _, cs := range deps {
				if _, ok := m.roll[cs]; !ok {
					return false
				}
			}
			return true
		}) {
			t.Fatalf("not all rolled in 60 min: %v", m.roll)
		}
		tr := m.roll[ev.Callsign]
		from, to := tr.Add(-3*time.Minute), tr.Add(3*time.Minute)
		e := eventOf(t, h, ev.Callsign)
		t.Logf("VIP rolled %s; rolls %v; delays %+v", tr.Format("15:04:05"), m.roll, e.Delays)
		held := 0
		for _, cs := range deps[1:] {
			if inWindow(m.roll[cs], from, to) {
				t.Errorf("%s rolled at %s, in the VIP's window", cs, m.roll[cs].Format("15:04:05"))
			}
			if h.Said(cs, "delay due special flight") {
				held++
			}
		}
		if held == 0 {
			t.Errorf("neither departure held for the VIP: %+v", e.Delays)
		}
		checkClean(t, h, log, deps, jumps)
	})
}

func vipDeparture(t *testing.T, rwy string, wind float64) {
	h, log := startSpecial(t, rwy, wind, 22, &world.SpecialOps{Mode: traffic.SpecialScripted})
	jumps := len(h.Sim.Jumps())
	var arrivals []string
	for i, fix := range []string{"LOMK", "VLM", "LOMK", "VLM"} {
		cs := fmt.Sprintf("VDA%d", i+1)
		spawnSTAR(t, h, cs, "A320", rwy, starFor(fix, rwy))
		arrivals = append(arrivals, cs)
		if i == 0 {
			ev, err := h.World.VIPMovement(world.VIPMovement{Kind: "departure", ICAO: "LKPR", Runway: rwy, InMin: 12})
			if err != nil {
				t.Fatal(err)
			}
			if ev.Callsign != "CEF001" || ev.Movement != "departure" {
				t.Fatalf("event %+v", ev)
			}
			spawnFlowDeparture(t, h, "LKPR", "VDD1", rwy, 10)
			spawnFlowDeparture(t, h, "LKPR", "VDD2", rwy, 13)
		}
		h.Advance(90 * time.Second)
	}
	vip := "CEF001"
	deps := []string{vip, "VDD1", "VDD2"}
	tails := append(slices.Clone(arrivals), deps...)
	var m moves
	if !watch(h, &m, 80*time.Minute, nil, func() bool {
		for _, cs := range arrivals {
			if _, ok := m.touch[cs]; !ok {
				return false
			}
		}
		for _, cs := range deps {
			if _, ok := m.roll[cs]; !ok {
				return false
			}
		}
		return true
	}) {
		t.Fatalf("not all down and rolled in 80 min: %v %v", m.touch, m.roll)
	}
	tr := m.roll[vip]
	from, to := tr.Add(-3*time.Minute), tr.Add(3*time.Minute)
	e := eventOf(t, h, vip)
	t.Logf("VIP rolled %s; touchdowns %v, rolls %v; delays %+v", tr.Format("15:04:05"), m.touch, m.roll, e.Delays)
	for _, cs := range arrivals {
		if inWindow(m.touch[cs], from, to) {
			t.Errorf("%s down at %s, in the VIP's window %s–%s", cs, m.touch[cs].Format("15:04:05"), from.Format("15:04:05"), to.Format("15:04:05"))
		}
	}
	held := 0
	for _, cs := range deps[1:] {
		if inWindow(m.roll[cs], from, to) {
			t.Errorf("%s rolled at %s, in the VIP's window", cs, m.roll[cs].Format("15:04:05"))
		}
		if h.Said(cs, "delay due special flight") {
			held++
		}
	}
	if held == 0 {
		t.Errorf("neither departure held for the VIP: %+v", e.Delays)
	}
	checkClean(t, h, log, tails, jumps)
}

// TestSpecialFormations: at LKPR on each runway formations of 2 and 4
// arrive each as one aircraft of ours (one call sign, one sequence place),
// the leader's first call giving the number of aircraft and the
// controller's answer saying it back (CAP 493 S1 Ch4 §15A.2); after the
// leader's landing clearance every other element is cleared to land in
// turn (CAP 413 §10.54). A formation of 4 crossing is one track. With no
// military model installed the leader flies the stand-in type. No jump,
// no conflict watch.
func TestSpecialFormations(t *testing.T) {
	for _, c := range []struct {
		rwy  string
		wind float64
	}{{"24", 240}, {"06", 60}} {
		t.Run(c.rwy, func(t *testing.T) { formations(t, c.rwy, c.wind) })
	}
}

func formations(t *testing.T, rwy string, wind float64) {
	h, log := startSpecial(t, rwy, wind, 33, &world.SpecialOps{Mode: traffic.SpecialScripted})
	jumps := len(h.Sim.Jumps())
	sizes := map[string]int{"CEF21": 2, "CEF41": 4}
	for _, c := range []struct {
		cs, fix string
	}{{"CEF21", "VLM"}, {"CEF41", "LOMK"}} {
		ev, err := h.World.MilitaryMovement(world.MilitaryMovement{Kind: "arrival", ICAO: "LKPR", Runway: rwy, Callsign: c.cs, Formation: sizes[c.cs], Star: starFor(c.fix, rwy)})
		if err != nil {
			t.Fatal(err)
		}
		if ev.Said != c.cs+" flight" || ev.Formation != sizes[c.cs] || ev.Type != traffic.FastJetStandIn || ev.ModelFallback == "" {
			t.Errorf("event %+v", ev)
		}
		h.Advance(90 * time.Second)
	}
	spawnSTAR(t, h, "MLA1", "A320", rwy, starFor("VLM", rwy))
	tr, err := h.World.MilitaryMovement(world.MilitaryMovement{Kind: "transit", ICAO: "LKPR", Callsign: "CEF61", Formation: 4})
	if err != nil {
		t.Fatal(err)
	}
	if tr.Movement != "transit" || tr.ModelFallback != "none" || tr.LevelFt == 0 {
		t.Errorf("transit %+v", tr)
	}
	var crossing []world.Traffic
	if b, err := h.World.Do(http.MethodGet, "/api/traffic", nil); err == nil {
		var all []world.Traffic
		_ = json.Unmarshal(b, &all)
		for _, a := range all {
			if strings.HasPrefix(a.Tail, "CEF61") {
				crossing = append(crossing, a)
			}
		}
	}
	if len(crossing) != 1 || !crossing[0].Virtual {
		t.Errorf("the formation of 4 crossing: %+v, want one virtual track", crossing)
	}
	tails := []string{"CEF21", "CEF41", "MLA1", "CEF61"}
	for cs, n := range sizes {
		if v, ok := h.Aircraft(cs); !ok || v.Formation != n || v.Special != "military" {
			t.Errorf("%s: %+v, want one aircraft, a formation of %d", cs, v, n)
		}
		if !h.Said(cs, fmt.Sprintf("%s flight, formation of %d aircraft", spoken(cs), n)) || !h.Said(cs, fmt.Sprintf("%s flight, roger, formation of %d aircraft", spoken(cs), n)) {
			t.Errorf("%s: no first call with its number: %q", cs, texts(heardBy(h, cs, traffic.IntentFormationCall, traffic.IntentFormationAck)))
		}
	}
	var m moves
	if !watch(h, &m, 50*time.Minute, nil, func() bool {
		for _, cs := range []string{"CEF21", "CEF41", "MLA1"} {
			if _, ok := m.touch[cs]; !ok {
				return false
			}
		}
		return true
	}) {
		t.Fatalf("not all down in 50 min: %v", m.touch)
	}
	for cs, n := range sizes {
		said := heardBy(h, cs, traffic.IntentLanding, traffic.IntentFormationLanding)
		land := indexOfIntent(said, 0, cs, traffic.IntentLanding)
		if land < 0 {
			t.Errorf("%s: no landing clearance: %q", cs, texts(said))
			continue
		}
		at := land
		for el := 2; el <= n; el++ {
			at = indexOf(said, at+1, fmt.Sprintf("%s %d, cleared to land in turn", spoken(cs), el))
			if at < 0 {
				t.Errorf("%s: element %d not cleared to land in turn after the leader: %q", cs, el, texts(said))
				break
			}
		}
		if indexOf(said, 0, fmt.Sprintf("%s %d,", spoken(cs), n+1)) >= 0 {
			t.Errorf("%s: an element past %d cleared: %q", cs, n, texts(said))
		}
	}
	if h.Said("MLA1", "cleared to land in turn") {
		t.Error("MLA1, no formation, cleared in turn")
	}
	checkClean(t, h, log, tails, jumps)
}

// TestSpecialFastJetCrossing: at LKPR on each runway a formation of 2
// fast jets crosses 3 NM from the field at the level of an arrival of
// ours: its level is planned clear of ours (the event's level not the one
// asked for, or nobody met), ours near it are told (CAP 413 §5.22–§5.25:
// "formation of 2 fast jets … thousand feet above/below, fast moving"),
// no departure starts its take-off while it is within 15 NM of the
// airport, and the conflict watch never fires. No jump.
func TestSpecialFastJetCrossing(t *testing.T) {
	for _, c := range []struct {
		rwy  string
		wind float64
	}{{"24", 240}, {"06", 60}} {
		t.Run(c.rwy, func(t *testing.T) { fastJetCrossing(t, c.rwy, c.wind) })
	}
}

func fastJetCrossing(t *testing.T, rwy string, wind float64) {
	h, log := startSpecial(t, rwy, wind, 44, &world.SpecialOps{Mode: traffic.SpecialScripted, Military: world.MilitarySettings{InfoNM: 25, InfoFt: 6000}})
	jumps := len(h.Sim.Jumps())
	spawnSTAR(t, h, "FJA1", "A320", rwy, starFor("LOMK", rwy))
	spawnDepartureAt(t, h, "LKPR", "FJD1", rwy)
	field := airport.LatLon{Lat: h.Layout.Latitude, Lon: h.Layout.Longitude}
	// The arrival within 30 NM: the crossing asked for at its level, across
	// its way in.
	var a world.ControlView
	if !h.Until(30*time.Minute, func() bool {
		v, ok := h.Aircraft("FJA1")
		a = v
		return ok && v.AltFt > 0 && calc.HaversineNM(v.Position.Lat, v.Position.Lon, field.Lat, field.Lon) < 30
	}) {
		t.Fatal("FJA1 never within 30 NM")
	}
	want := float64(int(a.AltFt/1000)) * 1000
	trk := calc.BearingDegrees(field.Lat, field.Lon, a.Position.Lat, a.Position.Lon) + 90
	ev, err := h.World.MilitaryMovement(world.MilitaryMovement{Kind: "transit", ICAO: "LKPR", Callsign: "CEF71", Formation: 2, LevelFt: want, Track: &trk})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("crossing asked at %.0f ft, planned %.0f ft (would meet %q); FJA1 at %.0f ft", want, ev.LevelFt, ev.Conflicting, a.AltFt)
	if ev.Conflicting != "" && ev.LevelFt == want {
		t.Errorf("crossing kept at %.0f ft, where it meets %s", want, ev.Conflicting)
	}
	tails := []string{"FJA1", "FJD1", "CEF71"}
	var m moves
	var near []time.Time // when the crossing was within 15 NM of the field
	if !watch(h, &m, 40*time.Minute, func(now time.Time) {
		b, err := h.World.Do(http.MethodGet, "/api/traffic", nil)
		if err != nil {
			return
		}
		var all []world.Traffic
		_ = json.Unmarshal(b, &all)
		for _, x := range all {
			if x.Tail == "CEF71" && calc.HaversineNM(x.Latitude, x.Longitude, field.Lat, field.Lon) <= 15 {
				near = append(near, now)
			}
		}
	}, func() bool {
		_, down := m.touch["FJA1"]
		_, rolled := m.roll["FJD1"]
		return down && rolled && eventOf(t, h, "CEF71").State == "ended"
	}) {
		t.Fatalf("FJA1 not down, FJD1 not rolled or the crossing not over in 40 min: %v %v %+v", m.touch, m.roll, eventOf(t, h, "CEF71"))
	}
	if len(near) == 0 {
		t.Fatal("the crossing never came within 15 NM of the field")
	}
	if r := m.roll["FJD1"]; !r.Before(near[0]) && !r.After(near[len(near)-1]) {
		t.Errorf("FJD1 rolled at %s with the crossing within 15 NM (%s–%s)", r.Format("15:04:05"), near[0].Format("15:04:05"), near[len(near)-1].Format("15:04:05"))
	}
	e := eventOf(t, h, "CEF71")
	if !slices.Contains(e.Informed, "FJA1") || !h.Said("FJA1", "formation of 2 fast jets") || !h.Said("FJA1", "fast moving") {
		t.Errorf("FJA1 not told of the crossing: informed %v, %q", e.Informed, texts(heardBy(h, "FJA1", traffic.IntentTrafficInfo)))
	}
	checkClean(t, h, log, tails, jumps)
}

// heardAll is every transmission with intent in, by or to anyone.
func heardAll(h *Harness, in traffic.Intent) []traffic.Transmission {
	var out []traffic.Transmission
	for _, tx := range h.Heard() {
		if tx.Intent == in {
			out = append(out, tx)
		}
	}
	return out
}

// spoken is a Czech Air Force call sign (CEF21) as said: "Czech Air Force
// 21" (the built-in telephony list's word).
func spoken(cs string) string { return "Czech Air Force " + strings.TrimPrefix(cs, "CEF") }
