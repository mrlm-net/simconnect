package traffic

import (
	"errors"
	"math"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// A turn direction given with a heading (Doc 4444 12.4.1.3: "turn left
// heading 270"). Told no direction, an aircraft takes the shorter turn
// (TurnTo); told one, it turns that way, the long way round if need be.
const (
	TurnLeft  = "left"
	TurnRight = "right"
)

// ErrTurn: a turn direction that is neither left nor right.
var ErrTurn = errors.New("traffic: turn: left or right")

// ParseTurn is a turn direction as a controller gives it: "left" or "right"
// (any case, "l" and "r" too), "" for none (the shorter turn); ErrTurn for
// anything else.
func ParseTurn(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return "", nil
	case "left", "l":
		return TurnLeft, nil
	case "right", "r":
		return TurnRight, nil
	}
	return "", ErrTurn
}

// turnArcStepDeg: the points of a turn the long way round lie this many
// degrees of heading apart, as an orbit's (Orbit): MSFS AI circles points
// set closer.
const turnArcStepDeg = 45.0

// turnArcNaturalDeg: a turn the aircraft takes the way it was told on its
// own (TurnTo) is left to it up to this much; past it, nearly a reversal,
// the way is set by points as the long way round is.
const turnArcNaturalDeg = 150.0

// turnArc is the way an aircraft at pos flying hdg (true) turns to the
// true heading to when told turn (TurnLeft, TurnRight): the points of a
// turn of radius r metres, every turnArcStepDeg, the last one where it
// flies to. Nil when the aircraft turns that way anyway (TurnTo, up to
// turnArcNaturalDeg) or turn is "": its next point alone turns it.
func turnArc(pos airport.LatLon, hdg, to float64, turn string, r float64) []airport.LatLon {
	if turn != TurnLeft && turn != TurnRight || r <= 0 {
		return nil
	}
	side := 1.0 // right
	if turn == TurnLeft {
		side = -1
	}
	sweep := math.Mod(side*(to-hdg)+720, 360) // degrees turned that way
	if sweep < turnArcStepDeg/2 || turn == TurnTo(hdg, to) && sweep <= turnArcNaturalDeg {
		return nil
	}
	centre := offsetHeading(pos, hdg+90*side, r)
	n := int(math.Ceil(sweep / turnArcStepDeg))
	out := make([]airport.LatLon, 0, n)
	for k := 1; k <= n; k++ {
		h := hdg + side*sweep*float64(k)/float64(n) // heading flown there
		out = append(out, offsetHeading(centre, h-90*side, r))
	}
	return out
}

// turnArcRadiusM is the radius turnArc lays a turn on at kts with at most
// maxBank of bank: a standard turn (StandardBankDeg); kts 0 as at 250 kt.
func turnArcRadiusM(kts, maxBank float64) float64 {
	if kts <= 0 {
		kts = 250
	}
	return turnRadiusMeters(kts, StandardBankDeg(kts, maxBank))
}

// TurnArcPoints is turnArc for a client of the package (an en route
// flight flown on waypoints): the points of the turn from hdg to to the
// way turn says, at kts as a jet turns (TurnBankDeg); nil when its next
// point alone turns it that way.
func TurnArcPoints(pos airport.LatLon, hdg, to float64, turn string, kts float64) []airport.LatLon {
	return turnArc(pos, hdg, to, turn, turnArcRadiusM(kts, TurnBankDeg))
}
