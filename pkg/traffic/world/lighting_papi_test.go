package world

import (
	"testing"
)

// TestLightingPAPIByDay (VECTOR.PRO #149): nobody working the tower, by
// day in good visibility the end landed on has its PAPI on and its other
// four systems off (EASA CS-ADR-DSN Issue 2, CS ADR-DSN.M.645(c)(1): "The
// system should be suitable for both day and night operations"); an end
// not landed on has all five off; a player's switch still wins.
func TestLightingPAPIByDay(t *testing.T) {
	w, cc, g := lightingCenter(t, lightDay, nil)
	landing := map[string]bool{}
	for _, e := range cc.runwaysInUse(g, true) {
		landing[e.Name] = true
	}
	if len(landing) == 0 {
		t.Fatal("no end landed on")
	}
	v := cc.lighting(g)
	for _, r := range v.Runways {
		if r.Needed {
			t.Errorf("%s needed by day in good visibility", r.End)
		}
		for _, s := range r.Systems {
			want := s.System == LightPAPI && landing[r.End]
			if s.On != want || s.Step != 0 {
				t.Errorf("%s %s: %+v, want on %v", r.End, s.System, s, want)
			}
		}
	}
	var end string
	for e := range landing {
		end = e
	}
	w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "tower"}})
	off := false
	if _, err := cc.switchLighting(g, LightingSwitch{Runway: end, System: LightPAPI, On: &off}, ""); err != nil {
		t.Fatal(err)
	}
	if p := system(endLights(t, cc.lighting(g), end), LightPAPI); p.On || !p.Set {
		t.Errorf("%s PAPI switched off by the player's tower: %+v", end, p)
	}
}
