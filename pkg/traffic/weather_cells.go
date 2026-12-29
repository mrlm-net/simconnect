package traffic

import (
	"hash/fnv"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
)

// Storm cells and flying round them (Airbus Safety First #22, July 2016,
// "Optimum use of the weather radar", "Avoidance strategy"): the crew
// decides at least 40 NM from the cell, prefers lateral avoidance, flies
// on its upwind side and clears it by 20 NM where it can.

// WxCell is a storm cell: a circle round its centre, moving with the
// weather.
type WxCell struct {
	ID       string         `json:"id"`
	Center   airport.LatLon `json:"center"`
	RadiusNM float64        `json:"radiusNM"`
	// TopFt: its top (feet MSL); 0 unknown (never overflown). One flown
	// over WxOverflyFt above its top is no threat (Airbus: "apply a
	// vertical margin of 5 000 feet").
	TopFt float64 `json:"topFt,omitempty"`
	// MoveDirTrue and MoveKts: where it drifts to (degrees true) and how
	// fast.
	MoveDirTrue float64 `json:"moveDirTrue,omitempty"`
	MoveKts     float64 `json:"moveKts,omitempty"`
	// Intensity: 1 light, 2 moderate, 3 heavy (a weather radar's green,
	// yellow, red): for display and the words said; avoided all the same.
	Intensity int `json:"intensity,omitempty"`
}

// Moved is the cell d later: its centre drifted MoveKts toward MoveDirTrue.
func (c WxCell) Moved(d time.Duration) WxCell {
	if c.MoveKts <= 0 || d <= 0 {
		return c
	}
	lat, lon := calc.DisplaceByHeading(c.Center.Lat, c.Center.Lon, c.MoveDirTrue, c.MoveKts*d.Hours()*1852)
	c.Center = airport.LatLon{Lat: lat, Lon: lon}
	return c
}

// The avoidance distances.
const (
	// WxDecideNM: the deviation is decided this far before the cell, or at
	// once nearer (Airbus SF#22: "a minimum distance of 40 NM from the
	// convective cloud to initiate the avoidance maneuver").
	WxDecideNM = 40.0
	// WxEnrouteMarginNM: a cell cleared by this laterally en route (Airbus
	// SF#22: "cleared by a minimum of 20 NM laterally whenever possible").
	WxEnrouteMarginNM = 20.0
	// WxTerminalMarginNM: near the airport, where 20 NM cannot be had
	// (Airbus SF#22 gives none for the terminal area): estimate.
	WxTerminalMarginNM = 5.0
	// WxTerminalNM: a cell whose centre is this near the airport of the
	// flight is cleared by WxTerminalMarginNM: estimate.
	WxTerminalNM = 40.0
	// WxOverflyFt: flown this far above a cell's top, it is no threat
	// (Airbus SF#22: "apply a vertical margin of 5 000 feet").
	WxOverflyFt = 5000.0
	// WxMoveEvery: the cells move in steps this far apart, not every frame.
	WxMoveEvery = 30 * time.Second
	// wxUpwindLonger: the upwind side is taken unless it is this much longer
	// than the other (estimate).
	wxUpwindLonger = 1.3
	// wxArcStepDeg: the way round is laid on tangents this many degrees
	// apart (estimate: a few turns, none sharp).
	wxArcStepDeg = 30.0
	// wxClearExtra: the tangents touch a circle this much wider than the
	// cell and its margin, so a rounded turn never cuts in (estimate).
	wxClearExtra = 1.05
	// wxCalmKts: below this wind the shorter way round (no upwind side).
	wxCalmKts = 5.0
)

// WxMarginNM is the lateral margin round a cell whose centre lies
// cellToFieldNM from the flight's airport: WxTerminalMarginNM within
// WxTerminalNM, WxEnrouteMarginNM beyond.
func WxMarginNM(cellToFieldNM float64) float64 {
	if cellToFieldNM <= WxTerminalNM {
		return WxTerminalMarginNM
	}
	return WxEnrouteMarginNM
}

// wxPlane is a flat plane round a point, in NM east and north: near enough
// for a cell and the way round it.
type wxPlane struct{ lat0, lon0, kx float64 }

func newWxPlane(at airport.LatLon) wxPlane {
	return wxPlane{lat0: at.Lat, lon0: at.Lon, kx: math.Cos(at.Lat * math.Pi / 180)}
}

func (p wxPlane) xy(l airport.LatLon) (float64, float64) {
	return (l.Lon - p.lon0) * 60 * p.kx, (l.Lat - p.lat0) * 60
}

func (p wxPlane) ll(x, y float64) airport.LatLon {
	return airport.LatLon{Lat: p.lat0 + y/60, Lon: p.lon0 + x/(60*p.kx)}
}

// segDistNM is the least distance from the origin of the plane to the
// segment a→b, and where along it (0 to 1).
func segDistNM(ax, ay, bx, by float64) (float64, float64) {
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	t := 0.0
	if l2 > 0 {
		t = math.Max(0, math.Min(1, -(ax*dx+ay*dy)/l2))
	}
	x, y := ax+t*dx, ay+t*dy
	return math.Hypot(x, y), t
}

// WxHit is a route's first meeting with a cell.
type WxHit struct {
	Cell int // index into the cells
	// AheadNM: along the route from where the aircraft is to where it comes
	// within the cell's radius and margin.
	AheadNM float64
	// Exit: the index in the route of the first point past the last leg
	// that comes within it (len(route): the route ends in it).
	Exit int
	// ExitNM: along the route to that point.
	ExitNM float64
}

// WxRouteHit is the first cell route meets from pos within the cell's
// radius and its margin (margin(cell)); flown over by WxOverflyFt (altFt at
// each point, nil unknown), not met. ok false: none.
func WxRouteHit(pos airport.LatLon, route []airport.LatLon, altFt []float64, cells []WxCell, margin func(WxCell) float64) (WxHit, bool) {
	best, found := WxHit{}, false
	pts := append([]airport.LatLon{pos}, route...)
	for ci, c := range cells {
		if c.RadiusNM <= 0 {
			continue
		}
		r := c.RadiusNM + margin(c)
		pl := newWxPlane(c.Center)
		along, first, last := 0.0, -1.0, -1
		for i := 0; i+1 < len(pts); i++ {
			ax, ay := pl.xy(pts[i])
			bx, by := pl.xy(pts[i+1])
			leg := math.Hypot(bx-ax, by-ay)
			d, t := segDistNM(ax, ay, bx, by)
			over := false
			if c.TopFt > 0 && altFt != nil && i < len(altFt) {
				a := altFt[i]
				if i+1 < len(altFt) {
					a = math.Min(a, altFt[i+1])
				}
				over = a > 0 && a >= c.TopFt+WxOverflyFt
			}
			if d < r && !over {
				if first < 0 {
					// Where the leg comes within r: back along it from its
					// nearest point.
					in := math.Sqrt(math.Max(0, r*r-d*d))
					first = math.Max(0, along+t*leg-in)
				}
				last = i
			}
			along += leg
		}
		if first < 0 {
			continue
		}
		exit, exitNM := last+1, 0.0
		for i := 0; i < exit && i+1 < len(pts); i++ {
			exitNM += calc.HaversineNM(pts[i].Lat, pts[i].Lon, pts[i+1].Lat, pts[i+1].Lon)
		}
		if !found || first < best.AheadNM {
			best, found = WxHit{Cell: ci, AheadNM: first, Exit: exit, ExitNM: exitNM}, true
		}
	}
	// Exit counted on pts (pos first): on route, one less.
	if found {
		best.Exit--
	}
	return best, found
}

// WxPathHits reports a path (its points in turn) coming within any cell's
// radius and margin.
func WxPathHits(path []airport.LatLon, cells []WxCell, margin func(WxCell) float64) bool {
	if len(path) < 2 {
		return false
	}
	_, hit := WxRouteHit(path[0], path[1:], nil, cells, margin)
	return hit
}

// WxDetour is a way round a cell: from where the aircraft is along Via to
// the rejoin point, then on along its route.
type WxDetour struct {
	Cell int
	// Side: "left" or "right" of track: the way the crew asks to deviate.
	Side string
	// Via: the points round the cell, the rejoin point not among them.
	Via []airport.LatLon
	// LengthNM: from where it is round to the rejoin point; DirectNM
	// straight there.
	LengthNM, DirectNM float64
	// Upwind: round the cell's upwind side.
	Upwind bool
}

// WxSides are the two ways round cell (radius and margin marginNM) from
// pos to rejoin: left of track and right; ok false when either point lies
// within it (no way round).
func WxSides(pos, rejoin airport.LatLon, cell WxCell, marginNM float64) (left, right WxDetour, ok bool) {
	rt := (cell.RadiusNM + marginNM) * wxClearExtra
	pl := newWxPlane(cell.Center)
	ax, ay := pl.xy(pos)
	bx, by := pl.xy(rejoin)
	da, db := math.Hypot(ax, ay), math.Hypot(bx, by)
	if da <= rt*1.001 || db <= rt*1.001 {
		return WxDetour{}, WxDetour{}, false
	}
	pa, pb := math.Atan2(ay, ax), math.Atan2(by, bx)
	alpha, beta := math.Acos(rt/da), math.Acos(rt/db)
	direct := calc.HaversineNM(pos.Lat, pos.Lon, rejoin.Lat, rejoin.Lon)
	round := func(ccw bool) WxDetour {
		// Counter-clockwise round the centre the cell is on the left: a
		// deviation right of track.
		var t1, span float64
		if ccw {
			t1 = pa + alpha
			span = math.Mod(pb-beta-t1+6*math.Pi, 2*math.Pi)
		} else {
			t1 = pa - alpha
			span = math.Mod(t1-(pb+beta)+6*math.Pi, 2*math.Pi)
		}
		n := max(1, int(math.Ceil(span/(wxArcStepDeg*math.Pi/180)-1e-9)))
		step := span / float64(n)
		rv := rt / math.Cos(step/2)
		d := WxDetour{Side: "left", DirectNM: direct}
		if ccw {
			d.Side = "right"
		}
		px, py := ax, ay
		for k := 0; k < n; k++ {
			th := t1 - (float64(k)+0.5)*step
			if ccw {
				th = t1 + (float64(k)+0.5)*step
			}
			x, y := rv*math.Cos(th), rv*math.Sin(th)
			d.Via = append(d.Via, pl.ll(x, y))
			d.LengthNM += math.Hypot(x-px, y-py)
			px, py = x, y
		}
		d.LengthNM += math.Hypot(bx-px, by-py)
		return d
	}
	return round(false), round(true), true
}

// PlanWxDetour chooses the way round cell from pos to rejoin: its upwind
// side (the wind from windFromTrue at windKts; Airbus SF#22: "Usually,
// there is less turbulence and hail upwind of a convective cloud") unless
// that is more than wxUpwindLonger the other's length, or in a calm the
// shorter; a side whose way meets another of cells (clear(path) false)
// not at all. ok false: no way round.
func PlanWxDetour(pos, rejoin airport.LatLon, cell WxCell, marginNM, windFromTrue, windKts float64, clear func([]airport.LatLon) bool) (WxDetour, bool) {
	l, r, ok := WxSides(pos, rejoin, cell, marginNM)
	if !ok {
		return WxDetour{}, false
	}
	path := func(d WxDetour) []airport.LatLon {
		return append(append([]airport.LatLon{pos}, d.Via...), rejoin)
	}
	lok, rok := clear == nil || clear(path(l)), clear == nil || clear(path(r))
	// Upwind: the side whose middle lies toward where the wind comes from.
	pl := newWxPlane(cell.Center)
	wx, wy := math.Sin(windFromTrue*math.Pi/180), math.Cos(windFromTrue*math.Pi/180)
	towind := func(d WxDetour) float64 {
		x, y := pl.xy(d.Via[len(d.Via)/2])
		return x*wx + y*wy
	}
	l.Upwind = windKts >= wxCalmKts && towind(l) > towind(r)
	r.Upwind = windKts >= wxCalmKts && !l.Upwind
	pick := func(a, b WxDetour) WxDetour { // a upwind
		if a.LengthNM > b.LengthNM*wxUpwindLonger {
			return b
		}
		return a
	}
	switch {
	case lok && rok && windKts < wxCalmKts:
		if l.LengthNM <= r.LengthNM {
			return l, true
		}
		return r, true
	case lok && rok && l.Upwind:
		return pick(l, r), true
	case lok && rok:
		return pick(r, l), true
	case lok:
		return l, true
	case rok:
		return r, true
	}
	return WxDetour{}, false
}

// WxGenerated is the weather generated for an airport (WxRandom).
type WxGenerated struct {
	Cells     []WxCell
	RVRM      float64 // 0: no fog
	CeilingFt float64 // 0: no low cloud
	// Runway: the surface of every runway (ok false: dry).
	Runway   RunwayState
	RunwayOK bool
}

// GenerateWx is the weather of airport icao at field for a level, the
// same for the same seed: storm cells round it drifting with the wind
// (windFromTrue, windKts), fog and low cloud, the runway's surface. The
// counts, sizes and chances are estimates: a game's, not a climate's.
func GenerateWx(seed uint64, level WxLevel, icao string, field airport.LatLon, windFromTrue, windKts float64) WxGenerated {
	h := fnv.New64a()
	h.Write([]byte(strings.ToUpper(icao)))
	r := rand.New(rand.NewPCG(seed, h.Sum64()))
	type spec struct {
		cells            int
		rMin, rMax       float64
		fog              float64 // chance
		rvrMin, rvrMax   float64
		ceilMin, ceilMax float64
		wet, snow        float64 // chances
	}
	specs := map[WxLevel]spec{
		WxFun:        {cells: 1, rMin: 3, rMax: 5, fog: 0, wet: 0.2},
		WxStandard:   {cells: 2, rMin: 4, rMax: 8, fog: 0.2, rvrMin: 700, rvrMax: 1500, ceilMin: 300, ceilMax: 800, wet: 0.4},
		WxSimulation: {cells: 3, rMin: 5, rMax: 12, fog: 0.35, rvrMin: 200, rvrMax: 1200, ceilMin: 100, ceilMax: 400, wet: 0.5, snow: 0.1},
	}
	sp, ok := specs[level]
	if !ok {
		sp = specs[WxStandard]
	}
	var g WxGenerated
	moveTo := math.Mod(windFromTrue+180, 360)
	for i := range sp.cells {
		brg := r.Float64() * 360
		nm := 20 + r.Float64()*40 // 20 to 60 NM out
		lat, lon := calc.DisplaceByHeading(field.Lat, field.Lon, brg, nm*1852)
		g.Cells = append(g.Cells, WxCell{
			ID:          strings.ToUpper(icao) + "-" + string(rune('A'+i)),
			Center:      airport.LatLon{Lat: lat, Lon: lon},
			RadiusNM:    sp.rMin + r.Float64()*(sp.rMax-sp.rMin),
			TopFt:       25000 + math.Round(r.Float64()*20)*1000,
			MoveDirTrue: moveTo,
			MoveKts:     math.Min(40, math.Max(5, windKts)),
			Intensity:   1 + r.IntN(3),
		})
	}
	if r.Float64() < sp.fog {
		g.RVRM = math.Round((sp.rvrMin+r.Float64()*(sp.rvrMax-sp.rvrMin))/50) * 50
		g.CeilingFt = math.Round((sp.ceilMin+r.Float64()*(sp.ceilMax-sp.ceilMin))/100) * 100
	}
	switch x := r.Float64(); {
	case x < sp.snow:
		g.Runway, g.RunwayOK = RunwayState{RWYCC: [3]int{3, 3, 3}, Descriptor: [3]string{"dry snow", "dry snow", "dry snow"}}, true
	case x < sp.snow+sp.wet:
		g.Runway, g.RunwayOK = RunwayState{RWYCC: [3]int{5, 5, 5}}, true
	}
	return g
}
