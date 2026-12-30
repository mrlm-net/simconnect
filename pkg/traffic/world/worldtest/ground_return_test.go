package worldtest

import (
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// returnHeard is what cs was told and said of its return: its request,
// its holds, continues, taxi and take-off clearances, in order.
func returnHeard(h *Harness, cs string) []traffic.Transmission {
	var out []traffic.Transmission
	for _, tx := range h.Heard() {
		if tx.Callsign != cs {
			continue
		}
		switch tx.Intent {
		case traffic.IntentReturnRequest, traffic.IntentHoldPosition, traffic.IntentContinueTaxi, traffic.IntentTaxi, traffic.IntentTakeoff:
			out = append(out, tx)
		}
	}
	return out
}

// taxiingOut waits for cs taxiing out, off its stand, at some speed.
func taxiingOut(t *testing.T, h *Harness, cs string, within time.Duration) world.ControlView {
	t.Helper()
	var v world.ControlView
	if !h.Until(within, func() bool {
		var ok bool
		v, ok = h.Aircraft(cs)
		return ok && v.Kind == "departure" && v.State == traffic.TaxiTaxiing.String() && v.GroundSpeed > 8
	}) {
		v, _ := h.Aircraft(cs)
		t.Fatalf("%s not taxiing out in %s: %s", cs, within, v.State)
	}
	return v
}

// TestGroundReturnToStand: ground disruptions on, a departure taxiing out
// asks to return to its stand ("request return to stand, technical
// problem"; the project's wording): told to hold position, then cleared
// to a stand and taxied there by its arrival's controller, the same
// aircraft and call sign, parked; never cleared for take-off. Its
// departure ended (EUROCONTROL ATFCM Users Manual §9.2: "after having
// started taxi, the flight returned back to stand"): the next departure
// goes as before. LKPR on both runways and EDDF. No jump, no conflict
// watch.
func TestGroundReturnToStand(t *testing.T) {
	for _, c := range []struct {
		icao, runway string
		wind         float64
	}{{"LKPR", "24", 240}, {"LKPR", "06", 60}, {"EDDF", "25C", 250}} {
		t.Run(c.icao+"_"+c.runway, func(t *testing.T) {
			h, log := startGround(t, c.icao, c.runway, c.wind, 55)
			if err := h.World.SetGroundOps(&world.GroundOps{Mode: traffic.GroundScripted}); err != nil {
				t.Fatal(err)
			}
			jumps := len(h.Sim.Jumps())
			tails := []string{"GRT1", "GRT2"}
			spawnDepartureAt(t, h, c.icao, tails[0], c.runway)
			v0 := taxiingOut(t, h, tails[0], 30*time.Minute)
			spawnDepartureAt(t, h, c.icao, tails[1], c.runway)
			if err := h.World.ReportGround(traffic.GroundEvent{Kind: traffic.GroundReturn, ICAO: c.icao, Tail: tails[0]}); err != nil {
				t.Fatal(err)
			}
			var v world.ControlView
			if !h.Until(30*time.Minute, func() bool {
				var ok bool
				v, ok = h.Aircraft(tails[0])
				return ok && v.Kind == "arrival" && v.State == traffic.ArrivalParked.String()
			}) {
				t.Fatalf("%s not back on a stand in 30 minutes: %s %s; %q\n%s", tails[0], v.Kind, v.State, texts(returnHeard(h, tails[0])), linesWith(log.String(), "ground ops", 40))
			}
			said := returnHeard(h, tails[0])
			req := indexOfIntent2(said, 0, traffic.IntentReturnRequest, true)
			hold := indexOfIntent2(said, req+1, traffic.IntentHoldPosition, false)
			taxi := indexOfIntent2(said, hold+1, traffic.IntentTaxi, false)
			if req < 0 || hold < 0 || taxi < 0 {
				t.Fatalf("the return's calls out of order: %q", texts(said))
			}
			if got := said[req].Text; got != tails[0]+", request return to stand, technical problem" {
				t.Errorf("request %q", got)
			}
			if s := said[taxi].Params[traffic.ParamStand]; s == "" || s != v.Stand {
				t.Errorf("cleared to stand %q, parked on %q (%q)", s, v.Stand, said[taxi].Text)
			}
			for _, tx := range said {
				if tx.Intent == traffic.IntentTakeoff {
					t.Errorf("%s cleared for take-off: %q", tails[0], tx.Text)
				}
			}
			if v.Stand != v0.Stand {
				t.Logf("%s back on %s, not its own %s", tails[0], v.Stand, v0.Stand)
			}
			n := h.World.GroundOpsNow()
			if len(n.Returns) != 0 || len(n.RecentReturns) != 1 || n.RecentReturns[0].Phase != "returned" || n.RecentReturns[0].Stand != v.Stand {
				t.Errorf("returns %+v, recent %+v", n.Returns, n.RecentReturns)
			}
			if !h.Until(30*time.Minute, func() bool { return airborne(h, tails[1]) }) {
				t.Fatalf("%s not airborne in 30 minutes after the return", tails[1])
			}
			checkClean(t, h, log, tails, jumps)
		})
	}
}

// TestGroundReturnOff: without ground disruptions a return is refused and
// a scripted one never comes: the departure asks nothing, is never held
// and goes.
func TestGroundReturnOff(t *testing.T) {
	h, log := startGround(t, "LKPR", "24", 240, 55)
	if err := h.World.SetGroundOps(&world.GroundOps{Mode: traffic.GroundOff, Events: []traffic.GroundEvent{{Kind: traffic.GroundReturn, ICAO: "LKPR", Tail: "GRO1", AtMin: 2}}}); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	tails := []string{"GRO1"}
	spawnDepartureAt(t, h, "LKPR", tails[0], "24")
	taxiingOut(t, h, tails[0], 30*time.Minute)
	if err := h.World.ReportGround(traffic.GroundEvent{Kind: traffic.GroundReturn, ICAO: "LKPR", Tail: tails[0]}); err == nil {
		t.Error("a return reported with ground disruptions off")
	}
	if !h.Until(30*time.Minute, func() bool { return airborne(h, tails[0]) }) {
		t.Fatalf("%s not airborne in 30 minutes", tails[0])
	}
	for _, tx := range returnHeard(h, tails[0]) {
		if tx.Intent == traffic.IntentReturnRequest || tx.Intent == traffic.IntentHoldPosition {
			t.Errorf("heard with none set: %q", tx.Text)
		}
	}
	if strings.Contains(log.String(), "return to stand") {
		t.Error("a return logged with none set")
	}
	checkClean(t, h, log, tails, jumps)
}

// TestGroundReturnDropped: a return asked for and the ground disruptions
// turned off before it is handed on: told to continue taxi if held, the
// departure goes, never cleared to a stand.
func TestGroundReturnDropped(t *testing.T) {
	h, log := startGround(t, "LKPR", "24", 240, 56)
	if err := h.World.SetGroundOps(&world.GroundOps{Mode: traffic.GroundScripted}); err != nil {
		t.Fatal(err)
	}
	jumps := len(h.Sim.Jumps())
	tails := []string{"GRD1"}
	spawnDepartureAt(t, h, "LKPR", tails[0], "24")
	taxiingOut(t, h, tails[0], 30*time.Minute)
	if err := h.World.ReportGround(traffic.GroundEvent{Kind: traffic.GroundReturn, ICAO: "LKPR", Tail: tails[0]}); err != nil {
		t.Fatal(err)
	}
	if !h.Until(time.Minute, func() bool { return len(h.World.GroundOpsNow().Returns) == 1 }) {
		t.Fatalf("no return under way: %+v", h.World.GroundOpsNow())
	}
	if err := h.World.SetGroundOps(nil); err != nil {
		t.Fatal(err)
	}
	if !h.Until(30*time.Minute, func() bool { return airborne(h, tails[0]) }) {
		v, _ := h.Aircraft(tails[0])
		t.Fatalf("%s not airborne in 30 minutes: %s %s; %q", tails[0], v.Kind, v.State, texts(returnHeard(h, tails[0])))
	}
	said := returnHeard(h, tails[0])
	if indexOfIntent2(said, 0, traffic.IntentReturnRequest, true) < 0 {
		t.Errorf("no request: %q", texts(said))
	}
	for _, tx := range said {
		if tx.Intent == traffic.IntentTaxi && tx.Params[traffic.ParamStand] != "" {
			t.Errorf("cleared to a stand after the return was dropped: %q", tx.Text)
		}
	}
	if hold := indexOfIntent2(said, 0, traffic.IntentHoldPosition, false); hold >= 0 && indexOfIntent2(said, hold+1, traffic.IntentContinueTaxi, false) < 0 {
		t.Errorf("held and never told to continue: %q", texts(said))
	}
	checkClean(t, h, log, tails, jumps)
}

// indexOfIntent2 is the first of txs of intent in, the pilot's or ATC's,
// from from on; -1 none.
func indexOfIntent2(txs []traffic.Transmission, from int, in traffic.Intent, pilot bool) int {
	for i := max(from, 0); i < len(txs); i++ {
		if txs[i].Intent == in && txs[i].Pilot == pilot {
			return i
		}
	}
	return -1
}

// linesWith is the last n lines of s with sub.
func linesWith(s, sub string, n int) string {
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) {
			lines = append(lines, l)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
