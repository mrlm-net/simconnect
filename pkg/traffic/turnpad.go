package traffic

import (
	"math"
	"sync"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// The turn round at a runway end (a backtracking departure's, backtrack.go;
// an arrival's rolling to the end, arrival_endturn.go): the teardrop within
// the runway's width (classicTurn), or, where the end has a turning pad in
// the data (airport.TurnPad):
//
//   - with a guide line, along it (guideTurn): off the centreline where it
//     starts, round the pad on it and back onto the centreline where it
//     ends, the radius the line's;
//   - with only a pad outline, round on it (padTurn): over to the side
//     away from the pad, as far as the paved edge allows with the main gear
//     inside, round onto the pad with the largest radius that keeps every
//     wheel on the runway and pad and the type can steer (turnGear), and
//     back onto the centreline with a reverse curve of the same radius,
//     lined up as close to the threshold as the teardrop or closer; a pad
//     the type's turn does not fit keeps the teardrop.
//
// Without a pad, exactly the teardrop; so too for a type that turns round
// in the teardrop (turnGear.fitsTeardrop: a C172 at LOWI), pad or not.

// turnXY is a point in a runway end's frame: x meters in from its
// Threshold along its Heading, y meters right of the centreline facing it.
type turnXY struct{ x, y float64 }

// endTurnShape is the turn round at a runway end, in its frame.
type endTurnShape struct {
	// pts: from where it leaves the centreline (pts[0]) to aligned on it
	// again (pts[align]); pts[arcFrom] starts the turn taken at
	// TurnSpeedKts, pts[turnEnd] ends it.
	pts                     []turnXY
	arcFrom, turnEnd, align int
	// leave and join: where it leaves the centreline and is back on it;
	// near: a nose this near the end or nearer is at it already.
	leave, join, near float64
	// backtrackLeft's pieces: back along the runway to backTo (plus
	// backExtra), the turn turnM at TurnSpeedKts, alignM at line-up speed.
	backTo, backExtra, turnM, alignM float64
	// extraM: the way round beyond twice the way to leave (endTurnMeters).
	extraM float64
	// r is the turn's radius (the teardrop's and padTurn's), pad whether it
	// is on a pad, guide whether along its guide line.
	r          float64
	pad, guide bool
	// sharp: where the turn is taken at SharpTurnSpeedKts (withSharp),
	// meters from pts[arcFrom]; sharpM their length. None in the teardrop.
	sharp  [][2]float64
	sharpM float64
}

// classicTurn is the teardrop of radius r centred a0 in: round from the
// right side through the end to the left, then back onto the centreline.
func classicTurn(r, a0 float64) endTurnShape {
	pts := []turnXY{{a0 + 2*r, 0}}
	for deg := 90.0; deg <= 270; deg += 15 {
		phi := deg * math.Pi / 180
		pts = append(pts, turnXY{a0 + r*math.Cos(phi), r * math.Sin(phi)})
	}
	turnEnd := len(pts) - 1
	pts = append(pts, turnXY{a0 + 2.5*r, 0}, turnXY{a0 + 2.5*r + 15, 0})
	return endTurnShape{
		pts: pts, arcFrom: 1, turnEnd: turnEnd, align: turnEnd + 2,
		leave: a0 + 2*r, join: a0 + 2.5*r, near: a0 + 3*r,
		backTo: a0, turnM: math.Pi * r, alignM: 2.5*r + 15,
		extraM: (math.Pi + 0.5) * r, r: r,
	}
}

// endTurnAt is the turn round at end of rwy for model, the teardrop's
// radius r centred a0 in (endTurnRadius, backtrackShape), no nearer
// end's threshold than the teardrop comes (a0 - r) unless on the pad: by
// the end's guide line, or round its pad when the type's turn fits it, else
// the teardrop, exactly as without a pad.
func endTurnAt(rwy airport.Runway, end airport.RunwayEnd, model string, r, a0 float64) endTurnShape {
	classic := classicTurn(r, a0)
	if end.TurnPad == nil {
		return classic
	}
	gear := turnGearFor(model)
	if gear.fitsTeardrop(r, rwy.Width) {
		return classic // a type that turns round in the runway's width needs no pad
	}
	if g := end.GuideLine(); len(g) >= 2 {
		return guideTurn(end, g, a0-r)
	}
	polys := end.PadPolygon(rwy.Width)
	if len(polys) == 0 {
		return classic
	}
	key := padTurnKey{pad: end.TurnPad, thr: end.Threshold, hdg: end.Heading, width: rwy.Width, length: rwy.Length, gear: gear, r: r, a0: a0}
	if sh, ok := padTurns.Load(key); ok {
		return sh.(endTurnShape)
	}
	sh, ok := padTurn(newPavement(rwy, end, polys), gear, a0-r, classic)
	if ok {
		sh = withSharp(sh)
	} else {
		sh = classic
	}
	padTurns.Store(key, sh)
	return sh
}

// padTurns caches padTurn's search (planning asks for it often).
var padTurns sync.Map

type padTurnKey struct {
	pad           *airport.TurnPad
	thr           airport.LatLon
	hdg           float64
	width, length float64
	gear          turnGear
	r, a0         float64
}

// Pad turn figures (m).
const (
	padRadiusStep = 0.5
	padCentreStep = 1.0
	padSampleM    = 1.0
	padAlignM     = 15.0 // straight on the centreline to the line-up point
	padLeaveM     = 10.0 // the way over to the far side at least
	guideLeadM    = 20.0 // along the centreline before the guide line starts
	padPastEndM   = 80.0 // a pad turn may reach this far past the end, paved
	// guideAlignM: straight on the centreline from the guide line's end to
	// the line-up point, so the main gear has eased in behind the nose (an
	// estimate, offline: 15 m left the A320 6–8° off at LOWI 26).
	guideAlignM = 40.0
)

// guideTurn is the turn round along the guide line g (GuideLine: toward
// the end first) at end: from the centreline guideLeadM before it starts,
// along it, and straight along the centreline guideAlignM past where it
// ends, lined up no nearer the end than minX less 5 m (the take-off start,
// #1660).
func guideTurn(end airport.RunwayEnd, g []airport.LatLon, minX float64) endTurnShape {
	var pts []turnXY
	for _, q := range g {
		pts = append(pts, turnXY{alongHeading(end.Threshold, end.Heading, q), alongHeading(end.Threshold, end.Heading+90, q)})
	}
	leave := pts[0].x + guideLeadM
	pts = append([]turnXY{{leave, 0}}, pts...)
	join := pts[len(pts)-1].x
	pts[len(pts)-1].y = 0 // back on the centreline
	turnEnd := len(pts) - 1
	alignX := math.Max(join+guideAlignM, minX-5+padAlignM)
	pts = append(pts, turnXY{alignX, 0})
	lead := xyDist(pts[0], pts[1])
	turn := 0.0
	for i := 2; i <= turnEnd; i++ {
		turn += xyDist(pts[i-1], pts[i])
	}
	return withSharp(endTurnShape{
		pts: pts, arcFrom: 1, turnEnd: turnEnd, align: turnEnd + 1,
		leave: leave, join: join, near: leave + padLeaveM,
		backTo: leave, backExtra: lead, turnM: turn, alignM: alignX - join,
		extraM: lead + turn + (leave - join), guide: true, pad: true,
	})
}

func xyDist(a, b turnXY) float64 { return math.Hypot(b.x-a.x, b.y-a.y) }

// sharpStepM: how finely withSharp looks along a turn round (m).
const sharpStepM = 0.5

// withSharp marks where sh's turn (pts[arcFrom] to pts[turnEnd]) is as
// sharp as a SharpTurnAngleDeg taxi turn: its heading changes by
// SharpTurnAngleDeg or more within MaxWaypointSpacingMeters (the longest
// leg between two taxi route points), centred there. Taken at
// SharpTurnSpeedKts there (limitSharp), as a taxi route slows for such a
// turn.
func withSharp(sh endTurnShape) endTurnShape {
	cum := make([]float64, len(sh.pts))
	for i := 1; i < len(sh.pts); i++ {
		cum[i] = cum[i-1] + xyDist(sh.pts[i-1], sh.pts[i])
	}
	heading := func(s float64) float64 {
		i := 1
		for i < len(sh.pts)-1 && cum[i] < s {
			i++
		}
		for i > 1 && cum[i]-cum[i-1] < 1e-6 {
			i--
		}
		a, b := sh.pts[i-1], sh.pts[i]
		return math.Atan2(b.y-a.y, b.x-a.x) * 180 / math.Pi
	}
	// Looked for along all of sh (the lead onto the turn and the way back
	// to the centreline too); sharpM counts the part in the turn.
	base, last := cum[sh.arcFrom], cum[len(cum)-1]
	half := MaxWaypointSpacingMeters / 2
	sh.sharp, sh.sharpM = nil, 0
	open := -1.0
	for s := 0.0; ; s += sharpStepM {
		s = math.Min(s, last)
		d := math.Abs(headingDiff(heading(math.Max(s-half, 0)), heading(math.Min(s+half, last))))
		if d >= SharpTurnAngleDeg && open < 0 {
			open = s
		}
		if (d < SharpTurnAngleDeg || s >= last) && open >= 0 {
			sh.sharp = append(sh.sharp, [2]float64{open - base, s - base})
			sh.sharpM += math.Max(0, math.Min(s, cum[sh.turnEnd])-math.Max(open, base))
			open = -1
		}
		if s >= last {
			break
		}
	}
	return sh
}

// limitSharp caps path at SharpTurnSpeedKts where the turn round sh, laid
// on it from from to to (path meters), is as sharp as a SharpTurnAngleDeg
// taxi turn (withSharp's test, on the path as laid), braking before at
// decel (the taxi turns'). Down to it half that window before, as a taxi
// route is on the leg to its turn's point (turnSpeed): the mover eases
// onto a planned speed, and at the point itself was up to 0.3 kt over
// (offline, LOWI). None for the teardrop: it is kept as it was.
func (sh endTurnShape) limitSharp(path *GroundPath, from, to, decel float64) {
	if len(sh.sharp) == 0 {
		return
	}
	half := MaxWaypointSpacingMeters / 2
	sharpAt := func(s float64) bool {
		h1, ok1 := path.headingAt(s-half, 0)
		h2, ok2 := path.headingAt(s+half, 0)
		return ok1 && ok2 && math.Abs(headingDiff(h1, h2)) >= SharpTurnAngleDeg
	}
	from, to = math.Max(0, from-half), math.Min(path.Length(), to+half)
	open := -1.0
	for s := from; ; s += sharpStepM {
		s = math.Min(s, to)
		sharp := sharpAt(s)
		if sharp && open < 0 {
			open = math.Max(0, s-half)
		}
		if (!sharp || s >= to) && open >= 0 {
			path.LimitRange(open, s, SharpTurnSpeedKts, decel)
			open = -1
		}
		if s >= to {
			break
		}
	}
}

// endTurnSpeeds plans an arrival's speed through its turn round sh at the
// far end (from to to along path): one even deceleration from v0 (m/s) to
// TurnSpeedKts by the turn, at least rolloutMinDecel, at most brake; and
// SharpTurnSpeedKts where the turn is sharp (limitSharp), braking at decel,
// the taxi turns'.
func endTurnSpeeds(path *GroundPath, sh endTurnShape, from, to, v0, brake, decel float64) {
	vt := TurnSpeedKts * ktsToMS
	evenT := (v0*v0 - vt*vt) / (2 * math.Max(from, 1))
	path.LimitRange(from, to, TurnSpeedKts, math.Min(math.Max(evenT, rolloutMinDecel), brake))
	sh.limitSharp(path, from, to, decel)
}

// turnSeconds is how long sh's turn takes: at TurnSpeedKts, its sharp
// parts at SharpTurnSpeedKts.
func (sh endTurnShape) turnSeconds() float64 {
	return (sh.turnM-sh.sharpM)/(TurnSpeedKts*knot) + sh.sharpM/(SharpTurnSpeedKts*knot)
}

// padPavement is where a turn round at an end may put a wheel, in its
// frame: the runway (x from 0 to length, within hw of the centreline) and
// the pad's outlines.
type padPavement struct {
	hw, length float64
	polys      [][]turnXY
}

func newPavement(rwy airport.Runway, end airport.RunwayEnd, polys [][]airport.LatLon) padPavement {
	p := padPavement{hw: rwy.Width / 2, length: rwy.Length}
	for _, poly := range polys {
		var loc []turnXY
		for _, q := range poly {
			loc = append(loc, turnXY{alongHeading(end.Threshold, end.Heading, q), alongHeading(end.Threshold, end.Heading+90, q)})
		}
		p.polys = append(p.polys, loc)
	}
	return p
}

// in reports whether q is paved.
func (p padPavement) in(q turnXY) bool {
	if q.x >= 0 && q.x <= p.length && math.Abs(q.y) <= p.hw {
		return true
	}
	for _, poly := range p.polys {
		if inPolygon(poly, q) {
			return true
		}
	}
	return false
}

// inBy reports whether q is paved m all round: q and 8 points m from it.
func (p padPavement) inBy(q turnXY, m float64) bool {
	if !p.in(q) {
		return false
	}
	for k := 0; k < 8; k++ {
		a := float64(k) * math.Pi / 4
		if !p.in(turnXY{q.x + m*math.Cos(a), q.y + m*math.Sin(a)}) {
			return false
		}
	}
	return true
}

// inPolygon: even-odd rule.
func inPolygon(poly []turnXY, q turnXY) bool {
	in := false
	for i, j := 0, len(poly)-1; i < len(poly); j, i = i, i+1 {
		a, b := poly[i], poly[j]
		if (a.y > q.y) != (b.y > q.y) && q.x < (b.x-a.x)*(q.y-a.y)/(b.y-a.y)+a.x {
			in = !in
		}
	}
	return in
}

// padTurn is the turn round on the pad of pav (above) for gear, lined up
// no further in than classic, its loop no nearer the threshold than minX
// on the runway (past it only where paved, padPastEndM at most): the
// largest radius that fits, nearest the end; false when none does or
// the turn would not reach past the runway's edge.
func padTurn(pav padPavement, gear turnGear, minX float64, classic endTurnShape) (endTurnShape, bool) {
	hw := pav.hw
	m := math.Max(0, hw-backtrackEdge-gear.halfTrack) // the far side's offset
	rMin := gear.minRadius()
	lineUp := classic.pts[classic.align].x
	for r := backtrackMaxRadius; r >= rMin; r -= padRadiusStep {
		if 2*r-m <= hw {
			break // not past the runway's edge: smaller ones neither
		}
		for _, side := range []float64{1, -1} {
			for c := r + minX - padPastEndM; c <= r+minX+pav.length/2; c += padCentreStep {
				sh := padShape(c, r, m, side)
				if sh.pts[sh.align].x > lineUp {
					break // further in only
				}
				if padFits(pav, sh, c, r, m, side, gear, minX) {
					return sh, true
				}
			}
		}
	}
	return endTurnShape{}, false
}

// padShape is the pad turn centred c in (x) with radius r, from the far
// side offset m, the pad on side (1 right, -1 left): a loop of 180° + β
// onto the pad and a reverse curve of β back onto the centreline, β such
// that the two meet it with no straight between (cos β = m / 2r).
func padShape(c, r, m, side float64) endTurnShape {
	uc := r - m // the loop's centre, toward the pad
	beta := math.Acos(math.Min(1, m/(2*r)))
	at := func(x, u float64) turnXY { return turnXY{x, side * u} }
	leave := c + math.Max(2.5*m, padLeaveM)
	pts := []turnXY{at(leave, 0)}
	arcFrom := len(pts)
	step := 15 * math.Pi / 180
	for th := 0.0; th < math.Pi+beta; th += step {
		pts = append(pts, at(c-r*math.Sin(th), uc-r*math.Cos(th)))
	}
	ex, eu := c+r*math.Sin(beta), uc+r*math.Cos(beta) // the loop's end
	pts = append(pts, at(ex, eu))
	qx, qu := ex+r*math.Sin(beta), eu+r*math.Cos(beta) // the reverse curve's centre
	for ph := beta - step; ph > 0; ph -= step {
		pts = append(pts, at(qx-r*math.Sin(ph), qu-r*math.Cos(ph)))
	}
	join := qx
	pts = append(pts, at(join, 0))
	turnEnd := len(pts) - 1
	pts = append(pts, at(join+padAlignM, 0))
	slide := math.Hypot(leave-c, m)
	turn := 0.0
	for i := arcFrom + 1; i <= turnEnd; i++ {
		turn += xyDist(pts[i-1], pts[i])
	}
	return endTurnShape{
		pts: pts, arcFrom: arcFrom, turnEnd: turnEnd, align: turnEnd + 1,
		leave: leave, join: join, near: leave + padLeaveM,
		backTo: leave, backExtra: slide, turnM: turn, alignM: padAlignM,
		extraM: slide + turn - (join - leave), r: r, pad: true,
	}
}

// padFits reports whether sh (centred c, radius r, from offset m, the pad
// on side) keeps backtrackEdge inside the pavement: the nose gear's path,
// and the band the main gear sweeps inside each curve (its wheels
// sqrt(r² - wheelbase²) ± the half track from the curve's centre);
// nowhere on the runway nearer the threshold than minX.
func padFits(pav padPavement, sh endTurnShape, c, r, m, side float64, gear turnGear, minX float64) bool {
	ok := func(q turnXY) bool {
		if q.x < minX && q.x >= 0 && math.Abs(q.y) <= pav.hw && !pav.inPad(q) {
			return false
		}
		return pav.inBy(q, backtrackEdge)
	}
	for i := 1; i < len(sh.pts); i++ {
		a, b := sh.pts[i-1], sh.pts[i]
		n := math.Max(1, math.Ceil(xyDist(a, b)/padSampleM))
		for k := 0.0; k <= n; k++ {
			if !ok(turnXY{a.x + (b.x-a.x)*k/n, a.y + (b.y-a.y)*k/n}) {
				return false
			}
		}
	}
	rm := math.Sqrt(math.Max(0, r*r-gear.wheelbase*gear.wheelbase))
	uc := r - m
	beta := math.Acos(math.Min(1, m/(2*r)))
	qx := c + 2*r*math.Sin(beta)
	band := func(cx, cu, from, to float64, sign float64) bool {
		for rho := math.Max(0, rm-gear.halfTrack); rho <= rm+gear.halfTrack+1e-9; rho += 2 {
			for th := from; th <= to+1e-9; th += 10 * math.Pi / 180 {
				q := turnXY{cx - rho*math.Sin(th), side * (cu - sign*rho*math.Cos(th))}
				if !pav.inBy(q, backtrackEdge) {
					return false
				}
			}
		}
		return true
	}
	// The loop round (c, uc), and the reverse curve round (qx, r).
	return band(c, uc, 0, math.Pi+beta, 1) && band(qx, r, 0, beta, 1)
}

// inPad reports whether q lies on one of the pad's outlines.
func (p padPavement) inPad(q turnXY) bool {
	for _, poly := range p.polys {
		if inPolygon(poly, q) {
			return true
		}
	}
	return false
}

// latLons is sh's points from index from on, placed at the end's
// threshold thr facing hdg.
func (sh endTurnShape) latLons(thr airport.LatLon, hdg float64, from int) []airport.LatLon {
	out := make([]airport.LatLon, 0, len(sh.pts)-from)
	for _, p := range sh.pts[from:] {
		out = append(out, offsetHeading(offsetHeading(thr, hdg, p.x), hdg+90, p.y))
	}
	return out
}
