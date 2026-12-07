package worldtest

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestHandoffOfferedOnlyWhileDue (VECTOR.PRO #110): a departure the
// player's tower and departure work, given line-up and take-off and never
// handed over by the player: whenever ControlView offers "handoff" the
// engine takes it, and once the departure is handed to departure (at the
// latest by the tower itself as it goes to the simulator's AI) nothing
// offers it any more. Before, a handoff that fell due on the departure's
// last event stayed offered and was refused "nothing to hand over".
func TestHandoffOfferedOnlyWhileDue(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	at := meetXBAK
	o := Options{DataDir: backtrackFieldDir(t), ICAO: at.icao, Manual: true, FrameRate: 10,
		AircraftTitles: append(slices.Clone(DefaultAircraftTitles), at.title)}
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.SetUser(func(u *Object) { u.Lat, u.AltFt, u.OnGround, u.GroundKts = u.Lat+1.5, 35000, false, 450 })
	_, end, _ := h.Layout.RunwayEnd(at.runway)
	wx := nav.StaticWeather(math.Mod(end.Heading+360, 360), 5, 9999, 100, 25, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway(at.icao, at.runway)
	h.World.SetStaffed([]world.StaffedStation{{ICAO: at.icao, Position: "tower"}, {ICAO: at.icao, Position: "departure"}, {ICAO: at.icao, Position: "approach"}})
	h.Advance(2 * time.Second)
	const dep = "MTD7"
	r := world.SpawnRequest{Kind: "departure", Tail: dep, ICAO: at.icao, Runway: at.runway, Model: at.title, Stand: 3}
	if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
		t.Fatal(err)
	}
	gave := map[string]bool{}
	var v world.ControlView
	done := h.Until(30*time.Minute, func() bool {
		v, _ = h.Aircraft(dep)
		for _, a := range []string{"lineup", "takeoff"} {
			if v.Manual && !gave[a] && slices.Contains(v.Actions, a) {
				gave[a] = true
				if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/%s", v.ID, a), nil); err != nil {
					t.Logf("%s %s: %v", dep, a, err)
				}
			}
		}
		return v.State == "complete"
	})
	if !done {
		t.Fatalf("%s never airborne and handed over: %s on %s", dep, v.State, v.ATC)
	}
	h.Advance(5 * time.Second)
	v, _ = h.Aircraft(dep)
	if slices.Contains(v.Actions, "handoff") {
		_, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/handoff", v.ID), nil)
		t.Errorf("complete on %s, still offered %v; handoff: %v", v.ATC, v.Actions, err)
	}
}
