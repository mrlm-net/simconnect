package jetway

import (
	"errors"
	"fmt"
	"math"
)

// Our own jetbridge (#572): a SimObject we place and pose every frame,
// not the simulator's bridge (whose docking to our traffic needs helpers
// and is redrawn at rest after a camera move, #1528). An apron-drive
// bridge: a fixed rotunda the tunnel turns about (Yaw), a telescoping
// tunnel (Extend), a cab turning at its end to face the fuselage (CabYaw),
// and a lift that sets the floor height (Floor).

// Rig is the size and reach of a bridge, metres and degrees. The defaults
// (DefaultRig) are those of the rig in our generated airport objects:
// rotunda radius 2.1 m, outer tunnel 16 m from the rotunda face, inner
// tunnel 15 m from 2 m into it, telescoping 0 to 12 m, cab 3.2 m and
// bellows 0.6 m, floor 3.8 m at rest; the turn and height ranges are
// estimates, no manufacturer's figures read.
type Rig struct {
	// PivotM: rotunda centre to the cab's pivot, the tunnel retracted.
	PivotM float64 `json:"pivotM"`
	// MaxExtendM: how far the tunnel telescopes.
	MaxExtendM float64 `json:"maxExtendM"`
	// CabReachM: the cab's pivot to the bellows face.
	CabReachM float64 `json:"cabReachM"`
	// CabYawMaxDeg: the cab turns this far either way of the tunnel.
	CabYawMaxDeg float64 `json:"cabYawMaxDeg"`
	// FloorMinM, FloorMaxM: the lift's range of floor heights above the
	// ground; FloorRestM where it rests.
	FloorMinM  float64 `json:"floorMinM"`
	FloorMaxM  float64 `json:"floorMaxM"`
	FloorRestM float64 `json:"floorRestM"`
}

// DefaultRig is the rig of our generated airport objects.
func DefaultRig() Rig {
	return Rig{PivotM: 2.1 + 2 + 15, MaxExtendM: 12, CabReachM: 3.2 + 0.6, CabYawMaxDeg: 125, FloorMinM: 2.5, FloorMaxM: 6.0, FloorRestM: 3.8}
}

// orDefault is r with every zero value the default's.
func (r Rig) orDefault() Rig {
	d := DefaultRig()
	if r.PivotM <= 0 {
		r.PivotM = d.PivotM
	}
	if r.MaxExtendM <= 0 {
		r.MaxExtendM = d.MaxExtendM
	}
	if r.CabReachM <= 0 {
		r.CabReachM = d.CabReachM
	}
	if r.CabYawMaxDeg <= 0 {
		r.CabYawMaxDeg = d.CabYawMaxDeg
	}
	if r.FloorMinM <= 0 {
		r.FloorMinM = d.FloorMinM
	}
	if r.FloorMaxM <= 0 {
		r.FloorMaxM = d.FloorMaxM
	}
	if r.FloorRestM <= 0 {
		r.FloorRestM = d.FloorRestM
	}
	return r
}

// BridgePose is where a bridge's parts are: the tunnel's heading (true,
// degrees), how far it is extended, the cab's turn from the tunnel
// (degrees, + clockwise) and the floor height above the ground (metres).
type BridgePose struct {
	Yaw    float64 `json:"yaw"`
	Extend float64 `json:"extend"`
	CabYaw float64 `json:"cabYaw"`
	FloorM float64 `json:"floorM"`
}

// Door is where a bridge docks: the door's sill, metres east and north of
// the rotunda and above the ground, and the heading the cab faces to meet
// it (across the fuselage, towards it: the aircraft's heading + 90 for a
// door on its left).
type Door struct {
	E, N, HeightM float64
	FacingDeg     float64
}

// ErrOutOfReach: no pose of the rig meets the door.
var ErrOutOfReach = errors.New("jetway: door out of the bridge's reach")

// unit is the east and north of a heading.
func unit(deg float64) (e, n float64) {
	r := deg * math.Pi / 180
	return math.Sin(r), math.Cos(r)
}

// norm180 is a turn in (-180, 180].
func norm180(d float64) float64 {
	d = math.Mod(d+180, 360)
	if d <= 0 {
		d += 360
	}
	return d - 180
}

// Face is the bellows face's centre for pose p (east, north of the
// rotunda).
func (r Rig) Face(p BridgePose) (e, n float64) {
	r = r.orDefault()
	te, tn := unit(p.Yaw)
	ce, cn := unit(p.Yaw + p.CabYaw)
	l := r.PivotM + p.Extend
	return te*l + ce*r.CabReachM, tn*l + cn*r.CabReachM
}

// Bogie is the lift's wheels, under the end of the tunnel (east, north).
func (r Rig) Bogie(p BridgePose) (e, n float64) {
	r = r.orDefault()
	te, tn := unit(p.Yaw)
	l := r.PivotM + p.Extend
	return te * l, tn * l
}

// Solve is the pose that puts the bellows face on door d, facing it.
func (r Rig) Solve(d Door) (BridgePose, error) {
	r = r.orDefault()
	fe, fn := unit(d.FacingDeg)
	pe, pn := d.E-fe*r.CabReachM, d.N-fn*r.CabReachM // the cab's pivot
	l := math.Hypot(pe, pn)
	p := BridgePose{Yaw: math.Mod(math.Atan2(pe, pn)*180/math.Pi+360, 360), Extend: l - r.PivotM, FloorM: d.HeightM}
	p.CabYaw = norm180(d.FacingDeg - p.Yaw)
	switch {
	case p.Extend < 0:
		return p, fmt.Errorf("%w: %.1f m too close", ErrOutOfReach, -p.Extend)
	case p.Extend > r.MaxExtendM:
		return p, fmt.Errorf("%w: %.1f m too far", ErrOutOfReach, p.Extend-r.MaxExtendM)
	case math.Abs(p.CabYaw) > r.CabYawMaxDeg:
		return p, fmt.Errorf("%w: the cab would turn %.0f°", ErrOutOfReach, p.CabYaw)
	case d.HeightM < r.FloorMinM || d.HeightM > r.FloorMaxM:
		return p, fmt.Errorf("%w: a sill %.1f m high", ErrOutOfReach, d.HeightM)
	}
	return p, nil
}

// Speeds of a bridge's moves. The drive speed is what the simulator's own
// bridges drive at as they dock (live, LKPR 2026-10-02: wheel speed 0.4 to
// 1.1 m/s, docked in 15 to 35 s); the rest are estimates, no operator's
// or manufacturer's figures read.
const (
	// BridgeDriveMps: the bogie's top speed on the way.
	BridgeDriveMps = 0.8
	// BridgeCreepMps: the last BridgeCreepM to the door, and the first
	// away from it.
	BridgeCreepMps = 0.1
	BridgeCreepM   = 1.0
	// BridgeAlignM: the bridge first drives to this far straight out from
	// the door, facing it, then straight in: its cab never sweeps into the
	// fuselage.
	BridgeAlignM = 3.0
	// BridgeCabDegS: the cab's top turn rate; BridgeLiftMps the lift's.
	BridgeCabDegS = 6.0
	BridgeLiftMps = 0.1
)

// bridgeLeg is one move of a bridge, eased in and out.
type bridgeLeg struct {
	from, to BridgePose
	dur      float64 // seconds
}

// legBetween is the move from a to b, as long as its slowest part needs
// at top speed v for the bogie: eased (smoothstep), the peak is 1.5 times
// the mean, so each part's mean is held to two thirds of its top.
func (r Rig) legBetween(a, b BridgePose, v float64) bridgeLeg {
	b.Yaw = a.Yaw + norm180(b.Yaw-a.Yaw)
	b.CabYaw = a.CabYaw + norm180(b.CabYaw-a.CabYaw)
	dist := 0.0
	pe, pn := r.Bogie(a)
	for i := 1; i <= 32; i++ {
		e, n := r.Bogie(lerpPose(a, b, float64(i)/32))
		dist += math.Hypot(e-pe, n-pn)
		pe, pn = e, n
	}
	t := 1.5 * math.Max(dist/v, math.Max(math.Abs(b.CabYaw-a.CabYaw)/BridgeCabDegS, math.Abs(b.FloorM-a.FloorM)/BridgeLiftMps))
	return bridgeLeg{from: a, to: b, dur: t}
}

func lerpPose(a, b BridgePose, f float64) BridgePose {
	l := func(x, y float64) float64 { return x + (y-x)*f }
	return BridgePose{Yaw: l(a.Yaw, b.Yaw), Extend: l(a.Extend, b.Extend), CabYaw: l(a.CabYaw, b.CabYaw), FloorM: l(a.FloorM, b.FloorM)}
}

// BridgeMove is a bridge on its way from one pose to another, in legs.
type BridgeMove struct {
	legs []bridgeLeg
	t    float64
}

// DockMove takes a bridge from pose from to door d: at drive speed to
// BridgeAlignM straight out from the door, then in to BridgeCreepM short
// of it, the floor brought to the sill's height on the way, then the last
// metre at creep speed.
func (r Rig) DockMove(from BridgePose, d Door) (*BridgeMove, error) {
	r = r.orDefault()
	at, err := r.Solve(d)
	if err != nil {
		return nil, err
	}
	out := func(m float64) (BridgePose, bool) {
		fe, fn := unit(d.FacingDeg)
		s := d
		s.E, s.N = d.E-fe*m, d.N-fn*m
		p, err := r.Solve(s)
		return p, err == nil
	}
	near, ok := out(BridgeCreepM)
	if !ok {
		// No room to stop short: all the way at creep speed.
		return &BridgeMove{legs: []bridgeLeg{r.legBetween(from, at, BridgeCreepMps)}}, nil
	}
	legs := []bridgeLeg{}
	if align, ok := out(BridgeAlignM); ok {
		legs = append(legs, r.legBetween(from, align, BridgeDriveMps), r.legBetween(align, near, BridgeDriveMps))
	} else {
		legs = append(legs, r.legBetween(from, near, BridgeDriveMps))
	}
	return &BridgeMove{legs: append(legs, r.legBetween(near, at, BridgeCreepMps))}, nil
}

// HomeMove takes a bridge docked at door d back to its rest pose home:
// BridgeCreepM straight back from the door at creep speed, then home at
// drive speed, the floor back to its rest height on the way.
func (r Rig) HomeMove(from BridgePose, d Door, home BridgePose) *BridgeMove {
	r = r.orDefault()
	home.FloorM = r.FloorRestM
	fe, fn := unit(d.FacingDeg)
	short := d
	short.E, short.N = d.E-fe*BridgeCreepM, d.N-fn*BridgeCreepM
	if near, err := r.Solve(short); err == nil {
		return &BridgeMove{legs: []bridgeLeg{r.legBetween(from, near, BridgeCreepMps), r.legBetween(near, home, BridgeDriveMps)}}
	}
	return &BridgeMove{legs: []bridgeLeg{r.legBetween(from, home, BridgeDriveMps)}}
}

// Step moves on dt seconds: the pose now, and whether it has arrived.
func (m *BridgeMove) Step(dt float64) (BridgePose, bool) {
	m.t += dt
	t := m.t
	for i, l := range m.legs {
		if t < l.dur || i == len(m.legs)-1 {
			f := 1.0
			if l.dur > 0 {
				f = math.Min(1, t/l.dur)
			}
			f = f * f * (3 - 2*f) // smoothstep: no jump in speed at either end
			p := lerpPose(l.from, l.to, f)
			p.Yaw = math.Mod(p.Yaw+360, 360)
			return p, i == len(m.legs)-1 && t >= l.dur
		}
		t -= l.dur
	}
	return BridgePose{}, true
}

// Duration is how long the whole move takes, seconds.
func (m *BridgeMove) Duration() float64 {
	d := 0.0
	for _, l := range m.legs {
		d += l.dur
	}
	return d
}
