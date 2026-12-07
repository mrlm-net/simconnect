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

// TestGatedArrivalReleasedTaxis (VECTOR.PRO #109): an arrival spawned
// gated (as the game's are), landed by the player's tower and handed to
// ground, which nobody staffs, is cleared to taxi in by the AI's ground and
// reaches its stand. Before, it stood "awaiting taxi" for good: nothing
// clears a gated arrival once it is automatic (LKPR AUA1752, 17 minutes).
func TestGatedArrivalReleasedTaxis(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	at := meetXBAK
	log := &lockedBuf{}
	o := Options{DataDir: backtrackFieldDir(t), ICAO: at.icao, Manual: true, FrameRate: 10,
		AircraftTitles: append(slices.Clone(DefaultAircraftTitles), at.title)}
	o.World.Output = log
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
	h.World.SetStaffed([]world.StaffedStation{{ICAO: at.icao, Position: "tower"}})
	h.Advance(2 * time.Second)
	const arr = "MTA9"
	r := world.SpawnRequest{Kind: "arrival", Tail: arr, ICAO: at.icao, Runway: at.runway, Model: at.title, Stand: at.standFor("arrival"), Gates: true, InjectApproach: true}
	if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
		t.Fatal(err)
	}
	gave := map[string]bool{}
	var v world.ControlView
	if !h.Until(30*time.Minute, func() bool {
		v, _ = h.Aircraft(arr)
		for _, a := range []string{"approach", "land", "handoff"} {
			if v.Manual && !gave[v.State+a] && slices.Contains(v.Actions, a) {
				gave[v.State+a] = true
				if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/%s", v.ID, a), nil); err != nil {
					t.Logf("%s %s: %v", arr, a, err)
				}
			}
		}
		return v.State == "awaiting taxi" && !v.Manual || v.State == "taxiing" && !v.Manual
	}) {
		t.Fatalf("never handed off the runway to the AI's ground: %s on %s, manual %v", v.State, v.ATC, v.Manual)
	}
	if !h.Until(5*time.Minute, func() bool {
		v, _ = h.Aircraft(arr)
		return v.State == "parking" || v.State == "parked" || v.Done
	}) {
		t.Errorf("%s with the AI's ground: %s on %s, never taxied in", arr, v.State, v.ATC)
	}
	if !h.Said(arr, "taxi") {
		t.Errorf("ground never cleared %s to taxi", arr)
	}
}
