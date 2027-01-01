package world

import (
	"errors"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestSpecialOpsConfig: what is refused (nothing changes), off is none, a
// movement asked for with none in force is refused.
func TestSpecialOpsConfig(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	for _, bad := range []*SpecialOps{
		{Mode: "often"},
		{Mode: traffic.SpecialRandom, Level: "hard"},
		{Mode: traffic.SpecialScripted, VIP: VIPSettings{BeforeMin: -1}},
		{Mode: traffic.SpecialScripted, Military: MilitarySettings{Formation: traffic.FormationMax + 1}},
	} {
		if err := w.SetSpecialOps(bad); err == nil {
			t.Errorf("%+v taken", bad)
		}
	}
	if w.SpecialOps() != nil {
		t.Fatal("a refused config set")
	}
	for _, off := range []*SpecialOps{nil, {Mode: traffic.SpecialOff, VIP: VIPSettings{BeforeMin: 9}}} {
		if err := w.SetSpecialOps(off); err != nil || w.SpecialOps() != nil || w.SpecialOpsNow().Mode != traffic.SpecialOff {
			t.Errorf("%+v: not off", off)
		}
	}
	if _, err := w.VIPMovement(VIPMovement{Kind: "arrival", ICAO: "LKPR"}); !errors.Is(err, errNoSpecialOps) {
		t.Errorf("VIP with none in force: %v", err)
	}
	if _, err := w.MilitaryMovement(MilitaryMovement{Kind: "transit", ICAO: "LKPR"}); !errors.Is(err, errNoSpecialOps) {
		t.Errorf("military with none in force: %v", err)
	}
	if err := w.SetSpecialOps(&SpecialOps{Mode: traffic.SpecialScripted, Level: traffic.WxSimulation, VIP: VIPSettings{AfterMin: 7, Callsign: " cef9 "}}); err != nil {
		t.Fatal(err)
	}
	c := w.SpecialOps()
	if b, a := c.window(0, 0); b != 5*time.Minute || a != 7*time.Minute {
		t.Errorf("window %s/%s, want the level's 5 before, the host's 7 after", b, a)
	}
	if b, _ := c.window(1, 0); b != time.Minute {
		t.Errorf("a movement's own window %s", b)
	}
	if c.VIP.Callsign != "CEF9" {
		t.Errorf("call sign %q", c.VIP.Callsign)
	}
}

// TestSpecialOpsOffIsIdentical: with none in force every hook gives what
// it was given: the sequence's priorities as they were (the same map), no
// protections, no closed windows, no crossings for the conflict watch, no
// take-off held, no formation's words. With a VIP under way the hooks do
// act (the test would pass without the feature only if they never did).
func TestSpecialOpsOffIsIdentical(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := &controlCenter{core: w.st.core}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	prio := map[string]bool{"MAYDAY1": true}
	check := func(on bool) {
		t.Helper()
		p, prot, closed := cc.specialSequence(now, "LKPR", "24", prio)
		if !on && (len(p) != 1 || !p["MAYDAY1"] || prot != nil || closed != nil) {
			t.Errorf("off: %v %v %v", p, prot, closed)
		}
		if on && (!p["CEF001"] || prot["CEF001"].After != 3*time.Minute || len(closed) != 1) {
			t.Errorf("on: %v %v %v", p, prot, closed)
		}
		if a := cc.specialAircraft(now); !on && a != nil {
			t.Errorf("off: crossings %v", a)
		}
		if who, _ := cc.core.special().specialBlocks(now, "LKPR", "06/24", lkprCentre); on == (who == "") {
			t.Errorf("on %v: blocked by %q", on, who)
		}
		el := (&controlled{cc: cc}).formationElements(traffic.Transmission{Callsign: "CEF21", Intent: traffic.IntentLanding})
		if on != (len(el) == 3) {
			t.Errorf("on %v: elements %v", on, el)
		}
	}
	check(false)
	if err := w.SetSpecialOps(&SpecialOps{Mode: traffic.SpecialScripted}); err != nil {
		t.Fatal(err)
	}
	x := cc.core.special()
	x.mu.Lock()
	x.vips["CEF001"] = &vipMove{cs: "CEF001", icao: "LKPR", end: "24", movement: "arrival", before: 3 * time.Minute, after: 3 * time.Minute, eta: now.Add(time.Minute)}
	x.vips["CEF002"] = &vipMove{cs: "CEF002", icao: "LKPR", end: "24", movement: "departure", before: 3 * time.Minute, after: 3 * time.Minute, eta: now.Add(20 * time.Minute)}
	x.forms["CEF21"] = 4
	x.mu.Unlock()
	check(true)
	if err := w.SetSpecialOps(nil); err != nil {
		t.Fatal(err)
	}
	check(false)
	if len(prio) != 1 {
		t.Errorf("the caller's priorities changed: %v", prio)
	}
}

// lkprCentre: about LKPR's reference point.
var lkprCentre = airport.LatLon{Lat: 50.1008, Lon: 14.26}
