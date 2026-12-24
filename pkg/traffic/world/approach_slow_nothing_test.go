package world

import (
	"errors"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// leftOnlyArrival is at its slowest with its route as long as it goes: a
// Slow leaves the time for a hold only.
type leftOnlyArrival struct {
	arrivalCtl
}

func (s *leftOnlyArrival) AbsorbDelay(time.Duration) (traffic.Absorption, error) {
	return traffic.Absorption{Left: time.Minute}, nil
}
func (s *leftOnlyArrival) ProcedureRoute() []airport.LatLon { return nil }

// TestSlowThatLosesNothing (#1762 b): the player's Slow that changes
// neither the speed nor the track is answered "nothing more to slow", not
// taken.
func TestSlowThatLosesNothing(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case f := <-cc.cmds:
				f()
			case <-stop:
				return
			}
		}
	}()
	cc.items[1] = &controlled{ID: 1, Tail: "SWR892", ICAO: "LKPR", cc: cc, arr: &leftOnlyArrival{}, removed: make(chan struct{})}
	s := traffic.NewApproachSequencer("24", traffic.SequencerOptions{})
	s.Update(cc.clock.Now(), []traffic.ApproachAircraft{{Callsign: "SWR892", Wake: traffic.Wake{ICAO: traffic.WakeMedium, Recat: traffic.RecatD}, DistanceToGoNM: 30, GroundKts: 220, FinalKts: 140, Runway: "24"}})
	q := &sequences{cc: cc, seq: map[string]*traffic.ApproachSequencer{"LKPR 24": s}, seqSaid: map[string]seqSaid{}}
	if err := q.approachAction("LKPR", "SWR892", "slow"); !errors.Is(err, errNothingToSlow) {
		t.Fatalf("slow with nothing to lose on: %v, want %v", err, errNothingToSlow)
	}
}
