package traffic

import (
	"math"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// TestStandServicesTurnBack (#1761 d): stairs and a bus told to leave while
// still driving in turn round and go home, clear of the push at once,
// without a jump: before, they drove on in (LFPG: 5.4 km at 4 m/s) and were
// removed at the push.
func TestStandServicesTurnBack(t *testing.T) {
	g := lkprGraph(t)
	l := g.Layout
	prof := ProfileFor("A320").Motion
	type vehicle interface {
		FuelService
		Attach(GroundPose) error
	}
	n := 0
	for _, stand := range l.Parking {
		if stand.IsGate() || stand.Size() == airport.StandNone || stand.Radius*2 < prof.SpanMeters {
			continue
		}
		n++
		pose := GroundPose{Position: StandPoint(stand, 0), Heading: stand.Heading}
		for _, kind := range []string{"stairs", "bus"} {
			c := &tugClient{}
			inj := NewInjector(c)
			var v vehicle
			var shown func() GroundPose
			switch kind {
			case "stairs":
				s := NewSimObjectStairs(c, inj, "FSDT_Staircase", 9003, prof)
				s.Layout = l
				v, shown = s, func() GroundPose { return shownIn(s.pose, s.arrive, s.away) }
			default:
				b := NewSimObjectBus(c, inj, "FSDT_Cobus_3000", 9003, 0, prof)
				b.Layout = l
				v, shown = b, func() GroundPose { return shownIn(b.pose, b.arrive, b.away) }
			}
			if err := v.Attach(pose); err != nil {
				t.Fatal(err)
			}
			v.Handle(assignedMsg(9003, 57))
			inj.Handle(groundMsg(DefaultInjectRequestBase+1, 57, 1200, 3))
			var last *GroundPose
			jumped := false
			step := func(leave bool) {
				if err := v.Update(pose, leave, 1.0/60); err != nil {
					t.Fatal(err)
				}
				p := shown()
				if last != nil && !jumped {
					d, turn := localDist(last.Position, p.Position), math.Abs(math.Remainder(p.Heading-last.Heading, 360))
					if d > 0.5 || turn > 3 {
						jumped = true
						t.Errorf("%s %s: jumped %.1f m, %.1f° in a frame", stand.Label(), kind, d, turn)
					}
				}
				last = &p
			}
			for i := 0; i < 60*20; i++ {
				step(false)
			}
			if v.Fuelling() {
				continue // a short way in: there already
			}
			for i := 0; i < 60*30 && !v.Clear(); i++ {
				step(true)
			}
			if !v.Clear() {
				t.Errorf("%s %s: told to leave on its way in, not clear of the push 30 s on", stand.Label(), kind)
			}
			for i := 0; i < 60*1800 && !v.Done(); i++ {
				step(true)
				if v.Fuelling() {
					t.Fatalf("%s %s: told to leave, drove on to the aircraft", stand.Label(), kind)
				}
			}
			if !v.Done() {
				t.Errorf("%s %s: told to leave on its way in, never home", stand.Label(), kind)
			}
		}
	}
	if n == 0 {
		t.Fatal("no remote stand at LKPR")
	}
}

// shownIn is pose as placed: in its lane on the road it drives (place).
func shownIn(pose GroundPose, arrive, away *GroundMover) GroundPose {
	road := arrive
	if road == nil {
		road = away
	}
	return lane(pose, road)
}
