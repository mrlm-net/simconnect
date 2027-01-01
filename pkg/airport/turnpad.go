package airport

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// Turning pads: paved room at a runway end, beside or past the runway,
// for turning round on it, and the painted guide line round it. The
// simulator's facility data has neither; data repos give them per runway
// end on the raw runway record (RawRunway.PrimaryTurnPad,
// SecondaryTurnPad). A backtracking departure and an arrival rolling to
// the end then follow the guide line, or with only a pad turn as wide as
// it allows, instead of turning within the runway's width (pkg/traffic,
// backtrack.go and arrival_endturn.go). Without one nothing changes.

// Turn pad sides of the rectangle shorthand, as seen landing on the end
// (facing its Heading at its Threshold).
const (
	TurnPadLeft  = "left"
	TurnPadRight = "right"
	TurnPadBoth  = "both"
)

// ErrBadTurnPad: a turning pad Build leaves out (CheckTurnPads).
var ErrBadTurnPad = errors.New("airport: bad turning pad")

// TurnPad is a runway end's turning pad, each part optional:
//
//   - Polygon (JSON "pad"): the pad's paved outline, lat/lon, at least
//     three points; it may take in part of the runway and reach past its
//     end. The pavement a turn round may use is the runway and the pad.
//   - Guide (JSON "guide"): the painted guide line round the pad, lat/lon,
//     from where it leaves the centreline to where it is back on it (either
//     way round; GuideLine orders it), both ends within the runway's
//     width.
//   - A rectangle shorthand for the pad when no Polygon is given: beside
//     the runway on Side (TurnPadLeft, TurnPadRight or TurnPadBoth, as seen
//     landing on the end), from StartM to EndM in from the end's Threshold
//     (the pavement end) along its Heading, DepthM beyond the runway's edge
//     (meters); PadPolygon turns it into an outline.
type TurnPad struct {
	Polygon []LatLon `json:"pad,omitempty"`
	Guide   []LatLon `json:"guide,omitempty"`
	Side    string   `json:"side,omitempty"`
	StartM  float64  `json:"startM,omitempty"`
	EndM    float64  `json:"endM,omitempty"`
	DepthM  float64  `json:"depthM,omitempty"`
}

// Right and Left report whether the rectangle shorthand lies on that side
// of the runway as seen landing on its end.
func (p TurnPad) Right() bool { return p.Side == TurnPadRight || p.Side == TurnPadBoth }
func (p TurnPad) Left() bool  { return p.Side == TurnPadLeft || p.Side == TurnPadBoth }

// endXY is q in e's frame: meters in from its Threshold along its Heading,
// meters right of the centreline (a local flat projection).
func endXY(e RunwayEnd, q LatLon) (x, y float64) {
	const mPerDeg = 111319.49
	h := e.Heading * math.Pi / 180
	dn := (q.Lat - e.Threshold.Lat) * mPerDeg
	de := (q.Lon - e.Threshold.Lon) * mPerDeg * math.Cos(e.Threshold.Lat*math.Pi/180)
	return de*math.Sin(h) + dn*math.Cos(h), de*math.Cos(h) - dn*math.Sin(h)
}

// endPoint is the point x in from e's Threshold and y right of its
// centreline.
func endPoint(e RunwayEnd, x, y float64) LatLon {
	const mPerDeg = 111319.49
	h := e.Heading * math.Pi / 180
	dn := x*math.Cos(h) - y*math.Sin(h)
	de := x*math.Sin(h) + y*math.Cos(h)
	return LatLon{Lat: e.Threshold.Lat + dn/mPerDeg, Lon: e.Threshold.Lon + de/(mPerDeg*math.Cos(e.Threshold.Lat*math.Pi/180))}
}

// padOverlapM: the rectangle shorthand's outline reaches this far into
// the runway, so the two overlap.
const padOverlapM = 1.0

// PadPolygon is e's turning pad outline on a runway width wide: its
// Polygon, else its rectangle shorthand as one (on both sides two), nil
// when it has neither.
func (e RunwayEnd) PadPolygon(width float64) [][]LatLon {
	p := e.TurnPad
	switch {
	case p == nil:
		return nil
	case len(p.Polygon) >= 3:
		return [][]LatLon{p.Polygon}
	case p.Side == "":
		return nil
	}
	hw := width / 2
	rect := func(s float64) []LatLon {
		return []LatLon{
			endPoint(e, p.StartM, s*(hw-padOverlapM)), endPoint(e, p.EndM, s*(hw-padOverlapM)),
			endPoint(e, p.EndM, s*(hw+p.DepthM)), endPoint(e, p.StartM, s*(hw+p.DepthM)),
		}
	}
	var out [][]LatLon
	if p.Right() {
		out = append(out, rect(1))
	}
	if p.Left() {
		out = append(out, rect(-1))
	}
	return out
}

// GuideLine is e's turning pad guide line in the order it is followed
// toward the end: from the end of it farther in from the Threshold; nil
// none.
func (e RunwayEnd) GuideLine() []LatLon {
	if e.TurnPad == nil || len(e.TurnPad.Guide) < 2 {
		return nil
	}
	g := slices.Clone(e.TurnPad.Guide)
	x0, _ := endXY(e, g[0])
	x1, _ := endXY(e, g[len(g)-1])
	if x1 > x0 {
		slices.Reverse(g)
	}
	return g
}

// guideEndSlackM: how far past the runway's end a guide line's end may lie
// (m). A line measured to its end on the pavement end can land just beyond
// the layout's end: LOWI 08's, measured to about 4 m along, ends 0.5 m past.
const guideEndSlackM = 5.0

// check is why p cannot be taken at end e of a runway width wide and
// length long, "" when it can.
func (p TurnPad) check(e RunwayEnd, width, length float64) string {
	if len(p.Polygon) == 0 && len(p.Guide) == 0 && p.Side == "" {
		return "neither pad, guide nor side"
	}
	if len(p.Polygon) > 0 && len(p.Polygon) < 3 {
		return "pad with fewer than 3 points"
	}
	if len(p.Guide) == 1 {
		return "guide with 1 point"
	}
	if len(p.Guide) >= 2 {
		for _, q := range []LatLon{p.Guide[0], p.Guide[len(p.Guide)-1]} {
			if x, y := endXY(e, q); x < -guideEndSlackM || x > length+guideEndSlackM || math.Abs(y) > width/2 {
				return "guide not starting and ending on the runway"
			}
		}
	}
	if len(p.Polygon) == 0 && p.Side != "" {
		switch {
		case p.Side != TurnPadLeft && p.Side != TurnPadRight && p.Side != TurnPadBoth:
			return "side not left, right or both"
		case p.StartM < 0 || p.EndM <= p.StartM:
			return "startM negative or endM not past it"
		case p.EndM > length:
			return "endM past the runway's far end"
		case p.DepthM <= 0:
			return "depthM not positive"
		}
	}
	return ""
}

// turnPad is raw as end e's pad on a runway width wide and length long:
// nil when absent or refused (CheckTurnPads), with the refusal.
func turnPad(raw *TurnPad, e RunwayEnd, width, length float32) (*TurnPad, error) {
	if raw == nil {
		return nil, nil
	}
	if why := raw.check(e, float64(width), float64(length)); why != "" {
		return nil, fmt.Errorf("%w: runway %s: %s", ErrBadTurnPad, e.Name, why)
	}
	p := *raw
	p.Polygon, p.Guide = slices.Clone(raw.Polygon), slices.Clone(raw.Guide)
	return &p, nil
}

// CheckTurnPads reports each turning pad in raw's runways that Build leaves
// out (ErrBadTurnPad): none of pad, guide or side; a pad of fewer than 3
// points; a guide of 1 point or not starting and ending within the
// runway; a rectangle with a side other than left, right or both, a
// negative start, an end not past the start or past the runway's far end,
// or a depth not positive. For data repos to check what they fill; nil
// when every pad is taken.
func CheckTurnPads(raw RawAirport) []error {
	var errs []error
	for i, r := range raw.Runways {
		rw := buildRunway(i, r)
		if _, err := turnPad(r.PrimaryTurnPad, rw.Primary, r.Width, r.Length); err != nil {
			errs = append(errs, err)
		}
		if _, err := turnPad(r.SecondaryTurnPad, rw.Secondary, r.Width, r.Length); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}
