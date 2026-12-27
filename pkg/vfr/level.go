package vfr

import "strings"

// Level is a difficulty level, from fun to simulation, as a host offers
// it. It marshals to JSON as its string.
type Level string

const (
	LevelFun        Level = "fun"
	LevelStandard   Level = "standard"
	LevelSimulation Level = "simulation"
)

// ParseLevel reads a level by name, case and spaces ignored; anything
// unknown (or "") is LevelStandard.
func ParseLevel(s string) Level {
	switch l := Level(strings.ToLower(strings.TrimSpace(s))); l {
	case LevelFun, LevelSimulation:
		return l
	}
	return LevelStandard
}

// Assists are the aids pkg/vfr acts on, set by a Level (Level.Assists) or
// by the host one by one. Scoring is the host's.
type Assists struct {
	// Guidance: show the bearing, distance and cross-track cues (the
	// host's display of a Guidance).
	Guidance bool `json:"guidance"`
	// APSteer: the Autopilot may steer the aircraft along the route.
	APSteer bool `json:"apSteer"`
	// LegSwitchRadiusNM: a waypoint within this is reached (the
	// Navigator's ArriveNM); bigger is more forgiving.
	LegSwitchRadiusNM float64 `json:"legSwitchRadiusNM"`
	// MaxInterceptDeg: the Autopilot's largest intercept angle.
	MaxInterceptDeg float64 `json:"maxInterceptDeg"`
	// PassRadiusNM: the radius to give Passed for a tour's points.
	PassRadiusNM float64 `json:"passRadiusNM"`
	// ScoreLeniency: the share of each deduction to waive when scoring a
	// flight (flight.AssessOptions.Leniency); 0 the full deductions.
	ScoreLeniency float64 `json:"scoreLeniency"`
}

// Assists are the level's default aids (an unknown level's are
// LevelStandard's). The numbers are estimates, not from a source: fun has
// every aid and generous radii, simulation no cues, no steering by the
// autopilot unless the host turns it on, and tight radii.
func (l Level) Assists() Assists {
	switch ParseLevel(string(l)) {
	case LevelFun:
		return Assists{Guidance: true, APSteer: true, LegSwitchRadiusNM: 1.0, MaxInterceptDeg: 45, PassRadiusNM: 1.0, ScoreLeniency: 0.6}
	case LevelSimulation:
		return Assists{Guidance: false, APSteer: false, LegSwitchRadiusNM: DefaultArriveNM, MaxInterceptDeg: 30, PassRadiusNM: 0.25}
	}
	return Assists{Guidance: true, APSteer: true, LegSwitchRadiusNM: 0.5, MaxInterceptDeg: 30, PassRadiusNM: 0.5, ScoreLeniency: 0.3}
}

// ApplyTo sets n's leg switching radius from the assists (0 keeps n's).
func (a Assists) ApplyTo(n *Navigator) {
	if a.LegSwitchRadiusNM > 0 {
		n.ArriveNM = a.LegSwitchRadiusNM
	}
}
