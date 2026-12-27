package vfr

import (
	"encoding/json"
	"testing"
)

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]Level{
		"fun": LevelFun, " Simulation ": LevelSimulation, "STANDARD": LevelStandard,
		"": LevelStandard, "hard": LevelStandard, "arcade": LevelStandard,
	} {
		if got := ParseLevel(in); got != want {
			t.Errorf("ParseLevel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLevelAssists(t *testing.T) {
	fun, std, sim := LevelFun.Assists(), LevelStandard.Assists(), LevelSimulation.Assists()
	if !fun.Guidance || !fun.APSteer || !std.Guidance || !std.APSteer {
		t.Errorf("fun %+v, standard %+v: all aids expected", fun, std)
	}
	if sim.Guidance || sim.APSteer {
		t.Errorf("simulation %+v: no cues, no steering expected", sim)
	}
	// From fun to simulation the radii tighten.
	if !(fun.LegSwitchRadiusNM > std.LegSwitchRadiusNM && std.LegSwitchRadiusNM > sim.LegSwitchRadiusNM && sim.LegSwitchRadiusNM > 0) {
		t.Errorf("leg switch radii %v %v %v", fun.LegSwitchRadiusNM, std.LegSwitchRadiusNM, sim.LegSwitchRadiusNM)
	}
	if !(fun.PassRadiusNM > std.PassRadiusNM && std.PassRadiusNM > sim.PassRadiusNM && sim.PassRadiusNM > 0) {
		t.Errorf("pass radii %v %v %v", fun.PassRadiusNM, std.PassRadiusNM, sim.PassRadiusNM)
	}
	if fun.MaxInterceptDeg < std.MaxInterceptDeg || sim.MaxInterceptDeg <= 0 {
		t.Errorf("intercepts %v %v %v", fun.MaxInterceptDeg, std.MaxInterceptDeg, sim.MaxInterceptDeg)
	}
	if Level("bogus").Assists() != std {
		t.Error("an unknown level's assists are not standard's")
	}
}

func TestAssistsApplyToNavigator(t *testing.T) {
	n := NewNavigator(testRoute())
	LevelFun.Assists().ApplyTo(n)
	if n.ArriveNM != 1.0 {
		t.Fatalf("ArriveNM %v", n.ArriveNM)
	}
	Assists{}.ApplyTo(n)
	if n.ArriveNM != 1.0 {
		t.Fatal("a zero radius changed the navigator")
	}
	// The fun radius reaches B 0.85 NM away, before the turn lead.
	a, b := n.Route.Waypoints[0], n.Route.Waypoints[1]
	n.Update(pos(a.Lat, a.Lon, 100))
	lat, lon := at(b.Lat, b.Lon, -0.6, 0.6)
	if g := n.Update(pos(lat, lon, 60)); g.Leg != 2 {
		t.Fatalf("fun radius: %+v", g)
	}
}

func TestLevelJSON(t *testing.T) {
	b, err := json.Marshal(struct {
		Level   Level   `json:"level"`
		Assists Assists `json:"assists"`
	}{LevelSimulation, LevelSimulation.Assists()})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"level":"simulation","assists":{"guidance":false,"apSteer":false,"legSwitchRadiusNM":0.3,"maxInterceptDeg":30,"passRadiusNM":0.25,"scoreLeniency":0}}`
	if string(b) != want {
		t.Errorf("JSON %s, want %s", b, want)
	}
}
