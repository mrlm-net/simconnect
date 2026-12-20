package airport

import (
	"slices"
	"strings"
	"sync"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// StandSize is a parking spot's size class, from its TYPE and RADIUS.
type StandSize int

const (
	// StandNone is a spot not meant for parking aircraft: fuel, vehicles.
	StandNone StandSize = iota
	// StandSmall fits light and regional aircraft (radius below 15 m).
	StandSmall
	// StandMedium fits narrow-bodies such as the A320 and B737.
	StandMedium
	// StandHeavy fits wide-bodies.
	StandHeavy
)

func (s StandSize) String() string {
	switch s {
	case StandSmall:
		return "small"
	case StandMedium:
		return "medium"
	case StandHeavy:
		return "heavy"
	}
	return "none"
}

// Size classes a parking spot. The TYPE decides where the scenery names a
// size (GATE_SMALL/MEDIUM/HEAVY, RAMP_GA_SMALL/MEDIUM/LARGE); otherwise the
// RADIUS does: below 15 m small, below 25 m medium, heavy above.
func (p Parking) Size() StandSize {
	switch p.Type {
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_NONE, types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_FUEL,
		types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_VEHICLE:
		return StandNone
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_SMALL, types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_RAMP_GA_SMALL:
		return StandSmall
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_MEDIUM, types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_RAMP_GA_MEDIUM:
		return StandMedium
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_HEAVY, types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_RAMP_GA_LARGE,
		types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_EXTRA, types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_RAMP_GA_EXTRA:
		return StandHeavy
	}
	switch {
	case p.Radius < 15:
		return StandSmall
	case p.Radius < 25:
		return StandMedium
	}
	return StandHeavy
}

// ServesAirline reports whether the stand is assigned to the airline code
// (case-insensitive), or to no airline in particular.
func (p Parking) ServesAirline(code string) bool {
	if len(p.Airlines) == 0 || code == "" {
		return true
	}
	return slices.ContainsFunc(p.Airlines, func(a string) bool { return strings.EqualFold(a, code) })
}

// ParkingConflicts returns the parking spots whose RADIUS circles overlap
// spot i: an aircraft filling spot i blocks them (split or alternate
// stands, e.g. LKPR's two S22), in index order. It is nil for an unknown i.
func (l *Layout) ParkingConflicts(i int) []int {
	if i < 0 || i >= len(l.Parking) {
		return nil
	}
	p := l.Parking[i]
	var out []int
	for _, q := range l.Parking {
		if q.Index != i && calc.HaversineMeters(p.Position.Lat, p.Position.Lon, q.Position.Lat, q.Position.Lon) < p.Radius+q.Radius-standOverlapToleranceMeters {
			out = append(out, q.Index)
		}
	}
	return out
}

// standOverlapToleranceMeters ignores circles that only touch: neighbouring
// gates are usually drawn edge to edge.
const standOverlapToleranceMeters = 0.5

// SuitableStands returns the parking spots with at least minRadius meters
// of RADIUS (half the span an aircraft needs, plus margin) and, if any are
// given, one of the TYPEs, in index order, that an aircraft of half span
// minRadius can taxi to from a runway and from to a runway within the
// airport's published span limits (KnownTaxiwayMaxSpan, StandInLimits).
// Spots of class StandNone (fuel, vehicles) are never suitable.
func (l *Layout) SuitableStands(minRadius float64, kinds ...types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE) []int {
	out := l.StandsWithin(minRadius, kinds...)
	if len(KnownTaxiwayMaxSpan[l.ICAO]) == 0 {
		return out
	}
	return slices.DeleteFunc(out, func(i int) bool { return !l.StandInLimits(i, minRadius) })
}

// StandsWithin is SuitableStands by the circle alone (RADIUS and TYPE),
// whatever the taxiways to it take: where an aircraft is seen standing.
func (l *Layout) StandsWithin(minRadius float64, kinds ...types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE) []int {
	var out []int
	for _, p := range l.Parking {
		if p.Size() == StandNone || p.Radius < minRadius {
			continue
		}
		if len(kinds) > 0 && !slices.Contains(kinds, p.Type) {
			continue
		}
		out = append(out, p.Index)
	}
	return out
}

// StandInLimits reports whether an aircraft of half span half can taxi
// from a runway to stand and from stand to a runway without a taxiway over
// its published span limit (KnownTaxiwayMaxSpan, the limit the route
// search keeps to), runways crossed as taxi routes cross them. A stand
// is given only to types that do (VECTOR.PRO #131 c: LKPR, a B757 was
// given A6, A7, B9-B11 and C24-C31 and an MD-11 C24, every way to and
// from them over the code C limit of B1, B2 or H1, eAIP LKPR AD
// 2.20.4.7). True at an airport with no published limits.
func (l *Layout) StandInLimits(stand int, half float64) bool {
	limits := KnownTaxiwayMaxSpan[l.ICAO]
	if len(limits) == 0 || stand < 0 || stand >= len(l.Parking) {
		return true
	}
	v, _ := standReach.LoadOrStore(l, &limitReach{})
	r := v.(*limitReach)
	r.once.Do(func() { r.g, _ = BuildGraph(l) })
	if r.g == nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ok, done := r.by[half]
	if !done {
		ok = r.g.standsInLimits(limits, half)
		if r.by == nil {
			r.by = map[float64][]bool{}
		}
		r.by[half] = ok
	}
	n, found := r.g.ParkingNode(stand)
	return !found || int(n) >= len(ok) || ok[n]
}

// standReach caches, by layout, which stands each half span reaches
// within the limits (StandInLimits).
var standReach sync.Map // *Layout → *limitReach

type limitReach struct {
	once sync.Once
	g    *Graph
	mu   sync.Mutex
	by   map[float64][]bool // half span → by node: reached both ways
}

// standsInLimits marks the nodes reached from a runway and reaching one,
// by taxi paths (not along a runway) none over its limit for half, with
// half span half.
func (g *Graph) standsInLimits(limits map[string]float64, half float64) []bool {
	n := len(g.Nodes)
	opts := RouteOptions{TaxiwayMaxSpan: limits}
	rev := make([][]NodeID, n)
	onRunway := make([]bool, n)
	for a, es := range g.Adj {
		for _, e := range es {
			if e.Type == types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_RUNWAY {
				onRunway[a], onRunway[e.To] = true, true
				continue
			}
			if !opts.overLimit(e, half) {
				rev[e.To] = append(rev[e.To], NodeID(a))
			}
		}
	}
	walk := func(next func(NodeID, func(NodeID))) []bool {
		seen := make([]bool, n)
		var queue []NodeID
		for i, r := range onRunway {
			if r {
				seen[i] = true
				queue = append(queue, NodeID(i))
			}
		}
		for len(queue) > 0 {
			a := queue[0]
			queue = queue[1:]
			if g.Nodes[a].Kind == NodeParking && !onRunway[a] {
				continue // a stand is no way through
			}
			next(a, func(b NodeID) {
				if !seen[b] {
					seen[b] = true
					queue = append(queue, b)
				}
			})
		}
		return seen
	}
	in := walk(func(a NodeID, f func(NodeID)) { // runway → stand
		for _, e := range g.Adj[a] {
			if e.Type != types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_RUNWAY && !opts.overLimit(e, half) {
				f(e.To)
			}
		}
	})
	out := walk(func(a NodeID, f func(NodeID)) { // stand → runway, walked back
		for _, b := range rev[a] {
			f(b)
		}
	})
	both := make([]bool, n)
	for i := range both {
		both[i] = in[i] && out[i]
	}
	return both
}
