package traffic

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// PointSnapNM: a point picked on the map within this of a named fix ahead
// on the route is that fix (ATC says "direct" to it).
const PointSnapNM = 1.0

// DirectTo sends an arrival flying its procedure to p, picked on the map
// (#443), then on along its route from the first point after the one
// nearest p; nothing ahead climbs. p within PointSnapNM of a named fix
// ahead is that fix: fix is its name ("cleared direct to …"). A point
// elsewhere is flown on a radar vector: v is the heading from where it is
// ("fly heading …"); once there it is told to resume own navigation direct
// to its next named fix (VectorDue). ErrNotOnProcedure on the final or in
// a circuit, ErrHolding in the hold.
func (c *ArrivalController) DirectTo(p airport.LatLon) (fix string, v Vector, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.req.Circuit != nil || len(c.corners) < 3 {
		return "", Vector{}, ErrNotOnProcedure
	}
	if c.holding != nil {
		return "", Vector{}, ErrHolding
	}
	pos := c.last.Position
	final := len(c.corners) - 2 // align and join: the final, kept
	k := c.cornerAhead()
	if pos == (airport.LatLon{}) || k >= final {
		return "", Vector{}, ErrNotOnProcedure
	}
	ll := func(i int) airport.LatLon {
		return airport.LatLon{Lat: c.corners[i].Latitude, Lon: c.corners[i].Longitude}
	}
	// A named fix ahead near p: there.
	for j := k; j < final; j++ {
		if n := c.cornerName(j); n != "" && calc.HaversineNM(p.Lat, p.Lon, ll(j).Lat, ll(j).Lon) <= PointSnapNM {
			if err := c.reroute(pos, append([]types.SIMCONNECT_DATA_WAYPOINT(nil), c.corners[j:]...), append([]string(nil), c.cornerNames[j:]...)); err != nil {
				return "", Vector{}, err
			}
			c.note("direct to "+n, nil)
			return n, Vector{}, nil
		}
	}
	v, err = c.flyToPoint(pos, p, k, final)
	return "", v, err
}

// ErrFixNotAhead: no fix of that name ahead on the arrival's route.
var ErrFixNotAhead = errors.New("traffic: no such fix ahead on its route")

// DirectToFix sends an arrival flying its procedure direct to the named fix
// ahead on its route, said by the controller ("proceed direct OKLUK"), then
// on along the route from there; nothing ahead climbs. The fix is the
// route's own (its STAR and approach): ErrFixNotAhead for a name not ahead
// of it, ErrNotOnProcedure on the final or in a circuit, ErrHolding in the
// hold. A fix of the final (its IF or FAF, "CI24", "FF24") is flown to and
// the final on from it (directToFinalFix): refused with ErrFinalTurn when
// the turn onto the final there would be too sharp, ErrFixInsideJoin when
// it lies inside the point the final is joined at. fix is the name as the
// route spells it.
func (c *ArrivalController) DirectToFix(name string) (fix string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.req.Circuit != nil || len(c.corners) < 2 {
		return "", ErrNotOnProcedure
	}
	if c.holding != nil {
		return "", ErrHolding
	}
	pos := c.last.Position
	final := len(c.corners) - 2 // align and join: the final, kept
	k, before := c.beforeFinal(pos, c.cornerAhead())
	if pos == (airport.LatLon{}) || !before {
		return "", ErrNotOnProcedure
	}
	for j := k; j < final; j++ {
		if n := c.cornerName(j); n != "" && strings.EqualFold(n, name) {
			if err := c.reroute(pos, append([]types.SIMCONNECT_DATA_WAYPOINT(nil), c.corners[j:]...), append([]string(nil), c.cornerNames[j:]...)); err != nil {
				return "", err
			}
			c.note("direct to "+n, nil)
			return n, nil
		}
	}
	if fix, ok, err := c.directToFinalFix(pos, name); ok {
		return fix, err
	}
	return "", fmt.Errorf("%w: %s", ErrFixNotAhead, strings.ToUpper(name))
}

// A direct to a fix of the final: its intermediate fix (CI24) or its final
// approach fix (FF24), named on the route as ControlView.airFixes lists
// them. The turn onto the final there is a procedure's at most (PANS-OPS,
// Doc 8168 Vol II: an intermediate segment joined at its IF with a turn of
// up to 90°, the final at the FAF with up to 30°).
const (
	FinalFixMaxTurnDeg = 90.0
	FAFMaxTurnDeg      = 30.0
)

// ErrFinalTurn: direct to a fix of the final from where the aircraft is
// would turn it onto the final more sharply than FinalFixMaxTurnDeg (at an
// IF) or FAFMaxTurnDeg (at the FAF). The error says the turn.
var ErrFinalTurn = errors.New("traffic: too sharp a turn onto the final")

// ErrFixInsideJoin: the fix is on the final inside the point where an
// arrival joins it (ProcedureJoinNm and on: the injected approach starts
// there), so it cannot be flown to and the final flown on from it.
var ErrFixInsideJoin = errors.New("traffic: fix inside where the final is joined")

// finalFixOffNM: a fix of the procedure this near the final's extended
// centreline is on the final.
const finalFixOffNM = 1.0

// directToFinalFix is DirectToFix for a fix of the procedure on the final
// (finalFixOffNM of its centreline, outside the threshold, not the runway):
// straight there, then the final from it: beyond the align point the fix,
// the align and join points; near the align point those two; between them
// the fix and the join point, its height on the final's descent. ok false
// when name is no such fix. Refused, nothing changes: ErrFixNotAhead when
// the aircraft is not outside the fix, ErrFixInsideJoin inside the join
// point, ErrFinalTurn when the turn there is too sharp. c.mu held.
func (c *ArrivalController) directToFinalFix(pos airport.LatLon, name string) (string, bool, error) {
	if c.plan == nil || len(c.corners) < 2 {
		return "", false, nil
	}
	t := c.plan.End.LandingThreshold()
	course := c.plan.End.Heading
	out := math.Mod(course+180, 360)
	fLat, fLon := calc.DisplaceByHeading(t.Lat, t.Lon, out, 30*1852)
	along := func(p airport.LatLon) float64 {
		return calc.AlongTrackMeters(t.Lat, t.Lon, fLat, fLon, p.Lat, p.Lon) / 1852
	}
	var f *airport.NavPoint
	for i, n := range c.req.Procedure {
		if n.Ident == "" || n.Kind == "R" || !strings.EqualFold(n.Ident, name) {
			continue
		}
		if math.Abs(calc.CrossTrackMeters(t.Lat, t.Lon, fLat, fLon, n.Position.Lat, n.Position.Lon))/1852 <= finalFixOffNM && along(n.Position) > 0 {
			f = &c.req.Procedure[i]
		}
	}
	if f == nil {
		return "", false, nil
	}
	ident := f.Ident
	n := len(c.corners)
	align, join := c.corners[n-2], c.corners[n-1]
	ll := func(w types.SIMCONNECT_DATA_WAYPOINT) airport.LatLon {
		return airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}
	}
	fixNM, alignNM, joinNM := along(f.Position), along(ll(align)), along(ll(join))
	if fixNM < joinNM+0.5 {
		return "", true, fmt.Errorf("%w: %s is %.1f NM out, the final is joined %.0f NM out", ErrFixInsideJoin, ident, fixNM, joinNM)
	}
	if along(pos) < fixNM+0.5 {
		return "", true, fmt.Errorf("%w: %s (on the final, behind it)", ErrFixNotAhead, ident)
	}
	limit, what := FinalFixMaxTurnDeg, "an intermediate fix"
	if f.FAF {
		limit, what = FAFMaxTurnDeg, "the final approach fix"
	}
	if turn := math.Abs(headingDiff(calc.BearingDegrees(pos.Lat, pos.Lon, f.Position.Lat, f.Position.Lon), course)); turn > limit {
		return "", true, fmt.Errorf("%w: %s from here is a %.0f° turn onto the final, at most %.0f° at %s", ErrFinalTurn, ident, turn, limit, what)
	}
	var plain []types.SIMCONNECT_DATA_WAYPOINT
	switch {
	case fixNM > alignNM+0.5:
		alt := align.Altitude + (fixNM-alignNM)*ProcedureDescentFtPerNm
		plain = []types.SIMCONNECT_DATA_WAYPOINT{procedureWaypoint(f.Position, alt, align.KtsSpeed), align, join}
	case fixNM >= alignNM-0.5:
		plain = []types.SIMCONNECT_DATA_WAYPOINT{align, join}
	default:
		// Between the align and join points: on the final's descent there.
		k := (fixNM - joinNM) / math.Max(alignNM-joinNM, 1e-6)
		alt := join.Altitude + k*(align.Altitude-join.Altitude)
		plain = []types.SIMCONNECT_DATA_WAYPOINT{procedureWaypoint(f.Position, alt, align.KtsSpeed), join}
	}
	if err := c.reroute(pos, plain, make([]string, len(plain))); err != nil {
		return "", true, err
	}
	c.vectored = false // direct to a fix: its own navigation
	c.note("direct to "+ident+", on the final", nil)
	return ident, true, nil
}

// FixesAhead are the named fixes a direct by name (DirectToFix) takes now:
// those of its route ahead before the final, then the final's own ahead of
// it outside the join point (VECTOR.PRO ask #97: a fix left behind by a
// heading vector stayed listed in ControlView.airFixes and was refused).
// Nil when it is not flying its procedure (in a hold, in a circuit, not
// yet handed over): a host shows what it shows otherwise.
func (c *ArrivalController) FixesAhead() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.req.Circuit != nil || c.holding != nil || len(c.corners) < 2 || c.plan == nil {
		return nil
	}
	pos := c.last.Position
	if pos == (airport.LatLon{}) {
		return nil
	}
	out := []string{}
	final := len(c.corners) - 2
	k, before := c.beforeFinal(pos, c.cornerAhead())
	if !before {
		return out
	}
	for j := k; j < final; j++ {
		if n := c.cornerName(j); n != "" {
			out = append(out, n)
		}
	}
	// The final's fixes still ahead of it (directToFinalFix's).
	t := c.plan.End.LandingThreshold()
	fLat, fLon := calc.DisplaceByHeading(t.Lat, t.Lon, math.Mod(c.plan.End.Heading+180, 360), 30*1852)
	along := func(p airport.LatLon) float64 {
		return calc.AlongTrackMeters(t.Lat, t.Lon, fLat, fLon, p.Lat, p.Lon) / 1852
	}
	join := c.corners[len(c.corners)-1]
	joinNM, posNM := along(airport.LatLon{Lat: join.Latitude, Lon: join.Longitude}), along(pos)
	for _, n := range c.req.Procedure {
		if n.Ident == "" || n.Kind == "R" || slices.Contains(out, n.Ident) {
			continue
		}
		if math.Abs(calc.CrossTrackMeters(t.Lat, t.Lon, fLat, fLon, n.Position.Lat, n.Position.Lon))/1852 > finalFixOffNM {
			continue
		}
		if nm := along(n.Position); nm >= joinNM+0.5 && nm < posNM-0.5 {
			out = append(out, n.Ident)
		}
	}
	return out
}

// headingLegNM is how far a heading is flown with nothing further said: long
// enough to be vectored off it first, and then back on its route.
const headingLegNM = 30.0

// FlyHeading has an arrival on its procedure fly a true heading, off its route
// (#1414). Told nothing else, it resumes own navigation after headingLegNM,
// direct to its next named fix; DirectTo, JoinFinal or another heading replace
// it. ErrNotOnProcedure on the final or in a circuit, ErrHolding in the hold.
func (c *ArrivalController) FlyHeading(trueDeg float64) (Vector, error) {
	return c.FlyHeadingTurn(trueDeg, "")
}

// FlyHeadingTurn is FlyHeading turning the way it is told: turn TurnLeft or
// TurnRight ("turn left heading 270"), the long way round if that is the way
// (its points laid on a standard turn, turnArc); "" the shorter turn. The
// Vector returned says the turn it was told. ErrTurn for any other turn.
func (c *ArrivalController) FlyHeadingTurn(trueDeg float64, turn string) (Vector, error) {
	turn, err := ParseTurn(turn)
	if err != nil {
		return Vector{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.req.Circuit != nil || len(c.corners) < 2 {
		return Vector{}, ErrNotOnProcedure
	}
	if c.holding != nil {
		return Vector{}, ErrHolding
	}
	pos := c.last.Position
	final := len(c.corners) - 2
	k, before := c.beforeFinal(pos, c.cornerAhead())
	if pos == (airport.LatLon{}) || !before {
		return Vector{}, ErrNotOnProcedure
	}
	kts := c.last.GroundSpeed
	arc := turnArc(pos, c.last.Heading, trueDeg, turn, turnArcRadiusM(kts, MaxBankDeg(*c.aircraft())))
	from := pos
	if len(arc) > 0 {
		from = arc[len(arc)-1]
	}
	lat, lon := calc.DisplaceByHeading(from.Lat, from.Lon, trueDeg, headingLegNM*1852)
	v, err := c.flyToPointVia(pos, arc, airport.LatLon{Lat: lat, Lon: lon}, k, final)
	if err == nil && turn != "" {
		v.HeadingDeg, v.Turn = trueDeg, turn
	}
	return v, err
}

// flyToPoint flies p on a radar vector, then on from the corner after the one
// nearest p. c.mu held.
func (c *ArrivalController) flyToPoint(pos, p airport.LatLon, k, final int) (Vector, error) {
	return c.flyToPointVia(pos, nil, p, k, final)
}

// flyToPointVia is flyToPoint through the points of a turn first (turnArc,
// unnamed, at p's height and speed). c.mu held.
func (c *ArrivalController) flyToPointVia(pos airport.LatLon, arc []airport.LatLon, p airport.LatLon, k, final int) (Vector, error) {
	ll := func(i int) airport.LatLon {
		return airport.LatLon{Lat: c.corners[i].Latitude, Lon: c.corners[i].Longitude}
	}
	near, best := k, -1.0
	for j := k; j < final; j++ {
		if d := calc.HaversineNM(p.Lat, p.Lon, ll(j).Lat, ll(j).Lon); best < 0 || d < best {
			near, best = j, d
		}
	}
	next := min(near+1, final)
	w := c.corners[near]
	var plain []types.SIMCONNECT_DATA_WAYPOINT
	for _, a := range arc {
		plain = append(plain, procedureWaypoint(a, w.Altitude, w.KtsSpeed))
	}
	plain = append(append(plain, procedureWaypoint(p, w.Altitude, w.KtsSpeed)), c.corners[next:]...)
	names := append(make([]string, len(arc)+1), c.cornerNames[next:]...)
	if err := c.reroute(pos, plain, names); err != nil {
		return Vector{}, err
	}
	c.reachFirst = true // the point: flown to, not passed by geometry
	resume := ""
	for j := 1; j < len(names) && j < len(plain)-2; j++ {
		if names[j] != "" && !CircuitPointName(names[j]) {
			resume = names[j]
			break
		}
	}
	v := Vector{HeadingDeg: calc.BearingDegrees(pos.Lat, pos.Lon, p.Lat, p.Lon)}
	v.Turn = TurnTo(c.last.Heading, v.HeadingDeg)
	if resume != "" {
		c.vectors = []Vector{{At: p, Fix: resume}} // there: back on its own navigation
	}
	c.vectored = true
	c.note("vectored to a point", nil)
	return v, nil
}

// reroute flies plain (named by names) from pos, with nothing ahead
// climbing; earlier vectors are dropped. Not sent, nothing changes (#94:
// the state changed and the command reported success all the same).
// c.mu held.
func (c *ArrivalController) reroute(pos airport.LatLon, plain []types.SIMCONNECT_DATA_WAYPOINT, names []string) error {
	noClimb(plain, c.climbCap())
	out := roundedChain(pos, plain, MaxBankDeg(*c.aircraft()))
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+arrDefWaypoints, c.airWaypoints(out)); err != nil {
		c.note("direct", err)
		return err
	}
	c.proc.Waypoints, c.procNext = out, 0
	c.corners, c.cornerNames, c.cornerNext, c.cornerFrom = plain, names, 0, pos
	c.vectors, c.reachFirst = nil, false
	c.joinMinM, c.lastRunwayM = 0, 0
	return nil
}

// FinalInterceptDeg is the angle an arrival joining the final at a
// distance (JoinFinal) intercepts the centreline at.
const FinalInterceptDeg = 30.0

// finalInterceptLeadNM: the intercept starts this far outside the
// joining point.
const finalInterceptLeadNM = 3.0

// JoinFinal has an arrival on its procedure join the final where p,
// picked on the map, lies along it (#443): nm out from the threshold, on
// a FinalInterceptDeg intercept from its side, then the final as before.
// Nearer than the align point it goes straight to that. v is the heading
// it is given from where it is. ErrNotOnProcedure on the final or in a
// circuit, ErrHolding in the hold.
func (c *ArrivalController) JoinFinal(p airport.LatLon) (nm float64, v Vector, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.req.Circuit != nil || len(c.corners) < 2 {
		return 0, Vector{}, ErrNotOnProcedure
	}
	if c.holding != nil {
		return 0, Vector{}, ErrHolding
	}
	pos := c.last.Position
	if pos == (airport.LatLon{}) {
		return 0, Vector{}, ErrNotOnProcedure
	}
	n := len(c.corners)
	align, join := c.corners[n-2], c.corners[n-1]
	t := c.plan.End.LandingThreshold()
	out := math.Mod(c.plan.End.Heading+180, 360)
	fLat, fLon := calc.DisplaceByHeading(t.Lat, t.Lon, out, 30*1852)
	alignNM := calc.HaversineNM(t.Lat, t.Lon, align.Latitude, align.Longitude)
	nm = math.Max(alignNM, calc.AlongTrackMeters(t.Lat, t.Lon, fLat, fLon, p.Lat, p.Lon)/1852)
	plain := []types.SIMCONNECT_DATA_WAYPOINT{align, join}
	if nm > alignNM+0.5 {
		alt := align.Altitude + (nm-alignNM)*ProcedureDescentFtPerNm
		jLat, jLon := calc.DisplaceByHeading(t.Lat, t.Lon, out, nm*1852)
		at := airport.LatLon{Lat: jLat, Lon: jLon}
		plain = append([]types.SIMCONNECT_DATA_WAYPOINT{procedureWaypoint(at, alt, align.KtsSpeed)}, plain...)
		// From its side, a lead before: unless it is already inside it.
		if calc.AlongTrackMeters(t.Lat, t.Lon, fLat, fLon, pos.Lat, pos.Lon)/1852 > nm+finalInterceptLeadNM {
			side := 90.0
			if calc.CrossTrackMeters(t.Lat, t.Lon, fLat, fLon, pos.Lat, pos.Lon) < 0 {
				side = -90
			}
			qLat, qLon := calc.DisplaceByHeading(jLat, jLon, out, finalInterceptLeadNM*1852)
			qLat, qLon = calc.DisplaceByHeading(qLat, qLon, out+side, finalInterceptLeadNM*math.Tan(FinalInterceptDeg*math.Pi/180)*1852)
			plain = append([]types.SIMCONNECT_DATA_WAYPOINT{procedureWaypoint(airport.LatLon{Lat: qLat, Lon: qLon}, alt, align.KtsSpeed)}, plain...)
		}
	}
	if err := c.reroute(pos, plain, make([]string, len(plain))); err != nil {
		return 0, Vector{}, err
	}
	v = Vector{HeadingDeg: calc.BearingDegrees(pos.Lat, pos.Lon, plain[0].Latitude, plain[0].Longitude)}
	v.Turn = TurnTo(c.last.Heading, v.HeadingDeg)
	c.vectored = true
	c.note(fmt.Sprintf("joining the final at %.0f NM", nm), nil)
	return nm, v, nil
}

// AssignSpeed has an arrival on its procedure fly kts on the rest of its
// STAR (#443), no slower than its type's minimum there; 0 resumes the
// normal speed (ProcedureSpeedKts). The final is not touched; any
// vectors it was given stay. It returns the speed set.
func (c *ArrivalController) AssignSpeed(kts float64) (float64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.req.Circuit != nil || len(c.corners) < 2 {
		return 0, ErrNotOnProcedure
	}
	if c.holding != nil {
		return 0, ErrHolding
	}
	pos := c.last.Position
	final := len(c.corners) - 2
	k, before := c.beforeFinal(pos, c.cornerAhead())
	if pos == (airport.LatLon{}) || !before {
		return 0, ErrNotOnProcedure
	}
	minKts := MinProcedureSpeedKts
	if c.aircraft().Category == CategoryTurboprop {
		minKts = MinProcedureSpeedTurbopropKts
	}
	set := ProcedureSpeedKts
	if kts > 0 {
		set = math.Max(minKts, math.Min(kts, ProcedureSpeedKts))
	}
	plain := append([]types.SIMCONNECT_DATA_WAYPOINT(nil), c.corners[k:]...)
	for i := range plain[:final-k] {
		plain[i].KtsSpeed = set
	}
	if k == final {
		plain[0].KtsSpeed = set // only the final ahead: the speed on the way to it (#97)
	}
	vectors, vectored := c.vectors, c.vectored
	if err := c.reroute(pos, plain, append([]string(nil), c.cornerNames[k:]...)); err != nil {
		return 0, err
	}
	c.vectors, c.vectored = vectors, vectored
	c.procSpeed = 0
	if kts > 0 {
		c.procSpeed = set
	}
	c.note(fmt.Sprintf("speed %.0f kt", set), nil)
	return set, nil
}

// InterceptOnHeading has an arrival cleared for the approach with "turn
// heading … to intercept" fly that heading: from where it is, on hdg
// (true) to where it meets the final's extended centreline, then the final
// as before. What it is told is what it flies (the user: told 060, it
// follows 060). False, and nothing changed, when hdg does not meet the
// centreline ahead between the align point and 30 NM out, or the arrival
// is not on its procedure.
func (c *ArrivalController) InterceptOnHeading(hdg float64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.flyingProc || c.proc == nil || c.req.Circuit != nil || len(c.corners) < 2 || c.holding != nil {
		return false
	}
	pos := c.last.Position
	if pos == (airport.LatLon{}) {
		return false
	}
	n := len(c.corners)
	align, join := c.corners[n-2], c.corners[n-1]
	t := c.plan.End.LandingThreshold()
	out := math.Mod(c.plan.End.Heading+180, 360)
	at, ok := courseMeets(pos, hdg, t, out)
	if !ok {
		return false
	}
	nm := calc.HaversineNM(t.Lat, t.Lon, at.Lat, at.Lon)
	alignNM := calc.HaversineNM(t.Lat, t.Lon, align.Latitude, align.Longitude)
	if nm < alignNM-0.5 || nm > 30 {
		return false
	}
	plain := []types.SIMCONNECT_DATA_WAYPOINT{align, join}
	if nm > alignNM+0.5 {
		alt := math.Min(align.Altitude+(nm-alignNM)*ProcedureDescentFtPerNm, math.Max(c.altitudeNow(), align.Altitude))
		plain = append([]types.SIMCONNECT_DATA_WAYPOINT{procedureWaypoint(at, alt, align.KtsSpeed)}, plain...)
	}
	if err := c.reroute(pos, plain, make([]string, len(plain))); err != nil {
		return false
	}
	c.vectored = true
	c.note(fmt.Sprintf("intercepting on %03.0f°, the final at %.0f NM", hdg, nm), nil)
	return true
}

// courseMeets is where the line from p on hdg meets the line from t on
// course (both ahead), false when they do not meet ahead of both.
func courseMeets(p airport.LatLon, hdg float64, t airport.LatLon, course float64) (airport.LatLon, bool) {
	// Local flat frame at t, metres east and north.
	k := math.Cos(t.Lat * math.Pi / 180)
	px, py := (p.Lon-t.Lon)*111320*k, (p.Lat-t.Lat)*111320
	dx, dy := math.Sin(hdg*math.Pi/180), math.Cos(hdg*math.Pi/180)
	ex, ey := math.Sin(course*math.Pi/180), math.Cos(course*math.Pi/180)
	den := dx*ey - dy*ex
	if math.Abs(den) < 1e-6 {
		return airport.LatLon{}, false // parallel
	}
	// p + s·d = u·e
	s := (px*ey - py*ex) / -den
	u := (px*dy - py*dx) / -den
	if s <= 0 || u <= 0 {
		return airport.LatLon{}, false
	}
	return airport.LatLon{Lat: t.Lat + u*ey/111320, Lon: t.Lon + u*ex/(111320*k)}, true
}
