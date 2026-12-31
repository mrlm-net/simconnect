//go:build windows

package systems

import (
	"errors"
	"fmt"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// PowerStep is one step of a profile's power-up (Controls.PowerUp): key
// event Event with its data, sent only while every value of If reads on
// and none of Unless does. With one datum (or none: 0) it goes as
// TransmitClientEvent, with two to five as TransmitClientEventEx1 (the
// client needs ControlClientEx1). Once: sent at most once from Controls.Use
// or Reset on, for a toggle that a state read late would toggle back.
type PowerStep struct {
	Event  string   `json:"event"`
	Data   []uint32 `json:"data,omitempty"`
	If     []string `json:"if,omitempty"`
	Unless []string `json:"unless,omitempty"`
	Once   bool     `json:"once,omitempty"`
	Note   string   `json:"note,omitempty"`
}

// due reports whether step s is to be sent in state now.
func (s PowerStep) due(now State) bool {
	for _, k := range s.If {
		if now.Values[k] == 0 {
			return false
		}
	}
	for _, k := range s.Unless {
		if now.Values[k] != 0 {
			return false
		}
	}
	return true
}

// ControlClientEx1 is a ControlClient that also sends key events with up
// to five data (pkg/engine's and pkg/manager's do).
type ControlClientEx1 interface {
	TransmitClientEventEx1(objectID uint32, eventID uint32, groupID uint32, flags types.SIMCONNECT_EVENT_FLAG, data [5]uint32) error
}

// ErrNoEx1: a power-up step has more than one datum and the client sends
// no TransmitClientEventEx1.
var ErrNoEx1 = errors.New("systems: the client has no TransmitClientEventEx1")

// PowerUp sends the steps of the profile's power-up (Profile.PowerUp)
// that are due in state now (a Reader's), in order, and returns their
// events. Call it again with a fresh state until it sends nothing: a step
// waiting for another's effect (the C172 G1000's bus connection, once
// avionics switch 2 is on and its bus still dark) goes on a later call.
// ErrNoControl: the profile has no power-up.
func (c *Controls) PowerUp(now State) ([]string, error) {
	c.mu.Lock()
	steps := c.powerUp
	c.mu.Unlock()
	if len(steps) == 0 {
		return nil, fmt.Errorf("%w: power-up", ErrNoControl)
	}
	var sent []string
	for i, s := range steps {
		c.mu.Lock()
		done := c.onceSent[i]
		c.mu.Unlock()
		if done || !s.due(now) {
			continue
		}
		if err := c.eventEx(s.Event, s.Data); err != nil {
			return sent, err
		}
		sent = append(sent, s.Event)
		if s.Once {
			c.mu.Lock()
			if c.onceSent == nil {
				c.onceSent = map[int]bool{}
			}
			c.onceSent[i] = true
			c.mu.Unlock()
		}
	}
	return sent, nil
}

// eventEx sends event name with data: one datum (or none) the plain way,
// more through TransmitClientEventEx1.
func (c *Controls) eventEx(name string, data []uint32) error {
	if len(data) <= 1 {
		var d uint32
		if len(data) == 1 {
			d = data[0]
		}
		return c.event(name, d)
	}
	if len(data) > 5 {
		return fmt.Errorf("systems: %s: %d data, at most 5", name, len(data))
	}
	id, client, err := c.mapped(name)
	if err != nil {
		return err
	}
	ex, ok := client.(ControlClientEx1)
	if !ok {
		return fmt.Errorf("%w: %s", ErrNoEx1, name)
	}
	var d [5]uint32
	copy(d[:], data)
	return ex.TransmitClientEventEx1(types.SIMCONNECT_OBJECT_ID_USER, id,
		types.SIMCONNECT_GROUP_PRIORITY_HIGHEST, types.SIMCONNECT_EVENT_FLAG_GROUPID_IS_PRIORITY, d)
}
