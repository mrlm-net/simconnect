//go:build windows

package vfr

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/systems"
)

// TestTaxiSend: the rudder, throttle and both brakes in percent each
// sample; the parking brake once when asked, nothing after it.
func TestTaxiSend(t *testing.T) {
	f := &fakeControls{}
	tx := &Taxi{}
	if err := tx.Send(f, TaxiControls{Rudder: -0.25, Throttle: 0.3, Brake: 0.1}, systems.State{}); err != nil {
		t.Fatal(err)
	}
	_ = tx.Send(f, TaxiControls{Done: true, ParkingBrake: true}, systems.State{})
	_ = tx.Send(f, TaxiControls{Rudder: 1, Throttle: 1}, systems.State{})
	r, th, bl, br := f.values(systems.Rudder), f.values(systems.Throttle), f.values(systems.BrakeLeft), f.values(systems.BrakeRight)
	if len(r) != 2 || r[0] != -25 || r[1] != 0 || len(th) != 2 || th[0] != 30 || len(bl) != 2 || bl[0] != 10 || len(br) != 2 || br[0] != 10 {
		t.Errorf("rudder %v, throttle %v, brakes %v %v", r, th, bl, br)
	}
	if n := f.sets(systems.ParkingBrake); n != 1 {
		t.Errorf("parking brake set %d times", n)
	}
}
