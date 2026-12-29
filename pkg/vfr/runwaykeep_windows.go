//go:build windows

package vfr

import "github.com/mrlm-net/simconnect/pkg/systems"

// Send sets c's rudder and aileron (pkg/systems' Controls: AXIS_RUDDER_SET
// and AXIS_AILERONS_SET by default, −16383…16383) from c's controls: while
// Active, and centred once when Released; nothing otherwise, so the
// player's controls are left alone. The aileron is not sent when
// NoAileron is set. Feed it every frame or two (15–30 Hz): a 1 s update is
// too slow to keep a centreline. Pedals or a yoke that hold a value fight
// these writes.
func (k *RunwayKeeper) Send(c APControls, kc KeeperControls, now systems.State) error {
	if !kc.Active && !kc.Released {
		return nil
	}
	if err := c.SetValue(systems.Rudder, kc.Rudder*100, now); err != nil {
		return err
	}
	if k.NoAileron {
		return nil
	}
	return c.SetValue(systems.Aileron, kc.Aileron*100, now)
}
