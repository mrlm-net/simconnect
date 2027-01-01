package worldtest

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestLOWILiveRun replays the live LOWI run of 2026-12-31 (the film's
// flow): the player's C172 parked on N11, its ATC naming that stand; ours
// AUA907 departing 26 from gate 8, DLH2EH landing 26 from 12 NM out ahead
// of it. Runway 26 has no entry at its threshold: AUA907 backtracks.
//   - The player's own aircraft on N11 never keeps N11 from being held for
//     it (live: "stand N11 not held for it: aircraft 606208 holds N11",
//     606208 the user object).
//   - AUA907 is told "enter runway 26 and backtrack, line up and wait"
//     before "cleared for take-off", and cleared only once lined up (live:
//     the take-off clearance 11 s before the backtrack).
//   - DLH2EH reports "vacated" as it leaves the runway, not later (live:
//     2.5 min after its touchdown, the time of its backtrack to A).
//   - Nobody is told to contact the station and frequency it is on (LOWI
//     tower works delivery and ground on 120.10 at night; live: "readback
//     correct, contact Innsbruck Tower 120.10" from Innsbruck Tower on
//     120.10, then a second check-in), and no crew greets one station twice.
func TestLOWILiveRun(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	t.Run("LOWI", func(t *testing.T) { lowiLive(t, lowiData(t)) })
}

// lowiData is the data directory with LOWI's layout, else the subtest skips.
func lowiData(t *testing.T) string {
	t.Helper()
	d := dataDir(t)
	if _, err := os.Stat(filepath.Join(d, "LOWI", "layout.json")); err != nil {
		t.Skip("no LOWI data")
	}
	return d
}

func lowiLive(t *testing.T, data string) {
	const me, meModel = "OKDBS", "Cessna 172"
	const depTail, arrTail = "AUA907", "DLH2EH"
	log := &lockedBuf{}
	o := Options{DataDir: data, ICAO: "LOWI", Manual: true, FrameRate: 10,
		AircraftTitles: slices.Clone(lowiLiveTitles)}
	o.World.Output = log
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	defer func() {
		if t.Failed() {
			_ = os.WriteFile(filepath.Join(os.TempDir(), "lowi-live.log"), []byte(log.String()), 0o644)
		}
	}()
	l := h.Layout
	stand := func(label string, gate bool) int {
		for i, p := range l.Parking {
			if p.Label() == label && (!gate || p.Radius >= 20) {
				return i
			}
		}
		t.Fatalf("no stand %s", label)
		return -1
	}
	sp := l.Parking[stand("N11", false)]
	gndFt := l.Altitude / 0.3048
	wx := nav.StaticWeather(270, 3, 9999, 8, 0, 1018)
	h.World.SetWeather(&wx)
	if _, err := h.World.Do(http.MethodPost, "/api/runway-use", map[string]string{"icao": "LOWI", "runway": "26"}); err != nil {
		t.Fatalf("runway-use 26: %v", err)
	}
	h.SetUser(func(u *Object) {
		u.Title, u.ATCID = "Cessna 172", me
		u.Lat, u.Lon, u.Heading, u.AltFt, u.OnGround, u.GroundKts, u.VSFpm = sp.Position.Lat, sp.Position.Lon, sp.Heading, gndFt, true, 0, 0
		u.EnginesRunning = true
	})
	h.Advance(30 * time.Second) // parked there a while, seen on it
	// Its ATC names N11 as it asks to taxi (the player stays parked: the
	// stand check is what matters here).
	if _, err := h.World.Do(http.MethodPost, "/api/player", world.PlayerClearance{ICAO: "LOWI", Runway: "26R", Phase: world.PlayerTaxi, Callsign: me, Model: meModel, Stand: "N11"}); err != nil {
		t.Fatalf("POST /api/player: %v", err)
	}
	spawn := func(r world.SpawnRequest) {
		t.Helper()
		r.ICAO = "LOWI"
		if _, err := h.World.Do(http.MethodPost, "/api/control", r); err != nil {
			t.Fatalf("spawn %s %s: %v", r.Kind, r.Tail, err)
		}
	}
	spawn(world.SpawnRequest{Kind: "departure", Tail: depTail, Model: "FSLTL_FAIB_A320_AUA-Austrian", Stand: stand("8", true), Runway: "26", PushInMin: 2, Procedure: true})
	arrSpawned := false
	var landedAt, vacatingAt time.Time
	var linedUpAt time.Time
	finished := h.Until(60*time.Minute, func() bool {
		if !arrSpawned {
			if v, ok := h.Aircraft(depTail); ok && v.State == "taxiing" {
				arrSpawned = true
				spawn(world.SpawnRequest{Kind: "arrival", Tail: arrTail, Model: "FSLTL A20N DLH Lufthansa", Stand: stand("5", true), Runway: "26", InjectApproach: true, SpawnNm: 12})
			}
		}
		if v, ok := h.Aircraft(arrTail); ok {
			if noStarLanded(v) && landedAt.IsZero() {
				landedAt = h.Clock.Now()
			}
			if v.State == "vacating" && vacatingAt.IsZero() {
				vacatingAt = h.Clock.Now()
			}
		}
		if v, ok := h.Aircraft(depTail); ok && (v.State == "lined up" || v.State == "departing") && linedUpAt.IsZero() {
			linedUpAt = h.Clock.Now()
		}
		v, ok := h.Aircraft(depTail)
		return arrSpawned && !vacatingAt.IsZero() && (!ok || v.State == "departing" || v.Done)
	})
	if !finished {
		t.Errorf("not finished: %s landed %v vacated %v", arrTail, !landedAt.IsZero(), !vacatingAt.IsZero())
	}

	var standLines []string
	for _, ln := range strings.Split(log.String(), "\n") {
		if strings.Contains(ln, "player: stand N11 not held") {
			standLines = append(standLines, ln)
		}
	}
	if len(standLines) > 0 {
		t.Errorf("the user aircraft keeps its own stand from it (%d):\n%s", len(standLines), strings.Join(standLines[:min(3, len(standLines))], "\n"))
	}

	// To the station and frequency it is said on; a crew's greeting
	// to a station it has called before.
	var same, twice, radio []string
	for _, tx := range h.Heard() {
		if tx.Callsign == depTail || tx.Callsign == arrTail {
			radio = append(radio, tx.At.Format("15:04:05")+" "+tx.Frequency+" "+tx.Text)
		}
	}
	t.Logf("radio:\n%s", strings.Join(radio, "\n"))
	greetedOn := map[string]bool{}
	greets := []string{"morning", "afternoon", "evening", "good day", "hello"}
	for _, tx := range h.Heard() {
		st, f := tx.Params[traffic.ParamStation], tx.Params[traffic.ParamFreq]
		if !tx.Pilot && f != "" && f == tx.Frequency && (tx.Intent == traffic.IntentContact || strings.Contains(tx.Text, "contact")) {
			same = append(same, tx.At.Format("15:04:05")+" "+tx.Text+" (on "+tx.Frequency+")")
		}
		if !tx.Pilot || st == "" || !strings.HasPrefix(tx.Text, st) {
			continue
		}
		key := tx.Callsign + " " + st + " " + tx.Frequency
		low := strings.ToLower(tx.Text)
		if slices.ContainsFunc(greets, func(w string) bool { return strings.Contains(low, w) }) && !strings.Contains(low, ", good day, "+strings.ToLower(tx.Callsign)) {
			if greetedOn[key] {
				twice = append(twice, tx.At.Format("15:04:05")+" "+tx.Text)
			}
			greetedOn[key] = true
		}
	}
	if len(same) > 0 {
		t.Errorf("told to contact the station it is on (%d):\n%s", len(same), strings.Join(same, "\n"))
	}
	if len(twice) > 0 {
		t.Errorf("a station greeted twice (%d):\n%s", len(twice), strings.Join(twice, "\n"))
	}

	var backAt, takeoffAt, vacatedAt time.Time
	for _, tx := range h.Heard() {
		switch {
		case tx.Callsign == depTail && !tx.Pilot && strings.Contains(tx.Text, "backtrack") && backAt.IsZero():
			backAt = tx.At
		case tx.Callsign == depTail && !tx.Pilot && strings.Contains(tx.Text, "cleared for take-off") && takeoffAt.IsZero():
			takeoffAt = tx.At
		case tx.Callsign == arrTail && tx.Pilot && strings.Contains(tx.Text, " vacated") && !strings.Contains(tx.Text, "When vacated") && vacatedAt.IsZero():
			vacatedAt = tx.At
		}
	}
	t.Logf("%s: backtrack %v, lined up %v, take-off %v", depTail, clockOf(backAt), clockOf(linedUpAt), clockOf(takeoffAt))
	switch {
	case backAt.IsZero() || takeoffAt.IsZero():
		t.Errorf("%s: no backtrack (%v) or take-off clearance (%v)", depTail, !backAt.IsZero(), !takeoffAt.IsZero())
	case takeoffAt.Before(backAt):
		t.Errorf("%s cleared for take-off %s before its backtrack", depTail, backAt.Sub(takeoffAt))
	case linedUpAt.IsZero() || takeoffAt.Before(linedUpAt):
		t.Errorf("%s cleared for take-off before lined up (lined up %v)", depTail, clockOf(linedUpAt))
	}
	t.Logf("%s: touchdown %v, vacating %v, vacated call %v (%s after the touchdown)", arrTail, clockOf(landedAt), clockOf(vacatingAt), clockOf(vacatedAt), vacatingAt.Sub(landedAt).Truncate(time.Second))
	if vacatedAt.IsZero() || vacatingAt.IsZero() {
		t.Errorf("%s: no vacated call (%v) or vacating (%v)", arrTail, !vacatedAt.IsZero(), !vacatingAt.IsZero())
	} else if d := vacatedAt.Sub(vacatingAt); d > 5*time.Second || d < -5*time.Second {
		t.Errorf("%s vacated call %s off its leaving the runway", arrTail, d)
	}
}

var lowiLiveTitles = []string{"FSLTL_FAIB_A320_AUA-Austrian", "FSLTL A20N DLH Lufthansa"}

func clockOf(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Format("15:04:05")
}
