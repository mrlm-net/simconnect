//go:build windows

package vfr

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/systems"
)

// TestRunwayKeeperSend: active sends the rudder and aileron in percent,
// released centres them once, inactive sends nothing; NoAileron sends the
// rudder only.
func TestRunwayKeeperSend(t *testing.T) {
	f := &fakeControls{}
	k := NewRunwayKeeper(lkpr24())
	if err := k.Send(f, KeeperControls{Rudder: -0.25, Aileron: 0.5, Active: true}, systems.State{}); err != nil {
		t.Fatal(err)
	}
	_ = k.Send(f, KeeperControls{}, systems.State{})
	_ = k.Send(f, KeeperControls{Released: true}, systems.State{})
	r, a := f.values(systems.Rudder), f.values(systems.Aileron)
	if len(r) != 2 || r[0] != -25 || r[1] != 0 || len(a) != 2 || a[0] != 50 || a[1] != 0 {
		t.Errorf("rudder %v, aileron %v", r, a)
	}
	f, k.NoAileron = &fakeControls{}, true
	_ = k.Send(f, KeeperControls{Rudder: 0.1, Aileron: 0.5, Active: true}, systems.State{})
	if len(f.values(systems.Aileron)) != 0 || len(f.values(systems.Rudder)) != 1 {
		t.Errorf("NoAileron: %+v", f.calls)
	}
}
