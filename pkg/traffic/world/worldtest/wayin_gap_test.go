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

// wayInGapTitle is the aircraft of TestWayInStreamReleasesIntoGap.
const wayInGapTitle = "FSLTL_DHC6_WIA-Winair"

// TestWayInStreamReleasesIntoGap (VECTOR.PRO #148 a, the ask's own test):
// at TFFJ landing 10, a departure on 1W, calling 3 minutes into a stream
// of arrivals every 90 s for 20 minutes, is airborne within those 20
// minutes. Parked arrivals are taken off their stands for the next (TFFJ
// has a few for the type); one with no stand free is not spawned, and
// counted. Where its data is present only (hasTFFJ).
func TestWayInStreamReleasesIntoGap(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	data := hasTFFJ(t)
	const (
		rwy    = "10"
		stand  = "1W"
		stream = 20 * time.Minute
		every  = 90 * time.Second
		calls  = 3 * time.Minute
	)
	log := &lockedBuf{}
	o := Options{DataDir: data, ICAO: "TFFJ", Manual: true, FrameRate: 10,
		AircraftTitles: append(slices.Clone(DefaultAircraftTitles), wayInGapTitle)}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.SetUser(func(u *Object) { u.Lat, u.AltFt, u.OnGround, u.GroundKts = u.Lat+1.5, 35000, false, 450 })
	_, end, ok := h.Layout.RunwayEnd(rwy)
	if !ok {
		t.Fatalf("no runway %s at TFFJ", rwy)
	}
	wx := nav.StaticWeather(math.Mod(end.Heading+360, 360), 5, 9999, 100, 25, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway("TFFJ", rwy)
	h.Advance(2 * time.Second)
	idx, err := h.Layout.ParkingIndex(stand)
	if err != nil {
		t.Fatal(err)
	}
	noStand := 0
	spawn := func(r world.SpawnRequest) {
		t.Helper()
		if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
			if r.Kind == "arrival" && strings.Contains(err.Error(), "no free suitable stand") {
				noStand++
				return
			}
			t.Fatalf("%s %s: %v", r.Kind, r.Tail, err)
		}
	}
	spawn(world.SpawnRequest{Kind: "departure", ICAO: "TFFJ", Tail: "WIA363", Runway: rwy, Stand: idx, Model: wayInGapTitle, PushInMin: calls.Minutes()})
	start := h.Clock.Now()
	next, n := start, 0
	airborne := time.Duration(-1)
	var seen []string // WIA363's state, request and departHeld as they changed
	last := ""
	h.Until(stream, func() bool {
		now := h.Clock.Now()
		if !now.Before(next) {
			n++
			spawn(world.SpawnRequest{Kind: "arrival", ICAO: "TFFJ", Tail: fmt.Sprintf("WIA%d", 500+n), Runway: rwy, Stand: -1, Model: wayInGapTitle, InjectApproach: true})
			next = next.Add(every)
		}
		for _, a := range h.World.Snapshot().Aircraft {
			if a.Kind == "arrival" && a.State == "parked" {
				if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/remove", a.ID), nil); err != nil {
					t.Fatalf("remove %s: %v", a.Tail, err)
				}
			}
		}
		v, ok := h.Aircraft("WIA363")
		if !ok {
			return false
		}
		if s := fmt.Sprintf("%s/%s/%s", v.State, v.Request, v.DepartHeld); s != last {
			last = s
			seen = append(seen, fmt.Sprintf("%.1f min %s", now.Sub(start).Minutes(), s))
		}
		if !v.OnGround && (v.State == "departing" || v.State == "complete") {
			airborne = now.Sub(start)
			return true
		}
		return false
	})
	if airborne < 0 {
		v, _ := h.Aircraft("WIA363")
		t.Fatalf("WIA363 not airborne in %s of arrivals every %s (%d spawned, %d with no stand; state %s, departHeld %q, groundHeld %q)\n%s\n%s",
			stream, every, n, noStand, v.State, v.DepartHeld, v.GroundHeld, strings.Join(seen, "\n"), log.String())
	}
	t.Logf("WIA363 airborne %s into the stream (%d arrivals, %d with no stand)", airborne.Round(time.Second), n, noStand)
}
