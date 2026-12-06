package worldtest

import (
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// fieldDir is the data root with icao's layout, or skips: <DataDir>/<ICAO>.
func fieldDir(t *testing.T, icao string) string {
	t.Helper()
	d := dataDir(t)
	if _, err := os.Stat(filepath.Join(d, icao, "layout.json")); err != nil {
		t.Skipf("no %s data at %s", icao, d)
	}
	return d
}

// TestVacateOfferedIsTaken (VECTOR.PRO #111): an arrival landed by the
// player's tower is offered "vacate" only with an exit ahead it can take,
// on the sides ControlView.vacateSides names; each side offered is taken,
// and the arrival then leaves the runway. Before, at TFFJ a Twin Otter for
// stand 3P told "vacate left via B" stopped on the runway in rollout for
// good (its vacate stop short of where it is clear of it), and LOWI and
// TNCM offered sides refused "none on the left" or "no route".
func TestVacateOfferedIsTaken(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	for _, c := range []struct{ icao, rwy, title, stand string }{
		{"TFFJ", "28", "FSLTL_DHC6_WIA-Winair", "3P"},
		{"TNCM", "10", "FSLTL_FAIB_A320_SmartWings_CzechAirlinesLivery", ""},
		{"LOWI", "26", "FSLTL_FAIB_A320_SmartWings_CzechAirlinesLivery", ""},
	} {
		t.Run(c.icao, func(t *testing.T) {
			log := &lockedBuf{}
			o := Options{DataDir: fieldDir(t, c.icao), ICAO: c.icao, Manual: true, FrameRate: 10,
				AircraftTitles: append(slices.Clone(DefaultAircraftTitles), c.title)}
			o.World.Output = log
			t.Cleanup(func() {
				if t.Failed() || t.Skipped() {
					t.Logf("engine log:\n%s", log.String())
				}
			})
			h, err := Start(o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(h.Close)
			h.SetUser(func(u *Object) { u.Lat, u.AltFt, u.OnGround, u.GroundKts = u.Lat+1.5, 35000, false, 450 })
			_, end, _ := h.Layout.RunwayEnd(c.rwy)
			wx := nav.StaticWeather(math.Mod(end.Heading+360, 360), 5, 9999, 100, 25, 1013)
			h.World.SetWeather(&wx)
			h.World.UseRunway(c.icao, c.rwy)
			h.World.SetStaffed([]world.StaffedStation{{ICAO: c.icao, Position: "tower"}})
			h.Advance(2 * time.Second)
			const arr = "WIA111"
			stand := -1
			if c.stand != "" {
				if stand, _ = h.Layout.ParkingIndex(c.stand); stand < 0 {
					t.Skipf("no stand %s", c.stand)
				}
			}
			r := world.SpawnRequest{Kind: "arrival", Tail: arr, ICAO: c.icao, Runway: c.rwy, Model: c.title, Stand: stand, Gates: true, InjectApproach: true, SpawnNm: 6, Procedure: true}
			if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
				t.Fatal(err)
			}
			var v world.ControlView
			landed := false
			if !h.Until(20*time.Minute, func() bool {
				v, _ = h.Aircraft(arr)
				if v.Manual && !landed && slices.Contains(v.Actions, "land") {
					landed = true
					h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/land", v.ID), nil)
				}
				return v.State == "rollout"
			}) {
				t.Skipf("never rolling out (not this test's case): %s on %s", v.State, v.ATC)
			}
			told := false
			off := h.Until(10*time.Minute, func() bool {
				v, _ = h.Aircraft(arr)
				if slices.Contains(v.Actions, "vacate") != (len(v.VacateSides) > 0) {
					t.Errorf("vacate offered %v with sides %v", v.Actions, v.VacateSides)
				}
				if v.State == "rollout" && !told && len(v.VacateSides) > 0 {
					told = true
					for _, side := range v.VacateSides {
						if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/vacate?side=%s", v.ID, side), nil); err != nil {
							t.Errorf("vacate %s offered %v, refused: %v", side, v.VacateSides, err)
						}
					}
				}
				return v.State != "rollout" && v.State != "landing"
			})
			if !off {
				t.Errorf("%s still on the runway 10 minutes after landing: %s at %.0f kt (told to vacate: %v)", arr, v.State, v.GroundSpeed, told)
			}
		})
	}
}
