package world

import (
	"net/http"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestViolationOpsConfig: what is refused (nothing changes), off is none,
// the shares by mode and level and the host's, the player's thresholds'
// defaults and overrides, the API.
func TestViolationOpsConfig(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	two := 2.0
	for _, bad := range []*ViolationOps{
		{Mode: "often"},
		{Mode: traffic.ViolationsRandom, Level: "hard"},
		{Mode: traffic.ViolationsScripted, Errors: map[traffic.ViolationKind]AIErrorSetting{traffic.ViolationSpeed: {}}},
		{Mode: traffic.ViolationsScripted, Errors: map[traffic.ViolationKind]AIErrorSetting{traffic.ViolationLevelBust: {Share: &two}}},
		{Mode: traffic.ViolationsScripted, Player: &PlayerChecks{Off: []traffic.ViolationKind{traffic.ViolationWrongTurn}}},
		{Mode: traffic.ViolationsScripted, Player: &PlayerChecks{LevelBustFt: -1}},
	} {
		if err := w.SetViolationOps(bad); err == nil {
			t.Errorf("%+v taken", bad)
		}
	}
	if w.ViolationOps() != nil {
		t.Fatal("a refused config set")
	}
	for _, off := range []*ViolationOps{nil, {Mode: traffic.ViolationsOff, Errors: map[traffic.ViolationKind]AIErrorSetting{traffic.ViolationLevelBust: {Flights: []string{"CSA1"}}}}} {
		if err := w.SetViolationOps(off); err != nil || w.ViolationOps() != nil || w.ViolationOpsNow().Mode != traffic.ViolationsOff {
			t.Errorf("%+v: not off", off)
		}
	}
	// Random by level; one kind off, one the host's.
	half := 0.5
	if err := w.SetViolationOps(&ViolationOps{Mode: traffic.ViolationsRandom, Level: traffic.WxSimulation, Errors: map[traffic.ViolationKind]AIErrorSetting{
		traffic.ViolationWrongTurn: {Off: true}, traffic.ViolationLevelBust: {Share: &half}}, Player: &PlayerChecks{LevelBustFt: 300}}); err != nil {
		t.Fatal(err)
	}
	v := w.ViolationOpsNow()
	if s := v.SharesInUse; s[traffic.ViolationWrongTurn] != 0 || s[traffic.ViolationLevelBust] != 0.5 || s[traffic.ViolationRunwayIncursion] != traffic.AIErrorShare(traffic.ViolationRunwayIncursion, traffic.WxSimulation) {
		t.Errorf("shares %v", s)
	}
	if c := v.Checks; c == nil || c.LevelBustFt != 300 || c.LevelBustSec != traffic.LevelBustSec || c.SpeedLimitKts != 250 || len(c.Classes) != len(traffic.ControlledClasses) {
		t.Errorf("checks %+v", c)
	}
	// Scripted: none but the flights named.
	if err := w.SetViolationOps(&ViolationOps{Mode: traffic.ViolationsScripted, Errors: map[traffic.ViolationKind]AIErrorSetting{traffic.ViolationLevelBust: {Flights: []string{" csa1 "}}}}); err != nil {
		t.Fatal(err)
	}
	x := w.st.core.violations()
	if x.chance(traffic.ViolationRunwayIncursion, "CSA2") || !x.chance(traffic.ViolationLevelBust, "CSA1") || x.chance(traffic.ViolationLevelBust, "CSA2") {
		t.Error("scripted chances")
	}
	x.madeBy(traffic.ViolationLevelBust, "CSA1")
	if x.chance(traffic.ViolationLevelBust, "CSA1") {
		t.Error("made twice")
	}
	// The API.
	if _, err := w.Do(http.MethodPut, "/api/violation-ops", map[string]any{"mode": "loud"}); err == nil {
		t.Error("PUT a bad mode taken")
	}
	if _, err := w.Do(http.MethodPut, "/api/violation-ops", map[string]any{"mode": "random", "level": "fun"}); err != nil {
		t.Fatal(err)
	}
	if c := w.ViolationOps(); c == nil || c.Mode != traffic.ViolationsRandom || c.Level != traffic.WxFun {
		t.Errorf("PUT: %+v", c)
	}
	if _, err := w.Do(http.MethodPut, "/api/violations/player", map[string]any{"clearedFL": 120, "taxiRoute": []string{" a ", "f"}, "taxiIcao": "lkpr"}); err != nil {
		t.Fatal(err)
	}
	if p := w.ViolationOpsNow().PlayerATC; p.ClearedFL != 120 || p.TaxiICAO != "LKPR" || len(p.TaxiRoute) != 2 || p.TaxiRoute[0] != "A" {
		t.Errorf("player ATC %+v", p)
	}
	id := x.record(ViolationEvent{Kind: traffic.ViolationSpeed, Callsign: "Player", Player: true})
	x.record(ViolationEvent{Kind: traffic.ViolationAirspace, Callsign: "Player", Player: true})
	if ev := w.Violations(id); len(ev) != 1 || ev[0].Kind != traffic.ViolationAirspace {
		t.Errorf("since %d: %+v", id, ev)
	}
	if b, err := w.Do(http.MethodGet, "/api/violations?since=0", nil); err != nil || len(b) < 10 {
		t.Errorf("GET /api/violations: %s %v", b, err)
	}
}

// TestPastHoldLine: a point on the runway side of a holding point's line
// is past it, one on the taxiway side not (LKPR's test layout, every
// holding point with its offset).
func TestPastHoldLine(t *testing.T) {
	g, err := airport.BuildGraph(lkprTestLayout(t))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for i, nd := range g.Nodes {
		hs := nd.HoldShort
		if hs == nil || hs.Offset <= 0 {
			continue
		}
		r := g.Layout.Runways[hs.Runway]
		a, b := r.Primary.Threshold, r.Secondary.Threshold
		f := hs.FromPrimary / r.Length
		lat, lon := a.Lat+(b.Lat-a.Lat)*f, a.Lon+(b.Lon-a.Lon)*f
		toward := func(m float64) airport.LatLon {
			k := m / hs.Offset
			return airport.LatLon{Lat: nd.Position.Lat + (lat-nd.Position.Lat)*k, Lon: nd.Position.Lon + (lon-nd.Position.Lon)*k}
		}
		id := airport.NodeID(i)
		if !pastHoldLine(g, id, toward(8), 2) || pastHoldLine(g, id, toward(-8), 2) || pastHoldLine(g, id, toward(1), 2) {
			t.Errorf("node %d (%s, %.0f m off)", i, r.Name(), hs.Offset)
		}
		n++
	}
	if n == 0 {
		t.Fatal("no holding points")
	}
}
