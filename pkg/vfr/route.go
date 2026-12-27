package vfr

import (
	"math"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
)

// Waypoint is a point of a route.
type Waypoint struct {
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	// AltFt is the altitude to fly there, feet above sea level; 0 none.
	AltFt float64 `json:"altFt,omitempty"`
	// ICAO: the point is this airport (written to a .pln as an airport);
	// "" a user point.
	ICAO string `json:"icao,omitempty"`
}

// LatLon is the waypoint's position.
func (w Waypoint) LatLon() airport.LatLon { return airport.LatLon{Lat: w.Lat, Lon: w.Lon} }

// Route is the waypoints in the order flown.
type Route struct {
	Waypoints []Waypoint `json:"waypoints"`
}

// Position is the aircraft as the host reads it: degrees, feet above sea
// level, ground speed in knots, track and heading in degrees true, and the
// magnetic variation in degrees, east positive (calc.TrueToMagnetic).
type Position struct {
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	AltFt       float64 `json:"altFt"`
	GSKt        float64 `json:"gsKt"`
	TrackTrue   float64 `json:"trackTrue"`
	HeadingTrue float64 `json:"headingTrue"`
	MagVar      float64 `json:"magVar"`
}

// LatLon is the position's latitude and longitude.
func (p Position) LatLon() airport.LatLon { return airport.LatLon{Lat: p.Lat, Lon: p.Lon} }

// Guidance is the navigation to the active waypoint at one position.
type Guidance struct {
	// Leg is the active leg: the index of To in the route.
	Leg int      `json:"leg"`
	To  Waypoint `json:"to"`
	// From is where the leg starts: the previous waypoint, or where the
	// aircraft was when the leg began (the first leg, a direct-to).
	From Waypoint `json:"from"`
	// BearingTrue, BearingMag: from the aircraft to To.
	BearingTrue float64 `json:"bearingTrue"`
	BearingMag  float64 `json:"bearingMag"`
	DistNM      float64 `json:"distNM"`
	// CourseTrue is the leg's course From → To where the aircraft is
	// abeam; XTKNM the cross-track distance from it, positive right of
	// course.
	CourseTrue float64 `json:"courseTrue"`
	XTKNM      float64 `json:"xtkNM"`
	// ETE: DistNM at the ground speed; 0 below 1 kt.
	ETE time.Duration `json:"ete"`
	// Done: the last waypoint is reached; To is still it.
	Done bool `json:"done"`
	// Switched: this update moved to a new leg (or to Done).
	Switched bool `json:"switched,omitempty"`
}

// Navigator default values.
const (
	// DefaultArriveNM: within this of the active waypoint it is reached.
	DefaultArriveNM = 0.3
	// DefaultTurnRateDeg: the turn rate the turn anticipation assumes,
	// degrees per second (a rate-one turn).
	DefaultTurnRateDeg = 3.0
	// MaxLeadNM caps the turn anticipation.
	MaxLeadNM = 2.0
)

// Navigator follows a Route, one leg at a time.
//
// The leg switching rule: the active waypoint is passed, and the next leg
// begins, when either
//   - the aircraft is within ArriveNM of it, or
//   - its along-track distance to go on the leg (measured along the
//     leg's course, so abeam the waypoint counts however far off course)
//     is at or below the turn anticipation: the distance before the
//     waypoint a turn at TurnRateDeg onto the next leg's course starts,
//     r·tan(Δ/2) with r the turn radius at the ground speed, Δ the course
//     change (capped at 120°), at most MaxLeadNM. The last waypoint has no
//     next leg: it is reached abeam (along-track to go ≤ 0) or within
//     ArriveNM, and Done is set.
type Navigator struct {
	Route Route
	// ArriveNM and TurnRateDeg: 0 the defaults.
	ArriveNM    float64
	TurnRateDeg float64

	leg     int
	from    Waypoint
	started bool
	done    bool
}

// NewNavigator returns a Navigator on r at its first waypoint.
func NewNavigator(r Route) *Navigator { return &Navigator{Route: r} }

// Leg is the active leg (the index of the waypoint flown to).
func (n *Navigator) Leg() int { return n.leg }

// Done reports whether the last waypoint is reached.
func (n *Navigator) Done() bool { return n.done }

// DirectTo makes waypoint i the active one, flown direct from p.
func (n *Navigator) DirectTo(i int, p Position) {
	if i < 0 || i >= len(n.Route.Waypoints) {
		return
	}
	n.leg, n.done, n.started = i, false, true
	n.from = Waypoint{Name: "", Lat: p.Lat, Lon: p.Lon, AltFt: p.AltFt}
}

// Update returns the guidance at p, switching legs as the rule above says.
// The first update of a route starts its first leg at p. An empty route
// gives Done.
func (n *Navigator) Update(p Position) Guidance {
	wps := n.Route.Waypoints
	if len(wps) == 0 {
		return Guidance{Done: true}
	}
	if !n.started {
		n.DirectTo(0, p)
	}
	switched := false
	for !n.done {
		g := n.guide(p)
		if !n.reached(g, p) {
			break
		}
		switched = true
		if n.leg == len(wps)-1 {
			n.done = true
			break
		}
		n.from = wps[n.leg]
		n.leg++
	}
	g := n.guide(p)
	g.Done, g.Switched = n.done, switched
	return g
}

// guide is the guidance on the active leg.
func (n *Navigator) guide(p Position) Guidance {
	to := n.Route.Waypoints[n.leg]
	g := Guidance{Leg: n.leg, To: to, From: n.from}
	g.BearingTrue = calc.BearingDegrees(p.Lat, p.Lon, to.Lat, to.Lon)
	g.BearingMag = calc.TrueToMagnetic(g.BearingTrue, p.MagVar)
	g.DistNM = calc.HaversineNM(p.Lat, p.Lon, to.Lat, to.Lon)
	if calc.HaversineMeters(n.from.Lat, n.from.Lon, to.Lat, to.Lon) < 1 {
		g.CourseTrue = g.BearingTrue
	} else {
		g.XTKNM = convert.MetersToNM(calc.CrossTrackMeters(n.from.Lat, n.from.Lon, to.Lat, to.Lon, p.Lat, p.Lon))
		g.CourseTrue = courseAbeam(n.from, to, p)
	}
	if p.GSKt >= 1 {
		g.ETE = time.Duration(g.DistNM / p.GSKt * float64(time.Hour))
	}
	return g
}

// courseAbeam is the great-circle course from → to at the point abeam p.
func courseAbeam(from, to Waypoint, p Position) float64 {
	at := calc.AlongTrackMeters(from.Lat, from.Lon, to.Lat, to.Lon, p.Lat, p.Lon)
	legM := calc.HaversineMeters(from.Lat, from.Lon, to.Lat, to.Lon)
	f := math.Max(0, math.Min(at/legM, 0.999))
	lat, lon := calc.IntermediatePoint(from.Lat, from.Lon, to.Lat, to.Lon, f)
	return calc.BearingDegrees(lat, lon, to.Lat, to.Lon)
}

// toGoNM is the along-track distance from p to the leg's end.
func toGoNM(from, to Waypoint, p Position) float64 {
	legM := calc.HaversineMeters(from.Lat, from.Lon, to.Lat, to.Lon)
	if legM < 1 {
		return calc.HaversineNM(p.Lat, p.Lon, to.Lat, to.Lon)
	}
	return convert.MetersToNM(legM - calc.AlongTrackMeters(from.Lat, from.Lon, to.Lat, to.Lon, p.Lat, p.Lon))
}

// reached reports whether the active waypoint is passed.
func (n *Navigator) reached(g Guidance, p Position) bool {
	arrive := n.ArriveNM
	if arrive <= 0 {
		arrive = DefaultArriveNM
	}
	if g.DistNM <= arrive {
		return true
	}
	wps := n.Route.Waypoints
	togo := toGoNM(n.from, wps[n.leg], p)
	if n.leg == len(wps)-1 {
		return togo <= 0
	}
	return togo <= n.lead(p.GSKt, wps[n.leg], wps[n.leg+1], g.CourseTrue)
}

// lead is the turn anticipation at the leg's end: r·tan(Δ/2).
func (n *Navigator) lead(gsKt float64, at, next Waypoint, course float64) float64 {
	rate := n.TurnRateDeg
	if rate <= 0 {
		rate = DefaultTurnRateDeg
	}
	if gsKt < 1 || calc.HaversineMeters(at.Lat, at.Lon, next.Lat, next.Lon) < 1 {
		return 0
	}
	r := TurnRadiusNM(gsKt, rate)
	d := math.Min(math.Abs(angleDiff(calc.BearingDegrees(at.Lat, at.Lon, next.Lat, next.Lon), course)), 120)
	return math.Min(r*math.Tan(d/2*math.Pi/180), MaxLeadNM)
}

// TurnRadiusNM is the radius of a turn at rateDeg degrees per second and
// gsKt knots.
func TurnRadiusNM(gsKt, rateDeg float64) float64 {
	if rateDeg <= 0 {
		return 0
	}
	return gsKt / 3600 / (rateDeg * math.Pi / 180)
}

// angleDiff is a − b in (−180, 180].
func angleDiff(a, b float64) float64 {
	d := math.Mod(a-b, 360)
	if d > 180 {
		d -= 360
	} else if d <= -180 {
		d += 360
	}
	return d
}

// norm360 is h in [0, 360).
func norm360(h float64) float64 {
	h = math.Mod(h, 360)
	if h < 0 {
		h += 360
	}
	return h
}

// Passed reports whether the straight segment prev → cur (two successive
// positions) came within radiusNM of point, and its closest approach in
// nautical miles. Over a segment of a few kilometres the flat projection
// around point is exact enough.
func Passed(prev, cur, point airport.LatLon, radiusNM float64) (passed bool, closestNM float64) {
	ax, az := convert.LatLonToOffset(point.Lat, point.Lon, prev.Lat, prev.Lon)
	bx, bz := convert.LatLonToOffset(point.Lat, point.Lon, cur.Lat, cur.Lon)
	dx, dz := bx-ax, bz-az
	t := 0.0
	if l2 := dx*dx + dz*dz; l2 > 0 {
		t = math.Max(0, math.Min(1, -(ax*dx+az*dz)/l2))
	}
	m := math.Hypot(ax+t*dx, az+t*dz)
	closestNM = convert.MetersToNM(m)
	return closestNM <= radiusNM, closestNM
}
