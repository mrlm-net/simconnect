package traffic

import (
	"hash/fnv"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Parked aircraft: the aircraft standing on an airport's stands
// that no flight of ours flies, so an apron is never empty between the
// turnarounds: night stops, spare aircraft, aircraft on a long turn, a
// freighter waiting for the evening, the business jets on the GA ramp.
//
// THEY ARE THE ENGINE'S. Which stands hold one, of which type and airline,
// is drawn here, from the airport's own stands and the schedule's
// airlines, the same tables a flight there is drawn from; the stand
// allocator holds those stands (StandAllocator.Park), so no flight of ours
// is ever given one. A client renders the list (no simulator object
// exists: nothing moves, nothing is scanned).
//
// DETERMINISTIC PER AIRPORT AND TIME. Each stand draws its own numbers from
// the airport, the operating day and its label: who stands on it that day,
// and how likely it is taken (its rank). The share of stands taken follows
// the local hour (ParkedOptions.Hours), so the set at a busier hour is a
// subset of the set at a quieter one the same day: an aircraft on a stand
// at 14:00 is the one there at 02:00.

// Stand uses a parked aircraft is drawn for (ParkedOptions.Fill).
const (
	ParkedGate     = "gate"     // an airliner stand (GATE type) with a jetway, or any where the jetways are not known
	ParkedRemote   = "remote"   // an airliner stand without a jetway
	ParkedCargo    = "cargo"    // a cargo ramp
	ParkedGA       = "ga"       // a GA ramp or dock
	ParkedMilitary = "military" // a military ramp
)

// ParkedAircraft is one aircraft parked on a stand.
type ParkedAircraft struct {
	Stand int    `json:"stand"` // parking index
	Label string `json:"label"`
	// Use is what the stand is (ParkedGate, ParkedRemote, ...).
	Use string `json:"use"`
	// Type is the ICAO type designator ("A320").
	Type string `json:"type"`
	// Airline is the ICAO airline code; "" a private or business aircraft.
	Airline string `json:"airline,omitempty"`
	// Registration is the airframe's (fictional) registration, without the
	// hyphen: what it calls by if it ever departs.
	Registration string `json:"registration"`
	// HalfSpan is the half span the allocator holds the stand for, meters.
	HalfSpan float64 `json:"halfSpan"`
	// Rank orders the stand's draw (0–1): parked while the hour's share of
	// its use is above it. Lower stays longer.
	Rank float64 `json:"rank"`
}

// Owner is the stand allocator owner a parked aircraft holds its stand
// as: never a call sign (those have no space).
func (p ParkedAircraft) Owner() string { return ParkedOwnerPrefix + p.Label }

// ParkedOwnerPrefix starts the owner of every parked aircraft's stand.
const ParkedOwnerPrefix = "PARKED "

// IsParkedOwner reports whether owner is a parked aircraft's.
func IsParkedOwner(owner string) bool { return strings.HasPrefix(owner, ParkedOwnerPrefix) }

// ParkedOptions steer ParkedAt.
type ParkedOptions struct {
	// Fill is the share of each use's stands taken at the hour of the most
	// (Hours 1), by use; a use left out takes none.
	Fill map[string]float64 `json:"fill"`
	// Hours scales Fill by the airport's local hour (0–23): the aprons are
	// fullest at night, emptiest in the day's waves.
	Hours [24]float64 `json:"hours"`
	// Reserve is the share of each stand size (small, medium, heavy) never
	// taken by a parked aircraft: left for the traffic.
	Reserve float64 `json:"reserve"`
	// Seed varies the draw; the same seed, airport and time draw the same.
	Seed uint64 `json:"seed"`
	// DayStartHour is the local hour an operating day begins at: the
	// aircraft drawn change from one day to the next there.
	DayStartHour int `json:"dayStartHour"`
	// SameDay: the operating day is not the date: the same aircraft on
	// every date, Seed varying them (#1763).
	SameDay bool `json:"sameDay,omitempty"`
}

// DefaultParkedOptions are the shipped values: about half the airliner
// stands taken at night, a third in the day, remote stands fuller than
// jetway gates (the gates are kept for the turnarounds), no military.
func DefaultParkedOptions() ParkedOptions {
	return ParkedOptions{
		Fill: map[string]float64{ParkedGate: 0.5, ParkedRemote: 0.65, ParkedCargo: 0.55, ParkedGA: 0.5, ParkedMilitary: 0},
		Hours: [24]float64{
			1, 1, 1, 1, 1, 0.95, // 00–05: the night stops
			0.8, 0.65, 0.6, 0.6, 0.6, 0.6, // 06–11: the morning wave gone
			0.6, 0.6, 0.6, 0.6, 0.6, 0.65, // 12–17
			0.7, 0.75, 0.8, 0.85, 0.9, 0.95, // 18–23: coming back for the night
		},
		Reserve:      0.3,
		DayStartHour: 3,
	}
}

// parkedLightRadiusM: a GA stand smaller than this takes a light aircraft
// (VFRTypes), a larger one a business aircraft (BusinessTypes) or, if it
// fits one, an airliner of the airport's airlines.
const parkedLightRadiusM = 9.0

// parkedBusinessRadiusM: a GA stand no airline is named on and smaller
// than this takes a business aircraft; a larger one an aircraft of the
// airport's airlines first (a GA ramp sized for airliners).
const parkedBusinessRadiusM = 20.0

// parkedMinFill: a type that fills less of its stand's radius than this
// share is drawn rarely (parkedSmallWeight): a turboprop on a wide-body
// stand happens, but not as often as a wide-body.
const (
	parkedMinFill     = 0.55
	parkedSmallWeight = 0.15
)

// StandUse is what stand i is for a parked aircraft (ParkedGate, ...),
// "" for a spot nothing parks on. bridged are the stands with a jetway
// where known (nil: not known, every airliner stand is a gate).
func StandUse(l *airport.Layout, i int, bridged []int) string {
	p := l.Parking[i]
	if p.Size() == airport.StandNone {
		return ""
	}
	switch p.Type {
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_RAMP_CARGO:
		return ParkedCargo
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_RAMP_MIL_CARGO, types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_RAMP_MIL_COMBAT:
		return ParkedMilitary
	}
	if p.IsGate() {
		if len(bridged) > 0 && !slices.Contains(bridged, i) {
			return ParkedRemote
		}
		return ParkedGate
	}
	return ParkedGA
}

// ParkedAt draws the aircraft parked on g's stands at time at: deterministic
// for the airport, the seed and the operating day, the share of stands
// taken by the local hour. cfg gives the airlines and types (the schedule's
// config, DefaultScheduleConfig); bridged the stands with a jetway where
// known. No two overlap or stand in each other's pushback way (the stand
// allocator's rule); none is drawn where no type fits. Sorted by stand.
func ParkedAt(g *airport.Graph, cfg ScheduleConfig, o ParkedOptions, bridged []int, at time.Time) []ParkedAircraft {
	l := g.Layout
	if l == nil || len(l.Parking) == 0 {
		return nil
	}
	ref := airport.LatLon{Lat: l.Latitude, Lon: l.Longitude}
	hour := LocalHour(l.ICAO, ref, at)
	scale := o.Hours[hour]
	day := operatingDay(l.ICAO, ref, at, o.DayStartHour)
	if o.SameDay {
		day = standStream(l.ICAO, "")
	}

	// Who flies here, as the schedule weighs it.
	sch := scheduler{cfg: cfg, airports: map[string]ScheduleAirport{}}
	for _, a := range cfg.Airports {
		sch.airports[a.ICAO] = a
	}
	focus, _ := sch.focusAirport(l.ICAO, l)
	known := map[string]bool{}
	for _, a := range cfg.Airlines {
		known[strings.ToUpper(a.ICAO)] = true
	}
	focus.Carriers = standCarriers(cfg, l, known, focus.region())
	shares := standShares(l)
	airlines := append(slices.Clone(cfg.Airlines), focus.Carriers...)
	weights := sch.airlineWeights(focus, shares)

	// Every stand's own draw, then the stands in rank order.
	var cands []ParkedAircraft
	classes := map[airport.StandSize]int{}
	for i, p := range l.Parking {
		use := StandUse(l, i, bridged)
		if use == "" {
			continue
		}
		classes[p.Size()]++
		rng := rand.New(rand.NewPCG(day^o.Seed, standStream(l.ICAO, p.Label())))
		rank := rng.Float64()
		if rank >= o.Fill[use]*scale {
			continue
		}
		typ, airline, ok := parkedType(rng, cfg, p, use, airlines, weights, focus.RunwayM)
		if !ok {
			continue
		}
		cands = append(cands, ParkedAircraft{Stand: i, Label: p.Label(), Use: use, Type: typ, Airline: airline,
			Registration: VFRRegistration(l.ICAO, rng), HalfSpan: StandHalfSpan(typ), Rank: rank})
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].Rank < cands[j].Rank })
	// At most 1-Reserve of each size, none in another's way.
	limit := map[airport.StandSize]int{}
	for s, n := range classes {
		limit[s] = int(math.Floor(float64(n) * (1 - math.Max(0, math.Min(1, o.Reserve)))))
	}
	alloc := NewStandAllocator(nil, g)
	taken := map[airport.StandSize]int{}
	var out []ParkedAircraft
	for _, c := range cands {
		size := l.Parking[c.Stand].Size()
		if taken[size] >= limit[size] {
			continue
		}
		if alloc.Occupy(c.Stand, c.Owner(), c.HalfSpan) != nil {
			continue
		}
		taken[size]++
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Stand < out[j].Stand })
	return out
}

// operatingDay is the seed of the airport's operating day at t: the local
// date, the day starting at dayStart (local hour).
func operatingDay(icao string, ref airport.LatLon, t time.Time, dayStart int) uint64 {
	var local time.Time
	if z := AirportZone(icao, ref); z != nil {
		local = t.In(z)
	} else {
		local = t.Add(time.Duration(ref.Lon / 15 * float64(time.Hour))).UTC()
	}
	local = local.Add(-time.Duration(dayStart) * time.Hour)
	y, m, d := local.Date()
	h := fnv.New64a()
	h.Write([]byte(icao))
	return h.Sum64() ^ uint64(y*10000+int(m)*100+d)*0x9e3779b97f4a7c15
}

// standStream is a stand's own random stream: its airport and label, so a
// stand draws the same whatever the other stands of the layout are.
func standStream(icao, label string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(icao + " " + label))
	return h.Sum64()
}

// airlineWeights are each airline's weight at focus (the config's, then
// focus.Carriers), as flight draws one: a base eightfold, presence on the
// stands (homeWeight), the region, and a fleet that fits the runway.
func (g *scheduler) airlineWeights(focus ScheduleAirport, shares map[string]float64) []float64 {
	prefix := focus.region()
	var weights []float64
	for _, a := range g.cfg.Airlines {
		w := a.Weight
		switch {
		case focus.basedHere(a):
			w *= 8
		case shares[a.ICAO] > 0:
			w *= homeWeight(shares[a.ICAO])
		case !contains(a.Regions, prefix) && !contains(a.Regions, "*"):
			w = 0
		}
		if !g.fitsRunway(a, focus.RunwayM) {
			w = 0
		}
		weights = append(weights, w)
	}
	for _, a := range focus.Carriers {
		w := a.Weight * homeWeight(shares[a.ICAO])
		if !g.fitsRunway(a, focus.RunwayM) {
			w = 0
		}
		weights = append(weights, w)
	}
	return weights
}

// parkedType draws who stands on stand p of use: an airline's type that
// fits the stand (the stand's own airlines first, cargo airlines on a
// cargo ramp, low-cost airlines more often on remote stands), on a GA
// ramp a light or business aircraft, or an airliner where the ramp is an
// airliner's size. ok false when nothing fits.
func parkedType(rng *rand.Rand, cfg ScheduleConfig, p airport.Parking, use string, airlines []Airline, weights []float64, runwayM float64) (typ, airline string, ok bool) {
	private := use == ParkedGA && len(p.Airlines) == 0
	if private && p.Radius < parkedLightRadiusM {
		t := pickGA(rng, p.Radius, vfrWeights())
		return t, "", t != ""
	}
	if private && p.Radius < parkedBusinessRadiusM {
		if t := pickGA(rng, p.Radius, businessWeights()); t != "" {
			return t, "", true
		}
	}
	if use == ParkedMilitary {
		return "", "", false
	}
	w := slices.Clone(weights)
	own := false
	for i, a := range airlines {
		switch {
		case use == ParkedCargo && !a.Cargo, use != ParkedCargo && a.Cargo:
			w[i] = 0
		case use == ParkedRemote && a.LowCost:
			w[i] *= 2
		case use == ParkedGate && a.LowCost:
			w[i] *= 0.5
		}
		if w[i] > 0 && len(p.Airlines) > 0 && p.ServesAirline(a.ICAO) {
			own = true
		}
	}
	if own {
		// The stand's own airlines alone.
		for i, a := range airlines {
			if !p.ServesAirline(a.ICAO) {
				w[i] = 0
			}
		}
	}
	// The airlines whose fleet fills the stand: a wide-body stand mostly
	// holds a wide-body operator's aircraft.
	for i := range w {
		if w[i] > 0 {
			w[i] *= fleetFit(cfg, airlines[i], p.Radius, runwayM)
		}
	}
	for range 8 {
		i := pick(rng, w)
		if i < 0 {
			break
		}
		if t, ok := fleetForParking(rng, cfg, airlines[i], p.Radius, runwayM); ok {
			return t, airlines[i].ICAO, true
		}
		w[i] = 0 // none of its fleet fits: another
	}
	if use == ParkedGA {
		if t := pickGA(rng, p.Radius, businessWeights()); t != "" {
			return t, "", true
		}
	}
	return "", "", false
}

// fleetFit is how well al's fleet fills a stand of radius: 1 when a type
// of it fills parkedMinFill of the radius or more, parkedSmallWeight when
// only smaller ones fit, 0 when none does.
func fleetFit(cfg ScheduleConfig, al Airline, radius, runwayM float64) float64 {
	best := 0.0
	for t, x := range al.Fleet {
		half := StandHalfSpan(t)
		if x <= 0 || half > radius || runwayM > 0 && runwayM < cfg.limits(t).RunwayM {
			continue
		}
		if half/radius >= parkedMinFill {
			return 1
		}
		best = parkedSmallWeight
	}
	return best
}

// fleetForParking draws a type of al's fleet that fits a stand of radius
// (half span within it, the allocator's rule) and the runway, the bigger
// of those that fit more often.
func fleetForParking(rng *rand.Rand, cfg ScheduleConfig, al Airline, radius, runwayM float64) (string, bool) {
	var ts []string
	for t := range al.Fleet {
		ts = append(ts, t)
	}
	sort.Strings(ts)
	var w []float64
	for _, t := range ts {
		half := StandHalfSpan(t)
		x := al.Fleet[t]
		lim := cfg.limits(t)
		switch {
		case half > radius, runwayM > 0 && runwayM < lim.RunwayM:
			x = 0
		case half/radius < parkedMinFill:
			x *= parkedSmallWeight
		}
		w = append(w, x)
	}
	i := pick(rng, w)
	if i < 0 {
		return "", false
	}
	return ts[i], true
}

// typeWeight is a type and its weight.
type typeWeight struct {
	Type   string
	Weight float64
}

// vfrWeights are VFRTypes as types and weights.
func vfrWeights() []typeWeight {
	out := make([]typeWeight, len(VFRTypes))
	for i, t := range VFRTypes {
		out[i] = typeWeight{t.Type, t.Weight}
	}
	return out
}

func businessWeights() []typeWeight {
	out := make([]typeWeight, len(BusinessTypes))
	for i, t := range BusinessTypes {
		out[i] = typeWeight{t.Type, t.Weight}
	}
	return out
}

// pickGA draws a type of list whose half span fits radius; "" none.
func pickGA(rng *rand.Rand, radius float64, list []typeWeight) string {
	w := make([]float64, len(list))
	for i, t := range list {
		if StandHalfSpan(t.Type) <= radius {
			w[i] = t.Weight
		}
	}
	i := pick(rng, w)
	if i < 0 {
		return ""
	}
	return list[i].Type
}
