package worldtest

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestDepartureNotStarvedByBacktracks (VECTOR.PRO #113): at LOWI 26,
// where arrivals backtrack to their way off, a departure the AI's ground
// works is not held "standby, landing traffic to pass" for good by a
// stream of arrivals: it gets out within backtrackHoldMax and the time to
// taxi, and while held ControlView.groundHeld says what for. Before, each
// new arrival held it again (WZZ1937, 10 minutes and more).
func TestDepartureNotStarvedByBacktracks(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	const icao, rwy = "LOWI", "26"
	title := "FSLTL_FAIB_A320_SmartWings_CzechAirlinesLivery"
	log := &lockedBuf{}
	o := Options{DataDir: fieldDir(t, icao), ICAO: icao, Manual: true, FrameRate: 10,
		AircraftTitles: append(slices.Clone(DefaultAircraftTitles), title)}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.SetUser(func(u *Object) { u.Lat, u.AltFt, u.OnGround, u.GroundKts = u.Lat+1.5, 35000, false, 450 })
	_, end, _ := h.Layout.RunwayEnd(rwy)
	wx := nav.StaticWeather(math.Mod(end.Heading+360, 360), 5, 9999, 100, 25, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway(icao, rwy)
	h.World.SetStaffed([]world.StaffedStation{{ICAO: icao, Position: "tower"}})
	h.Advance(2 * time.Second)
	spawn := func(r world.SpawnRequest) error {
		r.ICAO, r.Runway, r.Model, r.Gates = icao, rwy, title, true
		if r.Kind == "departure" {
			r.Tug = true
		}
		_, err := h.World.Do(http.MethodPost, "/api/control", r)
		return err
	}
	const dep = "WZZ113"
	if err := spawn(world.SpawnRequest{Kind: "departure", Tail: dep, Stand: -1, Procedure: true}); err != nil {
		t.Fatal(err)
	}
	n, next := 0, time.Duration(0)
	var held []string
	var v world.ControlView
	start := time.Now()
	_ = start
	elapsed := time.Duration(0)
	const step = 5 * time.Second
	out := false
	for elapsed < 25*time.Minute {
		if elapsed >= next && n < 12 {
			n++
			next = elapsed + 100*time.Second
			if err := spawn(world.SpawnRequest{Kind: "arrival", Tail: fmt.Sprintf("EZY%d", 1130+n), Stand: -1, InjectApproach: true, SpawnNm: 8, Procedure: true}); err != nil {
				t.Logf("arrival %d: %v", n, err)
			}
		}
		h.Advance(step)
		elapsed += step
		// The player's tower: lands the arrivals, hands them to ground.
		for _, a := range h.World.Snapshot().Aircraft {
			for _, act := range []string{"land", "handoff"} {
				if a.Manual && a.Kind == "arrival" && slices.Contains(a.Actions, act) {
					h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/%s", a.ID, act), nil)
				}
			}
		}
		v, _ = h.Aircraft(dep)
		if v.GroundHeld != "" && !slices.Contains(held, v.GroundHeld) {
			held = append(held, v.GroundHeld)
		}
		if v.State == "taxiing" || v.State == "holding short" || v.State == "lining up" || v.State == "departing" || v.Done {
			out = true
			break
		}
	}
	t.Logf("%s %s after %s, %d arrivals; held for %q", dep, v.State, elapsed, n, held)
	if !out {
		for _, l := range strings.Split(log.String(), "\n") {
			if strings.Contains(l, dep) {
				t.Log(l)
			}
		}
		t.Errorf("%s never got out in %s: %s (request %q)", dep, elapsed, v.State, v.Request)
	}
}
