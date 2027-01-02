//go:build windows

package flight

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// overlapInj counts the fleet's placements running at once.
type overlapInj struct {
	fleetInj
	in, most atomic.Int32
	mu       sync.Mutex
}

func (o *overlapInj) PlaceFlown(_ uint32, _ traffic.FlownPose) error {
	n := o.in.Add(1)
	for {
		m := o.most.Load()
		if n <= m || o.most.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(200 * time.Microsecond)
	o.in.Add(-1)
	return nil
}

func (o *overlapInj) Takeover(obj uint32) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.fleetInj.Takeover(obj)
}

// TestGhostFleetTickAndHandleApart: a host ticking the fleet on its own
// timer while Handle gets the messages on another goroutine never has two
// of the fleet's sends at once (live: SetDataOnSimObject on two goroutines
// dropped the SimConnect pipe, 0xC00000B0).
func TestGhostFleetTickAndHandleApart(t *testing.T) {
	player := &Track{Samples: []Sample{{T: 100, Lat: 50, Lon: 14}, {T: 200, Lat: 50, Lon: 14}}}
	sc := &Scene{Aircraft: []*SceneAircraft{{Key: "A", Title: "A320", Track: sceneTrack(100, 90, 50.01)}}}
	c, inj := &fleetClient{}, &overlapInj{}
	p := NewPlayer(player)
	f := NewGhostFleet(c, inj, sc, p, FleetOptions{Budget: 2})
	now := time.Now()
	p.Seek(5, now)
	f.Tick(now)
	f.Handle(assigned(c.reqs[0], 501))
	other := engine.Message{SIMCONNECT_RECV: &types.SIMCONNECT_RECV{DwID: types.DWORD(types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA)}}
	stop := time.Now().Add(400 * time.Millisecond)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for time.Now().Before(stop) {
			f.Tick(time.Now())
		}
	}()
	go func() {
		defer wg.Done()
		for time.Now().Before(stop) {
			f.Handle(other)
		}
	}()
	wg.Wait()
	if m := inj.most.Load(); m > 1 {
		t.Fatalf("%d placements at once", m)
	}
}
