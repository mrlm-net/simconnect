//go:build windows

package manager

import "testing"

// TestIsInRunningGameFlightCameraSubstateZero: MSFS 2024 reports a six DoF
// camera set by an add-on with substate 0 (Uninitialized) while a flight is
// loaded (C172 on the ground at LKKB, 2026-12-31). That is a running game;
// a menu with substate 0 is not.
func TestIsInRunningGameFlightCameraSubstateZero(t *testing.T) {
	for _, c := range []struct {
		name  string
		state SimState
		want  bool
	}{
		{"six DoF, substate 0", SimState{SimRunning: true, Camera: CameraStateSixDoF, Substate: CameraSubstateUninitialized}, true},
		{"cockpit, substate 0", SimState{SimRunning: true, Camera: CameraStateCockpit, Substate: CameraSubstateUninitialized}, true},
		{"chase, substate 0", SimState{SimRunning: true, Camera: CameraStateExternalChase, Substate: CameraSubstateUninitialized}, true},
		{"main menu, substate 0", SimState{SimRunning: true, Camera: CameraStateMainMenu, Substate: CameraSubstateUninitialized}, false},
		{"world map, substate 0", SimState{SimRunning: true, Camera: CameraStateWorldMap, Substate: CameraSubstateUninitialized}, false},
		{"camera uninitialized", SimState{SimRunning: true, Camera: CameraStateUninitialized, Substate: CameraSubstateUninitialized}, false},
		{"six DoF, sim not running", SimState{SimRunning: false, Camera: CameraStateSixDoF, Substate: CameraSubstateUninitialized}, false},
	} {
		if got := IsInRunningGame(c.state); got != c.want {
			t.Errorf("%s: IsInRunningGame %v, want %v", c.name, got, c.want)
		}
	}
	if !IsInGame(SimState{SimRunning: true, Camera: CameraStateSixDoF}) {
		t.Error("six DoF with substate 0: IsInGame false")
	}
}
