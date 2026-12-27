// Package vfr is a base for VFR fun flights in a light aircraft: a route of
// user waypoints and the guidance along it (bearing, distance, cross-track,
// time to go, leg switching), a closest-approach test for passing a point,
// circuit geometry and spawn points on final or downwind, touchdown
// metrics, and, through small client interfaces, steering the autopilot
// along the route, loading the route into the GPS as a .pln and placing the
// user aircraft.
//
// Everything but the client calls runs on values passed in: positions and
// samples the host reads from the simulator (or a demo sim feeds). The
// content of a flight (tours, landmarks, scores) is the host's.
package vfr
