package worldtest

import (
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// speedMotionMS: on the ground an aircraft moves, frame to frame, at most
// this much faster than the speed written with its placements (#1735).
// The INITPOSITION Airspeed is whole knots (up to 0.26 m/s rounded off);
// the reference point swings a little in a turn.
const speedMotionMS = 0.35

// speedCase is a departure of TestGroundSpeedMatchesMotion: from stand on
// icao's runway, of model.
type speedCase struct {
	name, icao, stand, runway, model string
}

// TestGroundSpeedMatchesMotion (#1735): a departure moves no faster, frame
// by frame, than the speed written with each placement: its push (the
// backwards speed written as VELOCITY BODY Z), its taxi from a standstill
// and its line-up, on both TNCM runways and at LKPR with several types.
// Before, starting to roll from a standstill it was placed at the standing
// aircraft's rate (every 30th frame) until it had moved: one placement
// carried up to a second's travel, 0.26 m in a frame at a written 1 kt
// (2.1 m/s over it, TNCM). The push read 1.6 m/s over its written 0 kt
// Airspeed: its speed is the VELOCITY BODY Z written with it.
func TestGroundSpeedMatchesMotion(t *testing.T) {
	for _, k := range []speedCase{
		{"TNCM10_B738", "TNCM", "A1", "10", "FSLTL_B738_KLM"},
		{"TNCM28_B738", "TNCM", "A1", "28", "FSLTL_B738_KLM"},
		{"LKPR24_A320", "LKPR", "C22", "24", "FSLTL_FAIB_A320_SmartWings_CzechAirlinesLivery"},
		{"LKPR24_B739", "LKPR", "C22", "24", "FSLTL_FAIB_B739_THY-Turkish Airlines"},
		{"LKPR24_E190", "LKPR", "C22", "24", "FSLTL_E190_KLM"},
		{"LKPR24_DA62", "LKPR", "C22", "24", "DA62 Passengers :: Private 02"},
	} {
		t.Run(k.name, func(t *testing.T) { speedRun(t, k) })
	}
}

// speedRun runs one speedCase to its take-off roll.
func speedRun(t *testing.T, k speedCase) {
	var h *Harness
	log := &lockedBuf{}
	if k.icao == "TNCM" {
		h, log = startTNCM(t)
	} else {
		h = startLKPR(t)
	}
	h.World.UseRunway(k.icao, k.runway)
	stand, err := h.Layout.ParkingIndex(k.stand)
	if err != nil {
		t.Fatal(err)
	}
	const tail = "SPD1"
	jumps := len(h.Sim.Jumps())
	if _, err := h.World.Do(http.MethodPost, "/api/control", world.SpawnRequest{Kind: "departure", ICAO: k.icao, Stand: stand, Runway: k.runway,
		Model: k.model, Tail: tail, Tug: true}); err != nil {
		t.Fatal(err)
	}
	// Moved against the speed written, frame by frame: the larger of the
	// Airspeed and the backwards speed, of this frame's placement and the
	// last.
	written := func(o Object) float64 {
		return math.Max(o.GroundKts*0.514444, math.Abs(o.bodyZMS))
	}
	var prev *Object
	var prevAt time.Time
	worst := map[string]float64{}
	at := map[string]string{}
	seen := map[string]bool{}
	if !h.Until(40*time.Minute, func() bool {
		v, _ := h.Aircraft(tail)
		if v.State == "departing" {
			return true
		}
		for _, o := range h.Sim.Objects() {
			if o.ATCID != tail || !o.OnGround {
				continue
			}
			now := h.Clock.Now()
			if prev != nil {
				if dt := now.Sub(prevAt).Seconds(); dt > 0 {
					m := math.Hypot((o.Lat-prev.Lat)*111195, (o.Lon-prev.Lon)*111195*math.Cos(o.Lat*math.Pi/180))
					said := math.Max(written(o), written(*prev))
					if m > 0 {
						seen[v.State] = true
					}
					if over := m/dt - said; over > worst[v.State] {
						worst[v.State] = over
						at[v.State] = fmt.Sprintf("%.3f m in %.2f s at %.2f m/s written", m, dt, said)
					}
				}
			}
			p := o
			prev, prevAt = &p, now
		}
		return false
	}) {
		v, _ := h.Aircraft(tail)
		t.Fatalf("%s never took off (%s):\n%s", tail, v.State, spawnFailures(log.String()))
	}
	t.Logf("moved over the speed written, by state: %v", worst)
	for _, s := range []string{"pushback", "taxiing", "lining up"} {
		if !seen[s] && !(s == "pushback" && strings.HasPrefix(k.model, "DA62")) {
			t.Errorf("%s never moved %s", tail, s)
		}
	}
	for s, o := range worst {
		if o > speedMotionMS {
			t.Errorf("%s moved %.2f m/s faster than the speed written %s (%s), want ≤ %.2f", tail, o, s, at[s], speedMotionMS)
		}
	}
	for _, j := range h.Sim.Jumps()[jumps:] {
		if j.Tail == tail {
			t.Errorf("%s jumped: %.1f m %.1f° in %v at %.0f kt (%s)", tail, j.Metres, j.TurnDeg, j.Dt, j.Kts, j.By)
		}
	}
	if lines := conflictLines(log.String(), tail); len(lines) > 0 {
		t.Errorf("conflict watch: %v", lines)
	}
}
