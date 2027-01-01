package world

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// airportTies are the focus airports' ties set (ScheduleSettings.Ties,
// #1678); nil none.
func (c *core) airportTies() map[string]traffic.AirportTie {
	if c == nil {
		return nil
	}
	if p := c.ties.Load(); p != nil {
		return *p
	}
	return nil
}

// setAirportTies replaces the ties, by upper-case code; empty clears them.
func (c *core) setAirportTies(ties map[string]traffic.AirportTie) {
	if len(ties) == 0 {
		c.ties.Store(nil)
		return
	}
	m := make(map[string]traffic.AirportTie, len(ties))
	for icao, t := range ties {
		t.Region = strings.ToUpper(strings.TrimSpace(t.Region))
		t.Like = strings.ToUpper(strings.TrimSpace(t.Like))
		m[strings.ToUpper(strings.TrimSpace(icao))] = t
	}
	c.ties.Store(&m)
}

// tieRegion is the region an airport's airlines serve it by, as the
// timetable takes it: its tie's Region, its Like's prefix, else its code's
// (#1678).
func tieRegion(icao string, t traffic.AirportTie) string {
	switch {
	case t.Region != "":
		return t.Region
	case t.Like != "":
		return t.Like[:min(2, len(t.Like))]
	}
	return icao[:min(2, len(icao))]
}

// core is the traffic engine's state that outlives a connection: what the
// library's World will hold (#710). One per process today; the control
// center of each connection reaches it as cc.core.
type core struct {
	// moments: the instants worth a cut, across connections (moments.go).
	moments *momentLog
	// log is the traffic log (console, file, /api/control/log).
	log *trafficLog

	// prio: the call signs with priority, an emergency (emergency.go).
	prio priorities
	// staff: the stations players work (staffed.go, #1096).
	staff staffing
	// lights: the players' lighting switches (lighting.go, #1765).
	lights lightingStore

	// cityOf: an airport's city, set by the host (SetAirportCity).
	cityOf atomic.Pointer[func(icao string) string]
	// ties: the focus airports' region and like-airport apart from their
	// codes (ScheduleSettings.Ties, #1678); nil none.
	ties atomic.Pointer[map[string]traffic.AirportTie]

	// parked: the parked aircraft's local tuning (parked.go).
	parked *parkedStore
	// sameDay: the schedule's seed when it draws the same day on any date
	// (seedByHourOfDay, #1763): the parked aircraft too; nil by the date.
	sameDay atomic.Pointer[uint64]

	// runwaysClosed: runways closed by the host (closures.go), made once.
	runwaysClosed *closures
	closedOnce    sync.Once
	// wx: the weather operations (weatherops.go), made once.
	wx     *wxOps
	wxOnce sync.Once
	// flow: the flow operations (flowops.go), made once.
	flow     *flowOps
	flowOnce sync.Once
	// gnd: the ground disruptions (groundops.go), made once.
	gnd     *gndOps
	gndOnce sync.Once
	// realismX: the realism extras (realismops.go), made once.
	realismX    *realismOps
	realismOnce sync.Once
	// violX: the violations (violationops.go), made once.
	violX    *violationOps
	violOnce sync.Once
	// specialX: the special flights (specialops.go), made once.
	specialX    *specialOps
	specialOnce sync.Once
	// vehicleSw: the ground vehicles by kind on or off (vehicles.go).
	vehicleSw    *vehicleSwitches
	vehiclesOnce sync.Once
	// vehicleRadioOff: the vehicles keep quiet on the radio (vehicles.go).
	vehicleRadioOff atomic.Bool
	// com1: the user aircraft's COM1 frequency ("118.100"; nil none yet),
	// for the overflights' radio (overflight_radio.go, #1487).
	com1 atomic.Pointer[string]
	// scanFrom: when the scan being taken began (UnixNano, traffic time),
	// the time of its positions (scanTime).
	scanFrom atomic.Int64

	// runwayMu guards selectors and inUse: each airport's runway in use,
	// one selector for the traffic and its ATIS (#454), and the last one
	// logged (#465).
	runwayMu  sync.Mutex
	selectors map[string]*nav.RunwaySelector
	inUse     map[string]string
	// servedMu guards served: each airport's runway ends its procedures
	// serve (servedEnds), for the runway in use (runwayLimits, #98). Its
	// own lock: the limits are built with the state's held.
	servedMu sync.Mutex
	served   map[string]func(end string) bool
	// busyMu guards busy: the airports with more arrivals within
	// runwayChangeGapNM on the final than finish on the old runway (the
	// towers' last look): no moment to change the runway in use.
	busyMu sync.Mutex
	busy   map[string]bool

	// ils: the airports' ILS and the lookups under way; circuits and
	// vfrSets: the circuits and reporting points set on the map, saved
	// beside it.
	ils      ilsStore
	circuits circuitStore
	vfrSets  vfrPointStore

	// player is the host's clearance of the user aircraft (World.ClearPlayer).
	player playerState

	// hooks are the host's (Options): the radio, COM1, scenes.
	hooks Options

	// zone is the managed airports' control zone class (-airspace, #570).
	zone traffic.AirspaceClass
	// pushes plans every stand's standard push of the airports we push
	// back at, in the background (planStandardPushes).
	pushes pushPlanQueue
}

func newCore(log *trafficLog) *core {
	return &core{moments: newMomentLog(), log: log, zone: traffic.ClassD, pushes: pushPlanQueue{log: log}, selectors: map[string]*nav.RunwaySelector{}, inUse: map[string]string{}, busy: map[string]bool{},
		ils:      ilsStore{byICAO: map[string]map[string]ilsInfo{}, pending: map[nav.FixKey][]ilsRef{}},
		circuits: circuitStore{m: map[string]map[string]traffic.CircuitConfig{}},
		vfrSets:  vfrPointStore{m: map[string][]traffic.ReportingPoint{}}}
}

// runwaySelector is icao's runway selector, made on first use.
// resettleRunways has every airport's runway choice follow the weather
// for nav.RunwaySettle, remembering none: a new connection, the
// simulator's weather loading (placeholder first, live LKPR 090°/10 kt
// held 06 for 40 minutes).
func (k *core) resettleRunways() {
	k.runwayMu.Lock()
	defer k.runwayMu.Unlock()
	for _, s := range k.selectors {
		s.Resettle()
	}
}

func (k *core) runwaySelector(icao string) *nav.RunwaySelector {
	k.runwayMu.Lock()
	defer k.runwayMu.Unlock()
	s := k.selectors[icao]
	if s == nil {
		// A change that is due waits for a gap in the traffic, as a tower
		// supervisor times it (the selector waits RunwayChangeMaxWait at
		// most; out of limits it changes at once).
		s = &nav.RunwaySelector{Ready: func(from, to nav.RunwayUse) bool {
			k.busyMu.Lock()
			defer k.busyMu.Unlock()
			return !k.busy[icao]
		}}
		s.Resettle() // its first weather may be the simulator's placeholder
		k.selectors[icao] = s
	}
	return s
}

// setProcedures keeps the runway ends icao's procedures serve.
func (k *core) setProcedures(icao string, p airport.Procedures) {
	k.servedMu.Lock()
	defer k.servedMu.Unlock()
	if k.served == nil {
		k.served = map[string]func(string) bool{}
	}
	k.served[strings.ToUpper(icao)] = servedEnds(p)
	k.realism().noteProcedures(icao, p) // glide path guidance for noise arrivals
}

// servedAt is the runway ends icao's procedures serve (nil: any).
func (k *core) servedAt(icao string) func(end string) bool {
	k.servedMu.Lock()
	defer k.servedMu.Unlock()
	return k.served[strings.ToUpper(icao)]
}

// setRunwaysBusy replaces the airports with no moment to change runway.
func (k *core) setRunwaysBusy(busy map[string]bool) {
	k.busyMu.Lock()
	k.busy = busy
	k.busyMu.Unlock()
}

// runwayChangeGapNM: an arrival this close on the final lands on the
// runway in use before a change.
const runwayChangeGapNM = 10.0

// logRunwayChange logs a change of icao's runway in use, with the wind
// that made it (#465: to see every change, and why, in the traffic log).
func (k *core) logRunwayChange(icao string, use nav.RunwayUse, w nav.Weather) {
	now := strings.Join(nav.Names(use.Departures), "+") + "/" + strings.Join(nav.Names(use.Arrivals), "+")
	k.runwayMu.Lock()
	before := k.inUse[icao]
	k.inUse[icao] = now
	k.runwayMu.Unlock()
	if before == now {
		return
	}
	head, cross := w.Components(use.Arrival.Heading)
	mode := ""
	if use.Parallel != nav.ParallelNone {
		mode = fmt.Sprintf(", %s, %.0f m apart", use.Parallel, use.SpacingM)
	}
	k.log.printf("runway in use %s: %s → %s (departures/arrivals)%s, wind %03.0f°/%.0f kt gust %.0f: headwind %.1f kt, crosswind %.1f kt on %s", icao, orNone(before), now, mode, w.WindDirTrue, w.WindKts, w.GustKts, head, cross, use.Arrival.Name)
}

// libraryIDs are the SimConnect ID bases of the library helpers the World
// creates (Options.IDBase).
type libraryIDs struct {
	loaderDef, loaderReq, procDef, procReq, navDef, navReq, airportList, injDef, injReq, injEvt uint32
	crawlDef, crawlReq, enrouteReq                                                              uint32
	// puppetRec, puppetReq: a primary's recorder, a follower's puppets (#964).
	puppetRec, puppetReq uint32
}

// libIDs are the helpers' IDs: the library defaults, or moved to IDBase.
func (k *core) libIDs() libraryIDs {
	if b := k.hooks.IDBase; b != 0 {
		return libraryIDs{b, b + 100, b + 200, b + 300, b + 400, b + 500, b + 600, b + 700, b + 800, b + 900, b + 1000, b + 1010, b + 1100, b + 2100, b + 2200}
	}
	return libraryIDs{airport.DefaultLoaderDefinitionBase, airport.DefaultLoaderRequestBase, airport.DefaultProcedureDefinitionBase, airport.DefaultProcedureRequestBase,
		nav.DefaultNavDefinitionBase, nav.DefaultNavRequestBase, traffic.DefaultAirportListRequestID,
		traffic.DefaultInjectDefinitionBase, traffic.DefaultInjectRequestBase, traffic.DefaultInjectEventBase, airwayCrawlDefBase, airwayCrawlReqBase, enrouteReqBase,
		puppetRecBase, puppetReqBase}
}

// arrivalRunwayInUse reports whether rwy is a runway in use for arrivals at
// icao as last chosen (none chosen yet: true), open.
func (k *core) arrivalRunwayInUse(icao, rwy string) bool {
	if (nav.RunwayLimits{Closed: k.closed(icao)}).ClosedEnd(rwy) {
		return false
	}
	k.runwayMu.Lock()
	now := k.inUse[icao]
	k.runwayMu.Unlock()
	_, arrs, ok := strings.Cut(now, "/")
	if !ok || arrs == "" {
		return true
	}
	return slices.Contains(strings.Split(arrs, "+"), rwy)
}
