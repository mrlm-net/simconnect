package worldtest

import (
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// startParked starts LKPR at 05:00 local (the aprons full) with parked
// aircraft on or off.
func startParked(t *testing.T, on bool) *Harness {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the World")
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10, Seed: 1745,
		Start: time.Date(2026, 1, 14, 4, 0, 0, 0, time.UTC), World: world.Options{Parked: on}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.Advance(2 * time.Second)
	return h
}

// TestParkedOnTheStands: GET /api/parked lists the parked aircraft, each
// placed on its stand's line, facing its heading, and GET /api/stands has
// their stands held; the same again for the same airport and time.
func TestParkedOnTheStands(t *testing.T) {
	h := startParked(t, true)
	list, err := h.World.Parked("LKPR")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 10 {
		t.Fatalf("%d parked at LKPR at 05:00", len(list))
	}
	for _, p := range list {
		s := h.Layout.Parking[p.Stand]
		if p.Label != s.Label() || p.Heading != s.Heading || p.ICAO != "LKPR" {
			t.Errorf("%+v on %s (heading %.0f)", p, s.Label(), s.Heading)
		}
		d := calc.HaversineMeters(s.Position.Lat, s.Position.Lon, p.Position.Lat, p.Position.Lon)
		if d > s.Radius {
			t.Errorf("%s %s %.1f m from the stand's centre, radius %.1f m", p.Label, p.Type, d, s.Radius)
		}
		// On the stand's line: across it within the stand rules' moves.
		brg := calc.BearingDegrees(s.Position.Lat, s.Position.Lon, p.Position.Lat, p.Position.Lon)
		if across := math.Abs(d * math.Sin((brg-s.Heading)*math.Pi/180)); across > 1 {
			t.Errorf("%s %s %.1f m off the stand's line", p.Label, p.Type, across)
		}
	}
	var stands []struct {
		Index  int    `json:"index"`
		Owner  string `json:"owner"`
		Parked bool   `json:"parked"`
	}
	if err := h.World.Get("/api/stands?icao=LKPR", &stands); err != nil {
		t.Fatal(err)
	}
	held := map[int]bool{}
	for _, s := range stands {
		if s.Parked {
			held[s.Index] = true
		}
	}
	for _, p := range list {
		if !held[p.Stand] {
			t.Errorf("%s parked, not held on /api/stands", p.Label)
		}
	}
	again := startParked(t, true)
	other, err := again.World.Parked("LKPR")
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != len(list) {
		t.Fatalf("%d parked, %d the second time", len(list), len(other))
	}
	for i := range list {
		if list[i].ParkedAircraft != other[i].ParkedAircraft {
			t.Errorf("%+v, then %+v", list[i].ParkedAircraft, other[i].ParkedAircraft)
		}
	}
}

// TestParkedOffByDefault: without Options.Parked no aircraft is parked
// (a simulator draws nothing for them), and the tuning turns them on.
func TestParkedOffByDefault(t *testing.T) {
	h := startParked(t, false)
	list, err := h.World.Parked("LKPR")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("%d parked with Options.Parked off", len(list))
	}
	on := true
	if err := h.World.SetParkedTuning(world.ParkedTuning{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if list, _ = h.World.Parked("LKPR"); len(list) == 0 {
		t.Error("none parked with the tuning on")
	}
	bad := 2.0
	if err := h.World.SetParkedTuning(world.ParkedTuning{Reserve: &bad}); err == nil {
		t.Error("reserve 2 taken")
	}
}

// TestParkedNeverUnderOurFlights: the game's flights over half an hour
// are never given a stand a parked aircraft stands on: every stand of an
// aircraft of ours is free of the parked ones at each look.
func TestParkedNeverUnderOurFlights(t *testing.T) {
	h := startParked(t, true)
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "intervalSec": 60}); err != nil {
		t.Fatal(err)
	}
	flights := map[string]bool{}
	for range 30 {
		h.Advance(time.Minute)
		list, err := h.World.Parked("LKPR")
		if err != nil {
			t.Fatal(err)
		}
		parked := map[string]string{}
		for _, p := range list {
			parked[p.Label] = p.Type
		}
		for _, v := range h.World.Snapshot().Aircraft {
			if v.Stand == "" || v.Done {
				continue
			}
			flights[v.Tail] = true
			if typ, ok := parked[v.Stand]; ok {
				t.Fatalf("%s (%s) on %s, where a parked %s stands", v.Tail, v.Kind, v.Stand, typ)
			}
		}
	}
	if len(flights) < 3 {
		t.Fatalf("%d flights with a stand in 30 minutes", len(flights))
	}
	t.Logf("%d flights with stands, none on a parked aircraft", len(flights))
}
