package worldtest

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// gameDebrief is GET /api/game as a debrief reads it.
type gameDebrief struct {
	On          bool              `json:"on"`
	Score       int               `json:"score"`
	Started     time.Time         `json:"started"`
	EndedAt     *time.Time        `json:"endedAt"`
	DurationSec float64           `json:"durationSec"`
	LastSeq     int               `json:"lastSeq"`
	Tally       []world.GameTally `json:"tally"`
	EventLog    []world.GameEvent `json:"eventLog"`
}

func debrief(t *testing.T, h *Harness, query string) gameDebrief {
	t.Helper()
	var g gameDebrief
	if err := h.World.Get("/api/game"+query, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func tallyOf(g gameDebrief, kind string) world.GameTally {
	for _, k := range g.Tally {
		if k.Kind == kind {
			return k
		}
	}
	return world.GameTally{}
}

// TestGameTallyAndEvents (VECTOR.PRO #123): a LKPR game, the player on
// delivery, one departure kept waiting for its IFR clearance until one
// point is taken, then cleared and flown out by the AI's ground and
// tower. GET /api/game "tally" has flight {1, +10} and wait {1, -1},
// every other kind 0, and sums to the score; "eventLog" has the wait and
// the flight as data (kind, points, the call sign, traffic time), and
// ?since= pages it; once the game is over, "endedAt" and "durationSec"
// say when and how long in traffic time.
func TestGameTallyAndEvents(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the World")
	}
	h, err := Start(Options{DataDir: dataDir(t), ICAO: "LKPR", Manual: true, FrameRate: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.World.SetStaffed([]world.StaffedStation{{ICAO: "LKPR", Position: "delivery", Mode: "silent"}})
	// One flight: the next after 7 hours.
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": true, "icao": "LKPR", "intervalSec": 36000}); err != nil {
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
		t.Fatalf("the game spawned no departure waiting for its clearance: %+v", debrief(t, h, ""))
	}
	// One point for the wait, then the clearance before the next (30 s).
	if !h.Until(90*time.Second, func() bool { return tallyOf(debrief(t, h, ""), world.GameEventWait).Count > 0 }) {
		t.Fatalf("%s: no wait charged in 90 s", dep.Tail)
	}
	mid := debrief(t, h, "")
	if _, err := h.World.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/clearance", dep.ID), nil); err != nil {
		t.Fatal(err)
	}
	if !h.Until(45*time.Minute, func() bool { return tallyOf(debrief(t, h, ""), world.GameEventFlight).Count > 0 }) {
		v, _ := h.Aircraft(dep.Tail)
		t.Fatalf("%s never handled in 45 min (%s)", dep.Tail, v.State)
	}
	g := debrief(t, h, "")
	sum := 0
	for _, k := range g.Tally {
		sum += k.Points
		want := world.GameTally{Kind: k.Kind, Label: k.Label}
		switch k.Kind {
		case world.GameEventFlight:
			want.Count, want.Points = 1, 10
		case world.GameEventWait:
			want.Count, want.Points = 1, -1
		}
		if k != want || k.Label == "" {
			t.Errorf("tally %+v, want %+v (labelled)", k, want)
		}
	}
	if len(g.Tally) != 9 || sum != g.Score || g.Score != 9 {
		t.Errorf("tally %+v sums to %d, score %d, want 9 kinds summing to the score 9", g.Tally, sum, g.Score)
	}
	// The events as data.
	var wait, flight world.GameEvent
	for _, e := range g.EventLog {
		switch e.Kind {
		case world.GameEventWait:
			wait = e
		case world.GameEventFlight:
			flight = e
		}
	}
	if wait.Points != -1 || !slices.Equal(wait.Tails, []string{dep.Tail}) || wait.Text == "" {
		t.Errorf("wait event %+v, want -1 for %s", wait, dep.Tail)
	}
	if flight.Points != 10 || !slices.Equal(flight.Tails, []string{dep.Tail}) || flight.Seq <= wait.Seq {
		t.Errorf("flight event %+v after wait %+v, want +10 for %s later", flight, wait, dep.Tail)
	}
	if now := trafficNow(t, h); flight.At.After(now) || now.Sub(flight.At) > 5*time.Minute || !wait.At.After(g.Started) || !flight.At.After(wait.At) {
		t.Errorf("at: wait %v, flight %v, started %v, traffic now %v: want traffic time, in order", wait.At, flight.At, g.Started, now)
	}
	// Paged: after what the debrief had read mid-game, only the newer.
	page := debrief(t, h, fmt.Sprintf("?since=%d", mid.LastSeq))
	if len(page.EventLog) == 0 || page.EventLog[0].Seq != mid.LastSeq+1 || page.EventLog[len(page.EventLog)-1].Seq != page.LastSeq {
		t.Errorf("?since=%d: %+v, want %d to %d", mid.LastSeq, page.EventLog, mid.LastSeq+1, page.LastSeq)
	}
	if slices.ContainsFunc(page.EventLog, func(e world.GameEvent) bool { return e.Kind == world.GameEventWait }) {
		t.Errorf("?since=%d served the wait read before it", mid.LastSeq)
	}
	if _, err := h.World.Do(http.MethodGet, "/api/game?since=x", nil); err == nil {
		t.Error("?since=x taken")
	}
	// Running: no end, a duration up to now.
	if g.EndedAt != nil || g.DurationSec <= 0 {
		t.Errorf("running: endedAt %v, durationSec %v", g.EndedAt, g.DurationSec)
	}
	h.Advance(10 * time.Second)
	if _, err := h.World.Do(http.MethodPost, "/api/game", map[string]any{"on": false}); err != nil {
		t.Fatal(err)
	}
	end := debrief(t, h, "")
	h.Advance(time.Minute)
	later := debrief(t, h, "")
	if end.EndedAt == nil || later.EndedAt == nil || !later.EndedAt.Equal(*end.EndedAt) || later.DurationSec != end.DurationSec ||
		end.DurationSec != end.EndedAt.Sub(end.Started).Seconds() {
		t.Errorf("over: endedAt %v, durationSec %v; a minute later %v, %v", end.EndedAt, end.DurationSec, later.EndedAt, later.DurationSec)
	}
	if last := end.EventLog[len(end.EventLog)-1]; last.Kind != world.GameEventOver || !last.At.Equal(*end.EndedAt) {
		t.Errorf("last event %+v, want over at endedAt", last)
	}
	if end.Score != 9 || tallyOf(end, world.GameEventFlight).Count != 1 {
		t.Errorf("over: score %d, tally %+v", end.Score, end.Tally)
	}
}
