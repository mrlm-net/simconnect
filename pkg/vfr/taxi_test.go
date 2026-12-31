package vfr

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// taxiSim is the reference flight's own offline ground model (gtest4.mjs
// beside ground3.mjs): the nose wheel follows the rudder (22° at full,
// lagging), a bicycle of 1.65 m wheelbase, thrust 4.2 m/s² at full
// throttle less rolling drag 0.35 + 0.004 v², the brakes 1.1 m/s² at
// full; 10 ms steps. x east, y north metres from ref.
type taxiSim struct {
	ref          airport.LatLon
	x, y, h, v   float64 // h degrees true, v m/s
	steer        float64 // degrees
	ru, th, brk  float64
	parkingBrake bool
	// tx, worst: the taxi driving it, and the furthest it has been from
	// that taxi's smoothed path (the polyline, not its 1 m points).
	tx    *Taxi
	worst float64
}

// crossTrack is how far m is from tx's smoothed path polyline.
func (m *taxiSim) crossTrack() float64 {
	la, lo := convert.OffsetToLatLon(m.ref.Lat, m.ref.Lon, m.x, m.y)
	x, y := convert.LatLonToOffset(m.tx.ref.Lat, m.tx.ref.Lon, la, lo)
	best := math.Inf(1)
	for i := 1; i < len(m.tx.p); i++ {
		a, b := m.tx.p[i-1], m.tx.p[i]
		dx, dy := b[0]-a[0], b[1]-a[1]
		f := 0.0
		if l := dx*dx + dy*dy; l > 0 {
			f = clampF(((x-a[0])*dx+(y-a[1])*dy)/l, 0, 1)
		}
		best = math.Min(best, math.Hypot(x-a[0]-f*dx, y-a[1]-f*dy))
	}
	return best
}

func (m *taxiSim) step(ms int) {
	for i := 0; i < ms/10; i++ {
		m.steer += (m.ru*22 - m.steer) * 0.03
		a := m.th*4.2 - (0.35 + 0.004*m.v*m.v)
		if m.v > 0 {
			a -= m.brk * 1.1
		}
		m.v = math.Max(0, m.v+a*0.01)
		w := m.v * math.Tan(m.steer*math.Pi/180) / 1.65 * 180 / math.Pi
		m.h += w * 0.01
		r := m.h * math.Pi / 180
		m.x += math.Sin(r) * m.v * 0.01
		m.y += math.Cos(r) * m.v * 0.01
	}
	if m.tx != nil {
		m.worst = math.Max(m.worst, m.crossTrack())
	}
}

func (m *taxiSim) sample(at time.Time) TaxiSample {
	la, lo := convert.OffsetToLatLon(m.ref.Lat, m.ref.Lon, m.x, m.y)
	return TaxiSample{Time: at, Lat: la, Lon: lo, HeadingTrue: norm360(m.h), GSKt: m.v / 0.5144, OnGround: true}
}

var taxiRef = airport.LatLon{Lat: 49.38, Lon: 15.63}

func taxiPath(xy ...[2]float64) []airport.LatLon { return fromXY(taxiRef, xy) }

// drive runs tx on m as the reference loop did (a sample every 45 ms)
// for at most secs, returning the last controls and the furthest off the
// raw path's polyline.
func drive(t *testing.T, tx *Taxi, m *taxiSim, secs float64) TaxiControls {
	t.Helper()
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var c TaxiControls
	m.tx = tx
	for i := 0; float64(i)*0.045 < secs; i++ {
		c = tx.Update(m.sample(at))
		if c.Rudder < -1 || c.Rudder > 1 || c.Throttle < 0 || c.Throttle > 1 || c.Brake < 0 || c.Brake > 1 {
			t.Fatalf("controls out of range: %+v", c)
		}
		if c.Done {
			m.parkingBrake = c.ParkingBrake
			return c
		}
		m.ru, m.th, m.brk = c.Rudder, c.Throttle, c.Brake
		m.step(45)
		at = at.Add(45 * time.Millisecond)
	}
	return c
}

func newTaxi(t *testing.T, path []airport.LatLon, kt float64) *Taxi {
	t.Helper()
	tx, err := NewTaxi(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	tx.Kt = kt
	return tx
}

func headingOf(a, b [2]float64) float64 {
	return norm360(math.Atan2(b[0]-a[0], b[1]-a[1]) * 180 / math.Pi)
}

// endOK: done at the end of the path, parked, within 1.2 m of its last
// point (the stop begins under 2 m to go, so it ends about 1 m short, as
// the reference did).
func endOK(t *testing.T, name string, c TaxiControls, m *taxiSim, end [2]float64) {
	t.Helper()
	if !c.Done || c.Reason != "" || !c.ParkingBrake {
		t.Errorf("%s: not done at the end: %+v", name, c)
	}
	if d := math.Hypot(m.x-end[0], m.y-end[1]); d > 1.2 || m.v > 0.2 {
		t.Errorf("%s: stopped %.2f m from the end at %.2f m/s", name, d, m.v)
	}
}

// TestTaxiStraight: 150 m straight at 11 kt: on the line within 0.3 m,
// up to speed, a smooth stop at the end.
func TestTaxiStraight(t *testing.T) {
	m := &taxiSim{ref: taxiRef, h: 0}
	tx := newTaxi(t, taxiPath([2]float64{0, 0}, [2]float64{0, 150}), 0)
	fast := 0.0
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var c TaxiControls
	m.tx = tx
	for i := 0; i < 1400 && !c.Done; i++ {
		c = tx.Update(m.sample(at))
		m.ru, m.th, m.brk = c.Rudder, c.Throttle, c.Brake
		m.step(45)
		at = at.Add(45 * time.Millisecond)
		fast = math.Max(fast, m.v/0.5144)
	}
	if m.worst > 0.3 {
		t.Errorf("straight: %.2f m off", m.worst)
	}
	if fast < 9 || fast > DefaultTaxiKt+1.5 {
		t.Errorf("straight: top speed %.1f kt", fast)
	}
	endOK(t, "straight", c, m, [2]float64{0, 150})
}

// TestTaxiCorner: a sharp 90° corner at 9 kt (the reference's taxi-out
// speed): within 1.2 m of the rounded path (a raw right angle, rounded
// only by the smoothing: tighter than the live paths), slowing for the
// corner, ending heading east.
func TestTaxiCorner(t *testing.T) {
	m := &taxiSim{ref: taxiRef, h: 0}
	tx := newTaxi(t, taxiPath([2]float64{0, 0}, [2]float64{0, 80}, [2]float64{80, 80}), 9)
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var c TaxiControls
	m.tx = tx
	slowest := 99.0
	for i := 0; i < 2000 && !c.Done; i++ {
		c = tx.Update(m.sample(at))
		m.ru, m.th, m.brk = c.Rudder, c.Throttle, c.Brake
		m.step(45)
		at = at.Add(45 * time.Millisecond)
		if math.Hypot(m.x, m.y-80) < 6 {
			slowest = math.Min(slowest, m.v/0.5144)
		}
	}
	if m.worst > 1.2 {
		t.Errorf("corner: %.2f m off", m.worst)
	}
	if slowest > 7 {
		t.Errorf("corner taken at %.1f kt", slowest)
	}
	if d := angleDiff(m.h, 90); math.Abs(d) > 3 {
		t.Errorf("corner: heading %.1f° off east", d)
	}
	endOK(t, "corner", c, m, [2]float64{80, 80})
}

// TestTaxiSBend: two 45° jogs either way at 11 kt (the reference's vacate
// speed): within 0.7 m.
func TestTaxiSBend(t *testing.T) {
	m := &taxiSim{ref: taxiRef, h: 0}
	pts := [][2]float64{{0, 0}, {0, 50}, {25, 75}, {25, 120}, {0, 145}, {0, 190}}
	tx := newTaxi(t, taxiPath(pts...), DefaultTaxiKt)
	c := drive(t, tx, m, 120)
	if m.worst > 0.7 {
		t.Errorf("S-bend: %.2f m off", m.worst)
	}
	endOK(t, "S-bend", c, m, pts[len(pts)-1])
}

// TestTaxiLineup: from a hold 40 m left of runway 24's centreline, facing
// it, a turn onto the runway at 7 kt (the reference's line-up speed): on
// the centreline within 0.5 m and aligned within 2° at the end.
func TestTaxiLineup(t *testing.T) {
	rwy := lkpr24()
	ref := airport.LatLon{Lat: rwy.Lat, Lon: rwy.Lon}
	at := func(past, right float64) [2]float64 {
		la, lo := rwy.Along(past, right)
		x, y := convert.LatLonToOffset(ref.Lat, ref.Lon, la, lo)
		return [2]float64{x, y}
	}
	start, entry := at(0, -40), at(0, -12)
	m := &taxiSim{ref: ref, x: start[0], y: start[1], h: headingOf(start, entry)}
	tx, err := NewTaxi(fromXY(ref, [][2]float64{start, entry, at(14, 0), at(70, 0)}), 0)
	if err != nil {
		t.Fatal(err)
	}
	tx.Kt = DefaultLineupKt
	c := drive(t, tx, m, 90)
	la, lo := convert.OffsetToLatLon(ref.Lat, ref.Lon, m.x, m.y)
	_, right := rwy.Offsets(la, lo)
	if m.worst > 0.7 || math.Abs(right) > 0.5 || math.Abs(angleDiff(m.h, rwy.HeadingTrue)) > 2 {
		t.Errorf("line-up: %.2f m off the path, %.2f m off the centreline, heading %.1f° off", m.worst, right, angleDiff(m.h, rwy.HeadingTrue))
	}
	if !c.Done || c.Reason != "" {
		t.Errorf("line-up: %+v", c)
	}
}

// TestTaxiLineupPath: 3 m right of the centreline, facing down it,
// LineupPath straightens onto it within 0.5 m (the reference's
// "straighten" at 6 kt).
func TestTaxiLineupPath(t *testing.T) {
	rwy := lkpr24()
	la, lo := rwy.Along(0, 3)
	p := LineupPath(rwy, la, lo)
	if len(p) != 4 {
		t.Fatalf("%d points", len(p))
	}
	ref := p[0]
	m := &taxiSim{ref: ref, h: rwy.HeadingTrue}
	tx := newTaxi(t, p, 6)
	c := drive(t, tx, m, 60)
	la, lo = convert.OffsetToLatLon(ref.Lat, ref.Lon, m.x, m.y)
	past, right := rwy.Offsets(la, lo)
	if !c.Done || math.Abs(right) > 0.5 || math.Abs(past-34) > 1.5 {
		t.Errorf("straightened to %.1f m on, %.2f m right: %+v", past, right, c)
	}
}

// TestUnkink: a stand's zigzag (north 5 m, east 5 m, north 25 m, then the
// taxi line east) becomes straight out north and one 16 m round curve
// onto the line; the taxi along it keeps within 0.5 m.
func TestUnkink(t *testing.T) {
	raw := [][2]float64{{0, 0}, {0, 5}, {5, 5}, {5, 30}, {40, 30}, {100, 30}}
	got := toXY(taxiRef, Unkink(taxiPath(raw...), 0, 0))
	if len(got) != 2+12+2 {
		t.Fatalf("%d points: %v", len(got), got)
	}
	near(t, "A x", got[1][0], 0, 0.01)
	near(t, "A y", got[1][1], 14, 0.01)
	for i, p := range got[2:14] {
		if d := math.Hypot(p[0]-16, p[1]-14); math.Abs(d-16) > 0.01 {
			t.Errorf("arc point %d %.2f m from the centre", i, d)
		}
	}
	near(t, "arc end x", got[13][0], 16, 0.01)
	near(t, "arc end y", got[13][1], 30, 0.01)
	for _, p := range got {
		if math.Hypot(p[0]-5, p[1]-5) < 3 {
			t.Errorf("still through the kink: %v", p)
		}
	}
	// A path that hardly bends, or bends too close, is kept.
	straight := taxiPath([2]float64{0, 0}, [2]float64{0, 5}, [2]float64{0.5, 10}, [2]float64{1, 20}, [2]float64{1.5, 30})
	if len(Unkink(straight, 0, 0)) != len(straight) {
		t.Error("straight path changed")
	}
	m := &taxiSim{ref: taxiRef}
	tx := newTaxi(t, fromXY(taxiRef, got), 9)
	if c := drive(t, tx, m, 60); m.worst > 0.5 || !c.Done {
		t.Errorf("along the unkinked path: %.2f m off, %+v", m.worst, c)
	}
}

// TestTaxiStops: starting 10 m off the path it stops at once (brakes and
// parking brake); airborne it stops; a path of one point is refused.
func TestTaxiStops(t *testing.T) {
	m := &taxiSim{ref: taxiRef, x: 10}
	tx := newTaxi(t, taxiPath([2]float64{0, 0}, [2]float64{0, 100}), 0)
	c := drive(t, tx, m, 1)
	if !c.Done || !strings.HasPrefix(c.Reason, "off the taxi line") || c.Throttle != 0 || c.Brake != 1 || !c.ParkingBrake {
		t.Errorf("off the line: %+v", c)
	}
	if again := tx.Update(m.sample(time.Now())); again != c {
		t.Errorf("after done: %+v", again)
	}
	tx = newTaxi(t, taxiPath([2]float64{0, 0}, [2]float64{0, 100}), 0)
	s := (&taxiSim{ref: taxiRef}).sample(time.Now())
	s.OnGround = false
	if c := tx.Update(s); c.Reason != "left the ground" {
		t.Errorf("airborne: %+v", c)
	}
	if _, err := NewTaxi(taxiPath([2]float64{0, 0}), 0); err == nil {
		t.Error("one point accepted")
	}
}

// TestTaxiRoute: from a point by a small L of taxiway to a point past its
// far end: the nodes in order, the points at the ends, and the taxi
// along it keeps within 1.2 m (its corner a raw right angle).
func TestTaxiRoute(t *testing.T) {
	pt := func(i int, x, y float64) airport.TaxiPoint {
		return airport.TaxiPoint{Index: i, Type: types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_NORMAL, Position: taxiPath([2]float64{x, y})[0]}
	}
	path := func(i int, a, b int32) airport.TaxiPath {
		return airport.TaxiPath{Index: i, Type: types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_TAXI, Width: 15, Start: a, End: b}
	}
	l := &airport.Layout{Latitude: taxiRef.Lat, Longitude: taxiRef.Lon,
		TaxiPoints: []airport.TaxiPoint{pt(0, 0, 0), pt(1, 0, 60), pt(2, 60, 60)},
		TaxiPaths:  []airport.TaxiPath{path(0, 0, 1), path(1, 1, 2)}}
	g, err := airport.BuildGraph(l)
	if err != nil {
		t.Fatal(err)
	}
	from, to := taxiPath([2]float64{0, -20})[0], taxiPath([2]float64{80, 60})[0]
	r, err := TaxiRoute(g, from, to, 0, airport.RouteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	xy := toXY(taxiRef, r)
	want := [][2]float64{{0, -20}, {0, 0}, {0, 60}, {60, 60}, {80, 60}}
	if len(xy) != len(want) {
		t.Fatalf("route %v", xy)
	}
	for i := range want {
		if math.Hypot(xy[i][0]-want[i][0], xy[i][1]-want[i][1]) > 0.05 {
			t.Errorf("point %d at %v, want %v", i, xy[i], want[i])
		}
	}
	if _, err := TaxiRoute(g, taxiPath([2]float64{2000, 0})[0], to, 0, airport.RouteOptions{}); err == nil {
		t.Error("a start 2 km away routed")
	}
	m := &taxiSim{ref: taxiRef, y: -20}
	c := drive(t, newTaxi(t, r, 9), m, 90)
	if m.worst > 1.2 {
		t.Errorf("along the route: %.2f m off", m.worst)
	}
	endOK(t, "route", c, m, want[len(want)-1])
}

// TestTaxiPlannedStop: 150 m straight at 11 kt to a planned stop point:
// the speed plan slows from the stop backwards at DefaultTaxiDec (about
// 8.6 kt wanted 30 m out, where a stop profile alone would ask under
// 6 kt), the slowing stays gentle (under 0.7 m/s² over any half second),
// the brake soft (at most 0.7), and it stops within 1.2 m of the last point.
func TestTaxiPlannedStop(t *testing.T) {
	m := &taxiSim{ref: taxiRef}
	end := [2]float64{0, 150}
	tx := newTaxi(t, taxiPath([2]float64{0, 0}, end), 0)
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var c TaxiControls
	m.tx = tx
	var speeds []float64
	want30, brake := -1.0, 0.0
	for i := 0; i < 1400 && !c.Done; i++ {
		c = tx.Update(m.sample(at))
		if want30 < 0 && c.LeftM <= 30 {
			want30 = c.WantKt
		}
		brake = math.Max(brake, c.Brake)
		if !c.Done {
			m.ru, m.th, m.brk = c.Rudder, c.Throttle, c.Brake
		}
		m.step(45)
		at = at.Add(45 * time.Millisecond)
		speeds = append(speeds, m.v)
	}
	if want30 < 7.5 || want30 > 9.5 {
		t.Errorf("30 m out: %.1f kt wanted", want30)
	}
	worst := 0.0
	for i := 11; i < len(speeds); i++ {
		worst = math.Max(worst, (speeds[i-11]-speeds[i])/(11*0.045))
	}
	if worst > 0.7 {
		t.Errorf("slowed at %.2f m/s²", worst)
	}
	if brake > 0.7+1e-9 {
		t.Errorf("brake %.2f", brake)
	}
	endOK(t, "planned stop", c, m, end)
}
