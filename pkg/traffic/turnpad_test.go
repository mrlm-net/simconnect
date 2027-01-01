package traffic

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// lowiPad is a LOWI runway end's turning pad as measured in the simulator
// (../airport/testdata/LOWI-turnpads.json): the pad outline and guide line
// a data repo would give, and the paved edge with the shoulder.
type lowiPad struct {
	airport.TurnPad
	Paved []airport.LatLon `json:"paved"`
}

// lowiPads reads the measured LOWI pads by end name; guide false leaves
// the guide lines out (the pad outline only).
func lowiPads(t *testing.T, guide bool) map[string]airport.TurnPad {
	t.Helper()
	b, err := os.ReadFile("../airport/testdata/LOWI-turnpads.json")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	out := map[string]airport.TurnPad{}
	for _, end := range []string{"08", "26"} {
		var p lowiPad
		if err := json.Unmarshal(raw[end], &p); err != nil {
			t.Fatal(err)
		}
		if !guide {
			p.Guide = nil
		}
		out[end] = p.TurnPad
	}
	return out
}

// withPads sets pads (by end name) on g's runway ends.
func withPads(g *airport.Graph, pads map[string]airport.TurnPad) {
	for i := range g.Layout.Runways {
		for _, e := range []*airport.RunwayEnd{&g.Layout.Runways[i].Primary, &g.Layout.Runways[i].Secondary} {
			if p, ok := pads[e.Name]; ok {
				e.TurnPad = &p
			}
		}
	}
}

// padModels: the types the pad turns are tested with.
var padModels = []string{"FSLTL A320 Air France SL", "FSLTL_A319_ACA", "FSLTL_AT76_ABR"}

// gearPoints are the nose wheel and the outer main wheels of model at
// pose, gear its mover profile (moverGear).
func gearPoints(pose GroundPose, gear MotionProfile, model string) []airport.LatLon {
	half := turnGearFor(model).halfTrack // the FSLTL track, else the estimate
	main := offsetHeading(pose.Position, pose.Heading, -gear.RefAheadMeters)
	return []airport.LatLon{
		NoseGear(pose.Position, pose.Heading, gear),
		offsetHeading(main, pose.Heading+90, half),
		offsetHeading(main, pose.Heading-90, half),
	}
}

// onPavement reports whether p lies on rwy or on one of its ends' pad
// outlines; off is its distance right of the centreline as landing on
// the primary end (at LOWI 08: south).
func onPavement(rwy airport.Runway, p airport.LatLon) (ok bool, off float64) {
	hw := rwy.Width / 2
	x := alongHeading(rwy.Primary.Threshold, rwy.Primary.Heading, p)
	off = alongHeading(rwy.Primary.Threshold, rwy.Primary.Heading+90, p)
	if x >= 0 && x <= rwy.Length && math.Abs(off) <= hw {
		return true, off
	}
	for _, e := range []airport.RunwayEnd{rwy.Primary, rwy.Secondary} {
		for _, poly := range e.PadPolygon(rwy.Width) {
			var loc []turnXY
			for _, q := range poly {
				loc = append(loc, turnXY{alongHeading(e.Threshold, e.Heading, q), alongHeading(e.Threshold, e.Heading+90, q)})
			}
			if inPolygon(loc, turnXY{alongHeading(e.Threshold, e.Heading, p), alongHeading(e.Threshold, e.Heading+90, p)}) {
				return true, off
			}
		}
	}
	return false, off
}

// turnWatch checks a turn round frame by frame: every gear point on the
// pavement while the nose is within turnWatchM of the end (thr facing
// hdg; before, on the way from the holding point, it is on the
// taxiway), no jump in position, heading or speed between frames, and
// how far out it went each side.
type turnWatch struct {
	t       *testing.T
	rwy     airport.Runway
	thr     airport.LatLon
	hdg     float64
	gear    MotionProfile
	model   string
	last    GroundPose
	started bool
	bad     int
	// south and north: the farthest a wheel went right and left of the
	// centreline as landing on the primary end (LOWI: south, north).
	south, north float64
	// worstAccel: the largest speed change a frame seen, m/s².
	worstAccel float64
	// path: the path laid, for the sharp turn checks; track the frames
	// near the end (sharpFrame), clock their time.
	path  *GroundPath
	track []trackFrame
	clock float64
	// guide: the end's guide line the nose is to follow (nil none);
	// offGuide the farthest the nose got from it while off the
	// centreline.
	guide    []airport.LatLon
	offGuide float64
}

// guideFollowM: the nose keeps this near the guide line while off the
// centreline (the path's rounded corners cut its bends a little).
const guideFollowM = 2.0

// fromLine is how far q lies from the polyline g, meters.
func fromLine(g []airport.LatLon, q airport.LatLon) float64 {
	best := math.Inf(1)
	for i := 1; i < len(g); i++ {
		a, b := g[i-1], g[i]
		ab := localDist(a, b)
		h := calcBearing(a, b)
		s := math.Max(0, math.Min(ab, alongHeading(a, h, q)))
		best = math.Min(best, localDist(offsetHeading(a, h, s), q))
	}
	return best
}

// calcBearing is the heading from a to b on the local flat projection.
func calcBearing(a, b airport.LatLon) float64 {
	dn := (b.Lat - a.Lat) * metersPerDegree
	de := (b.Lon - a.Lon) * metersPerDegree * math.Cos(a.Lat*math.Pi/180)
	return math.Atan2(de, dn) * 180 / math.Pi
}

const (
	turnWatchM   = 200.0
	speedJumpMS2 = 4.0
)

func (w *turnWatch) frame(p GroundPose, dt float64) {
	w.t.Helper()
	nose := NoseGear(p.Position, p.Heading, w.gear)
	if len(w.guide) >= 2 && math.Abs(alongHeading(w.thr, w.hdg+90, nose)) > 3 && alongHeading(w.thr, w.hdg, nose) <= turnWatchM {
		w.offGuide = math.Max(w.offGuide, fromLine(w.guide, nose))
	}
	if alongHeading(w.thr, w.hdg, nose) <= turnWatchM {
		for _, q := range gearPoints(p, w.gear, w.model) {
			ok, off := onPavement(w.rwy, q)
			w.south, w.north = math.Max(w.south, off), math.Max(w.north, -off)
			if !ok && w.bad < 3 {
				w.bad++
				w.t.Errorf("%s: gear off the pavement at %.1f m from the centreline (heading %.0f)", w.model, off, p.Heading)
			}
		}
	}
	if w.started {
		d := localDist(w.last.Position, p.Position)
		turn := math.Abs(headingDiff(w.last.Heading, p.Heading))
		step := time.Duration(dt * float64(time.Second))
		if JumpTraced(math.Max(w.last.GroundSpeedKts, p.GroundSpeedKts), step, step, d, turn) && w.bad < 3 {
			w.bad++
			w.t.Errorf("%s: jump %.2f m, %.2f° in a frame at %.1f kt", w.model, d, turn, p.GroundSpeedKts)
		}
		// A jump in speed: past the hard braking a mover may use with no
		// dead stop (TestGroundMoverBrakesSmoothlyForTraffic); the callers
		// hold the worst against the same run without a pad. Not the last
		// creep to rest (0.1 kt to 0 in a frame, with or without a pad).
		a := math.Abs(p.GroundSpeedKts-w.last.GroundSpeedKts) * knot / dt
		if math.Min(p.GroundSpeedKts, w.last.GroundSpeedKts) < 0.5 {
			a = 0
		}
		w.worstAccel = math.Max(w.worstAccel, a)
		if a > speedJumpMS2 && w.bad < 3 {
			w.bad++
			w.t.Errorf("%s: speed %.2f → %.2f kt in a frame (%.2f m/s², %.2f at most)", w.model, w.last.GroundSpeedKts, p.GroundSpeedKts, a, speedJumpMS2)
		}
	}
	if w.started && w.path != nil && alongHeading(w.thr, w.hdg, nose) <= turnWatchM {
		w.sharpFrame(p, dt)
	}
	w.last, w.started = p, true
}

// sharpFrame records a frame near the end: its pose, time and whether the
// path laid turns there as sharply as a SharpTurnAngleDeg taxi turn
// (SharpTurnAngleDeg within MaxWaypointSpacingMeters, centred at the
// nose).
func (w *turnWatch) sharpFrame(p GroundPose, dt float64) {
	s, half := p.Distance, MaxWaypointSpacingMeters/2
	h1, ok1 := w.path.headingAt(s-half, 0)
	h2, ok2 := w.path.headingAt(s+half, 0)
	sharp := ok1 && ok2 && math.Abs(headingDiff(h1, h2)) >= SharpTurnAngleDeg
	w.clock += dt
	w.track = append(w.track, trackFrame{pose: p, at: w.clock, sharp: sharp})
}

// trackFrame is a frame sharpFrame recorded.
type trackFrame struct {
	pose  GroundPose
	at    float64 // seconds
	sharp bool
}

// trackRadiusM: the turn rate and radius at a frame are those over the
// track this far before and after it (the circle through the three
// positions; the heading change over the time between the outer two).
const trackRadiusM = 10.0

// circumRadius is the radius of the circle through a, b and c (m); 0 on a
// straight line.
func circumRadius(a, b, c airport.LatLon) float64 {
	ab, bc, ca := localDist(a, b), localDist(b, c), localDist(c, a)
	s := (ab + bc + ca) / 2 // Heron: the triangle's area from its sides
	area := math.Sqrt(math.Max(0, s*(s-ab)*(s-bc)*(s-ca)))
	if area < 1e-6 {
		return 0
	}
	return ab * bc * ca / (4 * area)
}

// checkSharp: a turn round on a pad has a part as sharp as a sharp taxi
// turn, taken at SharpTurnSpeedKts at most, and there turning no faster
// than SharpTurnSpeedKts on its tightest radius there gives: the
// aircraft's track's (its reference point's, whose speed is
// GroundSpeedKts), the turn rate over the same stretch. Each frame's own
// turn rate is logged too. Speed jumps: frame.
func (w *turnWatch) checkSharp() {
	w.t.Helper()
	cum := make([]float64, len(w.track))
	for i := 1; i < len(w.track); i++ {
		cum[i] = cum[i-1] + localDist(w.track[i-1].pose.Position, w.track[i].pose.Position)
	}
	n, fastest, maxRate, frameRate, minR := 0, 0.0, 0.0, 0.0, math.Inf(1)
	j, k := 0, 0
	for i, f := range w.track {
		if !f.sharp {
			continue
		}
		n++
		fastest = math.Max(fastest, f.pose.GroundSpeedKts)
		if i > 0 {
			frameRate = math.Max(frameRate, math.Abs(headingDiff(w.track[i-1].pose.Heading, f.pose.Heading))/(f.at-w.track[i-1].at))
		}
		for j+1 < i && cum[i]-cum[j+1] >= trackRadiusM {
			j++
		}
		for k < len(w.track)-1 && (k <= i || cum[k]-cum[i] < trackRadiusM) {
			k++
		}
		if cum[i]-cum[j] < trackRadiusM || cum[k]-cum[i] < trackRadiusM {
			continue
		}
		a, b := w.track[j], w.track[k]
		maxRate = math.Max(maxRate, math.Abs(headingDiff(a.pose.Heading, b.pose.Heading))/(b.at-a.at))
		if r := circumRadius(a.pose.Position, f.pose.Position, b.pose.Position); r > 0 {
			minR = math.Min(minR, r)
		}
	}
	limit := SharpTurnSpeedKts * knot / minR * 180 / math.Pi
	w.t.Logf("sharp part %d frames: %.2f kt at most, turning %.1f°/s at most (a frame's %.1f), %.1f at %.0f kt on its tightest radius %.1f m",
		n, fastest, maxRate, frameRate, limit, SharpTurnSpeedKts, minR)
	switch {
	case n == 0:
		w.t.Errorf("no part as sharp as a sharp taxi turn: nothing checked")
	case fastest > SharpTurnSpeedKts+0.01:
		w.t.Errorf("%.2f kt in the sharp part, %.0f at most", fastest, SharpTurnSpeedKts)
	case maxRate > limit:
		w.t.Errorf("turning %.1f°/s in the sharp part, %.1f at most (%.0f kt on %.1f m)", maxRate, limit, SharpTurnSpeedKts, minR)
	}
}

// checkSides: at LOWI the pads are south; a turn on one goes past the
// runway's south edge and never past its north edge by more than the
// measurement error (1.5 m).
func (w *turnWatch) checkSides(hw float64) {
	w.t.Helper()
	if w.south <= hw {
		w.t.Errorf("south %.1f m at most: not onto the pad past the half width %.1f", w.south, hw)
	}
	if w.north > hw+1.5 {
		w.t.Errorf("north %.1f m: past the runway's north edge (%.1f)", w.north, hw)
	}
	if len(w.guide) >= 2 {
		w.t.Logf("nose at most %.2f m off the guide line", w.offGuide)
	}
	if len(w.guide) >= 2 && w.offGuide > guideFollowM {
		w.t.Errorf("nose %.1f m off the guide line, %.0f at most", w.offGuide, guideFollowM)
	}
}

// backtrackRun is one LOWI departure backtracking to endName: its line-up
// told at the holding point, flown, the nose's final distance in from the
// threshold and off the centreline, its heading, and the turn's watch.
type backtrackRun struct {
	told, flown          time.Duration
	along, off, hdgError float64
	watch                *turnWatch
	path                 []airport.LatLon // the line-up path laid
}

func runBacktrack(t *testing.T, endName, model string, pads map[string]airport.TurnPad) backtrackRun {
	t.Helper()
	g := lowiGraph(t)
	withPads(g, pads)
	ec := &eventClient{}
	inj := NewInjector(ec)
	ctl := NewTaxiController(NewFleet(ec), TaxiWithInjector(inj))
	stand, err := g.Layout.ParkingIndex("14")
	if err != nil {
		t.Fatal(err)
	}
	if err := ctl.Start(TaxiRequest{Graph: g, Parking: stand, Runway: endName, Model: model, Tail: "TVS1", HoldForRunway: true}); err != nil {
		t.Fatal(err)
	}
	if !ctl.Backtracks() {
		t.Fatalf("%s at LOWI not backtracked", endName)
	}
	now := time.Now()
	ctl.now = func() time.Time { return now }
	ctl.Handle(assignedMsg(DefaultTaxiRequestBase+reqOffSpawn, 77))
	inj.Handle(groundMsg(DefaultInjectRequestBase+1, 77, 1900, 12))
	mon := DefaultTaxiRequestBase + reqOffMonitor
	pos := g.Layout.Parking[stand].Position
	const dt = 1.0 / 60
	frame := func() { now = now.Add(time.Second / 60); ctl.Handle(positionMsg(mon, 77, pos, 0, 0, true)) }
	for i := 0; i < 60*60*30 && ctl.State() != TaxiHoldingShort; i++ {
		frame()
	}
	if ctl.State() != TaxiHoldingShort {
		t.Fatalf("state %v, not at the holding point", ctl.State())
	}
	var run backtrackRun
	run.told = ctl.LineUpLeft()
	start := now
	ctl.ClearToLineUp()
	gear := moverGear(ctl.profile(), model)
	w := &turnWatch{t: t, rwy: ctl.runway, thr: ctl.end.Threshold, hdg: ctl.end.Heading, gear: gear, model: model, guide: ctl.end.GuideLine()}
	for i := 0; i < 60*600 && ctl.State() != TaxiLinedUp; i++ {
		frame()
		if ctl.mover != nil {
			w.path = ctl.mover.Path()
			w.frame(ctl.mover.Pose(), dt)
		}
	}
	if ctl.State() != TaxiLinedUp {
		t.Fatalf("state %v, not lined up", ctl.State())
	}
	run.flown = now.Sub(start)
	_, end, _ := g.Layout.RunwayEnd(endName)
	last := ctl.mover.Pose()
	nose := NoseGear(last.Position, last.Heading, gear)
	run.along = alongHeading(end.Threshold, end.Heading, nose)
	run.off = alongHeading(end.Threshold, end.Heading+90, nose)
	run.hdgError = math.Abs(headingDiff(end.Heading, last.Heading))
	run.watch = w
	run.path = ctl.mover.Path().pts
	return run
}

// backtrackOnPad checks a backtrack with pads against the same without:
// onto the pad (south) and never north, lined up on the centreline no
// further in and about as straight, speed changes no worse, the line-up
// told at the holding point within a quarter of the one flown
// (TestBacktrackLineUpLeft).
func backtrackOnPad(t *testing.T, endName, model string, pads map[string]airport.TurnPad) {
	pad := runBacktrack(t, endName, model, pads)
	plain := runBacktrack(t, endName, model, nil)
	hw := lowiGraph(t).Layout.Runways[0].Width / 2
	t.Logf("pad: south %.1f north %.1f m (half width %.1f), lined up %.1f m in, %.2f m off, %.1f° off, told %v flown %v; without: %.1f/%.1f m, lined up %.1f m in, %.1f° off, told %v flown %v",
		pad.watch.south, pad.watch.north, hw, pad.along, pad.off, pad.hdgError, pad.told.Round(time.Second), pad.flown.Round(time.Second),
		plain.watch.south, plain.watch.north, plain.along, plain.hdgError, plain.told.Round(time.Second), plain.flown.Round(time.Second))
	pad.watch.checkSides(hw)
	pad.watch.checkSharp()
	if math.Max(plain.watch.south, plain.watch.north) > hw {
		t.Errorf("without a pad out %.1f/%.1f m: past the half width %.1f", plain.watch.south, plain.watch.north, hw)
	}
	// Lined up where the state machine says so, the main gear still
	// easing in: the heading within 1.5° of the run without a pad (3.5–4.9°
	// off in those, offline; the harness's runs differ a little each time).
	if math.Abs(pad.off) > 0.5 || pad.hdgError > plain.hdgError+1.5 {
		t.Errorf("lined up %.2f m off the centreline, heading %.1f° off (without a pad %.1f°)", pad.off, pad.hdgError, plain.hdgError)
	}
	if pad.watch.worstAccel > plain.watch.worstAccel+0.1 {
		t.Errorf("speed changed by up to %.2f m/s² in a frame, without a pad %.2f", pad.watch.worstAccel, plain.watch.worstAccel)
	}
	if pad.along > plain.along+1 {
		t.Errorf("lined up %.1f m in, without the pad %.1f", pad.along, plain.along)
	}
	if d := math.Abs(pad.told.Seconds() - pad.flown.Seconds()); d > pad.flown.Seconds()/4 {
		t.Errorf("told %v, flown %v", pad.told.Round(time.Second), pad.flown.Round(time.Second))
	}
}

// TestBacktrackFollowsTheGuide: at LOWI (pads and guide lines measured in
// the simulator, south of the runway at both ends) an A320, an A319 and an
// ATR 72 backtracking to either end follow the guide line round the pad:
// every wheel on the runway or pad, never north of the runway, no jump
// between frames, lined up on the centreline. Before, the pad was not
// known: the live LOWI turns stayed within ±13 m of the centreline of a
// 43.5 m runway (AUA907, 2027-01-01).
func TestBacktrackFollowsTheGuide(t *testing.T) {
	pads := lowiPads(t, true)
	for _, model := range padModels {
		for _, endName := range []string{"08", "26"} {
			t.Run(model+"/"+endName, func(t *testing.T) { backtrackOnPad(t, endName, model, pads) })
		}
	}
}

// TestBacktrackTurnsOnThePad: with only LOWI's pad outlines (no guide
// lines) the backtrack turns round on the pad as wide as it allows, as
// TestBacktrackFollowsTheGuide checks it.
func TestBacktrackTurnsOnThePad(t *testing.T) {
	pads := lowiPads(t, false)
	for _, model := range padModels {
		for _, endName := range []string{"08", "26"} {
			t.Run(model+"/"+endName, func(t *testing.T) { backtrackOnPad(t, endName, model, pads) })
		}
	}
}

// TestBacktrackUnusablePadAsWithout: a pad the turn cannot use (too
// shallow to reach past the edge, or off along the runway) leaves the
// backtrack exactly as without one: the line-up told and the path laid
// from the runway entry on. (The harness's frames are not the same run to
// run, so the path, not the poses.)
func TestBacktrackUnusablePadAsWithout(t *testing.T) {
	useless := map[string]airport.TurnPad{
		"08": {Side: airport.TurnPadRight, StartM: 0, EndM: 70, DepthM: 0.5},
		"26": {Side: airport.TurnPadBoth, StartM: 400, EndM: 420, DepthM: 30},
	}
	for _, endName := range []string{"08", "26"} {
		t.Run(endName, func(t *testing.T) {
			a := runBacktrack(t, endName, padModels[0], useless)
			b := runBacktrack(t, endName, padModels[0], nil)
			if a.told != b.told {
				t.Errorf("told %v, without %v", a.told, b.told)
			}
			const tail = 30 // the entry, the backtrack and the turn round
			if len(a.path) != len(b.path) || len(a.path) < tail {
				t.Fatalf("%d path points, without %d", len(a.path), len(b.path))
			}
			for i := len(a.path) - tail; i < len(a.path); i++ {
				if a.path[i] != b.path[i] {
					t.Fatalf("path point %d: %v, without %v", i, a.path[i], b.path[i])
				}
			}
		})
	}
}

// endTurnOnPad runs an arrival at LOWI landing on landName and rolling to
// the end (EndTurn) at 30 kt, 400 m out, with pads: it turns round on the
// far end's pad, every wheel on the runway or pad, never north, no jump
// between frames, back on the centreline heading the other way;
// EndTurnMeters counts the way round as laid.
func endTurnOnPad(t *testing.T, landName, model string, pads map[string]airport.TurnPad, guide bool) {
	g := lowiGraph(t)
	withPads(g, pads)
	rwy, land, _ := g.Layout.RunwayEnd(landName)
	far := oppositeEnd(rwy, land)
	ap := ProfileFor(model)
	ro := withDefaults(ap.Rollout, DefaultRolloutProfile())
	c := &ArrivalController{}
	c.req.Graph, c.req.Model = g, model
	c.plan = &ArrivalPlan{Runway: rwy, End: land, EndTurn: true}
	nose := offsetHeading(far.Threshold, far.Heading, 400)
	turn := c.endTurn(30, nose)
	if len(turn) < 4 {
		t.Fatal("no turn round: nothing checked")
	}
	sh := endTurnShapeFor(rwy, land, model)
	if !sh.pad || sh.guide != guide {
		t.Fatalf("the turn on the pad %v, by the guide %v", sh.pad, sh.guide)
	}
	// EndTurnMeters as laid: from an exit 300 m from the far end to the
	// turn, round it and back.
	laid := 2*(300-sh.leave) + pathLen(turn[:sh.turnEnd+1]) + (sh.leave - sh.join)
	if got := sh.meters(300); math.Abs(got-laid) > 0.5 {
		t.Errorf("EndTurnMeters %.1f, laid %.1f", got, laid)
	}
	pts := append([]airport.LatLon{nose}, turn...)
	from, to := pathLen(pts[:2]), pathLen(pts)
	pts = append(pts, offsetHeading(far.Threshold, far.Heading, 400))
	prof := ap.Motion
	fast := prof
	fast.CruiseKts = 60
	path, err := newGroundPath(pts, fast, firmZone{meters: math.Inf(1), decel: ro.BrakeDecel, lateral: ro.ExitLateralAccel})
	if err != nil {
		t.Fatal(err)
	}
	endTurnSpeeds(path, sh, from, to, 30*ktsToMS, ro.BrakeDecel, withDefaults(prof, DefaultMotionProfile()).Decel)
	path.LimitRange(to, path.Length(), BacktrackKts, ro.BrakeDecel)
	gear := moverGear(prof, model)
	gear.Decel, gear.Jerk = ro.BrakeDecel, RolloutJerk
	// Checked backOnM past the turn's end, backtracking along the
	// centreline (the main gear eases in behind the nose).
	const dt, backOnM = 1.0 / 60, 40.0
	m := NewGroundMoverFrom(path, gear, land.Heading, 30)
	w := &turnWatch{t: t, rwy: rwy, thr: far.Threshold, hdg: far.Heading, gear: gear, model: model, guide: far.GuideLine(), path: path}
	var p GroundPose
	for range int(600 / dt) {
		p = m.Step(dt)
		w.frame(p, dt)
		if p.Distance >= to+backOnM || p.Arrived {
			break
		}
	}
	hw := rwy.Width / 2
	nose = NoseGear(p.Position, p.Heading, gear)
	off := alongHeading(far.Threshold, far.Heading+90, nose)
	t.Logf("south %.1f north %.1f m (half width %.1f), radius %.1f, %.0f m past the turn %.1f m in, %.2f m off, heading %.1f° off, worst %.2f m/s²",
		w.south, w.north, hw, sh.r, backOnM, alongHeading(far.Threshold, far.Heading, nose), off, headingDiff(far.Heading, p.Heading), w.worstAccel)
	w.checkSides(hw)
	w.checkSharp()
	if math.Abs(off) > 0.5 || math.Abs(headingDiff(far.Heading, p.Heading)) > 1 {
		t.Errorf("after the turn %.2f m off the centreline, heading %.1f (runway %.1f)", off, p.Heading, far.Heading)
	}
}

// TestEndTurnFollowsTheGuide: an arrival at LOWI rolling to the end
// follows the far end's guide line round its pad: an A320, an A319 and an
// ATR 72, both directions (endTurnOnPad).
func TestEndTurnFollowsTheGuide(t *testing.T) {
	pads := lowiPads(t, true)
	for _, model := range padModels {
		for _, landName := range []string{"08", "26"} {
			t.Run(model+"/"+landName, func(t *testing.T) { endTurnOnPad(t, landName, model, pads, true) })
		}
	}
}

// TestEndTurnOnThePad: with only LOWI's pad outlines the arrival rolling
// to the end turns round on the far end's pad as wide as it allows.
func TestEndTurnOnThePad(t *testing.T) {
	pads := lowiPads(t, false)
	for _, model := range padModels {
		for _, landName := range []string{"08", "26"} {
			t.Run(model+"/"+landName, func(t *testing.T) { endTurnOnPad(t, landName, model, pads, false) })
		}
	}
}

// TestSmallTypeKeepsTheTeardrop: a C172 turns round in LOWI's width, so at
// 08 and 26, guide line and pad or not, it backtracks and rolls to the end
// exactly as without them: the same turn round, the same path, the same
// time told.
func TestSmallTypeKeepsTheTeardrop(t *testing.T) {
	const model = "Asobo PassiveAircraft C172"
	pads := lowiPads(t, true)
	for _, endName := range []string{"08", "26"} {
		t.Run(endName, func(t *testing.T) {
			g := lowiGraph(t)
			withPads(g, pads)
			rwy, land, _ := g.Layout.RunwayEnd(endName)
			plain := lowiGraph(t)
			prwy, pland, _ := plain.Layout.RunwayEnd(endName)
			a, b := endTurnShapeFor(rwy, land, model), endTurnShapeFor(prwy, pland, model)
			if a.pad || a.guide || !reflect.DeepEqual(a, b) {
				t.Fatalf("turn round with the pad %+v, without %+v", a, b)
			}

			ra := runBacktrack(t, endName, model, pads)
			rb := runBacktrack(t, endName, model, nil)
			if ra.told != rb.told {
				t.Errorf("told %v, without %v", ra.told, rb.told)
			}
			const tail = 30 // the entry, the backtrack and the turn round
			if len(ra.path) != len(rb.path) || len(ra.path) < tail {
				t.Fatalf("%d path points, without %d", len(ra.path), len(rb.path))
			}
			for i := len(ra.path) - tail; i < len(ra.path); i++ {
				if ra.path[i] != rb.path[i] {
					t.Fatalf("path point %d: %v, without %v", i, ra.path[i], rb.path[i])
				}
			}
		})
	}
}

// TestTeardropFitByType: which types turn round in LOWI's 43.54 m width
// (turnGear.fitsTeardrop) and which need the pad.
func TestTeardropFitByType(t *testing.T) {
	r, _ := endTurnRadius(airport.Runway{Width: 43.54})
	for model, fits := range map[string]bool{
		"Asobo PassiveAircraft C172": true,
		"FSLTL_E190_KLM":             true,
		"FSLTL_AT76_ABR":             false,
		"FSLTL_A319_ACA":             false,
		"FSLTL A320 Air France SL":   false,
		"FSLTL_B738_RYR":             false,
	} {
		if got := turnGearFor(model).fitsTeardrop(r, 43.54); got != fits {
			t.Errorf("%s: fits the teardrop %v, want %v", model, got, fits)
		}
	}
}

// TestNoPadTurnAsBefore: without a pad (and with one the turn does not
// fit) the turn round is the teardrop as it was laid before pads, point
// for point, with the same runway meters and line-up pieces.
func TestNoPadTurnAsBefore(t *testing.T) {
	g := lowiGraph(t)
	for _, width := range []float64{18, 30, 43.54, 60} {
		for _, endName := range []string{"08", "26"} {
			rwy, end, _ := g.Layout.RunwayEnd(endName)
			rwy.Width = width
			r, a0 := endTurnRadius(rwy)
			// As laid before pads (backtrack.go, arrival_endturn.go).
			thr, hdg := end.Threshold, end.Heading
			at := func(x, y float64) airport.LatLon { return offsetHeading(offsetHeading(thr, hdg, x), hdg+90, y) }
			want := []airport.LatLon{at(a0+2*r, 0)}
			for deg := 90.0; deg <= 270; deg += 15 {
				phi := deg * math.Pi / 180
				want = append(want, at(a0+r*math.Cos(phi), r*math.Sin(phi)))
			}
			want = append(want, at(a0+2.5*r, 0), at(a0+2.5*r+15, 0))
			for _, pad := range []*airport.TurnPad{nil, {Side: airport.TurnPadRight, StartM: 0, EndM: 70, DepthM: 0.5}} {
				end.TurnPad = pad
				sh := endTurnAt(rwy, end, padModels[0], r, a0)
				got := sh.latLons(thr, hdg, 0)
				if len(got) != len(want) {
					t.Fatalf("width %.0f %s: %d points, before %d", width, endName, len(got), len(want))
				}
				for i := range got {
					if got[i] != want[i] {
						t.Fatalf("width %.0f %s: point %d %v, before %v", width, endName, i, got[i], want[i])
					}
				}
				if sh.meters(300) != 2*math.Max(0, 300-(a0+2*r))+(math.Pi+0.5)*r {
					t.Errorf("width %.0f %s: runway meters %.3f", width, endName, sh.meters(300))
				}
				if sh.near != a0+3*r || sh.join != a0+2.5*r || sh.backTo != a0 || sh.backExtra != 0 || sh.turnM != math.Pi*r || sh.alignM != 2.5*r+15 || sh.turnEnd != len(want)-3 || sh.align != len(want)-1 || sh.arcFrom != 1 || sh.pad {
					t.Errorf("width %.0f %s: pieces %+v", width, endName, sh)
				}
			}
		}
	}
}
