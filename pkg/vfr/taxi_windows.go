//go:build windows

package vfr

import "github.com/mrlm-net/simconnect/pkg/systems"

// Send sets c's rudder, throttle and wheel brakes (pkg/systems' Controls:
// Rudder, Throttle, BrakeLeft and BrakeRight, in percent) from tc, and the
// parking brake (systems.ParkingBrake) once when tc asks for it. After
// that it sends nothing more. Feed it every sample (about 20 Hz). Pedals
// or a throttle that hold a value fight these writes. To check live: the
// default profile sends the throttle as AXIS_THROTTLE_SET 0…16383, where
// the reference flight sent THROTTLE_SET 0…16383; if the axis event's
// range is −16383…16383, a closed throttle would come out near half.
func (t *Taxi) Send(c APControls, tc TaxiControls, now systems.State) error {
	if t.parked {
		return nil
	}
	for _, v := range []struct {
		name string
		v    float64
	}{{systems.Rudder, tc.Rudder}, {systems.Throttle, tc.Throttle}, {systems.BrakeLeft, tc.Brake}, {systems.BrakeRight, tc.Brake}} {
		if err := c.SetValue(v.name, v.v*100, now); err != nil {
			return err
		}
	}
	if tc.ParkingBrake {
		t.parked = true
		return c.Set(systems.ParkingBrake, true, now)
	}
	return nil
}
