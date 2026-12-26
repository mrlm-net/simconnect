package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Scheduled traffic on the map (#367, #368): a schedule for the loaded
// airport (traffic.Schedule) run by a traffic.TrafficManager, which spawns
// departures on their stands before their STD and arrivals at their STAR
// entry before their STA through this spawner. Off until switched on.
//
//	GET  /api/schedule             — on/off, settings, every managed flight
//	POST /api/schedule             — {"enabled":true,"icao":"LKPR","density":1,"maxAircraft":12,"overflightsPerHour":10,"maxOverflights":20,"seed":1}
//	GET  /api/boards?icao=LKPR     — departures and arrivals of an airport

type scheduler struct {
	// engaged: in a conflict resolution, or just out of one (the conflict
	// watch's): predicted as it flies, not along its route.
	engaged func(cs string, now time.Time) bool

	st *state
	cc *controlCenter
	// base: the timetable's data; tuned: with the tuning (ScheduleTuning),
	// timing the manager's before it.
	base   traffic.ScheduleConfig
	tuned  atomic.Pointer[tunedSchedule]
	timing traffic.ManagerTiming
	mgr    *traffic.TrafficManager

	created time.Time // wall time, for weatherWait

	// waitSaid: the wait last logged per call sign (EventBlocked), its own
	// lock: events come from the manager, which may run under mu.
	waitMu   sync.Mutex
	waitSaid map[string]waitNote

	// planMu: one en route flight planned clear of the others at a time,
	// until it is among them (pending or a virtual track), so two
	// appearing at once each see the other (enroute.go).
	planMu sync.Mutex

	mu      sync.Mutex
	density float64
	// overPerHour: the overflights in the peak hour at density 1 (0:
	// defaultOverflightsPerHour).
	overPerHour float64
	// tiers: the overflights' distance tiers (#1482, overflight_tiers.go);
	// maxOver: MaxOverflights as set (0: the manager's default), the cap
	// on those in the simulator with the tiers on. nextVirtual numbers
	// the virtual tracks.
	tiers       OverflightTiers
	maxOver     int
	nextVirtual uint32
	over        overflightTraffic // overflight_traffic.go (#1483–#1487)
	seed        uint64
	// byHourOfDay: the seed per hour is the seed and the local hour of
	// day only, the same day on any date (#1763).
	byHourOfDay bool
	// noIFR and noVFR switch the airline (and overflying) and the light
	// aircraft flights off; both run by default.
	noIFR, noVFR bool
	// noGen: no generated flights, only those added (POST /api/flights,
	// #738).
	noGen bool
	// offset: the airline timetable of this much later (or earlier) is
	// flown now (#738): a morning wave in the evening.
	offset   time.Duration
	airlines map[string]traffic.Airline
	focus    []string // the managed airports (the overflights avoid them)
	// Enroute aircraft (#369): by call sign once created, by request ID
	// while the simulator creates them.
	enroute map[string]*enrouteAC
	// corridor: the traffic along the user's route (#740), looked after
	// at corridorAt.
	corridor   *CorridorSettings
	corridorAt time.Time
	pending    map[uint32]*enrouteAC
	nextReq    uint32
	// realOn: real-world traffic (#841), the generator off; real its
	// aircraft by their ID.
	realOn  bool
	pacedAt time.Time // paceEnroute's last look
	// usedCS: the schedule's call signs by the hour they were made (#98).
	usedCS map[string]time.Time
	// noStand: the airports and types said to have no stand ("ICAO type"),
	// and the types said to have no model ("model type").
	noStand map[string]bool
	// models: the aircraft titles as of the last tick (withModels).
	models []string
	// haveModel: by "airline|type", whether models has one for it
	// (withModels), for the list haveFor (its first title and length).
	haveModel map[string]bool
	haveFor   modelsKey
	real      map[string]*realID
	// fuelSizedAt: the fuel vehicles last sized for the schedule (tick,
	// schedule_fuel.go); fuelResize: the density changed, sized again at
	// the next tick.
	fuelSizedAt time.Time
	fuelResize  atomic.Bool
}

// ScheduleTiming times the scheduled traffic (Options.Schedule, #741);
// zero: the default in brackets.
type ScheduleTiming struct {
	// Horizon: how far ahead the timetable is planned (2 h).
	Horizon time.Duration
	// DepartureLead: a departure appears on its stand this long before its
	// STD (10 min); ArrivalLead: an arrival appears this long before its
	// STA to fly the STAR and approach (25 min); VFRLead: a VFR arrival,
	// near the airport (8 min).
	DepartureLead, ArrivalLead, VFRLead time.Duration
	// DepartureLate: a departure not started by STD plus this is cancelled
	// (15 min); ArrivalLate: an arrival not by STA-ArrivalLead plus this
	// (10 min).
	DepartureLate, ArrivalLate time.Duration
}

func newScheduler(st *state, cc *controlCenter) *scheduler {
	s := &scheduler{st: st, cc: cc, created: traffic.Now(), base: traffic.DefaultScheduleConfig(), density: 1, seed: uint64(traffic.Now().Unix()), airlines: map[string]traffic.Airline{},
		enroute: map[string]*enrouteAC{}, pending: map[uint32]*enrouteAC{}}
	s.tuned.Store(ScheduleTuning{}.tuned(s.base))
	for _, a := range s.base.Airlines {
		s.airlines[a.ICAO] = a
	}
	t := st.core.hooks.Schedule
	s.mgr = traffic.NewTrafficManager(s, traffic.ManagerOptions{Source: s.source, MaxAircraft: 12, MaxPerAirport: 12, OnEvent: s.event,
		Horizon: t.Horizon, DepartureLead: t.DepartureLead, ArrivalLead: t.ArrivalLead, VFRLead: t.VFRLead,
		DepartureLate: t.DepartureLate, ArrivalLate: t.ArrivalLate,
		Picture: cc.world, Overflights: s.overflights, OverflightsReady: s.areaKnown, Conditions: s.conditions, RunwayQueue: cc.runwayQueue,
		Night: s.night, Objects: s.objectsAt}) // other traffic respected by default
	s.mgr.SetEnabled(false)
	s.tiers = st.core.hooks.Overflights
	s.applyOverflightCaps()
	s.timing = s.mgr.Options().Timing()
	s.applyTuning(st.tuning.get())
	return s
}

// objectsViewMeters: our objects this close to an airport's reference
// point are in view there (ManagerOptions.MaxObjects): its runways,
// aprons and the ground vehicles' roads.
const objectsViewMeters = 6000.0

// objectsAt counts our objects in view at icao (ManagerOptions.Objects).
func (s *scheduler) objectsAt(icao string) int {
	l, ok := s.st.cache.Layout(icao)
	if !ok {
		return 0
	}
	return s.cc.inj.CountNear(airport.LatLon{Lat: l.Latitude, Lon: l.Longitude}, objectsViewMeters)
}

// config is the timetable's data with the tuning (#1303).
func (s *scheduler) config() traffic.ScheduleConfig { return s.tuned.Load().cfg }

// overnight: parked through the night, on a remote stand if the tuning
// wants that (#1298).
func (s *scheduler) overnight(through bool) bool { return through && s.tuned.Load().overnightRemote }

// night is an airport's night (ManagerOptions.Night, #1294): ok when t
// falls in it, on the timetable's clock (offset), with when its morning
// wave begins.
func (s *scheduler) night(icao string, t time.Time) (time.Time, bool) {
	l, ok := s.st.cache.Layout(icao)
	if !ok {
		return time.Time{}, false
	}
	s.mu.Lock()
	off := s.offset
	s.mu.Unlock()
	p := airport.LatLon{Lat: l.Latitude, Lon: l.Longitude}
	tu := s.tuned.Load()
	return nightAt(t, tu.nightWave, tu.cfg.Waves, func(at time.Time) int { return traffic.LocalHour(icao, p, at.Add(off)) })
}

// nightAt: ok when t falls in the night, an hour (hour, local) with waves at
// or below threshold, with when the morning wave begins. Looked at by the
// quarter hour: not every airport's hours begin on the UTC hour (+05:30).
// A night all day has no morning.
func nightAt(t time.Time, threshold float64, waves [24]float64, hour func(time.Time) int) (time.Time, bool) {
	quiet := func(at time.Time) bool { return waves[hour(at)] <= threshold }
	if !quiet(t) {
		return time.Time{}, false
	}
	for h, i := t.Truncate(15*time.Minute), 0; i < 24*4; i++ {
		h = h.Add(15 * time.Minute)
		if !quiet(h) {
			return h, true
		}
	}
	return time.Time{}, false
}

// conditions are the weather on final of an airport's arrival runway: the
// weather at the user aircraft (SimConnect reports no other), on the runway
// in use (#389).
func (s *scheduler) conditions(icao string) (traffic.ApproachConditions, bool) {
	if s.cc.weather == nil {
		return traffic.ApproachConditions{}, false
	}
	wx := s.cc.weather()
	g, err := s.st.cache.Graph(icao)
	if wx == nil || err != nil {
		return traffic.ApproachConditions{}, false
	}
	_, end, ok := g.Layout.RunwayEnd(s.cc.activeRunway(g, true))
	if !ok {
		return traffic.ApproachConditions{}, false
	}
	return traffic.ConditionsFrom(*wx, end.Heading), true
}

// source is the schedule of an hour for the managed airports; the seed per
// hour keeps it the same when asked again.
// airports are the managed airports.
func (s *scheduler) airports() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.focus...)
}

func (s *scheduler) source(from, to time.Time, focus []string) []traffic.Flight {
	s.mu.Lock()
	density, seed, noIFR, noVFR, noGen, off := s.density, s.seedAt(from, focus), s.noIFR, s.noVFR, s.noGen, s.offset
	s.mu.Unlock()
	if noGen {
		return nil
	}
	opts := traffic.ScheduleOptions{Focus: focus, Density: density, Seed: seed, Ties: s.st.core.airportTies()}
	for _, icao := range focus {
		if l, ok := s.st.cache.Layout(icao); ok {
			if opts.Layouts == nil {
				opts.Layouts = map[string]*airport.Layout{}
			}
			opts.Layouts[icao] = l
		}
		// The stands of the airport it is like, when loaded (#1678).
		if like := opts.Ties[icao].Like; like != "" {
			if l, ok := s.st.cache.Layout(like); ok {
				if opts.Layouts == nil {
					opts.Layouts = map[string]*airport.Layout{}
				}
				opts.Layouts[like] = l
			}
		}
	}
	var flights []traffic.Flight
	if !noIFR {
		// The timetable of from+offset, flown now (#738).
		// Call signs of the hours before kept out (#98).
		s.mu.Lock()
		opts.Used = s.usedCallsignsLocked(from)
		s.mu.Unlock()
		ifr := traffic.Schedule(s.config(), opts, from.Add(off), to.Add(off))
		s.mu.Lock()
		s.noteCallsignsLocked(ifr, from)
		s.mu.Unlock()
		// Business jets and turboprops at the large airports, IFR between
		// airports (#619).
		ifr = append(ifr, traffic.BusinessFlights(s.config(), traffic.BusinessOptions{Focus: focus, Layouts: opts.Layouts, Density: density,
			Seed: opts.Seed ^ 0xb1}, from.Add(off), to.Add(off))...)
		for i := range ifr {
			ifr[i].STD, ifr[i].STA = ifr[i].STD.Add(-off), ifr[i].STA.Add(-off)
		}
		// Planned within the runway's capacity, as slot coordination does:
		// times that can be kept. One moved past the hour is left out, its
		// slots in the next hour unknown here.
		ifr = traffic.CoordinateSlots(ifr, focus, traffic.SlotCapacity{})
		flights = ifr[:0]
		for _, f := range ifr {
			at := f.STA
			if slices.Contains(focus, f.Origin) {
				at = f.STD
			}
			if at.Before(to) {
				flights = append(flights, f)
			}
		}
	}
	// Light aircraft through the circuit, by day in visual conditions (#568).
	// Their lead is the manager's default VFRLead: Source runs under the
	// manager's lock, so its options are not asked for.
	if !noVFR {
		// On the schedule's clock like the others (E31): by day is the
		// simulator's day, not the wall clock's.
		vfr := traffic.VFRFlights(traffic.VFROptions{Focus: focus, Layouts: opts.Layouts, Density: density, Seed: opts.Seed ^ 0x7f,
			Visual: s.visual}, from.Add(off), to.Add(off))
		for i := range vfr {
			vfr[i].STD, vfr[i].STA = vfr[i].STD.Add(-off), vfr[i].STA.Add(-off)
		}
		flights = append(flights, vfr...)
	}
	// None the field cannot park (#1152): said once per airport and type.
	flights, out := traffic.FlightsThatFit(flights, opts.Layouts)
	for icao, types := range out {
		for _, t := range types {
			k := icao + " " + t
			s.mu.Lock()
			said := s.noStand[k]
			if s.noStand == nil {
				s.noStand = map[string]bool{}
			}
			s.noStand[k] = true
			s.mu.Unlock()
			if !said {
				s.cc.log.printf("schedule: no stand at %s for a %s: its flights left out", icao, t)
			}
		}
	}
	return s.withModels(flights)
}

// withModels leaves out the flights of a type the simulator has no model
// of: planned in the landing flow, one held a slot until its spawn failed
// (offline LKPR: three light aircraft, 16 minutes without a landing).
// Before the models are known, all are kept. Under the manager's lock: the
// models as of the last tick, no cc.mu.
//
// Whether there is a model is kept by airline and type for the list: each
// look ranks every title (live LKPR 2026-11-10: 7,072, for each of 30
// flights at 09:00 under the manager's lock, every aircraft of ours held
// still 400 ms).
func (s *scheduler) withModels(flights []traffic.Flight) []traffic.Flight {
	s.mu.Lock()
	list := s.models
	if k := keyOf(list); s.haveModel == nil || s.haveFor != k {
		s.haveModel, s.haveFor = map[string]bool{}, k
	}
	have := s.haveModel
	s.mu.Unlock()
	if len(list) == 0 {
		return flights
	}
	kept := flights[:0]
	for _, f := range flights {
		k := f.Airline + "|" + f.Type
		s.mu.Lock()
		ok, known := have[k]
		s.mu.Unlock()
		if !known {
			ok = len(traffic.ModelsForFlight(list, f.Airline, s.airlines[f.Airline].Name, f.Type, f.Callsign, 1)) > 0
			s.mu.Lock()
			have[k] = ok
			s.mu.Unlock()
		}
		if ok {
			kept = append(kept, f)
			continue
		}
		k = "model " + f.Type
		s.mu.Lock()
		said := s.noStand[k]
		if s.noStand == nil {
			s.noStand = map[string]bool{}
		}
		s.noStand[k] = true
		s.mu.Unlock()
		if !said {
			s.cc.log.printf("schedule: no model of a %s: its flights left out", f.Type)
		}
	}
	return kept
}

// modelsKey tells one titles list from another: its first title and
// length (withModels).
type modelsKey struct {
	first string
	n     int
}

func keyOf(list []string) modelsKey {
	if len(list) == 0 {
		return modelsKey{}
	}
	return modelsKey{list[0], len(list)}
}

// visual reports whether the weather at an airport allows VFR flights in
// its control zone: 5 km and a 1,500 ft ceiling (SERA.5005(b),
// traffic.CheckControlZone; unknown counts as good). The weather is the
// user's (conditions).
func (s *scheduler) visual(icao string) bool {
	c, ok := s.conditions(icao)
	if !ok {
		return true
	}
	return traffic.CheckControlZone(c.VisibilityM, c.CeilingFt, false).VFR
}

// Overflights cross the scan range around the picture's centre (SimConnect
// sees 108 NM): defaultOverflightsPerHour in the peak hour at density 1
// (POST /api/schedule overflightsPerHour), scaled by the density.
const (
	overflightRadiusNM        = 100
	defaultOverflightsPerHour = 10
)

// areaKnown reports whether the area the overflights cross is known: the
// picture has its centre.
func (s *scheduler) areaKnown() bool {
	_, ok := s.cc.world.Centre()
	return ok
}

// overflights are the flights crossing the area in an hour (#369).
func (s *scheduler) overflights(from, to time.Time) []traffic.Flight {
	c, ok := s.cc.world.Centre()
	if !ok {
		return nil
	}
	s.mu.Lock()
	density, perHour, seed, focus, noIFR := s.density, s.overPerHour, s.seedAt(from, s.focus), s.focus, s.noIFR || s.noGen
	s.mu.Unlock()
	if noIFR {
		return nil // airliners crossing the area are IFR traffic too
	}
	flows := s.overflightSettings().flows
	if perHour <= 0 && !flows { // with the flows, the area's volume (#1483)
		perHour = defaultOverflightsPerHour
	}
	return s.crossingTraffic(traffic.OverflightOptions{Centre: c, RadiusNM: overflightRadiusNM, PerHour: perHour, Density: density,
		Seed: seed ^ 0x0f, Exclude: focus, Flows: flows}, from, to)
}

// Spawn puts a managed flight into the simulator (traffic.Spawner): the
// model of its airline and type, a stand, the runway in use, a flight plan
// from or to the other end (else a SID or STAR of the runway). A
// turnaround departure adopts its parked arrival.
func (s *scheduler) Spawn(f traffic.ManagedFlight) {
	go func() {
		spawn := func() error { return s.spawnWith(f, nil, "") }
		switch f.Stage {
		case "enroute":
			spawn = func() error { return s.spawnEnroute(f) }
		case "midway":
			spawn = func() error { return s.spawnMidway(f) } // on its STAR from the start
		case "observed":
			spawn = func() error { return s.spawnObserved(f) } // a real aircraft in the air (#841)
		}
		s.runSpawn(f, spawn)
	}()
}

// runSpawn runs a flight's spawn. A spawn takes a while, so a hold can
// come while it is under way, and its pass over the flights and aircraft
// finds nothing of it yet: what comes up then goes again (#1318). Held
// before it starts (the manager's tick hands its spawns over after its
// lock, a hold in between), it is not spawned at all, and a spawn the
// hold refused is not failed: its flight is done, never tried again.
func (s *scheduler) runSpawn(f traffic.ManagedFlight, spawn func() error) {
	if s.isHeld() {
		s.mgr.Remove(f.Callsign, s.cc.clock.Now())
		return
	}
	if err := spawn(); err != nil {
		if errors.Is(err, ErrHeld) {
			s.mgr.Remove(f.Callsign, s.cc.clock.Now())
			s.Remove(f)
			return
		}
		if !errors.Is(err, traffic.ErrSpawnBlocked) { // a wait, logged once as such (EventBlocked)
			s.cc.log.printf("%-6s schedule: %s %s → %s (attempt %d) failed: %v", f.Callsign, f.Kind, f.Origin, f.Destination, f.Attempts, err)
		}
		s.mgr.Failed(f.Callsign, err, s.cc.clock.Now())
		return
	}
	if s.isHeld() {
		s.mgr.Remove(f.Callsign, s.cc.clock.Now())
		s.Remove(f) // the hold may have made its flight done already
	}
}

// spawnWith spawns f on its stand or at its STAR entry; pre is the
// arrival's route already planned (a handover from en route) and model its
// model, "" to choose.
// departurePushAt is when a scheduled departure pushes back: its STD, or
// its estimate when the manager retimed it, spawned late by a limit
// (#1679). A turnaround, a night stop, a start stand and a real aircraft
// keep their STD.
func departurePushAt(f traffic.ManagedFlight) time.Time {
	if f.TurnFrom == "" && !f.NightStop && !f.StartStand && f.Observed == nil && f.Estimated.After(f.STD) {
		return f.Estimated
	}
	return f.STD
}

func (s *scheduler) spawnWith(f traffic.ManagedFlight, pre *planned, model string) error {
	cc, st := s.cc, s.st
	g, err := st.cache.Graph(f.Airport)
	if err != nil {
		return err
	}
	if cc.core.allClosed(g.Layout) {
		return fmt.Errorf("%s: all runways closed", f.Airport) // waits for one to open (closures.go)
	}
	req := SpawnRequest{Kind: f.Kind, ICAO: f.Airport, Stand: -1, Tail: f.Callsign, Tug: true, Fuel: true, Deice: "auto"}
	vfr := f.Rules == "VFR"
	req.StandUse = s.standUse(f)
	if vfr {
		// A light aircraft joining the circuit (#568): no plan, no STAR.
		req.Circuit, req.Tug, req.Fuel, req.Deice = true, false, false, ""
		if !f.Departure() {
			// Its training circuits, by its operator (VFRFlights, #565).
			req.TouchAndGos, req.StopAndGo = f.TouchAndGos, f.StopAndGo
		}
		if !s.visual(f.Airport) {
			return fmt.Errorf("%w: no VFR in this weather", traffic.ErrSpawnBlocked)
		}
	}
	// Resolved by spawn (pickRunway); a planned arrival on its plan's.
	req.Runway = "active"
	if pre != nil && pre.plan != nil && pre.plan.Request.ArrivalRunway != "" && !f.Departure() {
		req.Runway = pre.plan.Request.ArrivalRunway
	}
	if pre != nil && pre.runway != "" && !f.Departure() {
		req.Runway = pre.runway
	}
	if pre != nil && pre.adopt != 0 && !f.Departure() {
		req.adopt = pre.adopt // the en route aircraft flies on (#643)
	}
	if f.Departure() {
		req.pushAt = departurePushAt(f)
		// A real aircraft parked with no departure seen (#841).
		req.parked = f.Observed != nil && !f.Observed.Seeded && f.STD.Sub(s.cc.clock.Now()) > s.mgr.Options().DepartureLead
		if f.NightStop {
			// On its stand through the night: it calls when the others do (#1294).
			req.parked, req.callAt, req.overnight = true, f.STD.Add(-s.mgr.Options().DepartureLead), s.overnight(true)
		}
		if f.StartStand {
			// On its stand from the start: it calls when it is due to.
			req.parked, req.callAt = true, f.STD.Add(-s.mgr.Options().DepartureLead)
		}
	} else if f.TurnTo != "" {
		// Its stand away from neighbours due off when its turnaround is.
		for _, d := range s.mgr.Flights() {
			if d.Callsign == f.TurnTo && d.Departure() {
				req.offBlock = d.STD
				// Turning around overnight (#1294): longer than any day's turn.
				req.overnight = s.overnight(d.STD.Sub(f.STA) > s.mgr.Options().MaxTurn)
			}
		}
	}
	// A turnaround: the arrival's aircraft on its stand.
	var turnFrom *controlled // a turnaround's arrival, forgotten once the departure is up
	if f.TurnFrom != "" {
		arr := cc.byTail(f.TurnFrom)
		var id uint32
		if arr != nil {
			arr.mu.Lock()
			id, req.Stand, req.Model = arr.objectID, arr.stand, arr.view.Model
			arr.mu.Unlock()
		}
		if id == 0 {
			return fmt.Errorf("turnaround: %s is not on its stand", f.TurnFrom)
		}
		req.adopt = id
		// The stand passes to the departure: its aircraft, detected there, is
		// then its own and not in the way (#470). Back to the arrival if the
		// departure fails (#73: the stand was freed under the parked aircraft
		// and the arrival forgotten, its object orphaned).
		arr.stands.Transfer(arr.Tail, f.Callsign)
		arr.stands.SetOffBlock(f.Callsign, f.STD)
		turnFrom = arr
	} else if model != "" {
		req.Model = model
	} else {
		a := s.airlines[f.Airline]
		models := traffic.ModelsForFlight(cc.modelList(), f.Airline, a.Name, f.Type, f.Callsign, 6)
		if len(models) == 0 {
			return fmt.Errorf("no model of a %s", f.Type)
		}
		if !f.Departure() {
			if models = s.parkable(g.Layout, f, models); len(models) == 0 {
				return fmt.Errorf("%w: no stand at %s fits a %s", traffic.ErrSpawnImpossible, f.Airport, f.Type)
			}
		}
		req.Model = models[(f.Attempts-1)%len(models)] // another one on each attempt
	}
	// A departure's stand first: with parallel runways used together its
	// runway is the one nearest the stand, and the flight plan's SID follows
	// the runway. An arrival takes the less busy runway (its stand comes
	// near it). Released again if the spawn fails.
	assigned := false
	if f.Departure() && req.Stand < 0 {
		m, _, _ := strings.Cut(req.Model, liverySep)
		sr := traffic.StandRequirements{Owner: f.Callsign, Airline: airlineOf(f.Callsign), HalfSpan: traffic.ProfileFor(m).Motion.SpanMeters / 2, OffBlock: f.STD, NoJetway: traffic.RemoteStands(m, airlineOf(f.Callsign)), Overnight: s.overnight(f.NightStop), Bridged: cc.jetwayStands(g.Layout.ICAO), Prefer: cc.jetwayGates(g.Layout.ICAO), Other: f.Destination}
		// A real aircraft on the stand where it is seen (#841).
		s, err := -1, traffic.ErrNoStand
		if o := f.Observed; o != nil && o.OnGround {
			s, err = cc.allocator(g).AssignNear(sr, o.Position, realStandNearM)
		}
		// Out of a backtracking arrival's way in, or not until it is by
		// (#1641). Never a player's.
		if err != nil && !req.Gates {
			i, ok, e := cc.clearDepartureStand(g, cc.allocator(g), sr, req.StandUse, m, req.Runway)
			if ok && e != nil {
				return fmt.Errorf("%w: %v", traffic.ErrSpawnBlocked, e) // tried again
			}
			if ok {
				s, err = i, nil
			}
		}
		// By its use (#833): gates for an airliner, GA ramps for a light
		// aircraft or a business jet (#568, #619), cargo stands for a
		// freighter; then another that fits.
		if err != nil {
			s, err = assignStand(cc.allocator(g), sr, req.StandUse)
		}
		if err != nil {
			return fmt.Errorf("%w: %v", traffic.ErrSpawnBlocked, err) // no stand free now: tried again
		}
		req.Stand, assigned = s, true
	}
	spawned := false
	defer func() {
		if turnFrom != nil && !spawned {
			turnFrom.stands.Transfer(f.Callsign, turnFrom.Tail)
		}
		if assigned && !spawned {
			cc.allocator(g).ReleaseOwner(f.Callsign)
		}
	}()
	// On its stand hours ahead: not on one a departure due now needs
	// (#1677). Tried again, as any blocked spawn.
	if assigned && (f.StartStand || f.NightStop) {
		needs := dueStandNeeds(s.mgr.Flights(), f.Airport, f.Callsign, s.cc.clock.Now(), s.mgr.Options())
		if !keepsStandsFor(cc.allocator(g), g.Layout, needs) {
			return fmt.Errorf("%w: stands kept for %d departures due", traffic.ErrSpawnBlocked, len(needs))
		}
	}
	if req.Runway == "active" {
		// One its aircraft can use and its stand reaches (#1561).
		m, _, _ := strings.Cut(req.Model, liverySep)
		rwy, err := cc.pickRunwayFor(g, !f.Departure(), req.Stand, m)
		if errors.Is(err, traffic.ErrRunwayTooShortToLand) {
			return fmt.Errorf("%w: %w", traffic.ErrSpawnImpossible, err) // cancelled, not tried again (#1718)
		}
		if err != nil {
			return err
		}
		req.Runway = rwy
	}
	// The flight plan from or to the other end, else the runway's procedure.
	req.Other = f.Destination
	if !f.Departure() {
		req.Other = f.Origin
	}
	var entry []airport.NavPoint
	p, err := pre, error(nil)
	if vfr {
		// Through the circuit: no flight plan, no procedure.
	} else if pre == nil && req.Other == "" {
		err = errNoOther // a real aircraft's other end is not known (#841)
	} else if pre == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		p, err = planFor(ctx, st, g, req)
		cancel()
		if err == nil && f.Departure() && f.Observed != nil {
			flyGiven(p, f.Observed.Route) // its route after the SID (#845)
		}
		if err == nil && f.Departure() && len(f.Path) > 0 {
			flyGiven(p, f.Path) // a recorded day: its path after the SID
		}
	}
	if errors.Is(err, errNoOther) {
		// The runway's procedure, said as such.
	} else if err != nil {
		s.cc.log.printf("%-6s schedule: no flight plan with %s (%v): the runway's procedure", f.Callsign, req.Other, err)
	}
	if err != nil {
		req.Other, req.Procedure = "", true
		// Picked here, to see where it starts; the spawn flies the same one.
		if pts, name, _, err := cc.procedureFor(g, req); err == nil {
			entry, req.ProcName = pts, name
		}
	} else if p != nil {
		req.planned, entry = p, p.route
	}
	// Nobody appears on top of other traffic: an arrival waits while an
	// aircraft is near its STAR entry (the manager tries again, no attempt).
	if !f.Departure() && len(entry) > 0 && pre == nil {
		if who := s.nearEntry(entry[0]); who != "" {
			return fmt.Errorf("%w: %s near %s", traffic.ErrSpawnBlocked, who, entry[0].Ident)
		}
		// Flown ahead along its STAR: released only clear of the arrivals
		// already on their way (release planning, release_plan.go).
		if who := s.releaseConflict(f.Callsign, entry); who != "" {
			return fmt.Errorf("%w: would meet %s on its way in", traffic.ErrSpawnBlocked, who)
		}
	}
	var it *controlled
	spawnIn := func() (e error) {
		it, e = cc.spawn(g, req)
		return e
	}
	if err := s.spawnUnlessHeld(spawnIn); errors.Is(err, ErrHeld) {
		return err
	} else if err != nil && req.Procedure && !f.Departure() {
		// No STAR for the runway: a straight-in approach.
		req.Procedure = false
		if err2 := s.spawnUnlessHeld(spawnIn); err2 != nil {
			if errors.Is(err2, ErrHeld) {
				return err2
			}
			return err
		}
	} else if errors.Is(err, traffic.ErrNoStand) || errors.Is(err, traffic.ErrStandTaken) {
		return fmt.Errorf("%w: %v", traffic.ErrSpawnBlocked, err)
	} else if err != nil {
		return err
	}
	spawned = true
	if turnFrom != nil {
		cc.forget(turnFrom)
	}
	it.mu.Lock()
	it.managed = s.mgr
	it.observed = f.Observed
	stand, runway := it.view.Stand, it.view.Runway
	it.mu.Unlock()
	s.mgr.Describe(f.Callsign, req.Model, stand, runway)
	when := "STD " + f.STD.Local().Format("15:04")
	if !f.Departure() {
		when = "STA " + f.STA.Local().Format("15:04")
	}
	s.cc.log.printf("%-6s schedule: %s %s → %s, %s, %s at %s", f.Callsign, f.Kind, orUnknown(f.Origin), orUnknown(f.Destination), f.Type, when, stand)
	return nil
}

// standUse is the stands f's aircraft takes (stand_use.go): a light
// aircraft's or a business jet's GA ramps (#568, #619), a cargo airline's
// cargo stands, else an airliner's gates.
func (s *scheduler) standUse(f traffic.ManagedFlight) string {
	switch {
	case f.Rules == "VFR" || f.Operator == "business":
		return standGA
	case s.airlines[airlineOf(f.Callsign)].Cargo:
		return standCargo
	}
	return standAirline
}

// parkable keeps the models an arrival of f can be given a stand for at
// its airport of layout l (standFits, the rule its spawn and its handover
// from en route assign by): none when the field has no stand that fits,
// and the flight is not made (follow-up to #1616: a B744 to TNCM flew en
// route for minutes and was cancelled at its handover, "no free suitable
// stand").
func (s *scheduler) parkable(l *airport.Layout, f traffic.ManagedFlight, models []string) []string {
	use := s.standUse(f)
	return slices.DeleteFunc(slices.Clone(models), func(m string) bool { return !standFits(l, m, use) })
}

// nearEntry names an airborne aircraft near an arrival's first point, ""
// when it is clear.
func (s *scheduler) nearEntry(p airport.NavPoint) string {
	alt := p.AltMax / 0.3048
	if alt == 0 {
		alt = p.AltMin / 0.3048
	}
	return s.nearPoint(p.Position, alt)
}

// Hold keeps a boarding departure on its stand or releases it
// (traffic.Holder): the manager's ground stop.
func (s *scheduler) Hold(f traffic.ManagedFlight, on bool) {
	if it := s.cc.byTail(f.Callsign); it != nil && it.dep != nil {
		it.mu.Lock()
		it.groundStop, it.groundStopWhy = on, ""
		if on {
			it.groundStopWhy = f.Note // the manager's reason ("departure queue …")
		}
		if !on && strings.HasPrefix(it.view.GroundHeld, "ground stop") {
			it.view.GroundHeld = ""
		}
		it.mu.Unlock()
		it.dep.HoldPushback(on)
	}
}

// waitNote is a wait logged: its reason and when.
type waitNote struct {
	reason string
	at     time.Time
}

// waitSayEvery: the same wait is logged again after this long.
const waitSayEvery = 5 * time.Minute

// event logs the manager's lifecycle (traffic.ManagerOptions.OnEvent):
// what the app reacts to.
func (s *scheduler) event(e traffic.ManagerEvent) {
	f := e.Flight
	// The same wait at every retry is said once (offline LOWW: DLH644 logged
	// "spawn point in use" twice a second for minutes).
	if e.Kind == traffic.EventBlocked {
		s.waitMu.Lock()
		last, ok := s.waitSaid[f.Callsign]
		said := ok && last.reason == e.Reason && e.Time.Sub(last.at) < waitSayEvery
		if !said {
			if s.waitSaid == nil {
				s.waitSaid = map[string]waitNote{}
			}
			s.waitSaid[f.Callsign] = waitNote{e.Reason, e.Time}
		}
		s.waitMu.Unlock()
		if said {
			return
		}
	}
	switch e.Kind {
	case traffic.EventHeld:
		s.cc.log.printf("%-6s schedule: held on the stand — %s", f.Callsign, e.Reason)
	case traffic.EventReleased:
		s.cc.log.printf("%-6s schedule: hold released", f.Callsign)
	case traffic.EventDelayed:
		s.cc.log.printf("%-6s schedule: %s delayed — %s", f.Callsign, f.Kind, e.Reason)
	case traffic.EventEstimated:
		if f.Estimated.IsZero() {
			s.cc.log.printf("%-6s schedule: on time", f.Callsign)
		} else {
			s.cc.log.printf("%-6s schedule: estimated %s (%s)", f.Callsign, f.Estimated.Local().Format("15:04"), e.Reason)
		}
	case traffic.EventBlocked:
		s.cc.log.printf("%-6s schedule: waiting — %s", f.Callsign, e.Reason)
	case traffic.EventTurnaround:
		s.cc.log.printf("schedule: turnaround %s", e.Reason)
	case traffic.EventStatus:
		switch f.Status {
		case traffic.FlightCancelled:
			s.cc.log.printf("%-6s schedule: cancelled — %s", f.Callsign, f.Err)
		case traffic.FlightDone:
			s.cc.log.printf("%-6s schedule: done", f.Callsign)
		}
	case traffic.EventEnabled, traffic.EventDisabled:
		s.cc.log.printf("schedule: %s", e.Kind)
	}
}

// Remove takes a managed flight's aircraft out (traffic.Spawner).
func (s *scheduler) Remove(f traffic.ManagedFlight) {
	if s.removeEnroute(f.Callsign) {
		s.cc.log.printf("%-6s schedule: removed (%s%s)", f.Callsign, f.Status, map[bool]string{true: ", " + f.Note}[f.Note != ""])
		return
	}
	it := s.cc.byTail(f.Callsign)
	if it == nil {
		return
	}
	s.cc.do(func() error { return s.cc.remove(it) })
	s.cc.log.printf("%-6s schedule: removed (%s)", f.Callsign, f.Status)
}

// managedStatus is the manager's status of a controller event; ok false
// when the event says nothing new.
func managedStatus(ev TaxiOrArrival) (traffic.FlightStatus, bool, error) {
	if e := ev.dep; e != nil {
		switch s := e.State; {
		case s == traffic.TaxiFailed || s == traffic.TaxiCancelled:
			return 0, false, orErr(e.Err, s.String())
		case s == traffic.TaxiAwaitingPushback:
			return traffic.FlightBoarding, true, nil
		case s >= traffic.TaxiPushback && s <= traffic.TaxiLinedUp:
			return traffic.FlightTaxiing, true, nil
		case s == traffic.TaxiDeparting:
			return traffic.FlightDeparting, true, nil
		case s == traffic.TaxiComplete:
			return traffic.FlightDeparted, true, nil
		}
	}
	if e := ev.arr; e != nil {
		switch s := e.State; {
		case s == traffic.ArrivalFailed || s == traffic.ArrivalCancelled:
			return 0, false, orErr(e.Err, s.String())
		case s == traffic.ArrivalApproaching || s == traffic.ArrivalLanding:
			return traffic.FlightApproaching, true, nil
		case s >= traffic.ArrivalRollout && s < traffic.ArrivalParked:
			return traffic.FlightLanded, true, nil
		case s == traffic.ArrivalParked:
			return traffic.FlightParked, true, nil
		}
	}
	return 0, false, nil
}

func orErr(err error, state string) error {
	if err != nil {
		return err
	}
	return errors.New(state)
}

// weatherWait is how long the schedule waits for the first weather sample
// before spawning without it (a simulator that gives none).
const weatherWait = 30 * time.Second

func (s *scheduler) tick(now time.Time) {
	// No spawn before the weather is known: the runway in use comes from it,
	// and a flight spawned on the fallback (the preferred runway) keeps that
	// runway (#458; LKPR, live: the first flights took 24, then 06).
	if s.cc.weather != nil && s.cc.weather() == nil && traffic.Since(s.created) < weatherWait && !s.actuating() {
		s.handovers(now)
		s.corridorTick(now)
		s.tiersTick(now)
		return
	}
	// The models for the schedule (withModels): taken here, not under the
	// manager's lock in source (a deadlock with an update holding cc.mu).
	// An actuator (#710): its traffic is the director's, none spawned here
	// (#1284: the schedule set before, or replayed on a connection, ran
	// beside it). Its settings stay for when the link ends.
	if s.actuating() {
		return
	}
	models := s.cc.modelList()
	s.mu.Lock()
	s.models = models
	s.mu.Unlock()
	s.mgr.Tick(now)
	s.fuelFleetTick(now)
	s.tiersTick(now) // virtual overflights on, near ones into the simulator
	s.expirePending()
	s.paceEnroute(now) // no catching up the one ahead en route
	s.enrouteResumes()
	s.handovers(now)
	s.corridorTick(now)
}

type scheduleView struct {
	Enabled     bool     `json:"enabled"`
	Airports    []string `json:"airports"`
	Density     float64  `json:"density"`
	MaxAircraft int      `json:"maxAircraft"`
	// MaxObjects: our objects in view at an airport at once, aircraft and
	// vehicles (0: no limit).
	MaxObjects int `json:"maxObjects"`
	// OverflightsPerHour in the peak hour at density 1, MaxOverflights at
	// once (on top of MaxAircraft).
	OverflightsPerHour float64                  `json:"overflightsPerHour"`
	MaxOverflights     int                      `json:"maxOverflights"`
	Others             traffic.OtherTrafficMode `json:"others"`
	// The overflights' distance tiers (#1482), when on: the ranges (NM)
	// an overflight is created in the simulator within and taken out
	// beyond, MaxOverflights then counting those in the simulator, and
	// MaxVirtualOverflights all of them at once; VirtualOverflights are
	// flown with no object now.
	OverflightMaterialiseNM   float64 `json:"overflightMaterialiseNM,omitempty"`
	OverflightDematerialiseNM float64 `json:"overflightDematerialiseNM,omitempty"`
	MaxVirtualOverflights     int     `json:"maxVirtualOverflights,omitempty"`
	VirtualOverflights        int     `json:"virtualOverflights,omitempty"`
	// IFR and VFR: the airline flights (and overflights) and the light
	// aircraft flights run.
	IFR bool `json:"ifr"`
	VFR bool `json:"vfr"`
	// Generator: the generated timetable runs; false only flights added.
	Generator bool `json:"generator"`
	// OffsetMin: the airline timetable this many minutes later is flown
	// now (#738).
	OffsetMin float64 `json:"offsetMin,omitempty"`
	Seed      uint64  `json:"seed"`
	// SeedByHourOfDay: the timetable and the parked aircraft the same on
	// any date (#1763).
	SeedByHourOfDay bool                    `json:"seedByHourOfDay,omitempty"`
	Active          int                     `json:"active"`
	Flights         []traffic.ManagedFlight `json:"flights"`
	// Now is the traffic time the flights' times are in (#413).
	Now time.Time `json:"now"`
	OverflightTraffic
	// StartStands, NightStops: the session's (#1677); 0 the defaults.
	StartStands int `json:"startStands,omitempty"`
	NightStops  int `json:"nightStops,omitempty"`
	// Ties: the airports' ties set (#1678).
	Ties map[string]traffic.AirportTie `json:"ties,omitempty"`
}

func registerSchedule(mux *http.ServeMux, st *state) {
	sched := func(w http.ResponseWriter) *scheduler {
		st.mu.Lock()
		s := st.schedule
		st.mu.Unlock()
		if s == nil {
			http.Error(w, "simulator not connected", http.StatusServiceUnavailable)
		}
		return s
	}
	mux.HandleFunc("GET /api/schedule", func(w http.ResponseWriter, r *http.Request) {
		s := sched(w)
		if s == nil {
			return
		}
		s.mu.Lock()
		density, seed, ifr, vfr, gen, off, perHour := s.density, s.seed, !s.noIFR, !s.noVFR, !s.noGen, s.offset.Minutes(), s.overPerHour
		s.mu.Unlock() // never held while calling the manager (its Source takes it)
		if perHour <= 0 {
			perHour = defaultOverflightsPerHour
		}
		o := s.mgr.Options()
		v := scheduleView{Enabled: s.mgr.Enabled(), Airports: s.mgr.Airports(), Density: density, Seed: seed, IFR: ifr, VFR: vfr, Generator: gen, OffsetMin: off,
			MaxAircraft: o.MaxAircraft, MaxObjects: o.MaxObjects, OverflightsPerHour: perHour, MaxOverflights: o.MaxOverflights, Others: o.Others, Active: s.mgr.Active(), Flights: s.mgr.Flights(), Now: s.cc.clock.Now()}
		s.mu.Lock()
		v.SeedByHourOfDay = s.byHourOfDay
		if t := s.tiers; t.On() {
			v.MaxOverflights = s.maxOverflightsOr()
			v.OverflightMaterialiseNM, v.OverflightDematerialiseNM, v.MaxVirtualOverflights = t.MaterialiseNM, t.Dematerialise(), t.Virtual()
		}
		s.mu.Unlock()
		v.VirtualOverflights = s.virtualCount()
		v.OverflightTraffic = s.overflightTrafficView()
		v.StartStands, v.NightStops = s.mgr.StandLimits()
		v.Ties = s.st.core.airportTies()
		writeJSON(w, v)
	})
	postSchedule := func(w http.ResponseWriter, r *http.Request) {
		s := sched(w)
		if s == nil {
			return
		}
		var req struct {
			Enabled     *bool    `json:"enabled"`
			ICAO        string   `json:"icao"`
			Airports    []string `json:"airports"` // several (#371); icao is one
			Density     float64  `json:"density"`
			MaxAircraft int      `json:"maxAircraft"`
			// MaxObjects: our objects in view at an airport at once (absent:
			// kept; negative: no limit).
			MaxObjects *int `json:"maxObjects"`
			// Overflights: in the peak hour at density 1 (from the next hour
			// planned), and at once.
			OverflightsPerHour float64 `json:"overflightsPerHour"`
			MaxOverflights     int     `json:"maxOverflights"`
			// The overflights' distance tiers (#1482): 0 keeps what is set,
			// a negative materialise range turns them off.
			OverflightMaterialiseNM   float64 `json:"overflightMaterialiseNM"`
			OverflightDematerialiseNM float64 `json:"overflightDematerialiseNM"`
			MaxVirtualOverflights     int     `json:"maxVirtualOverflights"`
			Seed                      *uint64 `json:"seed"`
			// SeedByHourOfDay: the same day on any date (#1763); absent kept.
			SeedByHourOfDay   *bool    `json:"seedByHourOfDay"`
			Others            string   `json:"others"`    // respect | ignore
			IFR               *bool    `json:"ifr"`       // airline flights and overflights
			VFR               *bool    `json:"vfr"`       // light aircraft through the circuit
			Generator         *bool    `json:"generator"` // false: only flights added (POST /api/flights, #738)
			OffsetMin         *float64 `json:"offsetMin"` // the airline timetable this many minutes later flown now (#738)
			OverflightTraffic          // overflights and transits (#1483–#1487)
			// StartStands, NightStops per airport for this session (#1677):
			// absent kept, 0 the default again, negative none.
			StartStands *int `json:"startStands"`
			NightStops  *int `json:"nightStops"`
			// Ties: airports' region and like-airport (#1678); absent kept,
			// {} cleared.
			Ties map[string]traffic.AirportTie `json:"ties"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		if req.Density > 0 {
			s.density = req.Density
			s.fuelResize.Store(true)
		}
		if req.OverflightsPerHour > 0 {
			s.overPerHour = req.OverflightsPerHour
		}
		if req.Seed != nil {
			s.seed = *req.Seed
		}
		if req.SeedByHourOfDay != nil {
			s.byHourOfDay = *req.SeedByHourOfDay
		}
		if s.byHourOfDay {
			seed := s.seed
			s.st.core.sameDay.Store(&seed)
		} else {
			s.st.core.sameDay.Store(nil)
		}
		if req.IFR != nil {
			s.noIFR = !*req.IFR
		}
		if req.VFR != nil {
			s.noVFR = !*req.VFR
		}
		if req.Generator != nil {
			s.noGen = !*req.Generator
		}
		if req.OffsetMin != nil {
			s.offset = time.Duration(*req.OffsetMin * float64(time.Minute))
		}
		s.mu.Unlock()
		// Switched off: its flights not yet in the simulator go at once (the
		// hours already planned would otherwise still bring them); those
		// flying finish their flight.
		if req.IFR != nil && !*req.IFR || req.VFR != nil && !*req.VFR {
			now := s.cc.clock.Now()
			for _, f := range s.mgr.Flights() {
				vfr := f.Rules == "VFR"
				if f.Status == traffic.FlightScheduled && (vfr && req.VFR != nil && !*req.VFR || !vfr && req.IFR != nil && !*req.IFR) {
					s.mgr.Remove(f.Callsign, now)
				}
			}
		}
		if req.MaxAircraft > 0 {
			s.mgr.SetLimits(req.MaxAircraft, req.MaxAircraft)
		}
		if req.MaxObjects != nil {
			s.mgr.SetMaxObjects(*req.MaxObjects)
		}
		if req.StartStands != nil {
			s.mgr.SetStartStands(*req.StartStands)
		}
		if req.NightStops != nil {
			s.mgr.SetNightStops(*req.NightStops)
		}
		retie := req.Ties != nil
		if retie {
			s.st.core.setAirportTies(req.Ties)
		}
		s.mu.Lock()
		if req.MaxOverflights > 0 {
			s.maxOver = req.MaxOverflights
		}
		if v := req.OverflightMaterialiseNM; v != 0 {
			s.tiers.MaterialiseNM = max(v, 0)
		}
		if v := req.OverflightDematerialiseNM; v != 0 {
			s.tiers.DematerialiseNM = max(v, 0)
		}
		if v := req.MaxVirtualOverflights; v != 0 {
			s.tiers.MaxVirtual = max(v, 0)
		}
		s.mu.Unlock()
		s.applyOverflightCaps()
		s.setOverflightTraffic(req.OverflightTraffic)
		if req.ICAO != "" {
			req.Airports = append(req.Airports, req.ICAO)
		}
		var airports []string
		for _, a := range req.Airports {
			icao := strings.ToUpper(strings.TrimSpace(a))
			if icao == "" || slices.Contains(airports, icao) {
				continue
			}
			// Loaded now if not yet: its stands, runways and procedures.
			if _, err := st.cache.Graph(icao); err != nil {
				ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
				_, err = st.load(ctx, icao, false, st.requests)
				cancel()
				if err != nil {
					http.Error(w, "loading "+icao+": "+err.Error(), http.StatusUnprocessableEntity)
					return
				}
			}
			airports = append(airports, icao)
		}
		if len(airports) > 0 {
			s.mgr.SetAirports(airports...)
			s.mu.Lock()
			s.focus = airports
			s.mu.Unlock()
		}
		switch req.Others {
		case "respect":
			s.mgr.SetOthers(traffic.OtherRespect)
		case "ignore":
			s.mgr.SetOthers(traffic.OtherIgnore)
		}
		if req.Enabled != nil {
			s.enable(*req.Enabled)
		}
		if retie {
			s.mgr.Replan() // the hours ahead drawn again with the ties
		}
		o := s.mgr.Options()
		s.mu.Lock()
		density, ifr, vfr, perHour := s.density, !s.noIFR, !s.noVFR, s.overPerHour
		s.mu.Unlock()
		if perHour <= 0 {
			perHour = defaultOverflightsPerHour
		}
		onOff := map[bool]string{true: "on", false: "off"}
		tlog.printf("schedule: %v at %s, density %.1f, max %d aircraft, overflights %.0f/h (max %d), IFR %s, VFR %s, other traffic: %s", onOff[s.mgr.Enabled()],
			strings.Join(s.mgr.Airports(), ","), density, o.MaxAircraft, perHour*density, o.MaxOverflights, onOff[ifr], onOff[vfr], o.Others)
		if t := s.tiersNow(); t.On() {
			s.mu.Lock()
			in := s.maxOverflightsOr()
			s.mu.Unlock()
			tlog.printf("schedule: overflights virtual beyond %.0f NM of the viewer, in the simulator within %.0f NM (max %d in it, %d in all)", t.Dematerialise(), t.MaterialiseNM, in, t.Virtual())
		}
		w.WriteHeader(http.StatusNoContent)
	}
	// Each setting taken is kept and set again on the next connection: a
	// connection lost and made again (the simulator dropped it) brought the
	// schedule back off, and no traffic for an hour (live, 2026-10-17).
	replay := func(body []byte) int {
		rec := httptest.NewRecorder()
		postSchedule(rec, httptest.NewRequest("POST", "/api/schedule", bytes.NewReader(body)))
		return rec.Code
	}
	st.mu.Lock() // the API is built lazily, the connection reading it (replaySchedule)
	st.scheduleReplay = replay
	st.mu.Unlock()
	mux.HandleFunc("POST /api/schedule", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		sw := &statusWriter{ResponseWriter: w, code: http.StatusOK}
		postSchedule(sw, r)
		if sw.code < 300 {
			st.mu.Lock()
			st.scheduleSet = append(st.scheduleSet, body)
			if n := len(st.scheduleSet); n > scheduleSetKeep {
				st.scheduleSet = st.scheduleSet[n-scheduleSetKeep:]
			}
			st.mu.Unlock()
		}
	})
	// POST /api/flights [traffic.Flight] — flights at a chosen time (#737):
	// a callsign, origin and destination (one of them a scheduled airport),
	// the STD and STA in traffic time (GET /api/schedule's now), and an
	// airline or type; the manager spawns them as it does the timetable's.
	// Answers the flights taken; 422 when one cannot be; 409 when the
	// schedule is off (?queue=1 takes them for when it is on) or a call sign
	// is already scheduled or flying.
	mux.HandleFunc("POST /api/flights", func(w http.ResponseWriter, r *http.Request) {
		s := sched(w)
		if s == nil {
			return
		}
		var flights []traffic.Flight
		if err := json.NewDecoder(r.Body).Decode(&flights); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		managed, now := s.mgr.Airports(), s.cc.clock.Now()
		// Nothing would fly them while the manager is off (a session flying
		// its own spawner, /api/schedule {enabled:false}): refused, unless
		// the caller queues them before it turns it on (?queue=1) (#95
		// VECTOR.PRO: taken, listed as scheduled, and never flown).
		if !s.mgr.Enabled() && r.URL.Query().Get("queue") != "1" {
			http.Error(w, "the schedule is off: nothing would fly these flights (POST /api/schedule {\"enabled\":true, \"generator\":false} flies only the flights added; ?queue=1 takes them for later)", http.StatusConflict)
			return
		}
		// A call sign already on the timetable as the same kind of flight
		// (the manager's key: a departure, an arrival), or twice so in this
		// list, is refused: the manager kept the first and dropped the
		// second, answered 200 all the same (#95). An arrival and a
		// departure may share one, as a through flight does.
		taken := map[string]bool{}
		for _, mf := range s.mgr.Flights() {
			if mf.Status != traffic.FlightDone && mf.Status != traffic.FlightCancelled {
				taken[mf.Key()] = true
			}
		}
		for i := range flights {
			f := &flights[i]
			f.Callsign, f.Origin, f.Destination = strings.ToUpper(f.Callsign), strings.ToUpper(f.Origin), strings.ToUpper(f.Destination)
			if f.Airline == "" && len(f.Callsign) > 3 {
				f.Airline = f.Callsign[:3]
			}
			switch {
			case f.Callsign == "" || f.Origin == "" || f.Destination == "":
				http.Error(w, fmt.Sprintf("flight %d: callsign, origin and destination are needed", i), http.StatusUnprocessableEntity)
				return
			case !slices.Contains(managed, f.Origin) && !slices.Contains(managed, f.Destination):
				http.Error(w, fmt.Sprintf("%s: neither %s nor %s is a scheduled airport (%s)", f.Callsign, f.Origin, f.Destination, strings.Join(managed, ",")), http.StatusUnprocessableEntity)
				return
			case slices.Contains(managed, f.Origin) && f.STD.IsZero(), slices.Contains(managed, f.Destination) && f.STA.IsZero():
				http.Error(w, f.Callsign+": an STD from a scheduled airport and an STA to one are needed", http.StatusUnprocessableEntity)
				return
			}
			var keys []string
			if slices.Contains(managed, f.Origin) {
				keys = append(keys, traffic.ManagedFlight{Flight: *f, Kind: "departure"}.Key())
			}
			if slices.Contains(managed, f.Destination) {
				keys = append(keys, traffic.ManagedFlight{Flight: *f, Kind: "arrival"}.Key())
			}
			for _, k := range keys {
				if taken[k] {
					http.Error(w, fmt.Sprintf("%s is already scheduled (%s)", f.Callsign, k), http.StatusConflict)
					return
				}
			}
			if s.cc != nil && s.cc.byTail(f.Callsign) != nil {
				http.Error(w, f.Callsign+" is already flying", http.StatusConflict)
				return
			}
			for _, k := range keys {
				taken[k] = true
			}
			if f.Type == "" {
				f.Type = "A320"
			}
			// Refused here, not flown en route to be cancelled at its
			// handover for want of a stand (standFits).
			for _, icao := range []string{f.Origin, f.Destination} {
				if l, ok := s.st.cache.Layout(icao); ok && l != nil && len(l.Parking) > 0 && slices.Contains(managed, icao) &&
					!standFits(l, f.Type, s.standUse(traffic.ManagedFlight{Flight: *f})) {
					http.Error(w, fmt.Sprintf("%s: no stand at %s fits a %s", f.Callsign, icao, f.Type), http.StatusUnprocessableEntity)
					return
				}
			}
			// Nor to an airport with no runway it can land on (#1718).
			if l, ok := s.st.cache.Layout(f.Destination); ok && l != nil && slices.Contains(managed, f.Destination) && !landsAt(l, f.Type) {
				http.Error(w, fmt.Sprintf("%s: no runway at %s long enough for a %s to land (needs %.0f m)", f.Callsign, f.Destination, f.Type, traffic.RequiredLandingRun(f.Type)), http.StatusUnprocessableEntity)
				return
			}
			// An arrival appears ArrivalLead before its STA to fly the STAR
			// and approach: one added later than that (and ArrivalLate) is
			// refused here rather than cancelled at once.
			o := s.mgr.Options()
			lead := o.ArrivalLead
			if f.Rules == "VFR" {
				lead = o.VFRLead
			}
			if slices.Contains(managed, f.Destination) && now.After(f.STA.Add(-lead).Add(o.ArrivalLate)) {
				http.Error(w, fmt.Sprintf("%s: STA %s is too soon: an arrival is added at least %v before its STA (it appears %v before, to fly the STAR and approach)",
					f.Callsign, f.STA.In(now.Location()).Format("15:04"), lead-o.ArrivalLate, lead), http.StatusUnprocessableEntity)
				return
			}
		}
		s.mgr.Add(flights)
		for _, f := range flights {
			tlog.printf("%-6s schedule: added %s → %s, %s, STD %s, STA %s", f.Callsign, f.Origin, f.Destination, f.Type, f.STD.In(now.Location()).Format("15:04"), f.STA.In(now.Location()).Format("15:04"))
		}
		writeJSON(w, flights)
	})
	// GET /api/flights — the manager's flights (as GET /api/schedule's).
	mux.HandleFunc("GET /api/flights", func(w http.ResponseWriter, r *http.Request) {
		s := sched(w)
		if s == nil {
			return
		}
		writeJSON(w, s.mgr.Flights())
	})
	mux.HandleFunc("GET /api/boards", func(w http.ResponseWriter, r *http.Request) {
		s := sched(w)
		if s == nil {
			return
		}
		deps, arrs := s.mgr.Board(strings.ToUpper(r.URL.Query().Get("icao")))
		if deps == nil {
			deps = []traffic.ManagedFlight{}
		}
		if arrs == nil {
			arrs = []traffic.ManagedFlight{}
		}
		writeJSON(w, map[string]any{"departures": deps, "arrivals": arrs})
	})
}

// usedCallsignsLocked are the call signs given less than usedCallsignFor
// before from, the airports' flights and the overflights alike (#98,
// #1708); older ones are forgotten. s.mu held.
func (s *scheduler) usedCallsignsLocked(from time.Time) map[string]bool {
	used := map[string]bool{}
	for cs, at := range s.usedCS {
		if from.Sub(at) > usedCallsignFor {
			delete(s.usedCS, cs)
			continue
		}
		used[cs] = true
	}
	return used
}

// noteCallsignsLocked records the call signs of fs as given at from, so
// neither schedule gives them again. s.mu held.
func (s *scheduler) noteCallsignsLocked(fs []traffic.Flight, from time.Time) {
	if s.usedCS == nil {
		s.usedCS = map[string]time.Time{}
	}
	for _, f := range fs {
		s.usedCS[f.Callsign] = from
	}
}

// usedCallsignFor: a scheduled call sign is not given again for this long.
const usedCallsignFor = 12 * time.Hour

// scheduleSetKeep: the schedule settings kept to set again at most.
const scheduleSetKeep = 32

// statusWriter notes the status a handler answers.
type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}

// replaySchedule sets the schedule settings taken before on this
// connection's scheduler, in order (a connection made again).
func (st *state) replaySchedule() {
	st.mu.Lock()
	set, replay := slices.Clone(st.scheduleSet), st.scheduleReplay
	st.mu.Unlock()
	if replay == nil || len(set) == 0 {
		return
	}
	for _, body := range set {
		if code := replay(body); code >= 300 {
			tlog.printf("schedule: setting again after the connection failed (%d): %s", code, body)
		}
	}
	tlog.printf("schedule: set again after the connection (%d settings)", len(set))
}

// seedAt is the seed of the hour from: the seed and the hour (from.Unix
// hours), so each hour draws its own; with byHourOfDay the seed and the
// local hour of day at the first of focus only, the same day on any date
// (#1763). s.mu held.
func (s *scheduler) seedAt(from time.Time, focus []string) uint64 {
	if !s.byHourOfDay {
		return s.seed ^ uint64(from.Unix()/3600)
	}
	h := from.UTC().Hour()
	if len(focus) > 0 && s.st != nil && s.st.cache != nil {
		if l, ok := s.st.cache.Layout(focus[0]); ok {
			h = traffic.LocalHour(focus[0], airport.LatLon{Lat: l.Latitude, Lon: l.Longitude}, from)
		}
	}
	return s.seed ^ uint64(h)
}
