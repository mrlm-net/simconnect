package worldtest

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// startViol starts LKPR with its ATC (withATC: CI's LKPR has none) on
// runway rwy, the wind down it.
func startViol(t *testing.T, rwy string) (*Harness, *lockedBuf) {
	t.Helper()
	h, log := startWxIn(t, 11, 9999, withATC(t))
	dir := 240.0
	if rwy == "06" {
		dir = 60
	}
	wx := nav.StaticWeather(dir, 8, 9999, 12, 8, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway("LKPR", rwy)
	h.Advance(2 * time.Second)
	return h, log
}

// scripted is violation ops making AI error k for the flights named, the
// rest off.
func scripted(k traffic.ViolationKind, flights ...string) *world.ViolationOps {
	return &world.ViolationOps{Mode: traffic.ViolationsScripted, Errors: map[traffic.ViolationKind]world.AIErrorSetting{k: {Flights: flights}}}
}

// violationOf is the first event of kind k for cs.
func violationOf(h *Harness, k traffic.ViolationKind, cs string) (world.ViolationEvent, bool) {
	for _, e := range h.World.Violations(0) {
		if e.Kind == k && strings.EqualFold(e.Callsign, cs) {
			return e, true
		}
	}
	return world.ViolationEvent{}, false
}

// checkEvent: e is reported with its rule and source, a position and a
// severity, caught by who, corrected as want.
func checkEvent(t *testing.T, e world.ViolationEvent, who string, corrected bool) {
	t.Helper()
	if e.Position.Lat == 0 || e.Severity == "" || !strings.Contains(e.Rule, "CAP 4") || e.At.IsZero() || e.Controller != who || e.Corrected != corrected {
		t.Errorf("event %+v, want caught by %s, corrected %v", e, who, corrected)
	}
}

// heardIndex is the index in h.Heard() of cs's first transmission of
// intent in (-1 none) with, if set, param ParamViolation.
func heardIndex(h *Harness, cs string, violation bool, in ...traffic.Intent) int {
	for i, tx := range h.Heard() {
		if strings.EqualFold(tx.Callsign, cs) && slices.Contains(in, tx.Intent) && (!violation || tx.Params[traffic.ParamViolation] != "") {
			return i
		}
	}
	return -1
}

// departed reports cs off the ground or handed on.
func departed(h *Harness, cs string) bool {
	v, ok := h.Aircraft(cs)
	return ok && (v.State == traffic.TaxiComplete.String() || v.State == traffic.TaxiDeparting.String() && !v.OnGround)
}

// TestViolationIncursion (LKPR 24 and 06): the second of two departures,
// named, rolls past its holding point while the first takes off; the
// tower sees it and says "hold position" (CAP 413 §4.40) before it clears
// it onto the runway; the event is reported (CAP 493 S2 Ch1 §10C.2),
// corrected; both take off. No jump, no conflict watch.
func TestViolationIncursion(t *testing.T) {
	for _, rwy := range []string{"24", "06"} {
		t.Run(rwy, func(t *testing.T) {
			h, log := startViol(t, rwy)
			if err := h.World.SetViolationOps(scripted(traffic.ViolationRunwayIncursion, "VIN2")); err != nil {
				t.Fatal(err)
			}
			jumps := len(h.Sim.Jumps())
			spawnDeparture(t, h, "VIN1", rwy)
			h.Advance(45 * time.Second)
			spawnDeparture(t, h, "VIN2", rwy)
			tails := []string{"VIN1", "VIN2"}
			if !h.Until(50*time.Minute, func() bool { return departed(h, "VIN1") && departed(h, "VIN2") }) {
				t.Fatalf("not both departed: %v", h.World.Violations(0))
			}
			e, ok := violationOf(h, traffic.ViolationRunwayIncursion, "VIN2")
			if !ok {
				t.Fatalf("no incursion: %v", h.World.Violations(0))
			}
			checkEvent(t, e, "ai", true)
			stop := heardIndex(h, "VIN2", true, traffic.IntentHoldPosition)
			cleared := heardIndex(h, "VIN2", false, traffic.IntentLineUp, traffic.IntentTakeoff)
			if stop < 0 || cleared < stop {
				t.Errorf("hold position at %d, cleared at %d", stop, cleared)
			}
			if n := len(h.World.Violations(0)); n != 1 {
				t.Errorf("%d events: %+v", n, h.World.Violations(0))
			}
			checkClean(t, h, log, tails, jumps)
		})
	}
}

// TestViolationLevelBust (LKPR 24 and 06): a named departure, cleared by
// departure to its level, climbs past it; seen more than 200 ft above
// (CAP 493 S1 Ch6 §10C.1), it is told "confirm level, cleared level is…"
// (CAP 413 Ch5 Table 2), reads it back and levels back, never above the
// overshoot. No jump, no conflict watch.
func TestViolationLevelBust(t *testing.T) {
	for _, rwy := range []string{"24", "06"} {
		t.Run(rwy, func(t *testing.T) {
			h, log := startViol(t, rwy)
			if err := h.World.SetViolationOps(scripted(traffic.ViolationLevelBust, "VLB1")); err != nil {
				t.Fatal(err)
			}
			jumps := len(h.Sim.Jumps())
			spawnDeparture(t, h, "VLB1", rwy)
			peak, at := 0.0, time.Time{}
			if !h.Until(45*time.Minute, func() bool {
				e, ok := violationOf(h, traffic.ViolationLevelBust, "VLB1")
				if v, seen := h.Aircraft("VLB1"); seen && ok {
					peak = max(peak, v.AltFt)
				}
				if ok && e.Corrected && at.IsZero() {
					at = h.Clock.Now()
				}
				return !at.IsZero() && h.Clock.Now().Sub(at) > 3*time.Minute
			}) {
				t.Fatalf("no level bust corrected: %+v", h.World.Violations(0))
			}
			e, _ := violationOf(h, traffic.ViolationLevelBust, "VLB1")
			checkEvent(t, e, "ai", true)
			ask := heardIndex(h, "VLB1", false, traffic.IntentCheckLevel)
			if ask < 0 || !strings.Contains(h.Heard()[ask].Text, "confirm level, cleared level is ") {
				t.Fatalf("no check-level call")
			}
			if rb := h.Heard()[ask+1:]; !slices.ContainsFunc(rb, func(tx traffic.Transmission) bool { return tx.Callsign == "VLB1" && tx.Pilot }) {
				t.Error("not read back")
			}
			cleared := e.AltFt - e.Value
			if v, _ := h.Aircraft("VLB1"); peak > cleared+traffic.LevelBustOvershootFt+300 || v.AltFt > cleared+traffic.LevelBustFt {
				t.Errorf("climbed to %.0f ft, now %.0f ft, cleared %.0f ft", peak, v.AltFt, cleared)
			}
			checkClean(t, h, log, []string{"VLB1"}, jumps)
		})
	}
}

// TestViolationWrongTurn (LKPR 24 and 06, and EDDF where the data has it):
// a named departure takes a wrong turn at a junction on its way out; seen
// off its route, ground gives it the way on from where it is; it takes
// off. No jump, no conflict watch.
func TestViolationWrongTurn(t *testing.T) {
	for _, rwy := range []string{"24", "06"} {
		t.Run(rwy, func(t *testing.T) {
			h, log := startViol(t, rwy)
			wrongTurn(t, h, log, "LKPR", rwy, func(tail string) { spawnDeparture(t, h, tail, rwy) })
		})
	}
	t.Run("EDDF", func(t *testing.T) {
		h, log := startRealism(t, "", "EDDF", day, 250, 8)
		wrongTurn(t, h, log, "EDDF", "", func(tail string) { spawnRealismDep(t, h, "EDDF", tail, "A320", "") })
	})
}

func wrongTurn(t *testing.T, h *Harness, log *lockedBuf, icao, rwy string, spawn func(string)) {
	t.Helper()
	if err := h.World.SetViolationOps(scripted(traffic.ViolationWrongTurn, "VWT1")); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	spawn("VWT1")
	if !h.Until(50*time.Minute, func() bool { return departed(h, "VWT1") }) {
		v, _ := h.Aircraft("VWT1")
		t.Fatalf("%s not departed (%s): %+v", icao, v.State, h.World.Violations(0))
	}
	e, ok := violationOf(h, traffic.ViolationWrongTurn, "VWT1")
	if !ok {
		t.Fatalf("%s %s: no wrong turn", icao, rwy)
	}
	checkEvent(t, e, "ai", true)
	if !slices.ContainsFunc(h.Heard(), func(tx traffic.Transmission) bool {
		return tx.Callsign == "VWT1" && !tx.Pilot && tx.Params[traffic.ParamViolation] == string(traffic.ViolationWrongTurn) && strings.Contains(tx.Text, "taxi")
	}) {
		t.Error("no new route said")
	}
	checkClean(t, h, log, []string{"VWT1"}, jumps)
}

// TestViolationInfringement (LKPR 24): a named VFR arrival flies into the
// control zone without a call; seen there, the tower says "caution,
// traffic believed to be you…" (CAP 413 Ch5 §5.48), it makes its call and
// lands. No jump, no conflict watch.
func TestViolationInfringement(t *testing.T) {
	h, log := startViol(t, "24")
	if err := h.World.SetViolationOps(scripted(traffic.ViolationAirspace, "OKVIO")); err != nil {
		t.Fatal(err)
	}
	no := false
	if err := h.World.SetSchedule(world.ScheduleSettings{Enabled: true, Airports: []string{"LKPR"}, Density: 3, MaxAircraft: 10, IFR: &no, VFR: &no, Generator: &no}); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	now := h.Clock.Now()
	flights := []traffic.Flight{{Callsign: "OKVIO", Origin: "LKKB", Destination: "LKPR", Type: "DA62", Rules: "VFR", STD: now.Add(-5 * time.Minute), STA: now.Add(10 * time.Minute)}}
	if _, err := h.World.Do(http.MethodPost, "/api/flights", flights); err != nil {
		t.Fatal(err)
	}
	if !h.Until(60*time.Minute, func() bool {
		e, ok := violationOf(h, traffic.ViolationAirspace, "OKVIO")
		return ok && e.Corrected && wxLanded(h, "OKVIO")
	}) {
		t.Fatalf("no infringement corrected and landed: %+v", h.World.Violations(0))
	}
	e, _ := violationOf(h, traffic.ViolationAirspace, "OKVIO")
	checkEvent(t, e, "ai", true)
	caution := heardIndex(h, "OKVIO", false, traffic.IntentZoneInfringement)
	call := heardIndex(h, "OKVIO", false, traffic.IntentVFRForLanding)
	if caution < 0 || call < caution {
		t.Errorf("caution at %d, its call at %d", caution, call)
	}
	checkClean(t, h, log, []string{"OKVIO"}, jumps)
}

// TestViolationReadbacks (LKPR 24): a named departure reads its first
// clearance back wrong and is corrected (CAP 413 §2.71); another misses
// one and is asked to read back (§2.69). Both reported; both depart.
func TestViolationReadbacks(t *testing.T) {
	h, log := startViol(t, "24")
	o := &world.ViolationOps{Mode: traffic.ViolationsScripted, Errors: map[traffic.ViolationKind]world.AIErrorSetting{
		traffic.ViolationReadback: {Flights: []string{"VRB1"}}, traffic.ViolationMissedReadback: {Flights: []string{"VRB2"}}}}
	if err := h.World.SetViolationOps(o); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	spawnDeparture(t, h, "VRB1", "24")
	h.Advance(45 * time.Second)
	spawnDeparture(t, h, "VRB2", "24")
	if !h.Until(50*time.Minute, func() bool { return departed(h, "VRB1") && departed(h, "VRB2") }) {
		t.Fatalf("not both departed: %+v", h.World.Violations(0))
	}
	for _, c := range []struct {
		cs   string
		k    traffic.ViolationKind
		said traffic.Intent
	}{{"VRB1", traffic.ViolationReadback, traffic.IntentCorrection}, {"VRB2", traffic.ViolationMissedReadback, traffic.IntentReadBackRequest}} {
		e, ok := violationOf(h, c.k, c.cs)
		if !ok {
			t.Errorf("%s: no %s", c.cs, c.k)
			continue
		}
		checkEvent(t, e, "ai", true)
		if heardIndex(h, c.cs, false, c.said) < 0 {
			t.Errorf("%s: no %s", c.cs, c.said)
		}
	}
	checkClean(t, h, log, []string{"VRB1", "VRB2"}, jumps)
}

// TestViolationStaffedTower (LKPR 24): the tower staffed by the player, a
// named departure rolls past its holding point: reported for the player
// to catch, nothing said by the World's tower.
func TestViolationStaffedTower(t *testing.T) {
	h, log := startViol(t, "24")
	h.World.SetStaffed([]world.StaffedStation{{ICAO: "LKPR", Position: "tower"}})
	if err := h.World.SetViolationOps(scripted(traffic.ViolationRunwayIncursion, "VST1")); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	spawnDeparture(t, h, "VST1", "24")
	var e world.ViolationEvent
	if !h.Until(40*time.Minute, func() bool {
		var ok bool
		e, ok = violationOf(h, traffic.ViolationRunwayIncursion, "VST1")
		return ok
	}) {
		v, _ := h.Aircraft("VST1")
		t.Fatalf("no incursion (%s)", v.State)
	}
	h.Advance(2 * time.Minute)
	e, _ = violationOf(h, traffic.ViolationRunwayIncursion, "VST1")
	checkEvent(t, e, "player", false)
	if heardIndex(h, "VST1", true, traffic.IntentHoldPosition) >= 0 {
		t.Error("the World's tower stopped it")
	}
	checkClean(t, h, log, []string{"VST1"}, jumps)
}

// TestViolationsOff: violation ops off (never set, or set off) the
// traffic is the same, word for word, and nothing is reported.
func TestViolationsOff(t *testing.T) {
	run := func(set bool) []string {
		h, _ := startViol(t, "24")
		if set {
			if err := h.World.SetViolationOps(&world.ViolationOps{Mode: traffic.ViolationsOff, Errors: map[traffic.ViolationKind]world.AIErrorSetting{traffic.ViolationLevelBust: {Flights: []string{"VOF1"}}}}); err != nil {
				t.Fatal(err)
			}
		}
		spawnDeparture(t, h, "VOF1", "24")
		h.Advance(45 * time.Second)
		spawnDeparture(t, h, "VOF2", "24")
		h.Until(30*time.Minute, func() bool { return departed(h, "VOF1") && departed(h, "VOF2") })
		h.Advance(5 * time.Minute)
		if n := len(h.World.Violations(0)); n != 0 {
			t.Errorf("%d events with violations off", n)
		}
		// Each crew's words in order (the World's timing between runs
		// varies by a second, off or on).
		var out []string
		for _, cs := range []string{"VOF1", "VOF2"} {
			for _, tx := range h.Heard() {
				if tx.Callsign == cs {
					out = append(out, tx.Text)
				}
			}
		}
		return out
	}
	a, b := run(false), run(true)
	if strings.Join(a, "\n") != strings.Join(b, "\n") {
		t.Errorf("off changed the traffic:\n%s\n---\n%s", strings.Join(a, "\n"), strings.Join(b, "\n"))
	}
}

// TestViolationStaffedBust (LKPR 24): departure staffed by the player, a
// named departure handed to it climbs past the level of its clearance:
// reported for the player to catch, nothing said by the World; the crew
// finds it itself SelfCorrectSec later and levels back. No jump, no
// conflict watch.
func TestViolationStaffedBust(t *testing.T) {
	h, log := startViol(t, "24")
	h.World.SetStaffed([]world.StaffedStation{{ICAO: "LKPR", Position: "departure"}})
	if err := h.World.SetViolationOps(scripted(traffic.ViolationLevelBust, "VSB1")); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	spawnDeparture(t, h, "VSB1", "24")
	peak, at := 0.0, time.Time{}
	if !h.Until(45*time.Minute, func() bool {
		e, ok := violationOf(h, traffic.ViolationLevelBust, "VSB1")
		if v, seen := h.Aircraft("VSB1"); seen && ok {
			peak = max(peak, v.AltFt)
		}
		if ok && e.Corrected && at.IsZero() {
			at = h.Clock.Now()
		}
		return !at.IsZero() && h.Clock.Now().Sub(at) > 3*time.Minute
	}) {
		v, _ := h.Aircraft("VSB1")
		t.Fatalf("no level bust corrected (%s, %.0f ft): %+v", v.State, v.AltFt, h.World.Violations(0))
	}
	e, _ := violationOf(h, traffic.ViolationLevelBust, "VSB1")
	if e.Controller != "player" || e.Said != "" || !e.Corrected {
		t.Errorf("event %+v", e)
	}
	if heardIndex(h, "VSB1", false, traffic.IntentCheckLevel) >= 0 {
		t.Error("the World's ATC told it")
	}
	cleared := e.AltFt - e.Value
	if v, _ := h.Aircraft("VSB1"); peak > cleared+traffic.LevelBustOvershootFt+300 || v.AltFt > cleared+traffic.LevelBustFt {
		t.Errorf("climbed to %.0f ft, now %.0f ft, cleared %.0f ft", peak, v.AltFt, cleared)
	}
	checkClean(t, h, log, []string{"VSB1"}, jumps)
}
