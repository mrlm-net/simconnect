package worldtest

import (
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// TestLineUpOnwardTNCM10 (#1731): a departure holding short of TNCM 10 on
// D lines up onward from where it holds, with no jump, moving no faster
// than the speed it reports (lineUpOverSpeedMS). Before, the line-up
// took C's entry, listed with D's holding point, routed back up D and round
// to C (some 300 m): the first leg 140° behind the aircraft, it pivoted on
// the spot, the reference point moving 5–6 m/s at a reported 0–1 kt (about
// 30 jump traces each line-up, WORLDTEST_SEED=1723 at 13:00Z).
// lineUpOverSpeedMS: lining up, the aircraft moves at most this much
// faster than the speed it reports (0.34 m/s with the fix, 7.0 before).
const lineUpOverSpeedMS = 1.0

func TestLineUpOnwardTNCM10(t *testing.T) {
	h, log := startTNCM(t)
	stand := -1
	for i, p := range h.Layout.Parking {
		if p.Label() == "A1" {
			stand = i
		}
	}
	if stand < 0 {
		t.Fatal("no stand A1 at TNCM")
	}
	jumps := len(h.Sim.Jumps())
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "departure", ICAO: "TNCM", Stand: stand, Runway: "10",
		Model: "FSLTL_B738_KLM", Tail: "TEX2", Tug: true}); err != nil {
		t.Fatal(err)
	}
	// Moved against the speed written, frame by frame on the ground: a
	// pivot moves the aircraft at a speed it does not report.
	var prev *Object
	var prevAt time.Time
	worst, worstKts, worstState := 0.0, 0.0, ""
	byState := map[string]float64{}
	if !h.Until(30*time.Minute, func() bool {
		v, _ := h.Aircraft("TEX2")
		if v.State == "departing" {
			return true
		}
		for _, o := range h.Sim.Objects() {
			if o.ATCID != "TEX2" || !o.OnGround {
				continue
			}
			now := h.Clock.Now()
			if prev != nil {
				if dt := now.Sub(prevAt).Seconds(); dt > 0 {
					ms := math.Hypot((o.Lat-prev.Lat)*111195, (o.Lon-prev.Lon)*111195*math.Cos(o.Lat*math.Pi/180)) / dt
					said := math.Max(o.GroundKts, prev.GroundKts) * 0.514444
					over := ms - said
					if over > worst {
						worst, worstKts, worstState = over, said/0.514444, v.State
					}
					if over > byState[v.State] {
						byState[v.State] = over
					}
				}
			}
			p := o
			prev, prevAt = &p, now
		}
		return false
	}) {
		v, _ := h.Aircraft("TEX2")
		t.Fatalf("TEX2 never took off (%s):\n%s", v.State, spawnFailures(log.String()))
	}
	t.Logf("TEX2 moved at most %.2f m/s faster than it said (%.0f kt said, %s); by state %v", worst, worstKts, worstState, byState)
	if o := byState["lining up"]; o > lineUpOverSpeedMS {
		t.Errorf("TEX2 moved %.2f m/s faster than it said while lining up, want ≤ %.1f", o, lineUpOverSpeedMS)
	}
	for _, j := range h.Sim.Jumps()[jumps:] {
		if j.Tail == "TEX2" {
			t.Errorf("TEX2 jumped: %.1f m %.1f° in %v at %.0f kt (%s)", j.Metres, j.TurnDeg, j.Dt, j.Kts, j.By)
		}
	}
	if lines := conflictLines(log.String(), "TEX2"); len(lines) > 0 {
		t.Errorf("conflict watch: %v", lines)
	}
}
