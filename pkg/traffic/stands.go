package traffic

import (
	"errors"
	"fmt"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

var (
	// ErrStandTaken is returned by Occupy for a stand that is occupied, or
	// blocked by an aircraft on an overlapping stand.
	ErrStandTaken = errors.New("traffic: stand is taken")
	// ErrNoStand is returned by Assign when no free stand fits.
	ErrNoStand = errors.New("traffic: no free suitable stand")
	// ErrStandClosed is returned by Occupy for a stand closed to traffic
	// (a stand rule's Closed, StandClosed).
	ErrStandClosed = errors.New("traffic: stand is closed")
)

// Occupant is who holds a stand: a reservation made through the allocator
// (Owner set) or an aircraft found standing on it by Scan (Detected).
type Occupant struct {
	Owner    string  `json:"owner,omitempty"`
	HalfSpan float64 `json:"halfSpan"` // meters
	Detected bool    `json:"detected"`
	ObjectID uint32  `json:"objectId,omitempty"` // detected aircraft
	// OffBlock is when the reserved aircraft is due off the stand (zero:
	// not known).
	OffBlock time.Time `json:"offBlock,omitempty"`
	// Parked: a parked aircraft no flight of ours flies stands there
	// (StandAllocator.Park); Owner is its ParkedAircraft.Owner.
	Parked bool `json:"parked,omitempty"`
	// User: the detected aircraft is the user aircraft; it keeps no stand
	// from itself (PlayerStandOwner).
	User bool `json:"user,omitempty"`
}

// StandRequirements describe the aircraft a stand is wanted for.
type StandRequirements struct {
	// Owner names who takes the stand, e.g. the tail number.
	Owner string
	// HalfSpan is half the wing span in meters; 0 uses DefaultHalfSpanMeters.
	HalfSpan float64
	// Airline prefers the stands assigned to this airline code; when none of
	// them is free, any stand that serves every airline is taken.
	Airline string
	// Types limits the parking TYPEs, e.g. gates only; empty allows all.
	Types []types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE
	// Runway is the arrival runway end: the stand with the shortest taxi-in
	// from its best exit wins. Empty ranks by stand index.
	Runway string
	// OffBlock is when the aircraft is due to leave the stand: a departure's
	// STD, an arrival's turnaround. Stands next to one whose aircraft is
	// due off at nearly the same time rank lower (StandPushConflictWindow),
	// so neighbours do not push into each other. Zero: not known.
	OffBlock time.Time
	// NoJetway: a type that boards by its own airstairs (traffic.NoJetway): stands
	// without one first, its airline's and then any, a gate only when no
	// other is free.
	NoJetway bool
	// Overnight: an aircraft parked through the night (#1294) takes the
	// stands as NoJetway does, remote ones first (#1298): the gates for
	// the day's turnarounds.
	Overnight bool
	// Bridged are the stands with a jetway, where known (the simulator's
	// jetway list: jetway.Helpers.Jetways). NoJetway and Overnight take an
	// airliner stand without one first, then a GA or cargo one, a jetway's
	// last. Most airports type their airliner stands GATE, jetway or not,
	// so without it Overnight changes nothing and NoJetway goes by the
	// types (airport.Parking.IsGate).
	Bridged []int
	// Prefer are stands taken first, the airline's and then open ones,
	// before any other: the gates whose jetway can dock to our traffic
	// (#572; live, airlines' own gates without one won).
	Prefer []int
	// Other is the flight's other airport (an arrival's origin, a
	// departure's destination; "" unknown): the stand areas of its side of
	// the Schengen border first, another area's last (StandAreaFor).
	Other string
	// Avoid are stands Assign never takes: where standing would be in the
	// way another is planned along (#1641). Empty: none.
	Avoid []int
}

// StandAllocator assigns stands at one airport and keeps track of who is on
// them (#292): reservations made with Occupy or Assign, and aircraft that
// Scan finds standing on stands (the user and MSFS AI traffic). An
// aircraft on a stand blocks the stands that overlap it
// (airport.Layout.ParkingConflicts) when the two aircraft's half spans and
// StandWingtipClearanceMeters do not fit between the stand centres.
//
// Feed every message to Handle from the message loop; call Scan
// periodically (e.g. every 10 s) to refresh the detected aircraft.
type StandAllocator struct {
	client           engine.Client
	g                *airport.Graph
	defBase, reqBase uint32
	radius           uint32 // scan radius, meters
	registered       bool

	mu       sync.Mutex
	reserved map[int]Occupant
	detected map[int]Occupant
	// parked: the parked aircraft (Park), by stand. They hold their
	// stands as a reservation does, and give one up to a flight of ours
	// only when no other stand fits it (Assign).
	parked   map[int]ParkedAircraft
	yielded  []ParkedAircraft     // given up for a flight of ours (Yielded)
	partial  map[uint32][]scanned // per scan request, until its last entry
	lastScan map[uint32][]scanned
	routes   map[string][]airport.NodeID
	// spread: stands within this share of the best taxi-in (plus
	// StandSpreadMeters) are picked at random (rng), so a schedule does not
	// fill the same gates every time; 0 picks the best.
	spread float64
	rng    *rand.Rand
	// taxiIn: each stand's taxi-in from a runway end (bestExit), kept:
	// the layout does not change, and ranking an arrival's stands asked
	// for it afresh each time, 200 ms on the connection's goroutine (live,
	// LKPR: every arrival's spawn held all traffic back).
	taxiInMu sync.Mutex
	taxiIn   map[string]float64 // "runway stand" → meters, -1 none
	warming  map[string]bool    // runway ends WarmTaxiIn is working out
}

// StandWithSpread sets how far from the best taxi-in a stand may be and
// still be picked at random (default StandSpread); 0 always picks the
// stand with the shortest taxi-in.
func StandWithSpread(share float64) StandOption {
	return func(a *StandAllocator) { a.spread = math.Max(0, share) }
}

type scanned struct {
	object uint32
	data   standScanData
	user   bool // the user aircraft
}

// standScanData is one aircraft of a scan, in definition order.
type standScanData struct {
	Lat, Lon      float64 // degrees
	OnGround      float64
	GroundSpeedKt float64
	WingSpanFt    float64
}

// StandOption configures a StandAllocator.
type StandOption func(*StandAllocator)

// StandWithIDs sets the SimConnect definition and request ID bases (one
// definition ID and two request IDs are used).
func StandWithIDs(defBase, reqBase uint32) StandOption {
	return func(a *StandAllocator) { a.defBase, a.reqBase = defBase, reqBase }
}

const (
	standReqAircraft = iota
	standReqUser
)

// NewStandAllocator creates an allocator for the airport of g. client may be
// nil when only reservations are used (no Scan).
func NewStandAllocator(client engine.Client, g *airport.Graph, opts ...StandOption) *StandAllocator {
	a := &StandAllocator{
		client: client, g: g,
		defBase: DefaultStandDefinitionBase, reqBase: DefaultStandRequestBase,
		reserved: map[int]Occupant{}, detected: map[int]Occupant{}, parked: map[int]ParkedAircraft{},
		partial: map[uint32][]scanned{}, lastScan: map[uint32][]scanned{},
		routes: map[string][]airport.NodeID{},
		spread: StandSpread,
		rng:    NewRandom(0x5354414e44),
	}
	for _, o := range opts {
		o(a)
	}
	// Scan out to the farthest stand from the airport reference, plus margin.
	far := 0.0
	ref := airport.LatLon{Lat: g.Layout.Latitude, Lon: g.Layout.Longitude}
	for _, p := range g.Layout.Parking {
		far = math.Max(far, localDist(ref, p.Position))
	}
	a.radius = uint32(far + 500)
	return a
}

func (a *StandAllocator) valid(stand int) bool {
	return stand >= 0 && stand < len(a.g.Layout.Parking)
}

// Occupant returns who holds the stand: a reservation first, else a
// detected aircraft.
func (a *StandAllocator) Occupant(stand int) (Occupant, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.occupant(stand)
}

// occupant merges a reservation with an aircraft detected on the same
// stand: the owner stays, the object ID and the measured span come from the
// scan.
func (a *StandAllocator) occupant(stand int) (Occupant, bool) {
	o, reserved := a.reserved[stand]
	d, detected := a.detected[stand]
	switch {
	case reserved && detected:
		o.Detected, o.ObjectID, o.HalfSpan, o.User = true, d.ObjectID, d.HalfSpan, d.User
		return o, true
	case reserved:
		return o, true
	case detected:
		return d, true
	}
	if p, ok := a.parked[stand]; ok {
		return Occupant{Owner: p.Owner(), HalfSpan: p.HalfSpan, Parked: true}, true
	}
	return Occupant{}, false
}

// Occupancy is a snapshot of every held stand, by parking index.
func (a *StandAllocator) Occupancy() map[int]Occupant {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[int]Occupant, len(a.reserved)+len(a.detected)+len(a.parked))
	for i := range a.parked {
		out[i], _ = a.occupant(i)
	}
	for i := range a.detected {
		out[i], _ = a.occupant(i)
	}
	for i := range a.reserved {
		out[i], _ = a.occupant(i)
	}
	return out
}

// Free reports whether an aircraft of halfSpan meters can use the stand:
// nobody holds it and no aircraft on an overlapping stand is in the way.
func (a *StandAllocator) Free(stand int, halfSpan float64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.blockedBy(stand, halfSpan, "") == ""
}

// FreeOrParked reports whether an aircraft of halfSpan meters can be given
// the stand by Assign: free (Free), or kept only by parked aircraft, which
// give it up for a flight of ours when nothing else fits.
func (a *StandAllocator) FreeOrParked(stand int, halfSpan float64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.blockedByAny(stand, halfSpan, "", false) == ""
}

// blockedBy names what keeps an aircraft of halfSpan off the stand ("" if
// nothing): its occupant, or an aircraft on an overlapping stand, whose
// wings come too near or which stands in one of the two aircraft's pushback
// way (one stand drawn twice, nose to tail, #1676). A reservation by owner
// itself does not block.
func (a *StandAllocator) blockedBy(stand int, halfSpan float64, owner string) string {
	return a.blockedByAny(stand, halfSpan, owner, true)
}

// blockedByAny is blockedBy, the parked aircraft left out unless parked
// (to find the stands they would give up, Assign).
func (a *StandAllocator) blockedByAny(stand int, halfSpan float64, owner string, parked bool) string {
	if halfSpan <= 0 {
		halfSpan = DefaultHalfSpanMeters
	}
	l := a.g.Layout
	if why, closed := StandClosed(l.ICAO, l.Parking[stand].Label()); closed {
		return l.Parking[stand].Label() + " is closed: " + why
	}
	occ := func(i int) (Occupant, bool) {
		o, ok := a.occupant(i)
		if ok && o.Parked && !parked {
			return Occupant{}, false
		}
		if ok && owner == PlayerStandOwner && o.User && o.Owner == "" {
			return Occupant{}, false // the user aircraft itself (live, LOWI N11)
		}
		return o, ok
	}
	if o, ok := occ(stand); ok && (owner == "" || o.Owner != owner) {
		return fmt.Sprintf("%s holds %s", o.describe(), l.Parking[stand].Label())
	}
	for _, c := range l.ParkingConflicts(stand) {
		o, ok := occ(c)
		if !ok || (owner != "" && o.Owner == owner) {
			continue
		}
		other := o.HalfSpan
		if other <= 0 {
			other = DefaultHalfSpanMeters
		}
		if halfSpan+o.HalfSpan+StandWingtipClearanceMeters > localDist(l.Parking[stand].Position, l.Parking[c].Position) ||
			onPushWay(l.Parking[stand], l.Parking[c], halfSpan) || onPushWay(l.Parking[c], l.Parking[stand], other) {
			return fmt.Sprintf("%s on %s is in the way", o.describe(), l.Parking[c].Label())
		}
	}
	return ""
}

// onPushWay reports whether stand q lies behind stand p within half meters
// of p's centre line: an aircraft of that half span on p pushes back over
// q, so the two are never held at once whatever their spans (#1676).
func onPushWay(p, q airport.Parking, half float64) bool {
	return alongHeading(p.Position, p.Heading, q.Position) < 0 &&
		math.Abs(alongHeading(p.Position, p.Heading+90, q.Position)) < half
}

func (o Occupant) describe() string {
	switch {
	case o.Parked:
		return "a parked aircraft"
	case o.Owner != "":
		return o.Owner
	case o.ObjectID != 0:
		return fmt.Sprintf("aircraft %d", o.ObjectID)
	}
	return "an aircraft"
}

// Occupy reserves the stand for owner, whose aircraft has halfSpan meters
// (0: DefaultHalfSpanMeters). It fails with ErrStandTaken if the stand is
// held by someone else or an aircraft on an overlapping stand is in the way,
// and with airport.ErrUnknownParking for an unknown stand. Occupying again
// for the same owner updates the reservation.
func (a *StandAllocator) Occupy(stand int, owner string, halfSpan float64) error {
	if !a.valid(stand) {
		return fmt.Errorf("%w: index %d", airport.ErrUnknownParking, stand)
	}
	if halfSpan <= 0 {
		halfSpan = DefaultHalfSpanMeters
	}
	if why, closed := StandClosed(a.g.Layout.ICAO, a.g.Layout.Parking[stand].Label()); closed {
		return fmt.Errorf("%w: %s: %s", ErrStandClosed, a.g.Layout.Parking[stand].Label(), why)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if why := a.blockedBy(stand, halfSpan, owner); why != "" {
		return fmt.Errorf("%w: %s", ErrStandTaken, why)
	}
	a.reserved[stand] = Occupant{Owner: owner, HalfSpan: halfSpan}
	return nil
}

// Release frees a reservation (detected aircraft stay until the next scan
// no longer finds them).
func (a *StandAllocator) Release(stand int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.reserved, stand)
}

// ReleaseOwner frees every stand and taxi route reserved by owner.
func (a *StandAllocator) ReleaseOwner(owner string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, o := range a.reserved {
		if o.Owner == owner {
			delete(a.reserved, i)
		}
	}
	delete(a.routes, owner)
}

// Assign reserves the best free stand for the requirements and returns its
// parking index: suitable for the span (airport.Layout.SuitableStands) and
// the TYPEs, the airline's own stands before stands open to any airline,
// then the shortest taxi-in from the arrival runway. ErrNoStand if none.
func (a *StandAllocator) Assign(req StandRequirements) (int, error) {
	half := req.HalfSpan
	if half <= 0 {
		half = DefaultHalfSpanMeters
	}
	l := a.g.Layout
	a.mu.Lock()
	var own, open []int
	for _, i := range l.SuitableStands(half, req.Types...) {
		if a.blockedBy(i, half, req.Owner) != "" || slices.Contains(req.Avoid, i) {
			continue
		}
		p := l.Parking[i]
		switch {
		case req.Airline != "" && len(p.Airlines) > 0 && p.ServesAirline(req.Airline):
			own = append(own, i)
		case len(p.Airlines) == 0 || req.Airline == "":
			open = append(open, i)
		}
	}
	a.mu.Unlock()
	groups := [][]int{own, open}
	if remote := a.remoteness(req); remote != nil {
		by := func(r int, g []int) []int {
			return slices.DeleteFunc(slices.Clone(g), func(i int) bool { return remote(i) != r })
		}
		groups = nil
		for r := range 3 {
			groups = append(groups, by(r, own), by(r, open))
		}
	} else if len(req.Prefer) > 0 {
		split := func(pref bool, g []int) []int {
			return slices.DeleteFunc(slices.Clone(g), func(i int) bool { return slices.Contains(req.Prefer, i) != pref })
		}
		groups = [][]int{split(true, own), split(true, open), split(false, own), split(false, open)}
	}
	// The stand areas (StandAreaFor): in each group the flight's own area
	// before stands in none; another flight's area only once nothing else
	// is free (a non-Schengen flight at a Schengen pier).
	fit := func(i int) int { return standAreaFit(l.ICAO, l.Parking[i].Label(), req.Airline, req.Other) }
	// The flight's own area and the other side of the border's together
	// (areaAway at StandAreaAwayMeters more), each pier the fuller the
	// further (pierLoad), stands in no area after them.
	order := func(i int) int {
		if f := fit(i); f != areaNone {
			return 0
		}
		return 1
	}
	load := a.pierLoad()
	extra := func(i int) float64 {
		m := load(i) * StandPierLoadMeters
		if fit(i) == areaAway {
			m += StandAreaAwayMeters
		}
		return m
	}
	for _, other := range []bool{false, true} {
		for _, group := range groups {
			group = slices.DeleteFunc(slices.Clone(group), func(i int) bool { return (fit(i) == areaOther) != other })
			if len(group) == 0 {
				continue
			}
			ranked := a.rank(group, req.Runway, req.OffBlock, extra)
			slices.SortStableFunc(ranked, func(i, j int) int { return order(i) - order(j) })
			for _, i := range ranked {
				if err := a.Occupy(i, req.Owner, half); err == nil {
					a.SetOffBlock(req.Owner, req.OffBlock)
					return i, nil
				}
			}
		}
	}
	// No stand free: one a parked aircraft gives up (towed off, Yielded),
	// in the same order, rather than no stand at all. A flight of ours is
	// never put on a parked aircraft.
	if s, ok := a.assignYielding(req, half, fit, order, extra); ok {
		return s, nil
	}
	return -1, ErrNoStand
}

// assignYielding is Assign's last resort: the first stand in its order
// that only parked aircraft keep the flight off, those aircraft removed
// (Yielded reports them). false when parked aircraft alone are not what
// is in the way anywhere.
func (a *StandAllocator) assignYielding(req StandRequirements, half float64, fit func(int) int, order func(int) int, extra func(int) float64) (int, bool) {
	l := a.g.Layout
	a.mu.Lock()
	if len(a.parked) == 0 {
		a.mu.Unlock()
		return -1, false
	}
	// The suitable stands that only parked aircraft keep us off.
	var cands []int
	for _, i := range l.SuitableStands(half, req.Types...) {
		if slices.Contains(req.Avoid, i) || a.blockedByAny(i, half, req.Owner, true) == "" || a.blockedByAny(i, half, req.Owner, false) != "" {
			continue
		}
		p := l.Parking[i]
		if req.Airline != "" && len(p.Airlines) > 0 && !p.ServesAirline(req.Airline) {
			continue
		}
		cands = append(cands, i)
	}
	a.mu.Unlock()
	if len(cands) == 0 {
		return -1, false
	}
	for _, other := range []bool{false, true} {
		var group []int
		for _, i := range cands {
			if (fit(i) == areaOther) == other {
				group = append(group, i)
			}
		}
		if len(group) == 0 {
			continue
		}
		ranked := a.rank(group, req.Runway, req.OffBlock, extra)
		slices.SortStableFunc(ranked, func(i, j int) int { return order(i) - order(j) })
		for _, i := range ranked {
			a.mu.Lock()
			gone := a.parkedInWay(i, half)
			for _, p := range gone {
				delete(a.parked, p.Stand)
			}
			why := a.blockedBy(i, half, req.Owner)
			if why != "" {
				for _, p := range gone { // something else is in the way after all
					a.parked[p.Stand] = p
				}
				a.mu.Unlock()
				continue
			}
			a.reserved[i] = Occupant{Owner: req.Owner, HalfSpan: half}
			a.yielded = append(a.yielded, gone...)
			a.mu.Unlock()
			a.SetOffBlock(req.Owner, req.OffBlock)
			return i, true
		}
	}
	return -1, false
}

// parkedInWay are the parked aircraft that keep an aircraft of half off
// stand: on it, or on an overlapping stand in the way (blockedBy's rule).
// a.mu is held.
func (a *StandAllocator) parkedInWay(stand int, half float64) []ParkedAircraft {
	l := a.g.Layout
	var out []ParkedAircraft
	if p, ok := a.parked[stand]; ok {
		out = append(out, p)
	}
	for _, c := range l.ParkingConflicts(stand) {
		p, ok := a.parked[c]
		if !ok {
			continue
		}
		if half+p.HalfSpan+StandWingtipClearanceMeters > localDist(l.Parking[stand].Position, l.Parking[c].Position) ||
			onPushWay(l.Parking[stand], l.Parking[c], half) || onPushWay(l.Parking[c], l.Parking[stand], p.HalfSpan) {
			out = append(out, p)
		}
	}
	return out
}

// Park puts the parked aircraft on their stands, each where nothing holds
// it or is in its way (a flight of ours, another parked aircraft, an
// aircraft standing there), and returns those placed. Parking a stand
// again replaces its aircraft.
func (a *StandAllocator) Park(list []ParkedAircraft) []ParkedAircraft {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []ParkedAircraft
	for _, p := range list {
		if !a.valid(p.Stand) {
			continue
		}
		old, had := a.parked[p.Stand]
		delete(a.parked, p.Stand)
		if a.blockedBy(p.Stand, p.HalfSpan, "") != "" {
			if had {
				a.parked[p.Stand] = old
			}
			continue
		}
		a.parked[p.Stand] = p
		out = append(out, p)
	}
	return out
}

// Unpark takes the parked aircraft off stand and returns it (false if
// none stands there): towed away, or turned into a departure of ours
// (its Registration, Type and Airline), which then occupies the stand.
func (a *StandAllocator) Unpark(stand int) (ParkedAircraft, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.parked[stand]
	delete(a.parked, stand)
	return p, ok
}

// UnparkAll takes every parked aircraft off its stand.
func (a *StandAllocator) UnparkAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.parked = map[int]ParkedAircraft{}
}

// Parked lists the parked aircraft, by stand.
func (a *StandAllocator) Parked() []ParkedAircraft {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]ParkedAircraft, 0, len(a.parked))
	for _, p := range a.parked {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Stand < out[j].Stand })
	return out
}

// Yielded returns, and forgets, the parked aircraft taken off their stands
// for a flight of ours since the last call (Assign's last resort).
func (a *StandAllocator) Yielded() []ParkedAircraft {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.yielded
	a.yielded = nil
	return out
}

// remoteness ranks a stand for NoJetway and Overnight: 0 an airliner
// stand (GATE type) without a jetway, 1 a stand of another type (GA,
// cargo), 2 a jetway's. Without the jetway list (Bridged) NoJetway takes
// the types alone (0 not GATE, 2 GATE) and Overnight cannot tell; nil when
// neither asks.
func (a *StandAllocator) remoteness(req StandRequirements) func(int) int {
	l := a.g.Layout
	switch {
	case (req.NoJetway || req.Overnight) && len(req.Bridged) > 0:
		return func(i int) int {
			switch {
			case slices.Contains(req.Bridged, i):
				return 2
			case l.Parking[i].IsGate():
				return 0
			}
			return 1
		}
	case req.NoJetway:
		return func(i int) int {
			if l.Parking[i].IsGate() {
				return 2
			}
			return 0
		}
	}
	return nil
}

// AssignNear reserves the free stand nearest pos within maxMeters that
// suits the span, of any type and airline: where a real aircraft is seen
// standing (#841). ErrNoStand if none.
func (a *StandAllocator) AssignNear(req StandRequirements, pos airport.LatLon, maxMeters float64) (int, error) {
	half := req.HalfSpan
	if half <= 0 {
		half = DefaultHalfSpanMeters
	}
	l := a.g.Layout
	best, bestM := -1, maxMeters
	a.mu.Lock()
	// Where it is seen standing: by the circle alone, however it got there.
	for _, i := range l.StandsWithin(half) {
		p := l.Parking[i].Position
		if m := calc.HaversineNM(pos.Lat, pos.Lon, p.Lat, p.Lon) * 1852; m <= bestM && a.blockedBy(i, half, req.Owner) == "" {
			best, bestM = i, m
		}
	}
	a.mu.Unlock()
	if best < 0 || a.Occupy(best, req.Owner, half) != nil {
		return -1, ErrNoStand
	}
	a.SetOffBlock(req.Owner, req.OffBlock)
	return best, nil
}

// pierLoad is how full each stand's pier is (0–1): the share of the
// stands with its label's letters ("C" for C17) that we hold.
func (a *StandAllocator) pierLoad() func(int) float64 {
	l := a.g.Layout
	pier := func(i int) string {
		s := strings.ToUpper(l.Parking[i].Label())
		if l.Parking[i].LabelText != "" {
			// A free-text label ("H17-1", "1B A380"): its leading letters.
			return s[:len(s)-len(strings.TrimLeftFunc(s, func(r rune) bool { return r >= 'A' && r <= 'Z' }))]
		}
		return strings.TrimRightFunc(s, func(r rune) bool { return r >= '0' && r <= '9' })
	}
	total, held := map[string]int{}, map[string]int{}
	for i := range l.Parking {
		total[pier(i)]++
	}
	a.mu.Lock()
	for i := range a.reserved {
		if a.valid(i) {
			held[pier(i)]++
		}
	}
	a.mu.Unlock()
	return func(i int) float64 {
		p := pier(i)
		if total[p] == 0 {
			return 0
		}
		return float64(held[p]) / float64(total[p])
	}
}

// rank orders stands by taxi-in length from the runway's best exit. Only
// the standRankCandidates nearest the runway are routed; the rest follow by
// an estimate from their distance. Without a runway the order is random
// (by index without the spread). Either way a stand next to one whose
// aircraft is due off near offBlock pays pushConflict, and extra (nil:
// none) is added in meters.
func (a *StandAllocator) rank(stands []int, runwayEnd string, offBlock time.Time, extra func(int) float64) []int {
	out := slices.Clone(stands)
	pen := map[int]float64{}
	a.mu.Lock()
	for _, i := range out {
		pen[i] = a.pushConflict(i, offBlock) + a.neighbourPenalty(i)
	}
	a.mu.Unlock()
	if extra != nil {
		for _, i := range out {
			pen[i] += extra(i)
		}
	}
	if runwayEnd == "" {
		// No runway to rank by: any suitable stand (the first by index was
		// always LKPR A1).
		if a.spread > 0 {
			a.mu.Lock()
			a.rng.Shuffle(len(out), func(x, y int) { out[x], out[y] = out[y], out[x] })
			a.mu.Unlock()
		}
		sort.SliceStable(out, func(x, y int) bool { return pen[out[x]] < pen[out[y]] })
		return out
	}
	l := a.g.Layout
	rwy, _, ok := l.RunwayEnd(runwayEnd)
	if !ok {
		return out
	}
	mid := airport.LatLon{Lat: (rwy.Primary.Threshold.Lat + rwy.Secondary.Threshold.Lat) / 2, Lon: (rwy.Primary.Threshold.Lon + rwy.Secondary.Threshold.Lon) / 2}
	cost := map[int]float64{}
	for _, i := range out {
		cost[i] = standTaxiEstimate * localDist(mid, l.Parking[i].Position)
	}
	sort.SliceStable(out, func(x, y int) bool { return cost[out[x]] < cost[out[y]] })
	routed, longest := map[int]bool{}, 0.0
	for _, i := range out[:min(len(out), standRankCandidates)] {
		if l, ok := a.taxiInNow(runwayEnd, i); ok && l >= 0 {
			cost[i], routed[i] = l, true
			longest = math.Max(longest, l)
		}
	}
	// A stand not routed is no nearer than the longest routed taxi-in.
	for _, i := range out {
		if !routed[i] {
			cost[i] = math.Max(cost[i], longest)
		}
	}
	for _, i := range out {
		cost[i] += pen[i]
	}
	sort.SliceStable(out, func(x, y int) bool { return cost[out[x]] < cost[out[y]] })
	// Not always the very best: the stands nearly as close (as a stand
	// controller allocates, or a schedule's gates) in random order first,
	// the least penalised of them first as without a runway. A draw alone
	// put a fuller pier's stand ahead of an emptier one's, and LKPR's first
	// eight gates went seven to C now and then (TestStandsSpreadOverPiers).
	if a.spread > 0 && len(out) > 1 {
		limit := cost[out[0]]*(1+a.spread) + StandSpreadMeters
		n := 0
		for n < len(out) && cost[out[n]] <= limit {
			n++
		}
		a.mu.Lock()
		a.rng.Shuffle(n, func(x, y int) { out[x], out[y] = out[y], out[x] })
		a.mu.Unlock()
		sort.SliceStable(out[:n], func(x, y int) bool { return pen[out[x]] < pen[out[y]] })
	}
	return out
}

// ReserveRoute records the taxi route owner is about to follow and returns
// the other owners whose reserved routes share a node with it (a first,
// warning-only version of segment reservation). A new reservation replaces
// the owner's previous one.
func (a *StandAllocator) ReserveRoute(owner string, nodes []airport.NodeID) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	mine := map[airport.NodeID]bool{}
	for _, n := range nodes {
		mine[n] = true
	}
	var clash []string
	for other, route := range a.routes {
		if other == owner {
			continue
		}
		if slices.ContainsFunc(route, func(n airport.NodeID) bool { return mine[n] }) {
			clash = append(clash, other)
		}
	}
	sort.Strings(clash)
	a.routes[owner] = slices.Clone(nodes)
	return clash
}

// ReleaseRoute drops owner's taxi route reservation.
func (a *StandAllocator) ReleaseRoute(owner string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.routes, owner)
}

// Scan asks the simulator for every aircraft (AI and the user) around the
// airport; Handle turns the answers into detected stand occupants.
func (a *StandAllocator) Scan() error {
	if a.client == nil {
		return ErrNotConnected
	}
	if !a.registered {
		for i, v := range []struct{ name, unit string }{
			{"PLANE LATITUDE", "degrees"}, {"PLANE LONGITUDE", "degrees"}, {"SIM ON GROUND", "bool"},
			{"GROUND VELOCITY", "knots"}, {"WING SPAN", "feet"},
		} {
			if err := a.client.AddToDataDefinition(a.defBase, v.name, v.unit, types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(i)); err != nil {
				return err
			}
		}
		a.registered = true
	}
	if err := a.client.RequestDataOnSimObjectType(a.reqBase+standReqAircraft, a.defBase, a.radius, types.SIMCONNECT_SIMOBJECT_TYPE_AIRCRAFT); err != nil {
		return err
	}
	return a.client.RequestDataOnSimObjectType(a.reqBase+standReqUser, a.defBase, 0, types.SIMCONNECT_SIMOBJECT_TYPE_USER)
}

// Handle consumes the allocator's scan answers; it reports whether msg was
// one of them.
func (a *StandAllocator) Handle(msg engine.Message) bool {
	if msg.SIMCONNECT_RECV == nil || types.SIMCONNECT_RECV_ID(msg.DwID) != types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA_BYTYPE {
		return false
	}
	d := msg.AsSimObjectDataBType()
	req := uint32(d.DwRequestID)
	if req != a.reqBase+standReqAircraft && req != a.reqBase+standReqUser {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if d.DwOutOf > 0 {
		a.partial[req] = append(a.partial[req], scanned{object: uint32(d.DwObjectID), data: *engine.CastDataAs[standScanData](&d.DwData), user: req == a.reqBase+standReqUser})
	}
	if d.DwOutOf == 0 || d.DwEntryNumber >= d.DwOutOf { // entries count from 1
		a.lastScan[req] = a.partial[req]
		delete(a.partial, req)
		a.detect()
	}
	return true
}

// detect rebuilds the detected occupants from the latest scans: an aircraft
// on the ground, below StandDetectKts, within a stand's RADIUS of it holds
// the nearest such stand.
func (a *StandAllocator) detect() {
	l := a.g.Layout
	a.detected = map[int]Occupant{}
	seen := map[uint32]bool{}
	for _, list := range a.lastScan {
		for _, s := range list {
			if seen[s.object] || s.data.OnGround < 0.5 || s.data.GroundSpeedKt > StandDetectKts {
				continue
			}
			seen[s.object] = true
			pos := airport.LatLon{Lat: s.data.Lat, Lon: s.data.Lon}
			best, bestD := -1, math.Inf(1)
			for _, p := range l.Parking {
				if p.Size() == airport.StandNone {
					continue
				}
				if d := localDist(pos, p.Position); d < p.Radius && d < bestD {
					best, bestD = p.Index, d
				}
			}
			if best < 0 {
				continue
			}
			half := s.data.WingSpanFt * 0.3048 / 2
			if half <= 0 {
				half = DefaultHalfSpanMeters
			}
			a.detected[best] = Occupant{Detected: true, ObjectID: s.object, HalfSpan: half, User: s.user}
		}
	}
}

// observe takes the aircraft on the ground at the airport from a
// TrafficPicture, in place of a Scan of its own.
func (a *StandAllocator) observe(list []scanned) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lastScan = map[uint32][]scanned{a.reqBase + standReqAircraft: list}
	a.detect()
}

// TakenFrom is what now keeps owner, whose aircraft is object (0: not yet
// known), off the stand it holds ("" if nothing): another aircraft detected
// on it, or on an overlapping stand in the way. A reservation does not stop
// MSFS AI or the user parking there: an arrival reserves its stand long
// before it lands (#479).
func (a *StandAllocator) TakenFrom(stand int, owner string, object uint32) string {
	if !a.valid(stand) {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	l := a.g.Layout
	half := DefaultHalfSpanMeters
	if o, ok := a.reserved[stand]; ok && o.Owner == owner && o.HalfSpan > 0 {
		half = o.HalfSpan
	}
	if d, ok := a.detected[stand]; ok && d.ObjectID != object {
		return fmt.Sprintf("%s holds %s", d.describe(), l.Parking[stand].Label())
	}
	// Held for the user aircraft (its ATC gave it this stand, #739): taken.
	if o, ok := a.reserved[stand]; ok && o.Owner != owner && o.Owner == PlayerStandOwner {
		return fmt.Sprintf("held for the user aircraft (%s)", l.Parking[stand].Label())
	}
	for _, c := range l.ParkingConflicts(stand) {
		d, ok := a.detected[c]
		if !ok || d.ObjectID == object {
			continue
		}
		if half+d.HalfSpan+StandWingtipClearanceMeters > localDist(l.Parking[stand].Position, l.Parking[c].Position) {
			return fmt.Sprintf("%s on %s is in the way", d.describe(), l.Parking[c].Label())
		}
	}
	return ""
}

// pushConflict is what taking stand costs an aircraft due off it at
// offBlock, in meters of taxi-in: StandPushConflictMeters for each
// reserved stand within StandPushNeighbourMeters whose aircraft is due off
// at the same time, less as the times are further apart, nothing from
// StandPushConflictWindow. a.mu is held.
// neighbourPenalty is StandNeighbourMeters for a stand next to one of
// ours (reserved), 0 otherwise (a.mu held). Aircraft detected are left
// out: the jetway placeholders stand on every gate.
func (a *StandAllocator) neighbourPenalty(stand int) float64 {
	l := a.g.Layout
	p := l.Parking[stand]
	for j := range a.reserved {
		if j == stand || !a.valid(j) {
			continue
		}
		q := l.Parking[j]
		if localDist(p.Position, q.Position)-p.Radius-q.Radius < StandNeighbourGapMeters {
			return StandNeighbourMeters
		}
	}
	return 0
}

func (a *StandAllocator) pushConflict(stand int, offBlock time.Time) float64 {
	if offBlock.IsZero() {
		return 0
	}
	l := a.g.Layout
	pen := 0.0
	for j, o := range a.reserved {
		if j == stand || o.OffBlock.IsZero() || !a.valid(j) {
			continue
		}
		if localDist(l.Parking[stand].Position, l.Parking[j].Position) > StandPushNeighbourMeters {
			continue
		}
		dt := o.OffBlock.Sub(offBlock).Abs()
		if dt < StandPushConflictWindow {
			pen += StandPushConflictMeters * (1 - float64(dt)/float64(StandPushConflictWindow))
		}
	}
	return pen
}

// SetOffBlock records when owner's aircraft is due off the stands it holds
// (StandRequirements.OffBlock): a turnaround's departure time once it is
// known, or a delay.
func (a *StandAllocator) SetOffBlock(owner string, t time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, o := range a.reserved {
		if o.Owner == owner {
			o.OffBlock = t
			a.reserved[i] = o
		}
	}
}

// Transfer passes every stand held by fromOwner to toOwner: a turnaround,
// the arrival's aircraft staying on its stand as the departure (#470). The
// aircraft detected there is then the new owner's own, not in the way:
// releasing the arrival's stand and occupying it for the departure failed
// with ErrStandTaken ("aircraft N holds A4").
func (a *StandAllocator) Transfer(fromOwner, toOwner string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, o := range a.reserved {
		if o.Owner == fromOwner {
			o.Owner = toOwner
			a.reserved[i] = o
		}
	}
	delete(a.routes, fromOwner)
}

// PlayerStandOwner owns the stand held for the user aircraft (its ATC
// gave it one): an arrival of ours holding it before it lands is moved.
const PlayerStandOwner = "Player"

// TaxiIn is the taxi-in from runwayEnd's best exit to stand, in meters
// (-1 none), worked out once (bestExit) and kept.
func (a *StandAllocator) TaxiIn(runwayEnd string, stand int) float64 {
	k := fmt.Sprintf("%s %d", runwayEnd, stand)
	a.taxiInMu.Lock()
	l, ok := a.taxiIn[k]
	a.taxiInMu.Unlock()
	if ok {
		return l
	}
	l = -1
	if x, r, err := bestExit(a.g, runwayEnd, stand, airport.RouteOptions{}, exitReach{}); err == nil && r != nil {
		l = r.Length
		// Back along the runway (#1563): after every stand a taxiway reaches.
		if rwy, _, ok := a.g.Layout.RunwayEnd(runwayEnd); ok {
			if _, back := backtrackClear(a.g, r, x, rwy); back {
				l += StandBacktrackPenaltyMeters
			}
		}
	}
	a.taxiInMu.Lock()
	if a.taxiIn == nil {
		a.taxiIn = map[string]float64{}
	}
	a.taxiIn[k] = l
	a.taxiInMu.Unlock()
	return l
}

// WarmTaxiIn works out every stand's taxi-in from each of runwayEnds
// (TaxiIn) now, for a host to run in the background as an airport loads,
// so no arrival's spawn has to. Meanwhile the ranking uses those already
// known and leaves the rest by distance, rather than work them out on the
// caller's goroutine (live, LKPR: the first arrival's spawn, 206 ms).
func (a *StandAllocator) WarmTaxiIn(runwayEnds []string) {
	a.taxiInMu.Lock()
	if a.warming == nil {
		a.warming = map[string]bool{}
	}
	for _, end := range runwayEnds {
		a.warming[end] = true
	}
	a.taxiInMu.Unlock()
	for _, end := range runwayEnds {
		for i := range a.g.Layout.Parking {
			a.TaxiIn(end, i)
			// A host on one thread with no preemption (WASM) runs its tick
			// only when this lets it (#1233: LFPG held for 2 min).
			runtime.Gosched()
		}
		a.taxiInMu.Lock()
		delete(a.warming, end)
		a.taxiInMu.Unlock()
	}
}

// taxiInNow is TaxiIn, but while WarmTaxiIn works runwayEnd out only a
// value already known (ok false otherwise).
func (a *StandAllocator) taxiInNow(runwayEnd string, stand int) (float64, bool) {
	a.taxiInMu.Lock()
	l, known := a.taxiIn[fmt.Sprintf("%s %d", runwayEnd, stand)]
	warming := a.warming[runwayEnd]
	a.taxiInMu.Unlock()
	if known {
		return l, true
	}
	if warming {
		return 0, false
	}
	return a.TaxiIn(runwayEnd, stand), true
}
