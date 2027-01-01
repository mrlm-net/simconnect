package traffic

import (
	"math"
	"sort"
	"strings"
)

// mainTrack is a model's main gear across and its nose gear's steering:
// HalfM the outermost main wheel's distance from the centreline (half the
// track, metres), SteerDeg the nose wheel's steering angle at most.
type mainTrack struct{ HalfM, SteerDeg float64 }

// mainTracks: by ICAO type designator (FSLTL base model), read from the
// FSLTL models' flight_model.cfg [CONTACT_POINTS] on 2027-01-01: HalfM the
// largest lateral offset of a wheel (class 1) contact point, SteerDeg the
// nose wheel point's steering angle (feet converted to metres, rounded to
// the centimetre).
var mainTracks = map[string]mainTrack{
	"A20N":  {3.86, 75},
	"A21N":  {3.85, 75},
	"A306":  {4.57, 75},
	"A306F": {4.57, 75},
	"A30B":  {4.61, 65},
	"A30BF": {4.61, 65},
	"A319":  {3.88, 75},
	"A320":  {3.85, 75},
	"A321":  {4.10, 75},
	"A321F": {3.84, 75},
	"A332":  {4.84, 75},
	"A333":  {5.52, 75},
	"A333F": {5.52, 75},
	"A343":  {5.59, 75},
	"A346":  {5.58, 75},
	"A359":  {4.80, 75},
	"A388":  {7.16, 75},
	"AT45":  {2.03, 70},
	"AT46":  {2.03, 70},
	"AT75":  {2.03, 75},
	"AT75F": {2.03, 75},
	"AT76":  {2.03, 75},
	"B733":  {3.06, 75},
	"B733F": {3.06, 75},
	"B734":  {2.61, 75},
	"B734F": {2.61, 75},
	"B737":  {2.87, 75},
	"B737F": {2.87, 75},
	"B738":  {2.86, 75},
	"B738F": {2.86, 75},
	"B739":  {2.86, 75},
	"B744":  {5.44, 75},
	"B744F": {5.41, 75},
	"B748":  {5.44, 75},
	"B748F": {5.44, 75},
	"B763":  {5.20, 75},
	"B763F": {5.20, 75},
	"B772":  {5.46, 75},
	"B77L":  {5.46, 75},
	"B77LF": {5.46, 75},
	"B77W":  {5.49, 75},
	"B788":  {4.78, 85},
	"B789":  {4.75, 75},
	"B78X":  {4.86, 75},
	"BCS1":  {3.00, 75},
	"BCS3":  {3.00, 75},
	"CRJ7":  {2.22, 75},
	"DH8C":  {4.04, 75},
	"DH8D":  {4.51, 75},
	"E170":  {2.40, 75},
	"E190":  {2.82, 75},
	"LJ25":  {1.28, 75},
	"P28A":  {1.49, 75},
	"SF34":  {3.02, 75},
	"SF34F": {3.02, 75},
	"SU95":  {2.82, 75},
}

// mainTrackKeys: mainTracks' keys, longest first (gearKeys).
var mainTrackKeys = func() []string {
	k := make([]string, 0, len(mainTracks))
	for t := range mainTracks {
		k = append(k, t)
	}
	sort.Slice(k, func(i, j int) bool { return len(k[i]) > len(k[j]) || len(k[i]) == len(k[j]) && k[i] < k[j] })
	return k
}()

// mainTrackFor is model's (a title or type) main gear track as gearFor
// finds its gear: by the type designator a title token starts with, else
// the type ProfileFor resolves.
func mainTrackFor(model string) (mainTrack, bool) {
	tokens := strings.FieldsFunc(strings.ToUpper(model), func(r rune) bool {
		return (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	})
	for _, t := range tokens {
		for _, k := range mainTrackKeys {
			if strings.HasPrefix(t, k) {
				return mainTracks[k], true
			}
		}
	}
	g, ok := mainTracks[ProfileFor(model).Type]
	return g, ok
}

// turnGear is what a turn round on a turning pad is planned with: the
// mover's wheelbase (nose to main gear, moverGear), the main gear's half
// track, the nose wheel's steering angle at most, and the wingspan.
type turnGear struct{ wheelbase, halfTrack, steerDeg, span float64 }

// turnGearFor is model's turnGear. A type mainTracks has no figures for
// takes the A320's half track scaled by its span and the A320's steering
// angle: an estimate.
func turnGearFor(model string) turnGear {
	prof := ProfileFor(model)
	wb := moverGear(prof.Motion, model).WheelbaseMeters
	span := prof.WingspanM
	if span <= 0 {
		span = DefaultMotionProfile().SpanMeters
	}
	t, ok := mainTrackFor(model)
	if !ok {
		a := mainTracks["A320"]
		t = mainTrack{HalfM: a.HalfM * span / DefaultMotionProfile().SpanMeters, SteerDeg: a.SteerDeg}
	}
	return turnGear{wheelbase: wb, halfTrack: t.HalfM, steerDeg: t.SteerDeg, span: span}
}

// wingOverEdgeM: how far past the runway's edge a wingtip may sweep in the
// teardrop (over the shoulder, every wheel on the runway), m. An estimate:
// no source read gives one.
const wingOverEdgeM = 2.5

// fitsTeardrop is whether g turns round in the teardrop of radius r on a
// runway width wide: its nose wheel steers r (minRadius), and its outer
// wingtip, half the span out from the main gear's circle (radius
// sqrt(r² - wheelbase²) about the turn's centre on the centreline), stays
// within wingOverEdgeM past the edge. At LOWI (43.54 m, r 16.8): a C172
// (tip 22.2 m out) and an E190 fit; an ATR 72 (27.1), A319, A320, DHC-8-400
// do not, and a B737-800 or CRJ-700 cannot steer it.
func (g turnGear) fitsTeardrop(r, width float64) bool {
	if g.minRadius() > r {
		return false
	}
	mains := math.Sqrt(math.Max(0, r*r-g.wheelbase*g.wheelbase))
	return mains+g.span/2 <= width/2+wingOverEdgeM
}

// minRadius is the nose gear's path radius at the steering angle at most:
// the wheelbase over its sine, backtrackMinRadius at least.
func (g turnGear) minRadius() float64 {
	s := math.Sin(math.Min(math.Max(g.steerDeg, 10), 89) * math.Pi / 180)
	return math.Max(backtrackMinRadius, g.wheelbase/s)
}
