//go:build windows

package pilot

import (
	"errors"

	"github.com/mrlm-net/simconnect/pkg/systems"
)

// Reason says why the engine refused to take the controls
// (Output.Refused) or gave them back (Output.HandbackReason).
type Reason string

const (
	// ReasonNoFuel: FUEL TOTAL QUANTITY reads 0: an engine start
	// (ENGINE_AUTO_START) would wait forever, a flight would not last.
	ReasonNoFuel Reason = "no-fuel"
	// ReasonAPUnpowered: the profile reads the autopilot's power and it
	// has none (systems.AutopilotState.Usable false): the stock C172
	// G1000 with avionics bus 2 dark.
	ReasonAPUnpowered Reason = "ap-unpowered"
	// ReasonGALanding: a light aircraft's approach reached
	// Config.HandbackAGLFt: the landing is the pilot's (the first
	// release flies no light aircraft landing).
	ReasonGALanding Reason = "ga-landing"
	// ReasonAPOff: the autopilot was ordered off (OrderAPOff): the pilot
	// flies.
	ReasonAPOff Reason = "ap-off"
)

// ErrRefused is what every RefusedError is (errors.Is).
var ErrRefused = errors.New("pilot: refused to take the controls")

// RefusedError is a refusal to take the controls, with its reason.
type RefusedError struct{ Reason Reason }

func (e *RefusedError) Error() string {
	return "pilot: refused to take the controls: " + string(e.Reason)
}

// Is makes errors.Is(err, ErrRefused) true.
func (e *RefusedError) Is(target error) bool { return target == ErrRefused }

// Ready reports whether the copilot can take the controls in state s:
// nil, or a *RefusedError. Refused: no fuel on board (systems.FuelQty
// read as 0), or the autopilot without power where the profile reads it.
// A value the profile does not read does not refuse. The engine checks it
// itself when it takes over (Output.Refused); the app may ask first,
// before starting the engines.
func Ready(s systems.State) error {
	if v, ok := s.Values[systems.FuelQty]; ok && v <= 0 {
		return &RefusedError{ReasonNoFuel}
	}
	if !s.AP.Usable() {
		return &RefusedError{ReasonAPUnpowered}
	}
	return nil
}

// readyOnGround is Ready for a take-off by hand: the autopilot's power
// is checked at its engage height instead.
func readyOnGround(s systems.State) error {
	if v, ok := s.Values[systems.FuelQty]; ok && v <= 0 {
		return &RefusedError{ReasonNoFuel}
	}
	return nil
}

// centred are the take-over's first actions, for every class: the
// elevator, ailerons and rudder centred (AXIS_ELEVATOR_SET,
// AXIS_AILERONS_SET, AXIS_RUDDER_SET 0 by default), so no axis left
// deflected by the player or a stale write fights the copilot.
func centred() []Action {
	return []Action{setValue(systems.Elevator, 0), setValue(systems.Aileron, 0), setValue(systems.Rudder, 0)}
}
