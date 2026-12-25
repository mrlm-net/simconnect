package airport

import (
	"container/heap"
	"errors"
	"math"
	"runtime"
	"sync"
	"weak"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// Ground vehicles (pushback tugs, #tug) drive on the airport's vehicle roads
// (VEHICLE and ROAD taxi paths) where they can, and on aprons and taxiways
// (PATH, TAXI, PARKING) only where they must; never on a runway or a
// closed path. They start and end at the vehicle parking spots
// (TAXI_PARKING_TYPE_VEHICLE): VehicleDepots.

// ErrNoVehicleRoute is returned when no vehicle route joins two points.
var ErrNoVehicleRoute = errors.New("airport: no vehicle route")

// Vehicle route costs: meters on a vehicle road count once, on an apron or
// taxiway vehicleOffRoad times.
const (
	vehicleOffRoad = 4.0
	// vehicleSnapM: a route starts and ends at a node this close at most.
	vehicleSnapM = 150.0
	// VehicleRoadReachM: a route joins a vehicle road this close to its
	// start or end straight across the apron (through an empty stand), not
	// by the taxiway the nearest node may be on.
	VehicleRoadReachM = 150.0
	// vehicleParkingCost: a stand's lead-in (PARKING) costs this many
	// times an apron's, down to where an aircraft may stand. A way runs
	// through another stand (in by one lead-in, out by another) only when
	// there is no other way, as it joins at none (#1630).
	vehicleParkingCost = 4.0
)

type vehicleEdge struct {
	to   int
	cost float64
}

type vehicleGraph struct {
	// np is the taxi points' count: pos[:np], the parking spots following.
	np int
	// depot and radius are, by parking spot (pos[np+k]), whether it is a
	// vehicle depot and its radius.
	depot  []bool
	radius []float64
	pos    []LatLon // taxi points, then parking spots
	adj    [][]vehicleEdge
	roads  [][2]int // the vehicle road segments (VEHICLE, ROAD)
}

// vehicleGraphs caches each layout's vehicle graph, keyed weakly: an entry
// goes when its layout is collected (E18: layouts loaded again, e.g. after
// a reconnect, piled up for good).
var vehicleGraphs sync.Map // weak.Pointer[Layout] -> *vehicleGraph

func (l *Layout) vehicleGraph() *vehicleGraph {
	key := weak.Make(l)
	if g, ok := vehicleGraphs.Load(key); ok {
		return g.(*vehicleGraph)
	}
	np := len(l.TaxiPoints)
	g := &vehicleGraph{np: np, pos: make([]LatLon, np+len(l.Parking)), adj: make([][]vehicleEdge, np+len(l.Parking))}
	for i, t := range l.TaxiPoints {
		g.pos[i] = t.Position
	}
	g.depot, g.radius = make([]bool, len(l.Parking)), make([]float64, len(l.Parking))
	for k, p := range l.Parking {
		g.pos[np+k] = p.Position
		g.depot[k] = p.Type == types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_VEHICLE
		g.radius[k] = p.Radius
	}
	for _, p := range l.TaxiPaths {
		w := 0.0
		switch p.Type {
		case types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_VEHICLE, types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_ROAD:
			w = 1
		case types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_PATH, types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_TAXI:
			w = vehicleOffRoad
		case types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_PARKING:
			w = vehicleOffRoad * vehicleParkingCost
		default:
			continue // runway, closed, painted line
		}
		if p.Start < 0 || int(p.Start) >= np || p.End < 0 {
			continue
		}
		a, b := int(p.Start), int(p.End)
		if p.EndsAtParking() {
			if int(p.End) >= len(l.Parking) {
				continue
			}
			b = np + int(p.End)
		} else if b >= np || a == b {
			continue
		}
		c := w * distM(g.pos[a], g.pos[b])
		g.adj[a] = append(g.adj[a], vehicleEdge{b, c})
		g.adj[b] = append(g.adj[b], vehicleEdge{a, c})
		if w == 1 {
			g.roads = append(g.roads, [2]int{a, b})
		}
	}
	got, loaded := vehicleGraphs.LoadOrStore(key, g)
	if !loaded {
		runtime.AddCleanup(l, func(k weak.Pointer[Layout]) { vehicleGraphs.Delete(k) }, key)
	}
	return got.(*vehicleGraph)
}

// nearest is the connected node nearest p, within vehicleSnapM: a taxi
// point or a depot, never a stand (under a parked aircraft, #1630).
func (g *vehicleGraph) nearest(p LatLon) (int, bool) {
	best, bestD := -1, vehicleSnapM
	for i, q := range g.pos {
		if len(g.adj[i]) == 0 || !g.joinable(i) {
			continue
		}
		if d := distM(p, q); d < bestD {
			best, bestD = i, d
		}
	}
	return best, best >= 0
}

// vehicleEnd is where a route leaves or joins the graph: the point on the
// nearest vehicle road within VehicleRoadReachM (at, between the nodes of
// seg), else the nearest node (at its position, seg both that node).
type vehicleEnd struct {
	at  LatLon
	seg [2]int
}

func (g *vehicleGraph) end(p LatLon) (vehicleEnd, bool) {
	best, bestD := vehicleEnd{}, VehicleRoadReachM
	found := false
	for _, r := range g.roads {
		q := closestOnSegment(p, g.pos[r[0]], g.pos[r[1]])
		if d := distM(p, q); d < bestD {
			best, bestD, found = vehicleEnd{at: q, seg: r}, d, true
		}
	}
	if found {
		return best, true
	}
	n, ok := g.nearest(p)
	if !ok {
		return vehicleEnd{}, false
	}
	return vehicleEnd{at: g.pos[n], seg: [2]int{n, n}}, true
}

// joinable reports whether a way may join the graph at node i: a taxi
// point or a vehicle depot, not a stand.
func (g *vehicleGraph) joinable(i int) bool {
	return i < g.np || g.depot[i-g.np]
}

// stand reports whether node i is a stand's parking spot (where an
// aircraft may stand), not a vehicle depot.
func (g *vehicleGraph) stand(i int) bool {
	return !g.joinable(i)
}

// join is end, or with atNode the nearest node.
func (g *vehicleGraph) join(p LatLon, atNode bool) (vehicleEnd, bool) {
	if !atNode {
		return g.end(p)
	}
	n, ok := g.nearest(p)
	if !ok {
		return vehicleEnd{}, false
	}
	return vehicleEnd{at: g.pos[n], seg: [2]int{n, n}}, true
}

// VehicleRoadDistance is how far (meters) p is from the nearest vehicle
// road's centreline; +Inf when the airport has none.
func (l *Layout) VehicleRoadDistance(p LatLon) float64 {
	g := l.vehicleGraph()
	best := math.Inf(1)
	for _, r := range g.roads {
		best = math.Min(best, distM(p, closestOnSegment(p, g.pos[r[0]], g.pos[r[1]])))
	}
	return best
}

// closestOnSegment is the point of the segment ab nearest p (local, flat).
func closestOnSegment(p, a, b LatLon) LatLon {
	kx := 111320 * math.Cos(a.Lat*math.Pi/180)
	bx, by := (b.Lon-a.Lon)*kx, (b.Lat-a.Lat)*111320
	px, py := (p.Lon-a.Lon)*kx, (p.Lat-a.Lat)*111320
	l2 := bx*bx + by*by
	if l2 == 0 {
		return a
	}
	t := math.Max(0, math.Min(1, (px*bx+py*by)/l2))
	return LatLon{Lat: a.Lat + t*(b.Lat-a.Lat), Lon: a.Lon + t*(b.Lon-a.Lon)}
}

// VehicleRoute is the way a ground vehicle drives from a to b, a and b
// included. Each end joins the vehicle road nearest it when one is within
// VehicleRoadReachM, straight across the apron: a tug at a stand drives
// through the stand to the service road behind it, not out along the
// taxiway among the aircraft. Otherwise it joins at the nearest node. In
// between it takes the cheapest way (roads 1×, aprons and taxiways
// vehicleOffRoad×).
func (l *Layout) VehicleRoute(a, b LatLon) ([]LatLon, error) {
	return l.VehicleRouteJoin(a, b, false, false)
}

// VehicleRouteJoin is VehicleRoute, but an end flagged (aAtNode, bAtNode)
// lies on the taxiways, away from the roads (a holding position, a runway
// exit): it joins the graph at its nearest node, not straight across to
// the nearest road, which may be across the grass (#1597).
func (l *Layout) VehicleRouteJoin(a, b LatLon, aAtNode, bAtNode bool) ([]LatLon, error) {
	r, err := l.vehicleRouteJoin(a, b, aAtNode, bAtNode, false)
	if errors.Is(err, ErrNoVehicleRoute) {
		r, err = l.vehicleRouteJoin(a, b, aAtNode, bAtNode, true)
	}
	return r, err
}

// vehicleRouteJoin is VehicleRouteJoin, through another stand only with
// throughStands: without, no way goes on from a stand (#1630).
func (l *Layout) vehicleRouteJoin(a, b LatLon, aAtNode, bAtNode, throughStands bool) ([]LatLon, error) {
	g := l.vehicleGraph()
	from, ok1 := g.join(a, aAtNode)
	to, ok2 := g.join(b, bAtNode)
	if !ok1 || !ok2 {
		return nil, ErrNoVehicleRoute
	}
	// Both on one road segment: along it.
	if from.seg == to.seg || (from.seg[0] == to.seg[1] && from.seg[1] == to.seg[0]) {
		return dedupeLatLon([]LatLon{a, from.at, to.at, b}), nil
	}
	dist, prev := g.spread(from, throughStands)
	// The end of the segment b joins by, cheapest with the way on to b.
	last, lastD := -1, math.Inf(1)
	for _, n := range to.seg {
		if d := dist[n] + distM(g.pos[n], to.at); d < lastD {
			last, lastD = n, d
		}
	}
	if last < 0 || math.IsInf(lastD, 1) {
		return nil, ErrNoVehicleRoute
	}
	var rev []LatLon
	for n := last; n >= 0; n = prev[n] {
		rev = append(rev, g.pos[n])
	}
	out := []LatLon{a, from.at}
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	return dedupeLatLon(append(out, to.at, b)), nil
}

// VehicleRouteNear is VehicleRouteJoin from a to b at its nearest node,
// and where b has none within reach (no node within vehicleSnapM, or none
// a reaches), the way to the node a reaches nearest b, any distance, then
// straight on to b off the ways: a rescue truck to a standby point on the
// grass beside a runway. ErrNoVehicleRoute when a joins nothing.
func (l *Layout) VehicleRouteNear(a, b LatLon, aAtNode bool) ([]LatLon, error) {
	if r, err := l.VehicleRouteJoin(a, b, aAtNode, true); err == nil {
		return r, nil
	}
	g := l.vehicleGraph()
	from, ok := g.join(a, aAtNode)
	if !ok {
		return nil, ErrNoVehicleRoute
	}
	dist, prev := g.spread(from, false)
	last, lastD := -1, math.Inf(1)
	for n := range g.pos {
		if math.IsInf(dist[n], 1) || !g.joinable(n) {
			continue
		}
		if d := distM(g.pos[n], b); d < lastD {
			last, lastD = n, d
		}
	}
	if last < 0 {
		return nil, ErrNoVehicleRoute
	}
	var rev []LatLon
	for n := last; n >= 0; n = prev[n] {
		rev = append(rev, g.pos[n])
	}
	out := []LatLon{a, from.at}
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	return dedupeLatLon(append(out, b)), nil
}

// spread is each node's cheapest way from e: its cost and the node
// before it on that way (-1: e's own); on from another stand only with
// throughStands (#1630).
func (g *vehicleGraph) spread(e vehicleEnd, throughStands bool) (dist []float64, prev []int) {
	dist, prev = make([]float64, len(g.pos)), make([]int, len(g.pos))
	for i := range dist {
		dist[i], prev[i] = math.Inf(1), -1
	}
	q := &vehicleQueue{}
	for _, n := range e.seg {
		if d := distM(e.at, g.pos[n]); d < dist[n] {
			dist[n] = d
			heap.Push(q, vehicleItem{n, d})
		}
	}
	for q.Len() > 0 {
		it := heap.Pop(q).(vehicleItem)
		if it.d > dist[it.n] || !throughStands && g.stand(it.n) {
			continue
		}
		for _, next := range g.adj[it.n] {
			if d := it.d + next.cost; d < dist[next.to] {
				dist[next.to], prev[next.to] = d, it.n
				heap.Push(q, vehicleItem{next.to, d})
			}
		}
	}
	return dist, prev
}

// VehicleRouteBack is the way back to b (a depot) for a vehicle at a with
// no node in VehicleRouteJoin's reach (#1656: one following an aircraft
// down a runway). On a runway it drives along it to the node with the
// cheapest way on to b, one not beyond any of past (an aircraft standing
// on it) where there is such a node. Else it joins at the nearest point
// of the paths leading to b, however far that is. Through another stand
// only when no way goes round (#1630).
func (l *Layout) VehicleRouteBack(a, b LatLon, past ...LatLon) ([]LatLon, error) {
	r, err := l.vehicleRouteBack(a, b, false, past)
	if errors.Is(err, ErrNoVehicleRoute) {
		r, err = l.vehicleRouteBack(a, b, true, past)
	}
	return r, err
}

// vehicleRouteBack is VehicleRouteBack, through another stand only with
// throughStands.
func (l *Layout) vehicleRouteBack(a, b LatLon, throughStands bool, past []LatLon) ([]LatLon, error) {
	g := l.vehicleGraph()
	to, ok := g.end(b)
	if !ok {
		return nil, ErrNoVehicleRoute
	}
	dist, prev := g.spread(to, throughStands)
	// on is the way from node n on to b, after head.
	on := func(head []LatLon, n int) []LatLon {
		for ; n >= 0; n = prev[n] {
			head = append(head, g.pos[n])
		}
		return dedupeLatLon(append(head, to.at, b))
	}
	if r, onRunway := l.RunwayAt(a, vehicleRunwaySideM); onRunway {
		p, s := r.Primary.Threshold, r.Secondary.Threshold
		kx := 111320 * math.Cos(p.Lat*math.Pi/180)
		rx, ry := (s.Lon-p.Lon)*kx, (s.Lat-p.Lat)*111320
		length := math.Hypot(rx, ry)
		axis := func(q LatLon) (along, cross float64) {
			x, y := (q.Lon-p.Lon)*kx, (q.Lat-p.Lat)*111320
			return (x*rx + y*ry) / length, math.Abs(x*ry-y*rx) / length
		}
		from, off := axis(a)
		best, bestCost, bestAlong := -1, math.Inf(1), 0.0
		for i, q := range g.pos[:g.np] {
			if math.IsInf(dist[i], 1) {
				continue
			}
			along, cross := axis(q)
			if cross > r.Width/2 || along < 0 || along > length {
				continue
			}
			cost := math.Abs(along-from)*vehicleOffRoad + dist[i]
			for _, x := range past {
				if at, c := axis(x); c <= r.Width && (at-from)*(along-from) > 0 && math.Abs(along-from) > math.Abs(at-from) {
					cost += vehiclePastCost
				}
			}
			if cost < bestCost {
				best, bestCost, bestAlong = i, cost, along
			}
		}
		if best >= 0 {
			head := []LatLon{a}
			if d := bestAlong - from; math.Abs(d) > 1 {
				// Onto the centre line at a slant, and along it.
				t := (from + math.Copysign(math.Min(math.Abs(d)/2, math.Max(vehicleRunwayLeadM, 3*off)), d)) / length
				head = append(head, LatLon{Lat: p.Lat + t*(s.Lat-p.Lat), Lon: p.Lon + t*(s.Lon-p.Lon)})
			}
			return on(head, best), nil
		}
	}
	var at LatLon
	via, near := -1, math.Inf(1)
	for i, edges := range g.adj {
		if math.IsInf(dist[i], 1) || !g.joinable(i) {
			continue
		}
		for _, e := range edges {
			if e.to < i || !g.joinable(e.to) {
				continue
			}
			q := closestOnSegment(a, g.pos[i], g.pos[e.to])
			if d := distM(a, q); d < near {
				at, via, near = q, i, d
				if dist[e.to]+distM(q, g.pos[e.to]) < dist[i]+distM(q, g.pos[i]) {
					via = e.to
				}
			}
		}
	}
	if via < 0 {
		return nil, ErrNoVehicleRoute
	}
	return on([]LatLon{a, at}, via), nil
}

// VehicleRouteBack figures: this far off a runway's edge it still drives
// along it; it takes to the centre line over this far at least; what a
// node beyond an aircraft standing on the runway costs more (metres).
const (
	vehicleRunwaySideM = 10.0
	vehicleRunwayLeadM = 30.0
	vehiclePastCost    = 100000.0
)

// dedupeLatLon drops points within half a meter of the one before.
func dedupeLatLon(pts []LatLon) []LatLon {
	out := pts[:0:0]
	for _, p := range pts {
		if len(out) > 0 && distM(out[len(out)-1], p) < 0.5 {
			continue
		}
		out = append(out, p)
	}
	return out
}

// VehicleDepots are the vehicle parking spots: where ground vehicles
// appear and leave, by parking index.
func (l *Layout) VehicleDepots() []int {
	var out []int
	for i, p := range l.Parking {
		if p.Type == types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_VEHICLE {
			out = append(out, i)
		}
	}
	return out
}

type vehicleItem struct {
	n int
	d float64
}

type vehicleQueue []vehicleItem

func (q vehicleQueue) Len() int           { return len(q) }
func (q vehicleQueue) Less(i, j int) bool { return q[i].d < q[j].d }
func (q vehicleQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *vehicleQueue) Push(x any)        { *q = append(*q, x.(vehicleItem)) }
func (q *vehicleQueue) Pop() any          { o := *q; it := o[len(o)-1]; *q = o[:len(o)-1]; return it }

// distM is the distance between two points in meters (local, flat).
func distM(a, b LatLon) float64 {
	kx := 111320 * math.Cos((a.Lat+b.Lat)/2*math.Pi/180)
	dx, dy := (b.Lon-a.Lon)*kx, (b.Lat-a.Lat)*111320
	return math.Sqrt(dx*dx + dy*dy)
}

// NearVehicleRoad reports whether a vehicle road is within
// VehicleRoadReachM of p: a route from p joins it there.
func (l *Layout) NearVehicleRoad(p LatLon) bool {
	g := l.vehicleGraph()
	for _, r := range g.roads {
		if distM(p, closestOnSegment(p, g.pos[r[0]], g.pos[r[1]])) < VehicleRoadReachM {
			return true
		}
	}
	return false
}

// TaxiwayAt is the taxiway p is on (#752): within half its width and
// VehicleTaxiwayMarginM of a named taxi path's centreline (MSFS gives the
// taxiways as PATH, some as TAXI) — not a vehicle road, an unnamed apron
// path or a stand's lead-in — and its name.
func (l *Layout) TaxiwayAt(p LatLon) (string, bool) {
	ix := l.taxiwayIndex()
	x, y := ix.xy(p)
	best, name, found := math.Inf(1), "", false
	for _, k := range ix.cells[ix.cell(x, y)] {
		s := ix.segs[k]
		bx, by, px, py := s.bx-s.ax, s.by-s.ay, x-s.ax, y-s.ay
		t := 0.0
		if l2 := bx*bx + by*by; l2 > 0 {
			t = math.Max(0, math.Min(1, (px*bx+py*by)/l2))
		}
		dx, dy := px-t*bx, py-t*by
		if d := math.Sqrt(dx*dx + dy*dy); d <= s.reach && d < best {
			best, name, found = d, s.name, true
		}
	}
	return name, found
}

// taxiwayIndex is the layout's named taxiway segments in a grid of
// taxiwayCellM cells, each listing the segments within reach of it: a
// lookup tests a handful, not every segment of the airport (a vehicle's
// path checked every 2 m took 19 ms at LKPR, in an aircraft's frame).
type taxiwayIndex struct {
	o     LatLon
	kx    float64
	segs  []taxiwaySeg
	cells map[[2]int32][]int
}

type taxiwaySeg struct {
	ax, ay, bx, by, reach float64
	name                  string
}

const taxiwayCellM = 50.0

var taxiwayIndexes sync.Map // weak.Pointer[Layout] -> *taxiwayIndex

func (ix *taxiwayIndex) xy(p LatLon) (float64, float64) {
	return (p.Lon - ix.o.Lon) * ix.kx, (p.Lat - ix.o.Lat) * 111320
}

func (ix *taxiwayIndex) cell(x, y float64) [2]int32 {
	return [2]int32{int32(math.Floor(x / taxiwayCellM)), int32(math.Floor(y / taxiwayCellM))}
}

func (l *Layout) taxiwayIndex() *taxiwayIndex {
	key := weak.Make(l)
	if ix, ok := taxiwayIndexes.Load(key); ok {
		return ix.(*taxiwayIndex)
	}
	var o LatLon // the plane's origin: the first taxi point
	if len(l.TaxiPoints) > 0 {
		o = l.TaxiPoints[0].Position
	}
	ix := &taxiwayIndex{o: o, kx: 111320 * math.Cos(o.Lat*math.Pi/180), cells: map[[2]int32][]int{}}
	for _, t := range l.TaxiPaths {
		if t.Type != types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_TAXI && t.Type != types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_PATH ||
			t.Start < 0 || t.End < 0 || int(t.Start) >= len(l.TaxiPoints) || int(t.End) >= len(l.TaxiPoints) || l.PathName(t) == "" {
			continue
		}
		ax, ay := ix.xy(l.TaxiPoints[t.Start].Position)
		bx, by := ix.xy(l.TaxiPoints[t.End].Position)
		s := taxiwaySeg{ax, ay, bx, by, t.Width/2 + VehicleTaxiwayMarginM, l.PathName(t)}
		k := len(ix.segs)
		ix.segs = append(ix.segs, s)
		lo := ix.cell(math.Min(ax, bx)-s.reach, math.Min(ay, by)-s.reach)
		hi := ix.cell(math.Max(ax, bx)+s.reach, math.Max(ay, by)+s.reach)
		for cx := lo[0]; cx <= hi[0]; cx++ {
			for cy := lo[1]; cy <= hi[1]; cy++ {
				ix.cells[[2]int32{cx, cy}] = append(ix.cells[[2]int32{cx, cy}], k)
			}
		}
	}
	got, _ := taxiwayIndexes.LoadOrStore(key, ix)
	return got.(*taxiwayIndex)
}

// VehicleTaxiwayMarginM: a vehicle this close to a taxiway's edge is on it.
const VehicleTaxiwayMarginM = 2.0

// RunwayAt is the runway p is on, its surface widened by margin meters
// each side (#752).
func (l *Layout) RunwayAt(p LatLon, margin float64) (Runway, bool) {
	for _, r := range l.Runways {
		a, b := r.Primary.Threshold, r.Secondary.Threshold
		kx := 111320 * math.Cos(a.Lat*math.Pi/180)
		ax, ay := 0.0, 0.0
		bx, by := (b.Lon-a.Lon)*kx, (b.Lat-a.Lat)*111320
		px, py := (p.Lon-a.Lon)*kx, (p.Lat-a.Lat)*111320
		length := math.Hypot(bx-ax, by-ay)
		if length == 0 {
			continue
		}
		along := (px*bx + py*by) / length
		cross := math.Abs(px*by-py*bx) / length
		if along > -margin && along < length+margin && cross < r.Width/2+margin {
			return r, true
		}
	}
	return Runway{}, false
}

// BusStagings are the parkings marked as bus staging areas (BusStaging), by
// index; none when the layout marks none (#1772).
func (l *Layout) BusStagings() []int {
	var out []int
	for i, p := range l.Parking {
		if p.BusStaging {
			out = append(out, i)
		}
	}
	return out
}
