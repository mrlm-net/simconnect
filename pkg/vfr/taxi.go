package vfr

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/convert"
)

// The taxi steering, planned braking, speed law and path rounding are a
// port of a live-measured reference flight at LKJI, 2026-12-31 (a C172
// taxied out, lined up, vacated and taxied in under it: worst cross-track
// out 0.6 m, line-up 0.5 m, vacate 0.6 m, stand 0.5 m; it stopped where
// planned every time). Its numbers are kept as the defaults. Only that one
// field and type were flown. Nothing here uses an elevation: ground
// heights come from the aircraft's own samples, never the airport's or a
// runway's (an apron can lie well below the runway).

// Taxi defaults, from the reference flight (see above).
const (
	// DefaultTaxiKt: the speed on the straight (the reference's own
	// default; it taxied out and in at 9 kt and vacated at 11 kt).
	DefaultTaxiKt = 11.0
	// DefaultLineupKt: the speed for a line-up (the reference's).
	DefaultLineupKt = 7.0
	// DefaultTaxiSmooth: the path's smoothing, points either side at 1 m
	// spacing (a second pass of 2 follows).
	DefaultTaxiSmooth = 3
	// DefaultTaxiOffM: further off the path than this and it stops.
	DefaultTaxiOffM = 7.0
	// DefaultTaxiRudderSlew: the most the rudder moves a second, of its
	// full travel 1.
	DefaultTaxiRudderSlew = 0.7
	// DefaultTaxiStuckS: asked to move but not moving this long, it stops.
	DefaultTaxiStuckS = 25.0
	// DefaultTaxiDec: the planned slowing for bends and the stop, m/s².
	DefaultTaxiDec = 0.38
	// DefaultUnkinkK, DefaultUnkinkRadiusM: Unkink's taxi line start point
	// and radius (the reference's defaults; it used 12 m out of a stand).
	DefaultUnkinkK       = 3
	DefaultUnkinkRadiusM = 16.0
)

// TaxiSample is one reading of the aircraft for a Taxi.
type TaxiSample struct {
	Time        time.Time `json:"time"`
	Lat         float64   `json:"lat"`
	Lon         float64   `json:"lon"`
	HeadingTrue float64   `json:"headingTrue"`
	GSKt        float64   `json:"gsKt"`
	OnGround    bool      `json:"onGround"`
}

// TaxiControls is what a Taxi asks for: Rudder −1…1 (right positive; the
// nose wheel follows it), Throttle 0…1, Brake 0…1 (both wheel brakes).
// ParkingBrake: set the parking brake (once Done). Done: the taxi ended,
// at the end of the path (Reason "") or stopped for Reason ("off the taxi
// line by 7.3 m", "left the ground", "does not move"); from then on the
// controls stay as given.
type TaxiControls struct {
	Rudder       float64 `json:"rudder"`
	Throttle     float64 `json:"throttle"`
	Brake        float64 `json:"brake"`
	ParkingBrake bool    `json:"parkingBrake,omitempty"`
	Done         bool    `json:"done,omitempty"`
	Reason       string  `json:"reason,omitempty"`
	// For display and tests: metres off the path, metres of path left,
	// the speed wanted, the yaw rate wanted and the one measured (degrees
	// a second, right positive), and the furthest off the path so far.
	OffM       float64 `json:"offM"`
	LeftM      float64 `json:"leftM"`
	WantKt     float64 `json:"wantKt"`
	YawWantDeg float64 `json:"yawWantDeg"`
	YawRateDeg float64 `json:"yawRateDeg"`
	FarM       float64 `json:"farM"`
}

// Taxi drives the user aircraft on the ground along a path: the rudder
// (nose wheel) by a pure pursuit of the path, the throttle and a gentle
// brake to a speed target that slows for bends and for the end, and a
// smooth stop with the parking brake at the end. It runs on samples the
// host reads (TaxiSample, at about 20 Hz like the reference's loop: its
// filters are per sample) and returns the controls to set
// (TaxiControls); sending them is the host's (Taxi.Send on Windows).
//
// The path is resampled to 1 m and smoothed. The whole way is known, so
// the speed is planned for each metre: Kt, less in bends, worked backwards
// from the stop at the end so that no bend and no stop needs more than
// Dec (a gentle brake). The speed wanted is the plan's about 0.7 s ahead;
// the brake follows how hard the plan slows there (seen a second early)
// plus any excess speed, softly (at most 0.7, moving 0.2 a second).
// Steering aims at a point 1.5 s ahead (4.5–10 m) and asks a yaw rate to
// reach it (at most 22°/s); the rudder is that rate over the speed plus a
// damping and an integral on the yaw rate's error.
type Taxi struct {
	// Kt: the speed on the straight (0: DefaultTaxiKt).
	Kt float64
	// OffM: stop when further off the path (0: DefaultTaxiOffM).
	OffM float64
	// RudderSlew: rudder travel a second (0: DefaultTaxiRudderSlew).
	RudderSlew float64
	// StuckS: stop when asked to move but still this long (0:
	// DefaultTaxiStuckS).
	StuckS float64
	// Dec: the planned slowing, m/s² (0: DefaultTaxiDec). Set Kt and Dec
	// before the first Update: the speed plan is made then.
	Dec float64

	p    [][2]float64 // metres east, north of ref
	bend []float64    // degrees a metre over ±4 m
	w    []float64    // planned speed at each metre, m/s
	dc   float64      // the plan's slowing ahead, m/s²
	ref  airport.LatLon

	ix                               int
	ru, ir, thr, it, yr, wv, bk, gsf float64
	stuck, far                       float64
	last                             TaxiSample
	haveLast                         bool
	stopping                         bool
	stopSince, settledT              float64
	done, parked                     bool
	final                            TaxiControls
	elapsed                          float64
}

// ErrShortPath: a taxi path needs two points at least a metre apart.
var ErrShortPath = errors.New("vfr: taxi path too short")

// NewTaxi returns a Taxi along path (the first point where the aircraft
// is), smoothed with smooth points either side (0: DefaultTaxiSmooth).
func NewTaxi(path []airport.LatLon, smooth int) (*Taxi, error) {
	if len(path) < 2 {
		return nil, ErrShortPath
	}
	if smooth <= 0 {
		smooth = DefaultTaxiSmooth
	}
	ref := path[0]
	xy := toXY(ref, path)
	r := resampleXY(xy, 1)
	if len(r) < 3 {
		return nil, ErrShortPath
	}
	p := smoothXY(smoothXY(r, smooth), 2)
	n := len(p)
	b := make([]float64, n)
	for i := range p {
		if i > 4 && i < n-5 {
			a, m, c := p[i-4], p[i], p[min(n-1, i+4)]
			b[i] = math.Abs(angleDiff(math.Atan2(c[0]-m[0], c[1]-m[1])*180/math.Pi, math.Atan2(m[0]-a[0], m[1]-a[1])*180/math.Pi)) / 4
		}
	}
	return &Taxi{p: p, bend: b, ref: ref, it: 0.16}, nil
}

// profile is the speed planned at each metre of the path (m/s), worked
// out on first use: the bend limit (the sharpest turn within 3 m), then
// backwards from a stop at the end so that no bend and no stop needs more
// than Dec (0.2 m/s² in the last 4 m).
func (t *Taxi) profile() []float64 {
	if t.w != nil {
		return t.w
	}
	kt := orDefault(t.Kt, DefaultTaxiKt)
	dec := orDefault(t.Dec, DefaultTaxiDec)
	n := len(t.p)
	w := make([]float64, n)
	for i := range w {
		m := 0.0
		for k := max(0, i-3); k < min(n, i+4); k++ {
			m = math.Max(m, t.bend[k])
		}
		c := kt
		if m > 1 {
			c = clampF(math.Min(10-m*1.05, 15.5/m), 3.4, kt)
		}
		w[i] = c * 0.5144
	}
	w[n-1] = 0
	for i := n - 2; i >= 0; i-- {
		a := dec
		if n-1-i < 4 {
			a = 0.2
		}
		w[i] = math.Min(w[i], math.Sqrt(w[i+1]*w[i+1]+2*a))
	}
	t.w = w
	return w
}

// Path is the path as it is followed (resampled to 1 m and smoothed).
func (t *Taxi) Path() []airport.LatLon { return fromXY(t.ref, t.p) }

// Done reports whether the taxi ended.
func (t *Taxi) Done() bool { return t.done }

func clampF(x, a, b float64) float64 { return math.Max(a, math.Min(b, x)) }

// Update returns the controls for sample s.
func (t *Taxi) Update(s TaxiSample) TaxiControls {
	if t.done {
		return t.final
	}
	dt := 0.04
	if t.haveLast {
		dt = clampF(s.Time.Sub(t.last.Time).Seconds(), 0.02, 0.3)
		t.yr += 0.35 * (angleDiff(s.HeadingTrue, t.last.HeadingTrue)/dt - t.yr)
	}
	t.last, t.haveLast = s, true
	t.elapsed += dt

	x, y := convert.LatLonToOffset(t.ref.Lat, t.ref.Lon, s.Lat, s.Lon)
	n := len(t.p)
	bd := math.Inf(1)
	for i := t.ix; i < min(n, t.ix+25); i++ {
		if d := (t.p[i][0]-x)*(t.p[i][0]-x) + (t.p[i][1]-y)*(t.p[i][1]-y); d < bd {
			bd, t.ix = d, i
		}
	}
	off := math.Sqrt(bd)
	left := float64(n - 1 - t.ix)
	v := s.GSKt * 0.5144
	t.far = math.Max(t.far, off)
	out := TaxiControls{OffM: off, LeftM: left, YawRateDeg: t.yr, FarM: t.far}

	if !s.OnGround {
		return t.end(out, "left the ground")
	}
	if off > orDefault(t.OffM, DefaultTaxiOffM) {
		return t.end(out, fmt.Sprintf("off the taxi line by %.1f m", off))
	}

	w := t.profile()
	t.gsf += 0.3 * (s.GSKt - t.gsf)
	ahead := min(n-1, t.ix+int(math.Round(v*0.7)))
	want := 0.0
	if left >= 1.5 {
		want = math.Max(1.3, w[ahead]/0.5144)
	}
	out.WantKt = want
	// how hard the plan slows down here, seen a second early
	need := 0.0
	if w[ahead] < w[t.ix]-0.02 {
		need = (w[t.ix]*w[t.ix] - w[ahead]*w[ahead]) / 2 / math.Max(1, float64(ahead-t.ix))
	}
	t.dc += (need - t.dc) * math.Min(1, dt/0.6)

	if t.stopping || (left < 2 && s.GSKt < 4) || (left < 1 && s.GSKt < 8) {
		return t.stop(out, s, dt)
	}

	la := clampF(v*1.5, 4.5, 10)
	q := t.p[min(n-1, t.ix+int(math.Round(la)))]
	eta := 0.0
	if left > 3 {
		eta = angleDiff(math.Atan2(q[0]-x, q[1]-y)*180/math.Pi, s.HeadingTrue)
	}
	yw := clampF(2*math.Max(v, 1)*math.Sin(clampF(eta, -90, 90)*math.Pi/180)/la*180/math.Pi, -22, 22)
	if v > 0.7 {
		t.ir = clampF(t.ir+0.02*(yw-t.yr)*dt, -0.5, 0.5)
	}
	u := clampF(yw/math.Max(v, 1.2)*0.055+0.007*(yw-t.yr)+t.ir, -1, 1)
	slew := orDefault(t.RudderSlew, DefaultTaxiRudderSlew) * dt
	t.ru += clampF(u-t.ru, -slew, slew)
	out.YawWantDeg = yw

	t.wv += clampF(want-t.wv, -1.6*dt, 0.9*dt)
	if t.wv > want+2.5 {
		t.wv = want + 2.5
	}
	e := t.wv - t.gsf
	t.it = clampF(t.it+0.006*e*dt, 0, 0.22)
	still := s.GSKt < 1.2 && want > 1.5
	tw := clampF(t.it+0.022*e, 0, 0.4)
	if still {
		tw, t.it = 0.6, math.Min(t.it, 0.18)
	}
	down, up := -0.1*dt, 0.07*dt
	if t.thr > 0.35 {
		down = -0.25 * dt
	}
	if still {
		up = 0.12 * dt
	}
	t.thr += clampF(tw-t.thr, down, up)
	t.bk += clampF(clampF(t.dc*0.75+(-e-0.3)*0.14, 0, 0.7)-t.bk, -0.22*dt, 0.2*dt)
	if t.bk > 0.02 {
		t.thr = math.Max(0, t.thr-0.15*dt)
	}

	if s.GSKt < 0.5 && want > 1 {
		t.stuck += dt
		if t.stuck > orDefault(t.StuckS, DefaultTaxiStuckS) {
			return t.end(out, "does not move")
		}
	} else {
		t.stuck = 0
	}
	out.Rudder, out.Throttle, out.Brake = t.ru, t.thr, t.bk
	return out
}

// stop is the reference's stop at the end of the path: throttle closed,
// the brake built up by 0.012 each 80 ms to 0.6 while the rudder eases
// off, until stopped (0.2 kt) or 4.8 s; 0.4 s later the parking brake.
func (t *Taxi) stop(out TaxiControls, s TaxiSample, dt float64) TaxiControls {
	if !t.stopping {
		t.stopping, t.stopSince, t.settledT = true, t.elapsed, -1
	}
	t.thr = 0
	if t.settledT < 0 {
		if s.GSKt > 0.2 && t.elapsed-t.stopSince < 4.8 {
			t.bk = math.Min(0.6, t.bk+0.012*dt/0.08)
			t.ru *= math.Pow(0.9, dt/0.08)
		} else {
			t.settledT = t.elapsed
		}
	}
	out.Rudder, out.Throttle, out.Brake = t.ru, 0, t.bk
	if t.settledT >= 0 && t.elapsed-t.settledT >= 0.4 {
		out.Rudder, out.Brake, out.ParkingBrake, out.Done = 0, 0, true, true
		t.done, t.final = true, out
	}
	return out
}

// end stops the taxi for reason: throttle closed, rudder centred, full
// brakes and the parking brake.
func (t *Taxi) end(out TaxiControls, reason string) TaxiControls {
	out.Rudder, out.Throttle, out.Brake, out.ParkingBrake, out.Done, out.Reason = 0, 0, 1, true, true, reason
	t.done, t.final = true, out
	return out
}

// TaxiRoute is a taxi path on g from from to to (any points, e.g. the
// aircraft and a hold or a stand): the taxi nodes nearest each (within
// maxM, 0: 300 m) routed by g.Route with opts, from and to added at the
// ends.
func TaxiRoute(g *airport.Graph, from, to airport.LatLon, maxM float64, opts airport.RouteOptions) ([]airport.LatLon, error) {
	if maxM <= 0 {
		maxM = 300
	}
	a, ok := g.NearestNode(from, maxM)
	if !ok {
		return nil, fmt.Errorf("vfr: no taxi node within %.0f m of the start", maxM)
	}
	b, ok := g.NearestNode(to, maxM)
	if !ok {
		return nil, fmt.Errorf("vfr: no taxi node within %.0f m of the goal", maxM)
	}
	r, err := g.Route(a, b, opts)
	if err != nil {
		return nil, err
	}
	out := append([]airport.LatLon{from}, r.Points...)
	return append(out, to), nil
}

// LineupPath is a path from (lat, lon) on runway r (on it or at its edge,
// facing down it) onto its centreline, as the reference straightened an
// aircraft at the hold: 9 m on at half the offset, 18 m on at a tenth,
// on the centreline 34 m on.
func LineupPath(r Runway, lat, lon float64) []airport.LatLon {
	past, right := r.Offsets(lat, lon)
	out := []airport.LatLon{{Lat: lat, Lon: lon}}
	for _, p := range [][2]float64{{past + 9, right * 0.5}, {past + 18, right * 0.1}, {past + 34, 0}} {
		la, lo := r.Along(p[0], p[1])
		out = append(out, airport.LatLon{Lat: la, Lon: lo})
	}
	return out
}

// Unkink rounds the zigzag of right angles airport data often leaves out
// of a stand: straight out from path[0] along its first leg as far as the
// taxi line that starts at path[k] (0: DefaultUnkinkK), and onto it in one
// round curve of radiusM (0: DefaultUnkinkRadiusM; less when there is no
// room). A path that bends less, or too close, is returned as it is.
func Unkink(path []airport.LatLon, k int, radiusM float64) []airport.LatLon {
	if k <= 0 {
		k = DefaultUnkinkK
	}
	if radiusM <= 0 {
		radiusM = DefaultUnkinkRadiusM
	}
	if len(path) < k+2 {
		return path
	}
	ref := path[0]
	p := toXY(ref, path)
	dir := func(a, b [2]float64) [2]float64 {
		l := math.Hypot(b[0]-a[0], b[1]-a[1])
		return [2]float64{(b[0] - a[0]) / l, (b[1] - a[1]) / l}
	}
	a, b := dir(p[0], p[1]), dir(p[k], p[k+1])
	x := a[0]*b[1] - a[1]*b[0]
	if math.Abs(x) < 0.2 {
		return path
	}
	d := [2]float64{p[k][0] - p[0][0], p[k][1] - p[0][1]}
	tt := (d[0]*b[1] - d[1]*b[0]) / x // metres straight out to the crossing
	if tt < 4 {
		return path
	}
	X := [2]float64{p[0][0] + a[0]*tt, p[0][1] + a[1]*tt}
	room := math.Hypot(p[k+1][0]-X[0], p[k+1][1]-X[1])
	half := math.Acos(clampF(a[0]*b[0]+a[1]*b[1], -1, 1)) / 2
	T := math.Min(radiusM*math.Tan(half), math.Min(tt-1.5, room*0.8))
	r := T / math.Tan(half)
	sg := math.Copysign(1, x)
	A := [2]float64{X[0] - a[0]*T, X[1] - a[1]*T}
	C := [2]float64{A[0] - a[1]*r*sg, A[1] + a[0]*r*sg}
	o := [][2]float64{p[0], A}
	for i := 1; i <= 12; i++ {
		w := 2 * half * float64(i) / 12 * sg
		dx, dy := A[0]-C[0], A[1]-C[1]
		o = append(o, [2]float64{C[0] + dx*math.Cos(w) - dy*math.Sin(w), C[1] + dx*math.Sin(w) + dy*math.Cos(w)})
	}
	o = append(o, p[k+1:]...)
	out := fromXY(ref, o)
	out[0] = path[0]
	return out
}

func toXY(ref airport.LatLon, pts []airport.LatLon) [][2]float64 {
	out := make([][2]float64, len(pts))
	for i, q := range pts {
		x, z := convert.LatLonToOffset(ref.Lat, ref.Lon, q.Lat, q.Lon)
		out[i] = [2]float64{x, z}
	}
	return out
}

func fromXY(ref airport.LatLon, pts [][2]float64) []airport.LatLon {
	out := make([]airport.LatLon, len(pts))
	for i, q := range pts {
		la, lo := convert.OffsetToLatLon(ref.Lat, ref.Lon, q[0], q[1])
		out[i] = airport.LatLon{Lat: la, Lon: lo}
	}
	return out
}

// resampleXY is p at every d metres along it, its last point kept.
func resampleXY(p [][2]float64, d float64) [][2]float64 {
	o := [][2]float64{p[0]}
	rest := d
	for i := 1; i < len(p); i++ {
		a, b := p[i-1], p[i]
		l := math.Hypot(b[0]-a[0], b[1]-a[1])
		t := rest
		for ; t <= l; t += d {
			o = append(o, [2]float64{a[0] + (b[0]-a[0])*t/l, a[1] + (b[1]-a[1])*t/l})
		}
		rest = t - l
	}
	return append(o, p[len(p)-1])
}

// smoothXY is p averaged over n points either side (fewer near the ends,
// which stay).
func smoothXY(p [][2]float64, n int) [][2]float64 {
	o := make([][2]float64, len(p))
	for i := range p {
		k := min(n, i, len(p)-1-i)
		var x, y float64
		for j := i - k; j <= i+k; j++ {
			x += p[j][0]
			y += p[j][1]
		}
		o[i] = [2]float64{x / float64(2*k+1), y / float64(2*k+1)}
	}
	return o
}
