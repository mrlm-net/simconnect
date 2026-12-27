package vfr

import (
	"math"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
)

// Runway is a runway end as landed on: the landing threshold, the landing
// direction (degrees true), the length from the threshold to the far end
// and the width in metres, and the elevation in feet.
type Runway struct {
	Name        string  `json:"name"` // "24"
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	HeadingTrue float64 `json:"headingTrue"`
	LengthM     float64 `json:"lengthM"`
	WidthM      float64 `json:"widthM"`
	ElevFt      float64 `json:"elevFt"`
}

// RunwayOf is end of runway r (a pkg/airport layout's) as landed on: its
// LandingThreshold, the length left from there.
func RunwayOf(r airport.Runway, end airport.RunwayEnd) Runway {
	t := end.LandingThreshold()
	return Runway{Name: end.Name, Lat: t.Lat, Lon: t.Lon, HeadingTrue: end.Heading,
		LengthM: math.Max(0, r.Length-end.DisplacedM), WidthM: r.Width, ElevFt: convert.MetersToFeet(r.Altitude)}
}

// RunwayFor finds runway end name ("24", "RW06") in layout l.
func RunwayFor(l *airport.Layout, name string) (Runway, bool) {
	r, e, ok := l.RunwayEnd(name)
	if !ok {
		return Runway{}, false
	}
	return RunwayOf(r, e), true
}

// Along is the point along metres down the runway from the threshold
// (negative: before it, on the approach) and side metres right of the
// centreline (negative: left).
func (r Runway) Along(along, side float64) (lat, lon float64) {
	lat, lon = calc.DisplaceByHeading(r.Lat, r.Lon, r.HeadingTrue, along)
	return calc.DisplaceByHeading(lat, lon, r.HeadingTrue+90, side)
}

// Offsets is where (lat, lon) is from the runway: metres past the threshold
// along the centreline and metres right of it (flat, exact enough within a
// few kilometres).
func (r Runway) Offsets(lat, lon float64) (pastM, rightM float64) {
	x, z := convert.LatLonToOffset(r.Lat, r.Lon, lat, lon)
	h := r.HeadingTrue * math.Pi / 180
	return x*math.Sin(h) + z*math.Cos(h), x*math.Cos(h) - z*math.Sin(h)
}
