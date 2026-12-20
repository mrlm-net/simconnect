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

// TestRemovedArrivalLeavesHolds (VECTOR.PRO #122 a): a departure of the
// player's holding short at XBAK, its line-up held for an arrival on the
// runway ("hold position", departHeld). The arrival is removed (as the
// schedule takes out a flight stuck in its rollout): the departure is no
// longer held for it, and lines up when cleared again.
func TestRemovedArrivalLeavesHolds(t *testing.T) {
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
	h.Advance(2 * time.Second)
	const dep, arr = "MTD1", "MTA1"
	give := func(tail, action string) {
		t.Helper()
		v, ok := h.Aircraft(tail)
		if !ok {
			t.Fatalf("%s: no %s", action, tail)
		}
		if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/%s", v.ID, action), nil); err != nil {
			t.Fatalf("%s %s: %v", tail, action, err)
		}
	}
	state := func(tail string) string {
		v, _ := h.Aircraft(tail)
		return v.State
	}
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "departure", Tail: dep, Stand: at.standFor("departure"), ICAO: at.icao, Runway: at.runway, Model: at.title}); err != nil {
		t.Fatal(err)
	}
	taxied := false
	if !h.Until(20*time.Minute, func() bool {
		if !taxied && state(dep) == "taxiing" {
			give(dep, "taxi") // the player's from here
			taxied = true
		}
		return state(dep) == "holding short"
	}) {
		t.Fatalf("%s never held short (%s)", dep, state(dep))
	}
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", Tail: arr, Stand: at.standFor("arrival"), ICAO: at.icao, Runway: at.runway, Model: at.title, InjectApproach: true, SpawnNm: 3}); err != nil {
		t.Fatal(err)
	}
	if !h.Until(10*time.Minute, func() bool { s := state(arr); return s == "rollout" }) {
		t.Fatalf("%s never rolled out (%s)", arr, state(arr))
	}
	give(dep, "lineup")
	v, _ := h.Aircraft(dep)
	t.Logf("%s after lineup with %s in rollout: %s, departHeld %q", dep, arr, v.State, v.DepartHeld)
	a, _ := h.Aircraft(arr)
	if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/remove", a.ID), nil); err != nil {
		t.Fatal(err)
	}
	h.Advance(time.Second)
	v, _ = h.Aircraft(dep)
	if v.DepartHeld == arr {
		t.Errorf("%s removed: %s still departHeld for it", arr, dep)
	}
	give(dep, "lineup")
	if !h.Until(time.Minute, func() bool { s := state(dep); return s == "lining up" || s == "lined up" }) {
		v, _ := h.Aircraft(dep)
		t.Errorf("%s removed: %s %s, departHeld %q, a minute after cleared again", arr, dep, v.State, v.DepartHeld)
	}
	if t.Failed() {
		for _, l := range strings.Split(log.String(), "\n") {
			if strings.Contains(l, dep) || strings.Contains(l, arr) {
				t.Log(l)
			}
		}
	}
}
