package worldtest

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// gameWaitJSON is a wait as GET /api/game serves it, its times as sent.
type gameWaitJSON struct {
	ID           int    `json:"id"`
	Tail         string `json:"tail"`
	Pos          string `json:"pos"`
	What         string `json:"what"`
	Since        string `json:"since"`
	ChargedFrom  string `json:"chargedFrom"`
	NextChargeAt string `json:"nextChargeAt"`
}

// gameState is GET /api/game: its waits and events.
func gameState(t *testing.T, h *Harness) (waits []gameWaitJSON, events []string) {
	t.Helper()
	b, err := h.World.Do(http.MethodGet, "/api/game", nil)
	if err != nil {
		t.Fatal(err)
	}
	var g struct {
		Waits  *[]gameWaitJSON `json:"waits"`
		Events []string        `json:"events"`
	}
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	if g.Waits == nil {
		t.Fatalf("GET /api/game: no waits: %s", b)
	}
	return *g.Waits, g.Events
}

// waitOf is tail's wait in waits.
func waitOf(waits []gameWaitJSON, tail string) (gameWaitJSON, bool) {
	for _, w := range waits {
		if w.Tail == tail {
			return w, true
		}
	}
	return gameWaitJSON{}, false
}

// rfc3339 parses a time GET /api/game sent.
func rfc3339(t *testing.T, what, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("%s %q: %v", what, s, err)
	}
	return at
}

// trafficNow is the World's traffic time, as GET /api/schedule says it.
func trafficNow(t *testing.T, h *Harness) time.Time {
	t.Helper()
	b, err := h.World.Do(http.MethodGet, "/api/schedule", nil)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Now string `json:"now"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return rfc3339(t, "now", s.Now)
}

// TestGameWaitsDelivery (VECTOR.PRO #120): a Game-mode departure at LKPR
// with the player on delivery waits for its IFR clearance: GET /api/game
// "waits" has it, pos "delivery", what "its IFR clearance", since in
// traffic time (the game's clock, RFC 3339), chargedFrom since + 60 s and
// the next charge then; once a point is taken, the next is due 30 s
// later. Cleared, it is gone from waits. Before (0.212.0), /api/game
// served the score and the events only: who was costing points showed
// once the point was gone.
func TestGameWaitsDelivery(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.World.SetStaffed([]world.StaffedStation{{ICAO: "LKPR", Position: "delivery", Mode: "silent"}})
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "intervalSec": 600}); err != nil {
		t.Fatal(err)
	}
	var dep world.ControlView
	if !h.Until(2*time.Minute, func() bool {
		for _, v := range h.World.Snapshot().Aircraft {
			if v.Kind == "departure" && v.State == traffic.TaxiAwaitingPushback.String() && slices.Contains(v.Actions, "clearance") {
				dep = v
				return true
			}
		}
		return false
	}) {
		b, _ := h.World.Do(http.MethodGet, "/api/game", nil)
		t.Fatalf("the game spawned no departure waiting for its clearance: %s", b)
	}
	var w gameWaitJSON
	if !h.Until(5*time.Second, func() bool {
		waits, _ := gameState(t, h)
		var ok bool
		w, ok = waitOf(waits, dep.Tail)
		return ok
	}) {
		waits, _ := gameState(t, h)
		t.Fatalf("%s waiting for its IFR clearance not in waits: %+v", dep.Tail, waits)
	}
	if w.ID != dep.ID || w.Pos != "delivery" || w.What != "its IFR clearance" {
		t.Errorf("%s: wait %+v, want id %d, pos delivery, what its IFR clearance", dep.Tail, w, dep.ID)
	}
	since := rfc3339(t, "since", w.Since)
	if now := trafficNow(t, h); since.After(now) || now.Sub(since) > 10*time.Second {
		t.Errorf("since %v, traffic time now %v", since, now)
	}
	from := rfc3339(t, "chargedFrom", w.ChargedFrom)
	if d := from.Sub(since); d != 60*time.Second {
		t.Errorf("chargedFrom %v after since, want 60 s", d)
	}
	if next := rfc3339(t, "nextChargeAt", w.NextChargeAt); !next.Equal(from) {
		t.Errorf("nextChargeAt %v before a point is taken, want chargedFrom %v", next, from)
	}
	// Held past the grace: a point taken, the next due 30 s after it.
	var charged time.Time
	if !h.Until(90*time.Second, func() bool {
		_, events := gameState(t, h)
		for _, e := range events {
			if strings.Contains(e, "-1  "+dep.Tail+" waiting") {
				charged = trafficNow(t, h)
				return true
			}
		}
		return false
	}) {
		t.Fatalf("%s: no wait charged in 90 s", dep.Tail)
	}
	waits, _ := gameState(t, h)
	w2, ok := waitOf(waits, dep.Tail)
	if !ok {
		t.Fatalf("%s charged and gone from waits: %+v", dep.Tail, waits)
	}
	if !rfc3339(t, "since", w2.Since).Equal(since) {
		t.Errorf("since %s, was %s: the same wait", w2.Since, w.Since)
	}
	if next := rfc3339(t, "nextChargeAt", w2.NextChargeAt); next.Sub(charged) > 30*time.Second || next.Sub(charged) < 28*time.Second {
		t.Errorf("nextChargeAt %v after the point taken at %v, want 30 s", next.Sub(charged), charged)
	}
	// Cleared: no longer waiting.
	if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/clearance", dep.ID), nil); err != nil {
		t.Fatal(err)
	}
	if !h.Until(30*time.Second, func() bool {
		waits, _ := gameState(t, h)
		_, ok := waitOf(waits, dep.Tail)
		return !ok
	}) {
		waits, _ := gameState(t, h)
		t.Errorf("%s cleared and still in waits: %+v", dep.Tail, waits)
	}
}

// TestGameWaitsHeldLeftOut (VECTOR.PRO #120): a departure of the player's
// holding short at XBAK waits for the player and is in GET /api/game
// "waits"; cleared to line up with another on the runway, its line-up held
// for that one ("hold position", departHeld), it waits on nobody and is
// left out while that one is on the runway (lined up), as the game charges
// it nothing.
func TestGameWaitsHeldLeftOut(t *testing.T) {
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
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": at.icao, "intervalSec": 0}); err != nil {
		t.Fatal(err)
	}
	const first, second = "MTD1", "MTD2"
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
	for i, tail := range []string{first, second} {
		r := world.SpawnRequest{Kind: "departure", Tail: tail, Stand: 3 + 2*i, ICAO: at.icao, Runway: at.runway, Model: at.title}
		if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
			t.Fatalf("%s: %v", tail, err)
		}
	}
	// The player takes each over as it taxis; the first lines up, the
	// second holds short behind it.
	given := map[string]bool{}
	taxi := func() {
		for _, tail := range []string{first, second} {
			if !given[tail] && state(tail) == "taxiing" {
				give(tail, "taxi")
				given[tail] = true
			}
		}
	}
	if !h.Until(20*time.Minute, func() bool {
		taxi()
		return state(first) == "holding short"
	}) {
		t.Fatalf("%s never held short (%s)", first, state(first))
	}
	give(first, "lineup")
	if !h.Until(3*time.Minute, func() bool {
		taxi()
		s := state(first)
		return (s == "lining up" || s == "lined up") && state(second) == "holding short"
	}) {
		t.Fatalf("not the case: %s %s, %s %s", first, state(first), second, state(second))
	}
	// Holding short for the player's word: in waits.
	var w gameWaitJSON
	if !h.Until(5*time.Second, func() bool {
		waits, _ := gameState(t, h)
		var ok bool
		w, ok = waitOf(waits, second)
		return ok
	}) {
		waits, _ := gameState(t, h)
		t.Fatalf("%s holding short, not cleared, not in waits: %+v", second, waits)
	}
	if !strings.HasPrefix(w.What, "holding short") {
		t.Errorf("%s: what %q, want holding short", second, w.What)
	}
	// Cleared to line up, held for the first on the runway: left out.
	give(second, "lineup")
	if !h.Until(10*time.Second, func() bool {
		v, _ := h.Aircraft(second)
		return v.DepartHeld == first
	}) {
		v, _ := h.Aircraft(second)
		t.Fatalf("%s: departHeld %q, want %s", second, v.DepartHeld, first)
	}
	// The first on the runway (lined up), and a tick of the game's (once a
	// second) gone by since.
	if !h.Until(time.Minute, func() bool { return state(first) == "lined up" }) {
		t.Fatalf("%s never lined up (%s)", first, state(first))
	}
	h.Advance(2 * time.Second)
	var in []string
	h.Until(90*time.Second, func() bool {
		waits, _ := gameState(t, h)
		if w, ok := waitOf(waits, second); ok && len(in) < 3 {
			v, _ := h.Aircraft(second)
			in = append(in, fmt.Sprintf("%+v (%s, held %q; %s %s)", w, v.State, v.DepartHeld, first, state(first)))
		}
		return false
	})
	if len(in) > 0 {
		t.Errorf("%s held for %s on the runway, in waits: %q", second, first, in)
	}
	if t.Failed() {
		for _, l := range strings.Split(log.String(), "\n") {
			if strings.Contains(l, first) || strings.Contains(l, second) || strings.Contains(l, "GAME") {
				t.Log(l)
			}
		}
	}
}
