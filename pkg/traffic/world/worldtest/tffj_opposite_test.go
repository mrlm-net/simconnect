package worldtest

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestTFFJPlayerLandsAgainstOurs: the player's C172 comes in to land on
// TFFJ 10 from 12 NM out, its ATC asking from 10 NM, while ours land on 28
// (made the runway in use). A Winair DHC-6 asked for then on a 12 NM
// straight-in to 28 would meet it head-on (offline TFFJ: WIA527 down the
// 28 final at the player, the conflict watch at 1.5 NM, 270 ft, the player
// told "continue approach" with nothing said). Ours give way by plan: the
// arrival appears only once it can be down after the player, never within
// traffic.OppositeSeparationNM of it in the air; the player is cleared to
// land on its approach, and any answer short of that says the traffic as
// said to a pilot and why. Where TFFJ's data is present only (a subtest).
func TestTFFJPlayerLandsAgainstOurs(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	t.Run("TFFJ", func(t *testing.T) { tffjOpposite(t, hasTFFJ(t)) })
}

func tffjOpposite(t *testing.T, data string) {
	const title = "FSLTL_DHC6_WIA-Winair"
	const arrTail, me, meModel = "WIA527", "OKDBS", "Cessna 172"
	log := &lockedBuf{}
	o := Options{DataDir: data, ICAO: "TFFJ", Manual: true, FrameRate: 10,
		AircraftTitles: append(slices.Clone(DefaultAircraftTitles), title)}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	defer func() {
		if dir := os.Getenv("SIMCONNECT_DATA"); dir != "" {
			_ = os.WriteFile(filepath.Join(filepath.Dir(dir), "tffj-opposite.log"), []byte(log.String()), 0o644)
		}
	}()
	l := h.Layout
	_, e10, _ := l.RunwayEnd("10")
	H, T := e10.Heading, e10.LandingThreshold()
	gndFt := l.Altitude / 0.3048
	nm := 1852.0
	at := func(along float64) airport.LatLon {
		la, lo := calc.DisplaceByHeading(T.Lat, T.Lon, H, along)
		return airport.LatLon{Lat: la, Lon: lo}
	}
	wx := nav.StaticWeather(103, 0, 9999, 28, 22, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway("TFFJ", "28")
	// The player: 12 NM out on the 10 final, level at 2000 ft to 6 NM, then
	// down a 3° path (318 ft a NM), 90 kt slowing to 65 kt by 3 NM, its
	// landing roll to a stop 300 m in.
	glide := func(d float64) float64 { return gndFt + 50 + d/nm*318 }
	ws := []tfWP{
		{p: at(-12 * nm), alt: gndFt + 2000, kts: 90},
		{p: at(-6 * nm), alt: glide(6 * nm), kts: 90},
		{p: at(-3 * nm), alt: glide(3 * nm), kts: 65},
		{p: at(0), alt: gndFt + 50, kts: 60},
		{p: at(120), alt: gndFt, kts: 55, gnd: true},
		{p: at(300), alt: gndFt, kts: 0, gnd: true},
	}
	f := &tfFollower{w: ws, pos: ws[0].p, hdg: H, alt: ws[0].alt, kts: 90}
	setUser := func() {
		h.SetUser(func(u *Object) {
			u.Title, u.ATCID = "Cessna 172", me
			u.Lat, u.Lon, u.Heading, u.AltFt, u.OnGround, u.GroundKts, u.VSFpm = f.pos.Lat, f.pos.Lon, f.hdg, f.alt, f.gnd, f.kts, f.vs
			u.COM1, u.EnginesRunning = 118.45, true
		})
	}
	setUser()
	h.Advance(2 * time.Second)
	start := h.Clock.Now()
	ts := func() string { return fmt.Sprintf("T+%s", h.Clock.Now().Sub(start).Truncate(time.Second)) }
	var timeline, badAnswer, tooClose []string
	mark := func(s string, a ...any) {
		line := ts() + " " + fmt.Sprintf(s, a...)
		timeline = append(timeline, line)
		t.Log(line)
	}
	var askNext, arrNext, clearedAt, downAt time.Time
	arrSpawned, landed, vacated := false, false, false
	clearedNM := -1.0
	closest := 99.0
	finished := h.Until(45*time.Minute, func() bool {
		now := h.Clock.Now()
		if !f.done {
			f.step(0.1)
			setUser()
		}
		toGo := calc.HaversineNM(T.Lat, T.Lon, f.pos.Lat, f.pos.Lon)
		if f.gnd && downAt.IsZero() {
			downAt = now
			mark("player touchdown, cleared to land %v", !clearedAt.IsZero())
		}
		// Its ATC asks from 10 NM out until cleared.
		if clearedAt.IsZero() && !f.gnd && toGo <= 10 && !now.Before(askNext) {
			b, err := h.World.Do(http.MethodPost, "/api/player/runway", world.PlayerQuery{ICAO: "TFFJ", Runway: "10", Phase: world.PlayerLanding, Callsign: me, Model: meModel})
			if err != nil {
				t.Fatalf("POST /api/player/runway: %v", err)
			}
			var a world.RunwayAnswer
			if err := json.Unmarshal(b, &a); err != nil {
				t.Fatal(err)
			}
			mark("player %.1f NM out, %.0f ft: %s", toGo, f.alt, strings.TrimSpace(string(b)))
			if strings.Contains(a.Traffic, arrTail) {
				badAnswer = append(badAnswer, fmt.Sprintf("%s traffic %q has a call sign", ts(), a.Traffic))
			}
			// Not given with ours in the air: who and why (with none, not
			// given only for its distance: nothing to say).
			if _, ours := h.Aircraft(arrTail); !a.Free && arrSpawned && ours && (a.Traffic == "" || a.Why == "") {
				badAnswer = append(badAnswer, fmt.Sprintf("%s not given without traffic or why: %+v", ts(), a))
			}
			askNext = now.Add(max(a.AskAgainIn, time.Second))
			if a.Free {
				if _, err := h.World.Do(http.MethodPost, "/api/player", world.PlayerClearance{ICAO: "TFFJ", Runway: "10", Phase: world.PlayerLanding, Callsign: me, Model: meModel}); err != nil {
					t.Errorf("POST /api/player landing: %v", err)
				}
				clearedAt, clearedNM = now, toGo
				mark("player cleared to land %.1f NM out", toGo)
			}
		}
		// Ours asked for once the player's ATC has asked, again each 30 s.
		if !arrSpawned && !askNext.IsZero() && !now.Before(arrNext) {
			b, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", ICAO: "TFFJ", Model: title, Tail: arrTail, Stand: -1, Runway: "28", InjectApproach: true, SpawnNm: 12})
			switch {
			case err != nil && strings.Contains(err.Error(), "422"):
				mark("spawn %s refused: %v", arrTail, err)
				arrNext = now.Add(30 * time.Second)
			case err != nil:
				t.Fatalf("spawn %s: %v", arrTail, err)
			default:
				arrSpawned = true
				mark("spawned %s: %.100s", arrTail, b)
			}
		}
		if f.done && !vacated {
			if _, err := h.World.Do(http.MethodPost, "/api/player", world.PlayerClearance{ICAO: "TFFJ", Runway: "10", Phase: world.PlayerVacated, Callsign: me}); err != nil {
				t.Errorf("POST /api/player vacated: %v", err)
			}
			vacated = true
			// Off the runway: on its stand.
			for _, p := range l.Parking {
				if p.Label() == "10N" {
					f.pos, f.hdg = p.Position, p.Heading
				}
			}
			setUser()
			mark("player off the runway")
		}
		for _, ob := range h.Sim.Objects() {
			if ob.ATCID != arrTail || ob.OnGround || f.gnd {
				continue
			}
			if c := calc.HaversineNM(f.pos.Lat, f.pos.Lon, ob.Lat, ob.Lon); c < closest {
				closest = c
				if c < traffic.OppositeSeparationNM {
					tooClose = append(tooClose, fmt.Sprintf("%s %s %.1f NM from the player in the air (%.0f ft, the player %.0f ft)", ts(), arrTail, c, ob.AltFt, f.alt))
				}
			}
		}
		if v, ok := h.Aircraft(arrTail); ok && noStarLanded(v) && !landed {
			landed = true
			mark("%s landed (%s)", arrTail, v.State)
		}
		return landed && vacated
	})
	t.Logf("timeline:\n%s", strings.Join(timeline, "\n"))
	t.Logf("closest in the air: %.1f NM", closest)
	if !finished {
		t.Errorf("not finished: %s spawned %v, landed %v; the player done %v", arrTail, arrSpawned, landed, f.done)
	}
	if clearedAt.IsZero() || clearedNM < 1 {
		t.Errorf("the player was not cleared to land on its approach (cleared %v, %.1f NM out)", !clearedAt.IsZero(), clearedNM)
	}
	check := func(name string, v []string) {
		if len(v) == 0 {
			t.Logf("PASS %s", name)
			return
		}
		if n := len(v); n > 15 {
			v = append(v[:10], v[n-5:]...)
		}
		t.Errorf("FAIL %s (%d):\n%s", name, len(v), strings.Join(v, "\n"))
	}
	check("traffic as said, a landing not given with traffic and why", badAnswer)
	check("never within the opposite-direction minimum in the air", tooClose)
	check("no conflict watch", append(conflictLines(log.String(), arrTail), conflictLines(log.String(), me)...))
	var around []string
	for _, tx := range h.Heard() {
		if tx.Callsign == arrTail && strings.Contains(tx.Text, "going around") {
			around = append(around, tx.Text)
		}
	}
	check(arrTail+" never sent around", around)
}

// TestTFFJArrivalNotOnTopOfDeparture: a Winair DHC-6 asked for 3 NM out on
// the TFFJ 10 final (no procedure there) as another climbs out off 10 a
// mile past the end does not appear on top of it (offline TFFJ: WIA527
// appeared 4.2 NM, 900 ft behind WIA412, the conflict watch at once). It
// appears once the departure is clear, and the two never come within the
// conflict watch's minima. Where TFFJ's data is present only (a subtest).
func TestTFFJArrivalNotOnTopOfDeparture(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	t.Run("TFFJ", func(t *testing.T) { tffjOnTop(t, hasTFFJ(t)) })
}

func tffjOnTop(t *testing.T, data string) {
	const title = "FSLTL_DHC6_WIA-Winair"
	const depTail, arrTail = "WIA412", "WIA527"
	log := &lockedBuf{}
	o := Options{DataDir: data, ICAO: "TFFJ", Manual: true, FrameRate: 10,
		AircraftTitles: append(slices.Clone(DefaultAircraftTitles), title)}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	l := h.Layout
	rw, e10, _ := l.RunwayEnd("10")
	H, T := e10.Heading, e10.LandingThreshold()
	alongOf := func(p airport.LatLon) float64 {
		b := calc.BearingDegrees(T.Lat, T.Lon, p.Lat, p.Lon)
		return calc.HaversineMeters(T.Lat, T.Lon, p.Lat, p.Lon) * math.Cos((b-H)*math.Pi/180)
	}
	wx := nav.StaticWeather(103, 0, 9999, 28, 22, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway("TFFJ", "10")
	h.Advance(2 * time.Second)
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "departure", ICAO: "TFFJ", Model: title, Tail: depTail, Stand: 1, Runway: "10"}); err != nil {
		t.Fatal(err)
	}
	// The departure a mile past the far end, climbing out.
	past := false
	for i := 0; i < 15*60 && !past; i++ {
		h.Advance(time.Second)
		for _, ob := range h.Sim.Objects() {
			if ob.ATCID == depTail && !ob.OnGround && alongOf(airport.LatLon{Lat: ob.Lat, Lon: ob.Lon}) > rw.Length+1852 {
				past = true
			}
		}
	}
	if !past {
		t.Fatal(depTail + " never a mile past the end")
	}
	var refused []string
	spawned, onTop := false, ""
	for i := 0; i < 10*60 && !spawned; i++ {
		if i%30 == 0 {
			_, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", ICAO: "TFFJ", Model: title, Tail: arrTail, Stand: -1, Runway: "10", InjectApproach: true, SpawnNm: 3})
			switch {
			case err == nil:
				spawned = true
				h.Advance(time.Second)
				onTop = gapAt(h.Sim.Objects(), depTail, arrTail)
			case strings.Contains(err.Error(), "422"):
				refused = append(refused, err.Error())
			default:
				t.Fatal(err)
			}
		}
		h.Advance(time.Second)
	}
	t.Logf("refused %d times before it appeared: %v", len(refused), refused)
	if !spawned {
		t.Fatal(arrTail + " never appeared")
	}
	for i := 0; i < 3*60; i++ {
		h.Advance(time.Second)
	}
	if onTop != "" {
		t.Errorf("%s appeared on top of %s: %s", arrTail, depTail, onTop)
	}
	if c := conflictLines(log.String(), arrTail); len(c) > 0 {
		t.Errorf("%s appeared on top of %s:\n%s", arrTail, depTail, strings.Join(c, "\n"))
	}
}

// gapAt is how far apart a and b are when within the minima the
// separation watch logs at TFFJ, 5 NM and 1000 ft; "" when not.
func gapAt(obs []Object, a, b string) string {
	var pa, pb *Object
	for i := range obs {
		switch obs[i].ATCID {
		case a:
			pa = &obs[i]
		case b:
			pb = &obs[i]
		}
	}
	if pa == nil || pb == nil || pa.OnGround || pb.OnGround {
		return ""
	}
	nm, ft := calc.HaversineNM(pa.Lat, pa.Lon, pb.Lat, pb.Lon), math.Abs(pa.AltFt-pb.AltFt)
	if nm >= 5 || ft >= 1000 {
		return ""
	}
	return fmt.Sprintf("%.1f NM, %.0f ft apart as it appeared", nm, ft)
}
