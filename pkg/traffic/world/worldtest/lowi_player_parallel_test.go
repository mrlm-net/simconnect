package worldtest

import (
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestLOWIPlayerParallelHold replays STREAMDECK's LOWI film (offline, on
// v0.244.1): the player's C172 on final to the grass 26R, 197 m beside 26,
// and OKLUX, a VFR C172 from GA stand 14, lined up on 26. OKLUX was cleared
// for take-off with the player on a 1 NM final and rolled 0.1 NM beside it.
// A close parallel holds our take-offs as one of ours on it would (#1561):
// OKLUX does not roll while the player is within 3 NM on its final or on
// 26R, and goes once the player is off the grass.
func TestLOWIPlayerParallelHold(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	data := lowiData(t)
	for _, seed := range []uint64{1, 2, 3} {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) { lowiParallelRun(t, data, seed) })
	}
}

func lowiParallelRun(t *testing.T, data string, seed uint64) {
	const me, meModel, tail, model = "OKDBS", "Cessna 172", "OKLUX", "C172SP G1000 Passengers"
	log := &lockedBuf{}
	o := Options{DataDir: data, ICAO: "LOWI", Manual: true, FrameRate: 10, Seed: seed, AircraftTitles: []string{model}}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	defer func() {
		if t.Failed() {
			_ = os.WriteFile(filepath.Join(os.TempDir(), fmt.Sprintf("lowi-parallel-%d.log", seed)), []byte(log.String()), 0o644)
		}
	}()
	l := h.Layout
	r26R, e26R, ok := l.RunwayEnd("26R")
	if !ok {
		t.Fatal("no runway 26R")
	}
	gndFt := l.Altitude / 0.3048
	T, H := e26R.LandingThreshold(), e26R.Heading
	at := func(along, right float64) airport.LatLon { // along 26R from its threshold, right of it
		la, lo := calc.DisplaceByHeading(T.Lat, T.Lon, H, along)
		la, lo = calc.DisplaceByHeading(la, lo, H+90, right)
		return airport.LatLon{Lat: la, Lon: lo}
	}
	stand := -1
	for i, p := range l.Parking {
		if p.Label() == "14" && p.Radius < 20 {
			stand = i
		}
	}
	if stand < 0 {
		t.Fatal("no GA stand 14")
	}
	wx := nav.StaticWeather(260, 6, 9999, 8, 0, 1018)
	h.World.SetWeather(&wx)
	if _, err := h.World.Do(http.MethodPost, "/api/runway-use", map[string]string{"icao": "LOWI", "runway": "26"}); err != nil {
		t.Fatalf("runway-use 26: %v", err)
	}
	// The player waits 3.5 NM out on the final to 26R (a 4 degree path),
	// beyond the 3 NM that holds a take-off beside it, until OKLUX lines up.
	tan4 := math.Tan(4 * math.Pi / 180)
	startM := 3.5 * 1852
	hgt := func(m float64) float64 { return gndFt + m*tan4/0.3048 }
	w := []tfWP{
		{p: at(-startM, 0), alt: hgt(startM), kts: 65},
		{p: at(-25-startM/2, 0), alt: hgt(startM / 2), kts: 62},
		{p: at(-25, 0), alt: gndFt + 30, kts: 60},
		{p: at(60, 0), alt: gndFt, kts: 55, gnd: true},
		{p: at(200, 0), alt: gndFt, kts: 8, gnd: true},
		{p: at(240, 15), alt: gndFt, kts: 6, gnd: true},
		{p: at(220, 60), alt: gndFt, kts: 0, gnd: true},
	}
	f := &tfFollower{w: w, pos: w[0].p, hdg: H, alt: w[0].alt, kts: 65}
	setUser := func() {
		h.SetUser(func(u *Object) {
			u.Lat, u.Lon, u.Heading, u.AltFt, u.OnGround, u.GroundKts, u.VSFpm = f.pos.Lat, f.pos.Lon, f.hdg, f.alt, f.gnd, f.kts, f.vs
		})
	}
	h.SetUser(func(u *Object) {
		u.Title, u.ATCID, u.EnginesRunning = meModel, me, true
	})
	setUser()
	h.Advance(2 * time.Second)
	start := h.Clock.Now()
	ts := func() string { return fmt.Sprintf("T+%s", h.Clock.Now().Sub(start).Truncate(time.Second)) }
	clear := func(ph world.PlayerPhase) {
		if _, err := h.World.Do(http.MethodPost, "/api/player", world.PlayerClearance{ICAO: "LOWI", Runway: "26R", Phase: ph, Callsign: me, Model: meModel}); err != nil {
			t.Errorf("POST /api/player %s: %v", ph, err)
		}
	}
	out := 260.0
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "departure", ICAO: "LOWI", Tail: tail, Model: model,
		Stand: stand, Runway: "26", Circuit: true, ExitBearing: &out, NoSurprises: true}); err != nil {
		t.Fatalf("spawn %s: %v", tail, err)
	}
	const (
		waiting = iota
		final
		rollout
		off
	)
	phase := waiting
	var states, bad []string
	var offAt, rolledAt time.Duration
	minNM := math.Inf(1)
	minWho := ""
	h.Until(30*time.Minute, func() bool {
		el := h.Clock.Now().Sub(start)
		v, ok := h.Aircraft(tail)
		if ok && (len(states) == 0 || !strings.HasSuffix(states[len(states)-1], " "+v.State)) {
			states = append(states, ts()+" "+v.State)
		}
		switch phase {
		case waiting:
			if ok && (v.State == "lining up" || v.State == "lined up" || v.State == "departing") {
				clear(world.PlayerLanding)
				phase = final
			}
		case final, rollout:
			f.step(0.1)
			setUser()
			if phase == final && f.gnd {
				phase = rollout
			}
			if phase == rollout && f.kts < 12 {
				clear(world.PlayerVacated)
			}
			if f.done {
				offAt, phase = el, off
			}
		}
		toGo := calc.HaversineNM(f.pos.Lat, f.pos.Lon, T.Lat, T.Lon)
		// On 26R: on its surface (and the 15 m a tower counts), not off it taxiing in.
		far := at(r26R.Length, 0)
		on26R := math.Abs(calc.CrossTrackMeters(T.Lat, T.Lon, far.Lat, far.Lon, f.pos.Lat, f.pos.Lon)) <= r26R.Width/2+15
		busy := phase == final && toGo <= 3 || phase == rollout && on26R
		if ok && v.State == "departing" {
			if rolledAt == 0 {
				rolledAt = el
			}
			if busy {
				bad = append(bad, fmt.Sprintf("%s %s rolling or climbing with the player %s (%.1f NM to go, %.0f ft, %.0f kt)", ts(), tail, map[int]string{final: "on final", rollout: "on 26R"}[phase], toGo, f.alt-gndFt, f.kts))
			}
			if !f.gnd || f.kts > 20 {
				if d := calc.HaversineNM(f.pos.Lat, f.pos.Lon, v.Position.Lat, v.Position.Lon); d < minNM {
					minNM, minWho = d, ts()
				}
			}
		}
		return phase == off && rolledAt > 0
	})
	t.Logf("seed %d: %s states %v; player stopped off 26R at %v, %s rolled at %v; closest while the player flew or rolled %.2f NM (%s)",
		seed, tail, states, offAt.Truncate(time.Second), tail, rolledAt.Truncate(time.Second), minNM, minWho)
	if phase == waiting {
		t.Fatalf("%s never lined up: %v", tail, states)
	}
	if len(bad) > 0 {
		if len(bad) > 6 {
			bad = append(bad[:3], bad[len(bad)-3:]...)
		}
		t.Errorf("take-off on 26 beside the player on 26R:\n%s", strings.Join(bad, "\n"))
	}
	if rolledAt == 0 {
		t.Errorf("%s never rolled after the player was off 26R (off at %v)", tail, offAt.Truncate(time.Second))
	}
	if cw := conflictLines(log.String(), tail); len(cw) > 0 {
		t.Errorf("conflict watch:\n%s", strings.Join(cw, "\n"))
	}
}
