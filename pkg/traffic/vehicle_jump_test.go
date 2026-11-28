package traffic

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"
)

// smoothWatch holds a service vehicle's placements to the jump trace's
// rule (JumpTraced, #1725): the Injector's clock steps with the updates
// the test drives (simulated time, not the wall clock's milliseconds
// between them), and each placement is checked against the one before.
// Before, the trace only printed: TestServiceVehiclesSmooth logged tug
// steps of 1.1-2.0 m "at 0 kt" and passed.
type smoothWatch struct {
	clk  time.Time
	inj  *Injector
	id   uint32
	last lastSent
	// report hears each jump, once a placement.
	report func(msg string)
}

// newSmoothWatch watches the placements inj makes, on its own clock.
func newSmoothWatch(inj *Injector, report func(string)) *smoothWatch {
	w := &smoothWatch{clk: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC), inj: inj, report: report}
	inj.now = func() time.Time { return w.clk }
	return w
}

// watch has it check object id.
func (w *smoothWatch) watch(id uint32) { w.id = id }

// update steps the clock by dt seconds, runs f (an Update by dt) and
// checks what it placed.
func (w *smoothWatch) update(dt float64, f func()) {
	w.clk = w.clk.Add(time.Duration(dt * float64(time.Second)))
	f()
	w.check()
}

// check compares the watched object's last placement with the one before.
func (w *smoothWatch) check() {
	w.inj.mu.Lock()
	var s lastSent
	if o, ok := w.inj.objects[w.id]; ok {
		s = o.sent
	}
	w.inj.mu.Unlock()
	if s.at.IsZero() || s.at.Equal(w.last.at) {
		return
	}
	last := w.last
	w.last = s
	if last.at.IsZero() {
		return
	}
	d := localDist(last.pos, s.pos)
	turn := math.Abs(math.Remainder(s.hdg-last.hdg, 360))
	dt := s.at.Sub(last.at)
	if JumpTraced(math.Max(last.kts, s.kts), dt, last.gap, d, turn) {
		w.report(fmt.Sprintf("jumped %.2f m, %.1f° in %s at %.0f kt", d, turn, dt, s.kts))
	}
}

// TestSmoothWatchCatchesStep: the watch catches a vehicle placed 1.5 m on
// at 0 kt a frame later, as the jump trace prints it (#1725), and passes
// one moving at its speed.
func TestSmoothWatchCatchesStep(t *testing.T) {
	c := &tugClient{}
	inj := NewInjector(c)
	var got []string
	w := newSmoothWatch(inj, func(m string) { got = append(got, m) })
	const id = 55
	if err := inj.Takeover(id); err != nil {
		t.Fatal(err)
	}
	inj.Handle(groundMsg(DefaultInjectRequestBase+1, id, 1200, 3))
	w.watch(id)
	at := GroundPose{Position: lkpr, Heading: 90}
	place := func(p GroundPose) {
		if err := inj.PlaceMoving(id, p); err != nil && !errors.Is(err, ErrGroundUnknown) {
			t.Fatal(err)
		}
	}
	for k := 0; k < 3; k++ {
		w.update(0.1, func() { place(at) })
	}
	if len(got) != 0 {
		t.Fatalf("at rest: %v", got)
	}
	// At 3 kt: 0.15 m a frame.
	moving := at
	moving.GroundSpeedKts = PushbackSpeedKts
	for k := 0; k < 10; k++ {
		moving.Position = offsetHeading(moving.Position, 90, PushbackSpeedKts*ktsToMS*0.1)
		w.update(0.1, func() { place(moving) })
	}
	if len(got) != 0 {
		t.Fatalf("moving at %.0f kt: %v", PushbackSpeedKts, got)
	}
	// 1.5 m on in a frame, at 0 kt.
	still := GroundPose{Position: offsetHeading(moving.Position, 90, 1.5), Heading: 90}
	w.update(0.1, func() { place(still) })
	if len(got) != 1 {
		t.Fatalf("a 1.5 m step at 0 kt: caught %d times (%v)", len(got), got)
	}
	t.Logf("caught: %s", got[0])
}
