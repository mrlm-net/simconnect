package traffic

import (
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// parkedNight and parkedNoon are one operating day at LKPR (UTC+1 in
// winter): 04:00 and 13:00 local.
var (
	parkedNight = time.Date(2026, 1, 14, 3, 0, 0, 0, time.UTC)
	parkedNoon  = time.Date(2026, 1, 14, 12, 0, 0, 0, time.UTC)
)

// TestParkedDeterministic: the same airport, seed and time draw the same
// aircraft; another day draws others.
func TestParkedDeterministic(t *testing.T) {
	g := lkprGraph(t)
	cfg, o := DefaultScheduleConfig(), DefaultParkedOptions()
	a := ParkedAt(g, cfg, o, nil, parkedNight)
	b := ParkedAt(g, cfg, o, nil, parkedNight)
	if len(a) == 0 {
		t.Fatal("no aircraft parked at LKPR at night")
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("the same airport and time drew different aircraft")
	}
	c := ParkedAt(g, cfg, o, nil, parkedNight.Add(24*time.Hour))
	if reflect.DeepEqual(a, c) {
		t.Error("the next day drew the same aircraft")
	}
	o.Seed = 7
	if reflect.DeepEqual(a, ParkedAt(g, cfg, o, nil, parkedNight)) {
		t.Error("another seed drew the same aircraft")
	}
}

// TestParkedFitsTheStands holds at every test airport: each type fits its
// stand (half span within the radius, the allocator's rule), no two are in
// each other's way, each stand size keeps its reserve free, nothing parks
// on a fuel or vehicle spot, freighters only on cargo stands and airliners'
// passengers never there.
func TestParkedFitsTheStands(t *testing.T) {
	cfg, o := DefaultScheduleConfig(), DefaultParkedOptions()
	for _, icao := range testAirports {
		t.Run(icao, func(t *testing.T) {
			g := airportGraph(t, icao)
			l := g.Layout
			list := ParkedAt(g, cfg, o, nil, parkedNight)
			if len(list) == 0 {
				t.Fatalf("no aircraft parked at %s", icao)
			}
			alloc := NewStandAllocator(nil, g)
			sizes, taken := map[airport.StandSize]int{}, map[airport.StandSize]int{}
			for _, p := range l.Parking {
				if p.Size() != airport.StandNone {
					sizes[p.Size()]++
				}
			}
			cargo := map[string]bool{}
			for _, a := range cfg.Airlines {
				cargo[a.ICAO] = a.Cargo
			}
			for _, p := range list {
				s := l.Parking[p.Stand]
				if s.Size() == airport.StandNone {
					t.Errorf("%s parked on %s, not a stand", p.Type, p.Label)
				}
				if p.Type == "" || p.HalfSpan > s.Radius {
					t.Errorf("%q (half span %.1f m) on %s of radius %.1f m", p.Type, p.HalfSpan, p.Label, s.Radius)
				}
				if p.HalfSpan != StandHalfSpan(p.Type) {
					t.Errorf("%s held for %.1f m, its half span is %.1f m", p.Label, p.HalfSpan, StandHalfSpan(p.Type))
				}
				if err := alloc.Occupy(p.Stand, p.Owner(), p.HalfSpan); err != nil {
					t.Errorf("%s %s: %v", p.Label, p.Type, err)
				}
				if (p.Use == ParkedCargo) != cargo[p.Airline] && p.Airline != "" && (p.Use == ParkedCargo || cargo[p.Airline]) {
					t.Errorf("%s %s of %s on a %s stand", p.Label, p.Type, p.Airline, p.Use)
				}
				if p.Registration == "" {
					t.Errorf("%s: no registration", p.Label)
				}
				taken[s.Size()]++
			}
			for s, n := range taken {
				if limit := int(math.Floor(float64(sizes[s]) * (1 - o.Reserve))); n > limit {
					t.Errorf("%d %s stands taken of %d, at most %d", n, s, sizes[s], limit)
				}
			}
			t.Logf("%s: %d parked of %d stands", icao, len(list), sizes[airport.StandSmall]+sizes[airport.StandMedium]+sizes[airport.StandHeavy])
		})
	}
}

// TestParkedFollowsTheHour: the aprons are fuller at night than at noon,
// and the noon aircraft are night ones still standing (the same day: a
// stand's draw is the day's).
func TestParkedFollowsTheHour(t *testing.T) {
	g := lkprGraph(t)
	cfg, o := DefaultScheduleConfig(), DefaultParkedOptions()
	night := ParkedAt(g, cfg, o, nil, parkedNight)
	noon := ParkedAt(g, cfg, o, nil, parkedNoon)
	if len(noon) >= len(night) {
		t.Fatalf("%d parked at noon, %d at night", len(noon), len(night))
	}
	// Each stand draws its aircraft once a day: whatever stands at noon is
	// what stood there at night, unless a neighbour drawn before it kept it
	// off then.
	byStand := map[int]ParkedAircraft{}
	for _, p := range night {
		byStand[p.Stand] = p
	}
	same := 0
	for _, p := range noon {
		if n, ok := byStand[p.Stand]; ok {
			if n != p {
				t.Errorf("%s: %s %s at night, %s %s at noon", p.Label, n.Airline, n.Type, p.Airline, p.Type)
			}
			same++
		}
	}
	if same < len(noon)*9/10 {
		t.Errorf("%d of the %d aircraft at noon stood there at night", same, len(noon))
	}
}

// TestParkedOff: no fill, no aircraft.
func TestParkedOff(t *testing.T) {
	o := DefaultParkedOptions()
	o.Fill = nil
	if got := ParkedAt(lkprGraph(t), DefaultScheduleConfig(), o, nil, parkedNight); len(got) != 0 {
		t.Errorf("%d parked with no fill", len(got))
	}
}

// TestParkedRemoteFirst: with the jetways known, the stands without one
// fill up more than the jetway gates (DefaultParkedOptions), and the
// low-cost airlines stand there more than the network ones.
func TestParkedRemoteFirst(t *testing.T) {
	g := lkprGraph(t)
	l := g.Layout
	var gates []int
	for i, p := range l.Parking {
		if p.IsGate() {
			gates = append(gates, i)
		}
	}
	bridged := gates[:len(gates)/2]
	o := DefaultParkedOptions()
	o.Reserve = 0
	use := map[string][2]int{}
	for d := range 20 {
		for _, p := range ParkedAt(g, DefaultScheduleConfig(), o, bridged, parkedNight.Add(time.Duration(d)*24*time.Hour)) {
			if p.Use != ParkedGate && p.Use != ParkedRemote {
				continue
			}
			n := use[p.Use]
			n[0]++
			if RemoteStands(p.Type, p.Airline) {
				n[1]++
			}
			use[p.Use] = n
		}
	}
	share := func(u string) float64 {
		var n int
		for _, i := range gates {
			if slices.Contains(bridged, i) == (u == ParkedGate) {
				n++
			}
		}
		return float64(use[u][0]) / float64(n*20)
	}
	if share(ParkedRemote) <= share(ParkedGate) {
		t.Errorf("remote stands %.2f full, jetway gates %.2f", share(ParkedRemote), share(ParkedGate))
	}
	lc := func(u string) float64 { return float64(use[u][1]) / math.Max(1, float64(use[u][0])) }
	if lc(ParkedRemote) <= lc(ParkedGate) {
		t.Errorf("low-cost share: %.2f on remote stands, %.2f at jetway gates", lc(ParkedRemote), lc(ParkedGate))
	}
}

// TestParkedHoldTheirStands: the allocator never gives a flight of ours a
// stand a parked aircraft stands on (or one it is in the way of) while
// another fits; Occupy refuses it; only when nothing else is free does a
// parked aircraft give its stand up (Yielded), never two flights one.
func TestParkedHoldTheirStands(t *testing.T) {
	g := lkprGraph(t)
	l := g.Layout
	alloc := NewStandAllocator(&eventClient{}, g)
	list := ParkedAt(g, DefaultScheduleConfig(), DefaultParkedOptions(), nil, parkedNight)
	placed := alloc.Park(list)
	if len(placed) != len(list) {
		t.Fatalf("%d of %d placed on an empty apron", len(placed), len(list))
	}
	parked := map[int]bool{}
	for _, p := range placed {
		parked[p.Stand] = true
	}
	if err := alloc.Occupy(placed[0].Stand, "CSA1", 17); !errors.Is(err, ErrStandTaken) {
		t.Errorf("occupied %s with a parked aircraft on it: %v", placed[0].Label, err)
	}
	if o, ok := alloc.Occupancy()[placed[0].Stand]; !ok || !o.Parked {
		t.Errorf("occupancy of %s: %+v %v, want parked", placed[0].Label, o, ok)
	}
	// Narrow-bodies until the apron is full.
	got := map[int]string{}
	yielded := 0
	for n := 0; ; n++ {
		owner := "TST" + string(rune('A'+n/26)) + string(rune('A'+n%26))
		s, err := alloc.Assign(StandRequirements{Owner: owner, HalfSpan: 17})
		if err != nil {
			break
		}
		if who, ok := got[s]; ok {
			t.Fatalf("%s given %s, held by %s", owner, l.Parking[s].Label(), who)
		}
		got[s] = owner
		y := alloc.Yielded()
		if parked[s] && len(y) == 0 {
			t.Fatalf("%s given %s with a parked aircraft on it", owner, l.Parking[s].Label())
		}
		for _, p := range y {
			if !slices.ContainsFunc(placed, func(q ParkedAircraft) bool { return q == p }) {
				t.Errorf("yielded %+v, never parked", p)
			}
			delete(parked, p.Stand)
		}
		if len(y) > 0 && yielded == 0 {
			// The first to yield: no stand without a parked aircraft was free.
			for _, i := range l.SuitableStands(17) {
				if alloc.Free(i, 17) {
					t.Errorf("%s yielded with %s free", owner, l.Parking[i].Label())
				}
			}
		}
		yielded += len(y)
		if n > 500 {
			t.Fatal("no end")
		}
	}
	if yielded == 0 {
		t.Error("no parked aircraft gave its stand up for a full apron")
	}
	// Whatever stays parked is where no flight of ours is.
	for _, p := range alloc.Parked() {
		if who, ok := got[p.Stand]; ok {
			t.Errorf("%s parked on %s, given to %s", p.Type, p.Label, who)
		}
	}
	t.Logf("%d flights given a stand, %d parked aircraft towed off, %d still parked", len(got), yielded, len(alloc.Parked()))
}

// TestParkSkipsTakenStands: parking after flights hold stands leaves
// those and the stands in their way alone.
func TestParkSkipsTakenStands(t *testing.T) {
	g := lkprGraph(t)
	list := ParkedAt(g, DefaultScheduleConfig(), DefaultParkedOptions(), nil, parkedNight)
	alloc := NewStandAllocator(&eventClient{}, g)
	held := list[0].Stand
	if err := alloc.Occupy(held, "CSA2", 17); err != nil {
		t.Fatal(err)
	}
	placed := alloc.Park(list)
	if len(placed) != len(list)-1 {
		t.Errorf("%d of %d placed, one stand held", len(placed), len(list))
	}
	for _, p := range placed {
		if p.Stand == held {
			t.Errorf("parked on %s, held by CSA2", p.Label)
		}
	}
	// Unparked (towed away, or to become a departure): only parked aircraft, if any,
	// are then in its way.
	last := placed[len(placed)-1]
	if p, ok := alloc.Unpark(last.Stand); !ok || p != last {
		t.Errorf("unpark %s: %+v %v", last.Label, p, ok)
	}
	if _, ok := alloc.Unpark(last.Stand); ok {
		t.Errorf("%s unparked twice", last.Label)
	}
	if !alloc.FreeOrParked(last.Stand, last.HalfSpan) {
		t.Errorf("%s held by a flight once unparked", last.Label)
	}
	if err := alloc.Occupy(last.Stand, "CSA3", last.HalfSpan); err != nil && alloc.Free(last.Stand, last.HalfSpan) {
		t.Errorf("%s free, not occupied: %v", last.Label, err)
	}
}
