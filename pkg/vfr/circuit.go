package vfr

import (
	"math"

	"github.com/mrlm-net/simconnect/pkg/convert"
)

// Side is the side of the runway a circuit is flown on, as seen landing:
// a left circuit turns left all the way round.
type Side string

const (
	Left  Side = "left"
	Right Side = "right"
)

// Pattern is a circuit's shape. Zero values take the defaults below.
type Pattern struct {
	Side Side `json:"side"`
	// HeightFt: the circuit height above the runway.
	HeightFt float64 `json:"heightFt,omitempty"`
	// WidthNM: downwind's distance from the centreline.
	WidthNM float64 `json:"widthNM,omitempty"`
	// UpwindNM: how far past the runway's far end the crosswind turn is.
	UpwindNM float64 `json:"upwindNM,omitempty"`
	// FinalNM: the length of final, base turning onto it this far before
	// the threshold.
	FinalNM float64 `json:"finalNM,omitempty"`
}

// Circuit defaults. All are estimates of a common light-aircraft circuit,
// not values from a read source: airports publish their own.
const (
	DefaultCircuitHeightFt = 1000 // a common GA circuit height (estimate)
	DefaultCircuitWidthNM  = 1.0  // estimate
	DefaultUpwindNM        = 0.5  // estimate
	DefaultFinalNM         = 1.0  // estimate
	// GlidePathDeg is the approach path the final and base heights and
	// the final spawn assume.
	GlidePathDeg = 3.0
	// ThresholdCrossingFt: the height over the threshold on that path
	// (estimate).
	ThresholdCrossingFt = 50.0
)

func (p Pattern) withDefaults() Pattern {
	if p.Side != Right {
		p.Side = Left
	}
	if p.HeightFt <= 0 {
		p.HeightFt = DefaultCircuitHeightFt
	}
	if p.WidthNM <= 0 {
		p.WidthNM = DefaultCircuitWidthNM
	}
	if p.UpwindNM <= 0 {
		p.UpwindNM = DefaultUpwindNM
	}
	if p.FinalNM <= 0 {
		p.FinalNM = DefaultFinalNM
	}
	return p
}

// sign is +1 for a right circuit (the circuit right of the centreline),
// −1 for a left one.
func (p Pattern) sign() float64 {
	if p.Side == Right {
		return 1
	}
	return -1
}

// glideFt is the height on the glide path distNM before the threshold.
func glideFt(distNM float64) float64 {
	return ThresholdCrossingFt + convert.MetersToFeet(convert.NMToMeters(distNM))*math.Tan(GlidePathDeg*math.Pi/180)
}

// Circuit is CircuitPattern with side, height and width, the rest default.
func Circuit(rwy Runway, side Side, heightFt, widthNM float64) []Waypoint {
	return CircuitPattern(rwy, Pattern{Side: side, HeightFt: heightFt, WidthNM: widthNM})
}

// CircuitPattern is a circuit to rwy as waypoints, the turn points in the
// order flown from the take-off: "CROSSWIND" (on the extended centreline
// UpwindNM past the far end), "DOWNWIND" (the turn onto downwind, abeam
// it), "BASE" (the turn onto base, FinalNM before the threshold),
// "FINAL" (the turn onto final, on the extended centreline), and the
// threshold named as the runway. Crosswind and downwind are at circuit
// height; base, final and the threshold on the glide path along the path
// still to fly (GlidePathDeg, ThresholdCrossingFt), base no higher than
// the circuit. Altitudes are above sea level.
func CircuitPattern(rwy Runway, p Pattern) []Waypoint {
	p = p.withDefaults()
	s := p.sign()
	nm := convert.NMToMeters
	far := rwy.LengthM + nm(p.UpwindNM)
	before := -nm(p.FinalNM)
	wide := s * nm(p.WidthNM)
	circuit := rwy.ElevFt + p.HeightFt
	pt := func(name string, along, side, alt float64) Waypoint {
		lat, lon := rwy.Along(along, side)
		return Waypoint{Name: name, Lat: lat, Lon: lon, AltFt: math.Round(alt)}
	}
	return []Waypoint{
		pt("CROSSWIND", far, 0, circuit),
		pt("DOWNWIND", far, wide, circuit),
		pt("BASE", before, wide, rwy.ElevFt+math.Min(p.HeightFt, glideFt(p.FinalNM+p.WidthNM))),
		pt("FINAL", before, 0, rwy.ElevFt+glideFt(p.FinalNM)),
		pt(rwy.Name, 0, 0, rwy.ElevFt+ThresholdCrossingFt),
	}
}
