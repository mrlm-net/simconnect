package airport

import "math"

// fromRunway is how far p lies from runway r: from its centreline between
// the thresholds, the nearer threshold beyond its ends.
func (g *Graph) fromRunway(r Runway, p LatLon) float64 {
	along, off := g.runwayCoords(r, p)
	switch {
	case along < 0:
		return math.Hypot(along, off)
	case along > r.Length:
		return math.Hypot(along-r.Length, off)
	}
	return off
}

// NearerThanHolds reports whether p lies nearer a runway than every
// runway holding point of that runway (its hold-short nodes, ILS critical
// area holds left out; fromRunway): on the runway's side of its holding
// points whichever way it is reached. A runway without holding points has
// no such place.
func (g *Graph) NearerThanHolds(p LatLon) bool {
	g.holdsOnce.Do(g.fillNearestHolds)
	for _, r := range g.Layout.Runways {
		if band := g.nearestHold[r.Index]; band > 0 && g.fromRunway(r, p) < band {
			return true
		}
	}
	return false
}

// fillNearestHolds works out how far each runway's nearest runway holding
// point lies from it (NearerThanHolds).
func (g *Graph) fillNearestHolds() {
	g.nearestHold = make([]float64, len(g.Layout.Runways))
	for _, n := range g.Nodes {
		h := n.HoldShort
		if h == nil || h.ILS || h.Runway < 0 || h.Runway >= len(g.Layout.Runways) {
			continue
		}
		d := g.fromRunway(g.Layout.Runways[h.Runway], n.Position)
		if g.nearestHold[h.Runway] == 0 || d < g.nearestHold[h.Runway] {
			g.nearestHold[h.Runway] = d
		}
	}
}

// PastHold reports whether p lies past runway holding point n, toward the
// runway it protects: nearer that runway than n (fromRunway). False when n
// is no runway holding point (an ILS critical area hold neither).
func (g *Graph) PastHold(n NodeID, p LatLon) bool {
	if n < 0 || int(n) >= len(g.Nodes) {
		return false
	}
	h := g.Nodes[n].HoldShort
	if h == nil || h.ILS || h.Runway < 0 || h.Runway >= len(g.Layout.Runways) {
		return false
	}
	r := g.Layout.Runways[h.Runway]
	return g.fromRunway(r, p) < g.fromRunway(r, g.Nodes[n].Position)
}
