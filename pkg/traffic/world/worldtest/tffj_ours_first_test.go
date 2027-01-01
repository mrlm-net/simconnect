package worldtest

import (
	"encoding/json"
	"fmt"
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

// TestTFFJOursFirstOnOppositeFinal: a Winair DHC-6 of ours already on the
// TFFJ 28 final (inside 15 NM) when the player's C172 appears 10 NM out on
// the 10 final, its ATC asking to land. TFFJ is AFIS only, class G (AD 2
// TFFJ 2.17, 2.18): the AFISO informs, the pilots decide (CAP 413 4.75,
// 4.79), and the World cannot move the user aircraft, so ours gives way.
//   - 12 NM: landing first it would meet the player (before: it went on at
//     it, went around on short final and came within 1.9 NM, the conflict
//     watch fired). It breaks off, one turn off the final and back on,
//     and lands after the player.
//   - 4 NM: down well before the player is near: it lands first.
//
// In both they never come within traffic.OppositeSeparationNM in the air,
// the conflict watch never fires, ours is not sent around, and the player
// is cleared on its approach. 8 NM (lands first, then the player 2.3 NM
// out; no break-off fits inside 8 NM without an orbit) is
// TestTFFJOursFirstTooClose. Where TFFJ's data is present only (subtests).
func TestTFFJOursFirstOnOppositeFinal(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	for _, nm := range []float64{12, 4} {
		t.Run(fmt.Sprintf("ours%.0fnm", nm), func(t *testing.T) { tffjOursFirst(t, hasTFFJ(t), nm, false) })
	}
}

// TestTFFJOursFirstTooClose: ours 8 NM out on the 28 final as the player
// appears 10 NM out on the 10 final: too close for a break-off (no orbit,
// no hold) and too far to be down before the player is near. It lands
// first; the player's ATC is told "continue approach", "opposite direction
// traffic" and why until it is down, then cleared to land; ours is not
// sent around. A player flying straight on comes within about 2.4 NM of
// it as it lands: logged, not checked. TFFJ is AFIS only, so no
// separation is given: the AFISO informs and the pilots see and avoid
// (AD 2 TFFJ 2.17, 2.18; CAP 413 4.75, 4.79), as the user decided. Where
// TFFJ's data is present only (a subtest).
func TestTFFJOursFirstTooClose(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	t.Run("ours8nm", func(t *testing.T) { tffjOursFirst(t, hasTFFJ(t), 8, true) })
}

func tffjOursFirst(t *testing.T, data string, oursNM float64, landsFirst bool) {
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
			_ = os.WriteFile(filepath.Join(filepath.Dir(dir), fmt.Sprintf("tffj-oursfirst-%.0f.log", oursNM)), []byte(log.String()), 0o644)
		}
	}()
	l := h.Layout
	_, e10, _ := l.RunwayEnd("10")
	_, e28, _ := l.RunwayEnd("28")
	H, T := e10.Heading, e10.LandingThreshold()
	T28 := e28.LandingThreshold()
	gndFt := l.Altitude / 0.3048
	nm := 1852.0
	at := func(along float64) airport.LatLon {
		la, lo := calc.DisplaceByHeading(T.Lat, T.Lon, H, along)
		return airport.LatLon{Lat: la, Lon: lo}
	}
	wx := nav.StaticWeather(103, 0, 9999, 28, 22, 1013)
	h.World.SetWeather(&wx)
	h.World.UseRunway("TFFJ", "28")
	// The player parked until it appears.
	var stand airport.Parking
	for _, p := range l.Parking {
		if p.Label() == "10N" {
			stand = p
		}
	}
	h.SetUser(func(u *Object) {
		u.Title, u.ATCID = "Cessna 172", me
		u.Lat, u.Lon, u.Heading, u.AltFt, u.OnGround, u.GroundKts = stand.Position.Lat, stand.Position.Lon, stand.Heading, gndFt, true, 0
		u.COM1, u.EnginesRunning = 118.45, false
	})
	h.Advance(2 * time.Second)
	jumps0 := len(h.Sim.Jumps())
	start := h.Clock.Now()
	ts := func() string { return fmt.Sprintf("T+%s", h.Clock.Now().Sub(start).Truncate(time.Second)) }
	var timeline, badAnswer, tooClose []string
	mark := func(s string, a ...any) {
		line := ts() + " " + fmt.Sprintf(s, a...)
		timeline = append(timeline, line)
		t.Log(line)
	}
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "arrival", ICAO: "TFFJ", Model: title, Tail: arrTail, Stand: -1, Runway: "28", InjectApproach: true, SpawnNm: 14}); err != nil {
		t.Fatal(err)
	}
	mark("spawned %s 14 NM out on the 28 final", arrTail)
	// The player: 10 NM out on the 10 final, as tffjOpposite flies it.
	glide := func(d float64) float64 { return gndFt + 50 + d/nm*318 }
	ws := []tfWP{
		{p: at(-10 * nm), alt: gndFt + 2000, kts: 90},
		{p: at(-6 * nm), alt: glide(6 * nm), kts: 90},
		{p: at(-3 * nm), alt: glide(3 * nm), kts: 65},
		{p: at(0), alt: gndFt + 50, kts: 60},
		{p: at(120), alt: gndFt, kts: 55, gnd: true},
		{p: at(300), alt: gndFt, kts: 0, gnd: true},
	}
	var f *tfFollower
	setUser := func() {
		h.SetUser(func(u *Object) {
			u.Lat, u.Lon, u.Heading, u.AltFt, u.OnGround, u.GroundKts, u.VSFpm = f.pos.Lat, f.pos.Lon, f.hdg, f.alt, f.gnd, f.kts, f.vs
			u.EnginesRunning = true
		})
	}
	var askNext, clearedAt, oursDownAt, meDownAt time.Time
	landed, vacated := false, false
	clearedNM, closest := -1.0, 99.0
	finished := h.Until(40*time.Minute, func() bool {
		now := h.Clock.Now()
		if f == nil {
			for _, ob := range h.Sim.Objects() {
				if ob.ATCID == arrTail && !ob.OnGround {
					if d := calc.HaversineNM(T28.Lat, T28.Lon, ob.Lat, ob.Lon); d <= oursNM {
						f = &tfFollower{w: ws, pos: ws[0].p, hdg: H, alt: ws[0].alt, kts: 90}
						setUser()
						askNext = now.Add(5 * time.Second) // its ATC's first question a moment after it appears
						mark("player appears 10 NM out on the 10 final, %s %.1f NM out on the 28 final at %.0f ft", arrTail, d, ob.AltFt)
					}
				}
			}
			if f == nil {
				return false
			}
		}
		if !f.done {
			f.step(0.1)
			setUser()
		}
		toGo := calc.HaversineNM(T.Lat, T.Lon, f.pos.Lat, f.pos.Lon)
		if f.gnd && meDownAt.IsZero() {
			meDownAt = now
			mark("player touchdown, cleared to land %v", !clearedAt.IsZero())
		}
		if clearedAt.IsZero() && !f.gnd && !now.Before(askNext) {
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
			// Not given inside the distance a landing is given at: who and
			// why (farther out, not given only for its distance: nothing to
			// say).
			if _, ours := h.Aircraft(arrTail); !a.Free && ours && !landed && toGo <= traffic.DefaultClearToLandNM && (a.Traffic == "" || a.Why == "") {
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
		if f.done && !vacated {
			if _, err := h.World.Do(http.MethodPost, "/api/player", world.PlayerClearance{ICAO: "TFFJ", Runway: "10", Phase: world.PlayerVacated, Callsign: me}); err != nil {
				t.Errorf("POST /api/player vacated: %v", err)
			}
			vacated = true
			f.pos, f.hdg = stand.Position, stand.Heading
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
			landed, oursDownAt = true, now
			mark("%s landed (%s)", arrTail, v.State)
		}
		return landed && vacated
	})
	t.Logf("timeline:\n%s", strings.Join(timeline, "\n"))
	t.Logf("closest in the air: %.1f NM; ours down %v, the player down %v", closest, oursDownAt.Sub(start).Truncate(time.Second), meDownAt.Sub(start).Truncate(time.Second))
	if !finished {
		t.Errorf("not finished: %s landed %v; the player done %v", arrTail, landed, f != nil && f.done)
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
	cw := append(conflictLines(log.String(), arrTail), conflictLines(log.String(), me)...)
	if landsFirst {
		// AFIS, no separation given (the user decided): logged, see and avoid.
		t.Logf("not checked (lands first): %d within the opposite-direction minimum, %d conflict-watch lines", len(tooClose), len(cw))
	} else {
		check("never within the opposite-direction minimum in the air", tooClose)
		check("no conflict watch", cw)
	}
	var around []string
	for _, tx := range h.Heard() {
		if tx.Callsign == arrTail && strings.Contains(tx.Text, "going around") {
			around = append(around, tx.Text)
		}
	}
	check(arrTail+" never sent around", around)
	var js []string
	for _, j := range h.Sim.Jumps()[jumps0:] {
		if j.Tail == arrTail {
			js = append(js, fmt.Sprintf("%+v", j))
		}
	}
	check("no frame jumps of ours", js)
}
