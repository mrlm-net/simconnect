package worldtest

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// playerEvents are the user aircraft's events of kind k.
func playerEvents(h *Harness, k traffic.ViolationKind) []world.ViolationEvent {
	var out []world.ViolationEvent
	for _, e := range h.World.Violations(0) {
		if e.Player && e.Kind == k {
			out = append(out, e)
		}
	}
	return out
}

// playerAt puts the user aircraft at p (its reference point), altFt,
// heading hdg, kts, on the ground or not, and lets 1 s pass.
func playerAt(h *Harness, p airport.LatLon, altFt, hdg, kts float64, onGround bool) {
	h.SetUser(func(u *Object) {
		u.Lat, u.Lon, u.AltFt, u.Heading, u.GroundKts, u.OnGround, u.VSFpm = p.Lat, p.Lon, altFt, hdg, kts, onGround, 0
	})
	h.Advance(time.Second)
}

// noseAt is where the user aircraft's reference point is with its nose
// gear at nose, heading hdg.
func noseAt(nose airport.LatLon, hdg float64) airport.LatLon {
	n := traffic.NoseGear(nose, hdg, traffic.MotionProfileFor("User Aircraft"))
	d := calc.HaversineMeters(nose.Lat, nose.Lon, n.Lat, n.Lon)
	lat, lon := calc.DisplaceByHeading(nose.Lat, nose.Lon, hdg+180, d)
	return airport.LatLon{Lat: lat, Lon: lon}
}

// off moves p d metres on heading hdg.
func off(p airport.LatLon, hdg, d float64) airport.LatLon {
	lat, lon := calc.DisplaceByHeading(p.Lat, p.Lon, hdg, d)
	return airport.LatLon{Lat: lat, Lon: lon}
}

// TestPlayerViolations: the user aircraft's violations, from scripted
// tracks at LKPR (its runways 06/24 and 12/30), each reported once with
// its rule and source, and not with the clearance or outside the rule:
// controlled airspace without a clearance (CAP 493 S1 Ch2 §2.5); off its
// cleared level by more than 200 ft (S1 Ch6 §10C.1), not within it; above
// 250 kt IAS below FL100 (S1 Ch2 §3A.1), not above FL100; on a runway or
// past its holding point without a clearance (S2 Ch1 §10C.2), not with
// one; across a lit stop bar (§11A.4); on a taxiway not on its route.
// With violation ops off, none.
func TestPlayerViolations(t *testing.T) {
	h, _ := startViol(t, "24")
	var gnd float64
	var home airport.LatLon
	h.SetUser(func(u *Object) { gnd, home = u.AltFt, airport.LatLon{Lat: u.Lat, Lon: u.Lon} })
	reset := func() {
		playerAt(h, off(home, 0, 60*1852), 35000, 0, 450, false)
		h.World.ClearPlayer(world.PlayerClearance{ICAO: "LKPR", Phase: world.PlayerVacated})
		h.World.SetPlayerATC(world.PlayerATC{})
		_ = h.World.SetViolationOps(nil) // the events cleared
		if err := h.World.SetViolationOps(&world.ViolationOps{Mode: traffic.ViolationsScripted}); err != nil {
			t.Fatal(err)
		}
		h.Advance(2 * time.Second)
	}
	l := h.Layout
	field := airport.LatLon{Lat: l.Latitude, Lon: l.Longitude}
	one := func(k traffic.ViolationKind, want int) []world.ViolationEvent {
		t.Helper()
		ev := playerEvents(h, k)
		if len(ev) != want {
			t.Errorf("%s: %d events, want %d: %+v", k, len(ev), want, ev)
		}
		for _, e := range ev {
			if e.Severity == "" || !strings.Contains(e.Rule, "CAP 493") && !strings.Contains(e.Rule, "CAP 413") || e.Position.Lat == 0 || e.Callsign == "" {
				t.Errorf("%s: %+v", k, e)
			}
		}
		return ev
	}

	t.Run("airspace", func(t *testing.T) {
		reset()
		p := off(field, 60, 3*1852)
		for range 5 {
			playerAt(h, p, gnd+2000, 240, 110, false)
		}
		one(traffic.ViolationAirspace, 1)
		// Cleared: no more, in or out and in again.
		h.World.SetPlayerATC(world.PlayerATC{AirspaceCleared: true})
		playerAt(h, off(field, 60, 30*1852), gnd+2000, 240, 110, false)
		for range 5 {
			playerAt(h, p, gnd+2000, 240, 110, false)
		}
		one(traffic.ViolationAirspace, 1)
	})

	t.Run("levelBust", func(t *testing.T) {
		reset()
		h.World.SetPlayerATC(world.PlayerATC{AirspaceCleared: true, ClearedAltFt: 6000})
		p := off(field, 60, 20*1852)
		for _, ft := range []float64{6000, 6000, 6150, 6150, 6150, 6150, 6150} {
			playerAt(h, p, ft, 240, 200, false)
		}
		one(traffic.ViolationLevelBust, 0)
		for range 5 {
			playerAt(h, p, 6400, 240, 200, false)
		}
		if ev := one(traffic.ViolationLevelBust, 1); len(ev) == 1 && math.Abs(ev[0].Value-400) > 5 {
			t.Errorf("%.0f ft off, want 400", ev[0].Value)
		}
	})

	t.Run("speed", func(t *testing.T) {
		reset()
		h.World.SetPlayerATC(world.PlayerATC{AirspaceCleared: true, Rules: "VFR"})
		p := off(field, 60, 25*1852)
		for range 8 {
			playerAt(h, p, 6000, 240, 330, false)
		}
		one(traffic.ViolationSpeed, 1)
		reset()
		h.World.SetPlayerATC(world.PlayerATC{AirspaceCleared: true, Rules: "VFR"})
		for range 8 {
			playerAt(h, p, 12000, 240, 330, false)
		}
		one(traffic.ViolationSpeed, 0)
		// Exempt (authorised): none.
		h.World.SetPlayerATC(world.PlayerATC{AirspaceCleared: true, Rules: "VFR", SpeedExempt: true})
		for range 8 {
			playerAt(h, p, 6000, 240, 330, false)
		}
		one(traffic.ViolationSpeed, 0)
	})

	for _, r := range l.Runways {
		t.Run("runway "+r.Name(), func(t *testing.T) {
			reset()
			a, b := r.Primary.Threshold, r.Secondary.Threshold
			hdg := calc.BearingDegrees(a.Lat, a.Lon, b.Lat, b.Lon)
			lat, lon := calc.IntermediatePoint(a.Lat, a.Lon, b.Lat, b.Lon, 0.5)
			mid := airport.LatLon{Lat: lat, Lon: lon}
			for range 3 {
				playerAt(h, mid, gnd, hdg, 0, true)
			}
			if ev := one(traffic.ViolationRunwayIncursion, 1); len(ev) == 1 && ev[0].Severity != traffic.SeveritySerious {
				t.Errorf("on the runway: %s", ev[0].Severity)
			}
			// Cleared for take-off on it: none.
			reset()
			// On the ground when cleared (airborne off the runway ends a
			// take-off clearance).
			playerAt(h, home, gnd, 0, 0, true)
			h.World.ClearPlayer(world.PlayerClearance{ICAO: "LKPR", Runway: r.Primary.Name, Phase: world.PlayerTakeoff})
			for range 3 {
				playerAt(h, mid, gnd, hdg, 0, true)
			}
			one(traffic.ViolationRunwayIncursion, 0)
		})
	}

	t.Run("stopBar", func(t *testing.T) {
		reset()
		b, err := h.World.Do(http.MethodGet, "/api/lighting?icao=LKPR", nil)
		if err != nil {
			t.Fatal(err)
		}
		var lv world.LightingView
		if err := json.Unmarshal(b, &lv); err != nil {
			t.Fatal(err)
		}
		g, err := airport.BuildGraph(l)
		if err != nil {
			t.Fatal(err)
		}
		var bar *world.StopBarLight
		for i, s := range lv.StopBars {
			hs := g.Nodes[s.Node].HoldShort
			if s.Lit && hs != nil && hs.Offset > 0 && l.Runways[hs.Runway].Name() == "06/24" {
				bar = &lv.StopBars[i]
				break
			}
		}
		if bar == nil {
			t.Fatal("no lit stop bar on 06/24")
		}
		hs := g.Nodes[bar.Node].HoldShort
		r := l.Runways[hs.Runway]
		ra, rb := r.Primary.Threshold, r.Secondary.Threshold
		f := hs.FromPrimary / calc.HaversineMeters(ra.Lat, ra.Lon, rb.Lat, rb.Lon)
		lat, lon := calc.IntermediatePoint(ra.Lat, ra.Lon, rb.Lat, rb.Lon, f)
		hdg := calc.BearingDegrees(bar.Position.Lat, bar.Position.Lon, lat, lon)
		// From 20 m short of the line to 10 m past it at about 4 kt.
		for d := -20.0; d <= 10; d += 2 {
			playerAt(h, noseAt(off(bar.Position, hdg, d), hdg), gnd, hdg, 4, true)
		}
		one(traffic.ViolationStopBar, 1)
		if ev := one(traffic.ViolationRunwayIncursion, 1); len(ev) == 1 && ev[0].Severity != traffic.SeverityMajor {
			t.Errorf("past the holding point: %s", ev[0].Severity)
		}
	})

	t.Run("taxiRoute", func(t *testing.T) {
		reset()
		g, err := airport.BuildGraph(l)
		if err != nil {
			t.Fatal(err)
		}
		var at airport.LatLon
		var name string
		var hdg float64
	find:
		for i, adj := range g.Adj {
			for _, e := range adj {
				if e.Name == "" || e.Length < 80 || e.AlongRunway {
					continue
				}
				a, b := g.Nodes[i].Position, g.Nodes[e.To].Position
				lat, lon := calc.IntermediatePoint(a.Lat, a.Lon, b.Lat, b.Lon, 0.5)
				p := airport.LatLon{Lat: lat, Lon: lon}
				loc, ok := airport.Locate(airport.LocateQuery{Position: p, OnGround: true}, []*airport.Layout{l})
				if ok && loc.Feature == airport.OnTaxiway && strings.EqualFold(loc.Name, e.Name) && loc.Meters == 0 && g.RunwayAt(p, 100) < 0 {
					at, name, hdg = p, e.Name, calc.BearingDegrees(a.Lat, a.Lon, b.Lat, b.Lon)
					break find
				}
			}
		}
		if name == "" {
			t.Fatal("no taxiway to test on")
		}
		h.World.SetPlayerATC(world.PlayerATC{TaxiICAO: "LKPR", TaxiRoute: []string{name}})
		for range 15 {
			playerAt(h, at, gnd, hdg, 10, true)
		}
		one(traffic.ViolationTaxiRoute, 0)
		h.World.SetPlayerATC(world.PlayerATC{TaxiICAO: "LKPR", TaxiRoute: []string{"ZZ"}})
		for range 15 {
			playerAt(h, at, gnd, hdg, 10, true)
		}
		one(traffic.ViolationTaxiRoute, 1)
	})

	t.Run("off", func(t *testing.T) {
		reset()
		if err := h.World.SetViolationOps(nil); err != nil {
			t.Fatal(err)
		}
		lat, lon := calc.IntermediatePoint(l.Runways[0].Primary.Threshold.Lat, l.Runways[0].Primary.Threshold.Lon, l.Runways[0].Secondary.Threshold.Lat, l.Runways[0].Secondary.Threshold.Lon, 0.5)
		for range 5 {
			playerAt(h, airport.LatLon{Lat: lat, Lon: lon}, gnd, 0, 0, true)
		}
		for range 8 {
			playerAt(h, off(field, 60, 3*1852), gnd+2000, 240, 330, false)
		}
		if n := len(h.World.Violations(0)); n != 0 {
			t.Errorf("%d events with violations off", n)
		}
	})
}
