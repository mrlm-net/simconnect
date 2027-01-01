// Command airport-map loads the complete ground layout of an airport from the
// simulator with pkg/airport (runways, taxi paths, taxi points, taxi names and
// parking spots) and serves it on an interactive Leaflet map at
// http://127.0.0.1:8080, with departure routes computed by pkg/airport.
//
// It is a visual debugging tool for taxi routing: every feature on the map
// shows its raw facility index and TYPE value in a popup, so the taxi graph
// can be checked against what SimConnect actually returns.
//
//	go run ./cmd/airport-map                      # live, default LKPR
//	go run ./cmd/airport-map -dump                # also save <ICAO>.json
//	go run ./cmd/airport-map -file LKPR.json      # offline, no simulator
package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// The page: web/index.html with its styles and scripts. web/classic.html
// is the previous page, served at /classic during the redesign.
//

// User aircraft position (and the simulation rate), polled once per
// second; the pause state as the simulator reports it (#413).
const (
	defAircraft uint32 = 2000
	reqAircraft uint32 = 2001
	evPause     uint32 = 2010
	evCom1Set   uint32 = 2011 // COM_RADIO_SET_HZ: the map tunes the user's COM1
	// A scene's time of day (Scene.Local).
	evZuluHours   uint32 = 2017
	evZuluMinutes uint32 = 2018
	// The simulation from the map: pause and resume, rate up and down.
	evPauseOn  uint32 = 2012
	evPauseOff uint32 = 2013
	evRateUp   uint32 = 2014
	evRateDown uint32 = 2015
	// evFrame: every rendered frame; the camera is set on it, in step
	// with the picture.
	evFrame uint32 = 2016
)

// simEvents are the simulator events the map's pause and rate buttons send.
var simEvents = map[string]struct {
	id    uint32
	event string
}{
	"pause":  {evPauseOn, "PAUSE_ON"},
	"resume": {evPauseOff, "PAUSE_OFF"},
	"faster": {evRateUp, "SIM_RATE_INCR"},
	"slower": {evRateDown, "SIM_RATE_DECR"},
}

// Live traffic scan, requested every second.
const (
	defTraffic    uint32 = 2002
	reqTraffic    uint32 = 2003
	trafficRadius uint32 = traffic.MaxScanRadiusMeters // meters around the user aircraft: SimConnect's maximum
)

// trafficRaw matches the defTraffic data definition (the names apart:
// trafficNames).
type trafficRaw struct {
	State                                          [256]byte
	Lat, Lon, AGL, GS, Heading, VS, OnGround, Gear float64
	Landing, Taxi, Strobe, Beacon, Nav             float64
	AltFt                                          float64 // MSL
}

// Traffic is one aircraft near the user, served at /api/traffic.
type Traffic struct {
	ObjectID uint32 `json:"objectId"`
	// Route: one of ours flown by MSFS AI, the way it still flies (its
	// plan, then its STAR); nil otherwise.
	Route       []airport.LatLon `json:"route,omitempty"`
	Title       string           `json:"title"`
	Tail        string           `json:"tail"`
	State       string           `json:"state"`
	Latitude    float64          `json:"lat"`
	Longitude   float64          `json:"lon"`
	AGL         float64          `json:"agl"`
	GroundKts   float64          `json:"groundKts"`
	Heading     float64          `json:"heading"`
	VerticalFpm float64          `json:"vs"`
	OnGround    bool             `json:"onGround"`
	Gear        float64          `json:"gear"`
	// Lights lists the lights that are on: L landing, T taxi, S strobe, B beacon, N nav.
	Lights string `json:"lights"`
	User   bool   `json:"user"`
	// Ours: driven by our controllers (spawned on the map or scheduled);
	// the rest is other traffic — MSFS AI, other add-ons.
	Ours bool `json:"ours"`
	// Span is the wing span in meters; Alt the altitude above sea level in feet.
	Span float64 `json:"span"`
	Alt  float64 `json:"alt"`
	// Type is the ICAO type designator from the model title ("B738"),
	// "" when not known.
	Type string `json:"type,omitempty"`
	// Virtual: one of ours flown by the World with no simulator object
	// (an overflight far from the viewer, #1482); ObjectID is then the
	// World's, no simulator's.
	Virtual bool `json:"virtual,omitempty"`
}

type aircraftRaw struct {
	Latitude  float64
	Longitude float64
	Heading   float64
	GroundKts float64
	OnGround  float64
	SimRate   float64 // SIMULATION RATE
	Com1      float64 // COM ACTIVE FREQUENCY:1, MHz
	Camera    float64 // CAMERA STATE: the simulator's camera now
	CamView   float64 // CAMERA VIEW TYPE AND INDEX:1: its view
	Zulu      float64 // ZULU TIME: seconds since midnight UTC, the simulator's
	Local     float64 // LOCAL TIME: seconds since local midnight
	Day       float64 // ZULU DAY OF MONTH
	Month     float64 // ZULU MONTH OF YEAR
	Year      float64 // ZULU YEAR
	DayPart   float64 // TIME OF DAY: 0 dawn, 1 day, 2 dusk, 3 night

	// GENERAL ENG COMBUSTION:1–4: an engine running.
	Eng1, Eng2, Eng3, Eng4 float64
}

// Aircraft is the user aircraft position served at /api/aircraft.
type Aircraft struct {
	Latitude  float64 `json:"lat"`
	Longitude float64 `json:"lon"`
	Heading   float64 `json:"heading"`
	GroundKts float64 `json:"groundKts"`
	OnGround  bool    `json:"onGround"`
	// SimRate and Paused: the simulator's rate and pause (traffic follows
	// them, #413).
	SimRate float64 `json:"simRate"`
	Paused  bool    `json:"paused"`
	// Camera is the simulator's CAMERA STATE now (its numbering differs
	// between versions: see simCameraStates).
	Camera  int `json:"camera"`
	CamView int `json:"cameraView"`
	// ZuluSec and LocalSec: the simulator's time of day, seconds since
	// midnight UTC and local (at the user's aircraft).
	ZuluSec  float64 `json:"zuluSec"`
	LocalSec float64 `json:"localSec"`
	// The simulator's UTC date, and the part of the day at the aircraft
	// (0 dawn, 1 day, 2 dusk, 3 night).
	ZuluDay   int       `json:"zuluDay"`
	ZuluMonth int       `json:"zuluMonth"`
	ZuluYear  int       `json:"zuluYear"`
	DayPart   int       `json:"dayPart"`
	Updated   time.Time `json:"updated"`

	// EnginesRunning: any engine of the user aircraft running.
	EnginesRunning bool `json:"enginesRunning"`
	// ObjectID is the user aircraft's object ID, as by-type scans report it.
	ObjectID uint32 `json:"objectId,omitempty"`
}

// airportResponse is the /api/airport payload: the Layout plus when it was
// fetched.
type airportResponse struct {
	*airport.Layout
	FetchedAt time.Time `json:"fetchedAt"`
	// Bridges are the taxiway gaps the taxi graph joins, to draw as
	// taxiway (airport.Layout.TaxiwayBridges).
	Bridges []airport.TaxiBridge `json:"bridges,omitempty"`
}

type state struct {
	// world is the World this state is (New): what a scene's actions run on.
	world *World
	// keepOnStop: Options.KeepOnStop.
	keepOnStop bool
	// held: the traffic held for a replay (hold.go), the World's, so a new
	// connection's scheduler keeps it (#1283); heldEnabled the schedule as
	// it was, or as set meanwhile, given back.
	held, heldEnabled bool
	// airportDump: Options.AirportDumpDir (offline.go).
	airportDump string
	// dropped counts the host's messages Feed dropped (queue full): a
	// layout loaded meanwhile may miss records (live, MyCrew: LKPR with no
	// runways), so it is loaded again.
	dropped atomic.Uint64
	// actLink, when set, makes the World an actuator: its simulator side
	// served on it to a director (#710).
	actLink link
	// core is the traffic engine's state that outlives a connection (#710).
	core *core
	// reviewDir holds GeoJSON overlays for review (GET /api/overlay).
	reviewDir string
	cache     *airport.Cache

	// sim sends a pause or rate event to the simulator (simEvents); nil
	// while not connected.
	sim func(action string) error

	// camera is the camera operator of the live connection (nil without).
	camera *cameraMan

	mu      sync.Mutex
	fetched map[string]time.Time
	waiters map[string][]chan error
	// refreshing: airports asked for with ?refresh, not read from the
	// disk cache (simcache.go).
	refreshing map[string]bool
	aircraft   *Aircraft
	traffic    []Traffic
	trafficAt  time.Time
	live       bool
	control    *controlCenter // traffic control while connected (#322)
	schedule   *scheduler     // scheduled traffic while connected (#368)
	// scheduleSet: the schedule settings posted (POST /api/schedule bodies, in
	// order), set again on the next connection; scheduleReplay applies one.
	scheduleSet    [][]byte
	scheduleReplay func(body []byte) int
	sequences      *sequences     // landing sequences while connected (#390)
	separation     *sepMonitor    // airborne separation (#395)
	towers         *towers        // runway controllers (#393)
	conflicts      *conflictWatch // airborne conflicts and resolutions (#395)
	tcas           *tcasWatch     // TCAS of ours (#450)
	// procedures are the SIDs, STARs and approaches by ICAO (#312), their
	// runway fixes on the layout's runway ends; proceduresRead the same as
	// read, which a changed layout places again (#1646).
	procedures     map[string]airport.Procedures
	proceduresRead map[string]airport.Procedures
	// airportRefs: every airport the simulator knows, worldwide, where it
	// is (ICAO → its list entry), asked once a connection: an overflight's
	// ends without loading them (planOverflight).
	airportRefs map[string]traffic.AirportRef
	// requests asks the connection to load an airport (load); airways is
	// the airway graph for flight plans (#331), nil for direct routes.
	requests chan<- string
	// airwayRoutes asks the connection for the airways along a flight's
	// way (PlanFlight).
	airwayRoutes chan airwayRoute
	// procRequests asks the connection for an airport's procedures alone (a
	// layout found in the cache without them); procAsked: asked already.
	procRequests chan string
	procAsked    map[string]bool
	airways      *nav.AirwayGraph
	// airwaysGiven is Options.Airways; airwaysBy each airport's read
	// from the sim (#799), merged into airways.
	airwaysGiven *nav.AirwayGraph
	airwaysBy    map[string]*nav.AirwayGraph
	// weather is the latest at the user aircraft; atis the information
	// services by ICAO (#357).
	weather *nav.Weather
	// weatherSet: set by the host (SetWeather), kept over the simulator's.
	weatherSet bool
	atis       map[string]*nav.ATISService
	// pads are the de-icing pads picked on the map (#323); pushes the
	// pushbacks drawn by hand.
	pads   *padStore
	pushes *pushStore
	// stations: the airports' own ATC stations (#722).
	stations *stationStore
	// modelRules: the local model rules (model_rules.go, #1024).
	modelRules  *modelRuleStore
	providers   *providerStore
	standRules  *standRuleStore
	tuning      *tuningStore     // the traffic's timing, local (schedule_tuning.go, #1303)
	doorOffsets *doorOffsetStore // jetway door offsets, local (jetways.go)
}

func (s *state) setLive(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = v
}

// finish records the outcome of a fetch and wakes everyone waiting for it.
// standardPushModel is the aircraft the stands' standard pushes are
// planned for: a narrow-body, the stands' usual user.
const standardPushModel = "FSLTL_B738_RYR"

// pushPlanQueue (core.pushes) plans stands' standard pushes
// (traffic.PlanStandardPushes): a stand then pushes the same way whatever
// the runway. On demand only: the stand of each departure placed, when not
// planned yet (an airport's saved ones are loaded on its first), one at a
// time in the background; a first visit costs only the stands traffic
// uses, not a sweep of every stand.
type pushPlanQueue struct {
	log    *trafficLog
	once   sync.Once
	mu     sync.Mutex
	loaded map[string]bool   // airports whose saved file was read
	queued map[standJob]bool // stands waiting or planned
	ch     chan standJob
}

// standJob is one stand to plan.
type standJob struct {
	g     *airport.Graph
	stand int
}

// standardPushDuty: the planner works this share of the time on one core,
// resting after each stand, so it never runs a core flat out.
const standardPushDuty = 0.15

// standardPushFile is where an airport's standard pushes are kept between
// runs ("" none): planned once per layout, loaded on later starts.
func standardPushFile(icao string) string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "mrlm-simconnect", "airport-map", "pushes", icao+".json")
}

// loadStandardPushes reads g's airport's saved standard pushes.
func loadStandardPushes(g *airport.Graph) {
	icao, file := g.Layout.ICAO, standardPushFile(g.Layout.ICAO)
	f, err := os.Open(file)
	if err != nil {
		return
	}
	n, err := traffic.LoadStandardPushes(f, g)
	f.Close()
	if err != nil {
		tlog.printf("%s: standard pushbacks not loaded from %s: %v", icao, file, err) // stale: planned again
		return
	}
	tlog.printf("%s: standard pushbacks of %d of %d stands loaded", icao, n, len(g.Layout.Parking))
}

// planStandardPush plans job's stand when not known yet, rests for the
// duty cycle, and saves the airport's file.
func planStandardPush(job standJob) {
	g := job.g
	if traffic.HasStandardPush(g, job.stand) {
		return
	}
	t := traffic.Now()
	traffic.PlanStandardPushes(g, standardPushModel, []int{job.stand})
	d := traffic.Since(t)
	saveStandardPushes(g, standardPushFile(g.Layout.ICAO))
	traffic.Sleep(time.Duration(float64(d) * (1 - standardPushDuty) / standardPushDuty))
}

// saveStandardPushes writes g's standard pushes planned so far to file,
// whole: a temporary file renamed over it.
func saveStandardPushes(g *airport.Graph, file string) {
	if file == "" {
		return
	}
	var buf bytes.Buffer
	if _, err := traffic.SaveStandardPushes(&buf, g); err != nil {
		return
	}
	tmp := file + ".tmp"
	err := os.MkdirAll(filepath.Dir(file), 0o755)
	if err == nil {
		err = os.WriteFile(tmp, buf.Bytes(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		tlog.printf("%s: standard pushbacks not saved: %v", g.Layout.ICAO, err)
	}
}

// want queues stand's standard push at g's airport (its saved ones loaded
// first, once per airport).
func (q *pushPlanQueue) want(g *airport.Graph, stand int) {
	q.once.Do(func() {
		q.loaded, q.queued, q.ch = map[string]bool{}, map[standJob]bool{}, make(chan standJob, 256)
		go func() {
			for job := range q.ch {
				planStandardPush(job)
				runtime.Gosched() // the tick first on a host with one thread (#1233)
			}
		}()
	})
	if stand < 0 || stand >= len(g.Layout.Parking) {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.loaded[g.Layout.ICAO] {
		q.loaded[g.Layout.ICAO] = true
		loadStandardPushes(g)
	}
	job := standJob{g, stand}
	if q.queued[job] || traffic.HasStandardPush(g, stand) {
		return
	}
	q.queued[job] = true
	select {
	case q.ch <- job:
	default:
		delete(q.queued, job) // full: asked again by the next departure
	}
}

func (s *state) finish(icao string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		s.fetched[icao] = traffic.Now().UTC()
	}
	for _, w := range s.waiters[icao] {
		w <- err
	}
	delete(s.waiters, icao)
}

// startWorld wires the World's decisions to cc — the front end's hooks,
// the schedule, sequences, separation, conflicts, towers and their ticks —
// and returns what stops them: on the World's own connection (runOn) or
// a director's, with the simulator side elsewhere (#710).
func (st *state) startWorld(cc *controlCenter) (stopWorld func()) {
	// The front end: the open maps, the voice and the camera hear it all.
	cc.onChange = func(topic string) {
		hub.publish(topic) // the open maps
		if h := st.core.hooks.OnChange; h != nil {
			h(topic)
		}
	}
	// The host hears each transmission on a goroutine of its own, in order:
	// called where it is said, with an aircraft's lock held, a host that
	// asked the World for its views from the callback deadlocked (E28).
	heard := make(chan traffic.Transmission, heardQueue)
	var heardMu sync.Mutex
	heardClosed := false
	go func() {
		for t := range heard {
			scenarioHeard(t) // a scenario's "ROLE:heard"
			st.mu.Lock()
			m := st.camera
			st.mu.Unlock()
			if m != nil && m.sceneRadio(t) {
				heardOnCamera(t) // not for the host, but a cue all the same
				continue
			}
			if h := st.core.hooks.OnTransmission; h != nil {
				h(t) // the host: its voice (#419), which cuts the camera as heard
			} else {
				heardOnCamera(t) // no voice: the camera cuts as it is said
			}
		}
	}()
	cc.onTransmission = func(t traffic.Transmission) {
		cc.changed("radio") // the open maps fetch it now (push.go)
		heardMu.Lock()
		defer heardMu.Unlock()
		if heardClosed {
			return
		}
		select {
		case heard <- t:
		default:
			fmt.Fprintf(stdout, "⚠️  transmission not heard (the host is %d behind): %s\n", heardQueue, t.Text)
		}
	}
	stopHeard := func() {
		heardMu.Lock()
		defer heardMu.Unlock()
		if !heardClosed {
			heardClosed = true
			close(heard)
		}
	}
	cc.graph = st.cache.Graph
	cc.layout = st.cache.Layout
	cc.loaded = st.cache.ICAOs
	cc.pads = st.pads.forAirport
	cc.localStations = st.stations.forAirport
	cc.weather = func() *nav.Weather {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.weather
	}
	cc.procedures = func(icao string) (airport.Procedures, bool) {
		st.mu.Lock()
		defer st.mu.Unlock()
		p, ok := st.procedures[icao]
		return p, ok
	}
	// Scheduled traffic: its own goroutine, as it waits for the connection.
	sched := newScheduler(st, cc)
	cc.extra = sched.handle
	seqs := newSequences(cc, sched)
	sep := newSepMonitor(cc.log)
	cw := newConflictWatch(sched)
	tcw := newTCASWatch(sched)
	cc.tcasView = tcw.view
	seqs.inConflict = cw.inConflict // conflict holds last until the conflict is over
	seqs.engaged = cw.engaged       // no shortcut undoes a resolution (#785)
	sched.engaged = cw.engaged      // one on a resolution's heading: predicted on it, not its route
	cc.climbStopped = cw.isStopped
	tw := newTowers(cc, sched)
	cc.landCleared = tw.landCleared
	cc.runwayBusy = tw.runwayBusy
	cc.arrivalLanding = tw.arrivalLanding
	cc.takeoffNeed = func(icao, rwy string, u traffic.RunwayUser) time.Duration {
		rc := traffic.NewRunwayController(traffic.RunwayControllerOptions{})
		if g, err := cc.graph(icao); err == nil {
			if r, ok := runwayOf(g.Layout, rwy); ok {
				tw.mu.Lock()
				if c := tw.ctl[icao+" "+r.Name()]; c != nil {
					rc = c
				}
				tw.mu.Unlock()
			}
		}
		return rc.TakeoffNeed(u)
	}
	cc.takeoffBlocker = func(it *controlled, lineUpIn time.Duration) string {
		g, err := cc.graph(it.ICAO)
		if err != nil {
			return ""
		}
		return tw.takeoffBlocker(it, g.Layout, lineUpIn)
	}
	cc.departureArrival = func(it *controlled, action string) string {
		g, err := cc.graph(it.ICAO)
		if err != nil {
			return ""
		}
		return tw.departureArrival(it, g.Layout, action)
	}
	cc.departureCleared, cc.departuresAhead = tw.departureCleared, tw.departuresAhead
	// A go-around is sequenced again (#394), and cleared to land again on
	// its next approach (#486).
	cc.crewDivert, cc.crewDiverting = seqs.crewDivert, seqs.crewDiverting
	cc.crewGoAround = tw.crewGoAround
	cc.rejoin = func(icao, tail string) {
		seqs.rejoin(icao, tail)
		tw.forgetLanding(tail)
		tw.dropBehind(tail) // nobody waits to line up behind an arrival that went around
	}
	cc.followed = seqs.behind
	cc.numberFor = seqs.numberFor
	// A call sign spawned again (a scene replayed): no clearance remembered.
	cc.forgetTower = tw.forgetTail
	cc.leftRunways = tw.leftRunways
	cc.forgetFlight = func(tail string) { seqs.forget(tail); cw.forget(tail) }
	cc.lineUpBehind = tw.behindNext
	cc.behindSaid = func(it *controlled) string { return tw.arrivalSaid(tw.nextArrival(it)) }
	cc.sequencesAt = seqs.at
	cc.canOpenGap = seqs.canOpenGap
	cc.changeDeadline = seqs.changeDeadline
	cc.plannedTraffic = sched.plannedTraffic
	cc.toFinal = func(icao, tail string) {
		if err := seqs.approachAction(icao, tail, "direct"); err != nil {
			cc.log.printf("%-6s arrival: direct to the final failed: %v", tail, err)
		}
	}
	cc.saidCallsign = sched.base.SaidCallsign // telephony as the schedule has it (#462)
	cc.namedAirport = sched.base.AirportName
	cc.atisLetter = st.atisLetter
	cc.atisRefresh = func(now time.Time, icao string) { st.atisTick(now, cc, []string{icao}) }
	stop := make(chan struct{}) // this connection only
	// tickDone: the second's work below has ended, waited for when the
	// World stops (#1701: a tick under way logged into the World started
	// next).
	tickDone := make(chan struct{})
	go func() {
		defer close(tickDone)
		t := traffic.NewTicker(time.Second)
		defer t.Stop()
		// The time stands still through its work on a manual clock (#1645).
		worked := t.Track()
		var atisAt time.Time // the last ATIS refresh (#418)
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				select {
				case <-stop: // stopped and the second come at once: stopped
					worked()
					return
				default:
				}
				now := cc.clock.Now() // traffic time (#413)
				// Each part on its own: a panic in one is logged and the rest
				// go on, the next second too (E27: it ended the World).
				safe := func(part string, f func()) { recoverTick(part, f) }
				if now.Sub(atisAt) >= time.Minute {
					atisAt = now
					safe("atis", func() { st.atisTick(now, cc, sched.airports()) })
				}
				// LVP, the runway's surface and the cells (weatherops.go).
				safe("weather ops", func() { cc.wxTick(now, sched.airports()) })
				// Runway inspections, debris and birds (groundops.go).
				safe("ground ops", func() { cc.groundTick(now, sched.airports()) })
				safe("pending", func() { cc.pending.run(now) })  // clearances and actions in radio order (#462)
				safe("agenda", func() { cc.agenda.run(now) })    // the controllers' calls, most urgent first
				safe("runways", func() { cc.checkRunways(now) }) // a new runway in use re-plans the traffic (#456)
				safe("staffed", func() { cc.checkStaffed(now) }) // the player's aircraft on staffed stations (#1096)
				safe("stop bars", cc.crewStopBars)               // crews at a lit stop bar (#1765)
				// The AI's errors and the user aircraft's violations
				// (violationops.go).
				safe("violations", func() { cc.violationsTick(now, sched.airports()) })
				// VIP and military movements (specialops.go).
				safe("special ops", func() { cc.specialTick(now, sched.airports()) })
				safe("schedule", func() { sched.tick(now) })
				safe("sequences", func() { seqs.tick(now) })
				air := cc.world.Aircraft()
				// Ours by our call sign, not the object's first ATC ID: a
				// turnaround flies on in the arrival's object (live, KLM1433
				// seen as KLM185, not steered as our departure).
				tails := cc.ownTails()
				for i := range air {
					if tail := tails[air[i].ObjectID]; tail != "" {
						air[i].Tail = tail
					}
				}
				safe("separation", func() {
					sep.needed = cc.separationNeeded(air, sched.airports())
					sep.tick(now, air)
				})
				safe("conflicts", func() {
					// The military crossings with no object too (specialops.go):
					// other traffic, ours kept clear of them.
					if jets := cc.specialAircraft(now); len(jets) > 0 {
						cw.tick(now, append(slices.Clone(air), jets...))
						return
					}
					cw.tick(now, air)
				})
				safe("tcas", func() { tcw.tick(now, air) })
				safe("towers", func() { tw.tick(now) })
				worked()
			}
		}
	}()
	st.mu.Lock()
	st.control, st.schedule, st.sequences, st.separation, st.towers, st.conflicts, st.tcas = cc, sched, seqs, sep, tw, cw, tcw
	st.mu.Unlock()
	go st.replaySchedule() // as set before a connection lost (it loads its airports)

	st.setLive(true)
	return func() {
		close(stop)
		wait := time.NewTimer(removeLogWait)
		select {
		case <-tickDone:
		case <-wait.C:
		}
		wait.Stop()
		stopHeard()
		st.mu.Lock()
		st.control, st.schedule, st.sequences, st.separation, st.towers, st.conflicts, st.tcas = nil, nil, nil, nil, nil, nil, nil
		st.mu.Unlock()
		st.setLive(false)
	}
}

// heardQueue: transmissions waiting for the host (OnTransmission) at most;
// beyond, one is dropped with a warning rather than blocking the engine.
const heardQueue = 256

// runOn runs the traffic on a connected client whose messages arrive on
// stream (the client's own, or a host's fed through World.Feed), until ctx
// ends (ctx.Err()) or stream closes (nil: the simulator went away).
// slowStep: a step of the connection loop longer than this is logged.
const slowStep = 40 * time.Millisecond

// msgLabel names a message for the slow-step log.
func msgLabel(m engine.Message) string {
	if m.SIMCONNECT_RECV == nil {
		return "message"
	}
	return fmt.Sprintf("message %d", m.DwID)
}

// handled (nil: not told) is called once for each message taken from
// stream when the World has finished with it (World.InFlight).
func runOn(ctx context.Context, st *state, client engine.Client, stream <-chan engine.Message, handled func(), requests <-chan string, dumpDir string) error {
	st.core.resettleRunways()
	if err := client.SubscribeToSystemEvent(evFrame, "Frame"); err != nil {
		fmt.Fprintln(stdout, "❌ SubscribeToSystemEvent(Frame):", err)
	}
	if e, ok := client.(systemEventStater); ok {
		e.SetSystemEventState(evFrame, types.SIMCONNECT_STATE_OFF) // on with the camera
	}
	if err := client.SubscribeToSystemEvent(evPause, "Pause"); err != nil {
		fmt.Fprintln(stdout, "❌ SubscribeToSystemEvent(Pause):", err)
	}
	// Following COM1 both ways: a frequency picked on the map tunes it.
	for id, name := range map[uint32]string{evZuluHours: "ZULU_HOURS_SET", evZuluMinutes: "ZULU_MINUTES_SET"} {
		if err := client.MapClientEventToSimEvent(id, name); err != nil {
			fmt.Fprintf(stdout, "❌ MapClientEventToSimEvent(%s): %v\n", name, err)
		}
	}
	if err := client.MapClientEventToSimEvent(evCom1Set, "COM_RADIO_SET_HZ"); err != nil {
		fmt.Fprintln(stdout, "❌ MapClientEventToSimEvent(COM_RADIO_SET_HZ):", err)
	}
	for _, e := range simEvents {
		if err := client.MapClientEventToSimEvent(e.id, e.event); err != nil {
			fmt.Fprintf(stdout, "❌ MapClientEventToSimEvent(%s): %v\n", e.event, err)
		}
	}
	for i, v := range []struct{ name, unit string }{
		{"PLANE LATITUDE", "degrees"},
		{"PLANE LONGITUDE", "degrees"},
		{"PLANE HEADING DEGREES TRUE", "degrees"},
		{"GROUND VELOCITY", "knots"},
		{"SIM ON GROUND", "bool"},
		{"SIMULATION RATE", "number"},
		{"COM ACTIVE FREQUENCY:1", "MHz"},
		{"CAMERA STATE", "number"},
		{"CAMERA VIEW TYPE AND INDEX:1", "number"},
		{"ZULU TIME", "seconds"},
		{"LOCAL TIME", "seconds"},
		{"ZULU DAY OF MONTH", "number"},
		{"ZULU MONTH OF YEAR", "number"},
		{"ZULU YEAR", "number"},
		{"TIME OF DAY", "enum"},
		{"GENERAL ENG COMBUSTION:1", "bool"},
		{"GENERAL ENG COMBUSTION:2", "bool"},
		{"GENERAL ENG COMBUSTION:3", "bool"},
		{"GENERAL ENG COMBUSTION:4", "bool"},
	} {
		if err := client.AddToDataDefinition(defAircraft, v.name, v.unit, types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(i)); err != nil {
			fmt.Fprintf(stdout, "❌ AddToDataDefinition(%q): %v\n", v.name, err)
		}
	}
	if err := client.RequestDataOnSimObject(reqAircraft, defAircraft, types.SIMCONNECT_OBJECT_ID_USER,
		types.SIMCONNECT_PERIOD_SECOND, types.SIMCONNECT_DATA_REQUEST_FLAG_DEFAULT, 0, 0, 0); err != nil {
		fmt.Fprintf(stdout, "❌ RequestDataOnSimObject: %v\n", err)
	}

	defineTrafficScan(client)
	var (
		scan   []Traffic
		userID uint32
		// Last position per object: aircraft moved by position injection
		// (pkg/traffic Injector) report 0 kt, so their speed is derived.
		lastPos = map[uint32]fix{}
		names   = newTrafficNames()
		// scanAsked: when the last traffic scan was asked (traffic time).
		scanAsked time.Time
	)

	// The loader sends facility requests; this loop hands it every message.
	ids := st.core.libIDs()
	loader := airport.NewLoader(client, airport.LoaderWithCache(st.cache), airport.LoaderWithIDs(ids.loaderDef, ids.loaderReq),
		airport.LoaderWithTimeout(loaderTimeout)) // its error before the callers' 30 s
	procLoader := airport.NewProcedureLoaderWithIDs(client, ids.procDef, ids.procReq)
	// The runways' ILS: frequency and name from their navaid records.
	navLoader := nav.NewNavLoaderWithIDs(client, ids.navDef, ids.navReq, 8)
	st.core.resetILS() // lookups of a connection before: never answered now
	// Weather at the user aircraft, whenever it changes.
	weather := nav.NewWeatherReader(client, weatherDefID, weatherReqID)
	if err := weather.Subscribe(); err != nil {
		fmt.Fprintf(stdout, "⚠️  weather: %v\n", err)
	}

	// Traffic control: controllers live in this goroutine; HTTP handlers
	// queue commands to it.
	cc := newControlCenter(client, st.core)
	cc.airportRefs = func() map[string]traffic.AirportRef {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.airportRefs
	}
	stopWorld := st.startWorld(cc)
	defer stopWorld()
	defer strutsLessons.attach(cc.inj)()
	// COM1 tuned from the map, in this connection's goroutine.
	if h := st.core.hooks.OnTune; h != nil {
		defer h(nil)
		h(func(mhz float64) error {
			return cc.do(func() error {
				return client.TransmitClientEvent(types.SIMCONNECT_OBJECT_ID_USER, evCom1Set, uint32(math.Round(mhz*1e6)),
					types.SIMCONNECT_GROUP_PRIORITY_HIGHEST, types.SIMCONNECT_EVENT_FLAG_GROUPID_IS_PRIORITY)
			})
		})
	}
	// What the loop reads goes to the World through the feed (#710).
	var feed simFeed = localFeed{st: st, cc: cc}
	// An actuator (#710): its simulator side served to a director.
	var act *actuatorSim
	st.mu.Lock()
	actLink := st.actLink
	st.mu.Unlock()
	if actLink != nil {
		act, feed = st.actuate(ctx, cc, client, actLink)
	}
	// The airways around each airport loaded, from the sim (#799).
	airways := newAirwayKeeper(client, feed, st.core.hooks.DataDir, st.core.hooks.AirwaysMaxAge, ids.crawlDef, ids.crawlReq, st.core.log.printf)
	// The airports around, for the traffic picture: now and every minute.
	airports := traffic.NewAirportLister(client, ids.airportList)
	if err := airports.Request(); err != nil {
		fmt.Fprintf(stdout, "⚠️  airport list: %v\n", err)
	}
	// Every airport worldwide, once: where an overflight's ends are, not
	// loaded in full for it (live: KJFK's taxiways loaded at LKPR for a
	// Bucharest–New York overflight, the frame loop stood still meanwhile).
	everywhere := traffic.NewAirportLister(client, ids.airportList+1)
	// Kept on disk while fresh, not asked again (simcache.go); none
	// without a simulator.
	var sc *simCache
	if _, simless := client.(*traffic.SimlessAI); !simless {
		sc = newSimCache(st.core.hooks.DataDir, packageStamp())
	}
	if refs, ok := sc.airports(); ok {
		st.mu.Lock()
		st.airportRefs = refs
		st.mu.Unlock()
		tlog.printf("airports worldwide: %d, kept (%s)", len(refs), sc.dir)
	} else if err := everywhere.RequestAll(); err != nil {
		fmt.Fprintf(stdout, "⚠️  worldwide airport list: %v\n", err)
	}
	if m, ok := sc.models(); ok {
		cc.feedModels(m)
		tlog.printf("models: %d aircraft, %d ground vehicles, kept (%s)", len(m.Aircraft), len(m.Ground), sc.dir)
	} else {
		if err := cc.requestFuelTitles(); err != nil {
			fmt.Fprintf(stdout, "⚠️  fuel truck list: %v\n", err)
		}
		if err := cc.requestModels(); err != nil {
			fmt.Fprintf(stdout, "❌ model list: %v\n", err)
		}
	}
	// The camera on our traffic: cut to the aircraft on the radio as the
	// call is heard.
	st.mu.Lock()
	st.sim = func(action string) error {
		e, ok := simEvents[action]
		if !ok {
			return fmt.Errorf("action: pause, resume, faster or slower")
		}
		return cc.do(func() error {
			return client.TransmitClientEvent(types.SIMCONNECT_OBJECT_ID_USER, e.id, 0, types.SIMCONNECT_GROUP_PRIORITY_HIGHEST, types.SIMCONNECT_EVENT_FLAG_GROUPID_IS_PRIORITY)
		})
	}
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		st.sim = nil
		st.mu.Unlock()
	}()
	cam := newCameraMan(cc, client)
	cam.w = st.world // a scene's actions
	// The view the simulator's camera is on: stepping starts from it.
	cam.sim.stateNow = func() (int, bool) {
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.aircraft == nil {
			return 0, false
		}
		return st.aircraft.Camera, true
	}
	cam.sim.viewNow = func() (int, bool) {
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.aircraft == nil {
			return 0, false
		}
		return st.aircraft.CamView, true
	}
	cam.frames = func(on bool) {
		state := types.SIMCONNECT_STATE_OFF
		if on {
			state = types.SIMCONNECT_STATE_ON
		}
		if e, ok := client.(systemEventStater); ok {
			go cc.do(func() error { return e.SetSystemEventState(evFrame, state) })
		}
	}
	// The camera goes back to the simulator however this connection ends:
	// a camera left acquired stays stuck for the user.
	defer cam.connectionEnds()
	cameraHeard.Store(&cam)
	defer cameraHeard.Store(nil)
	st.mu.Lock()
	cam.simTime = func() (zulu, local float64, ok bool) {
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.aircraft == nil {
			return 0, 0, false
		}
		return st.aircraft.ZuluSec, st.aircraft.LocalSec, true
	}
	cam.sendZulu = func(hours, minutes uint32) error {
		for ev, v := range map[uint32]uint32{evZuluHours: hours, evZuluMinutes: minutes} {
			if err := client.TransmitClientEvent(types.SIMCONNECT_OBJECT_ID_USER, ev, v, types.SIMCONNECT_GROUP_PRIORITY_HIGHEST, types.SIMCONNECT_EVENT_FLAG_GROUPID_IS_PRIORITY); err != nil {
				return err
			}
		}
		return nil
	}
	cam.setZulu = func(hours, minutes uint32) error {
		return cc.do(func() error { return cam.sendZulu(hours, minutes) })
	}
	st.camera = cam
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		st.camera = nil
		st.mu.Unlock()
	}()
	camTick := traffic.NewTicker(cameraRate)
	defer camTick.Stop()
	if ai, ok := client.(*traffic.SimlessAI); ok {
		ai.SetClock(cc.clock.Now) // flown up to the time it is seen or removed at, not only on camTick
	}
	var lastFrame time.Time          // the simulator's last frame event
	droppedAt := map[string]uint64{} // by ICAO: Feed's drop count when its layout was asked
	var excWindow time.Time          // SimConnect exceptions logged since
	excLogged := 0
	tick := traffic.NewTicker(time.Second)
	offlineFed := false        // the offline airports given the picture (SimlessAI)
	airportsDue := &listGate{} // the airport list asked again once the user moved
	defer tick.Stop()

	// Slow work in this loop holds back every injected aircraft (its
	// frames queue, then it jumps): each step over slowStep is logged.
	var slowAt time.Time
	slowWhat := ""
	// The tickers' work is over when the loop comes round (a case may
	// continue): till then a manual clock stands still (#1645: moved on
	// between an overflight's pose and its creation, 50 m at 490 kt).
	camWorked, tickWorked := camTick.Track(), tick.Track()
	var worked func()
	// msgDone: a message taken from stream is handled when the loop comes
	// round (a case may continue), or when it returns.
	var msgDone func()
	defer func() {
		if msgDone != nil {
			msgDone()
		}
	}()
	for {
		if worked != nil {
			worked()
			worked = nil
		}
		if msgDone != nil {
			msgDone()
			msgDone = nil
		}
		if slowWhat != "" {
			if d := traffic.Since(slowAt); d > slowStep {
				tlog.printf("slow: %s took %s (traffic frames held back)", slowWhat, d.Round(time.Millisecond))
			}
			slowWhat = ""
		}
		select {
		case <-ctx.Done():
			// Stopped, the connection perhaps still open: ours leave the
			// simulator (Options.KeepOnStop keeps them).
			if !st.keepOnStop {
				st.mu.Lock()
				sched := st.schedule
				st.mu.Unlock()
				removeOurs(cc, sched)
			}
			return ctx.Err()

		case cmd := <-cc.cmds:
			slowAt, slowWhat = traffic.Now(), "command "+runtime.FuncForPC(reflect.ValueOf(cmd).Pointer()).Name()
			cmd()

		case now := <-camTick.C:
			worked = camWorked
			slowAt, slowWhat = traffic.Now(), "camera tick"
			// Only when the simulator sends no frames (its menu): on frames
			// the camera moves with the picture, no double or missed steps.
			if now.Sub(lastFrame) > 3*cameraRate {
				cam.tick(now)
			}
			cc.rescueFrame(cc.clock.Now())
			if ai, ok := client.(*traffic.SimlessAI); ok {
				ai.Step(cc.clock.Now()) // no simulator: the AI flown here
			}

		case icao := <-st.procRequests:
			slowAt, slowWhat = traffic.Now(), "procedures "+icao
			if p, ok := sc.procedures(icao); ok {
				feed.Procedures(p)
				airways.want(p, traffic.Now())
			} else if err := procLoader.Request(icao); err != nil {
				fmt.Fprintf(stdout, "❌ procedures of %s: %v\n", icao, err)
			}

		case r := <-st.airwayRoutes:
			slowAt, slowWhat = traffic.Now(), "airway route"
			airways.route(r, traffic.Now())

		case icao := <-requests:
			slowAt, slowWhat = traffic.Now(), "airport request "+icao
			fmt.Fprintf(stdout, "🛫 Fetching facility data for %s...\n", icao)
			refresh := st.takeRefresh(icao)
			if l, raw, ok := st.keptLayout(sc, icao); ok && !refresh {
				// Kept on disk: as the loader would have it.
				tlog.printf("%s: airport kept (%s): %d runways, %d stands, %d taxi points", l.ICAO, sc.dir, len(l.Runways), len(l.Parking), len(l.TaxiPoints))
				st.cache.Put(l)
				st.dump(l.ICAO, dumpLayout, raw)
				st.core.requestILS(navLoader, l)
				feed.Layout(icao, l, nil)
			} else {
				droppedAt[strings.ToUpper(icao)] = st.dropped.Load()
				tlog.printf("%s: loading the airport from the simulator", strings.ToUpper(icao)) // in the log too: a host may not show stdout
				if err := loader.Request(icao); err != nil {
					feed.Layout(icao, nil, err)
				}
			}
			if p, ok := sc.procedures(icao); ok && !refresh {
				feed.Procedures(p)
				airways.want(p, traffic.Now())
			} else if err := procLoader.Request(icao); err != nil {
				fmt.Fprintf(stdout, "❌ procedures of %s: %v\n", icao, err)
			}

		case now := <-tick.C:
			worked = tickWorked
			slowAt, slowWhat = traffic.Now(), "second tick"
			cc.timed("control", cc.tick)
			// The airports around, looked at once a minute (#70: ticks never
			// counted, asked every second, a multi-part list reset half-way),
			// asked again only once the user has moved (listGate).
			if user := st.core.userAt(); !offlineFed || cc.ticks%60 == 0 && airportsDue.due(now, user) {
				airportsDue.done(now, user)
				airports.Request()
				// No simulator: the offline list around the user stands in
				// for the facility list (the picture gives aircraft their
				// airport from it: an emergency's rescue, sequences).
				if _, simless := client.(*traffic.SimlessAI); simless {
					if list := st.offlineAirportsNear(cc.world.Aircraft()); len(list) > 0 {
						feed.Airports(list)
						offlineFed = true
					}
				} else {
					offlineFed = true
				}
			}
			cc.ticks++
			// Every aircraft within TrafficRadius of the user aircraft; the scan
			// restarts with its first entry, not here (#81: a reply still coming
			// in was cut, aircraft vanished for a cycle).
			scanAsked = cc.clock.Now()
			client.RequestDataOnSimObjectType(reqTraffic, defTraffic, trafficRadius, types.SIMCONNECT_SIMOBJECT_TYPE_AIRCRAFT)
			cc.timed("airways", func() { airways.tick(now) })
			for _, r := range navLoader.Expire(now) {
				feed.ILS(r)
			}
			cc.timed("ILS retry", func() { st.core.retryILS(navLoader) })
			for _, res := range loader.Expire(now) {
				tlog.printf("%s: airport not loaded: %v", res.ICAO, res.Err)
				fmt.Fprintf(stdout, "❌ %v\n", res.Err)
				feed.Layout(res.ICAO, nil, res.Err)
			}

		case msg, ok := <-stream:
			slowAt, slowWhat = traffic.Now(), msgLabel(msg)
			if ok {
				msgDone = handled
			}
			if !ok {
				fmt.Fprintln(stdout, "📴 Simulator disconnected")
				for _, icao := range loader.Pending() {
					feed.Layout(icao, nil, errors.New("simulator disconnected"))
				}
				return nil
			}
			if msg.Err != nil {
				fmt.Fprintf(stdout, "❌ Stream error: %v\n", msg.Err)
				continue
			}
			if ai, ok := client.(*traffic.SimlessAI); ok {
				ai.Handle(msg) // where the aircraft it will fly were created
			}

			if list, ok := everywhere.Handle(msg); ok {
				refs := make(map[string]traffic.AirportRef, len(list))
				for _, a := range list {
					refs[strings.ToUpper(a.ICAO)] = a
				}
				st.mu.Lock()
				st.airportRefs = refs
				st.mu.Unlock()
				tlog.printf("airports worldwide: %d", len(refs))
				st.dumpAirports(list)
				sc.writeAirports(list)
				continue
			}
			if list, ok := airports.Handle(msg); ok {
				feed.Airports(list)
				continue
			}
			if wx, ok := weather.Handle(msg); ok {
				feed.Weather(wx)
				continue
			}
			if r, done := navLoader.Handle(msg); done {
				feed.ILS(r)
				continue
			}
			if airways.handle(msg) {
				continue
			}
			if p, done := procLoader.Handle(msg); done {
				sc.writeProcedures(p)
				feed.Procedures(p)
				airways.want(p, traffic.Now())
				continue
			}
			if res, done := loader.Handle(msg); done {
				// Messages dropped while it loaded: some of its records may be
				// missing; not kept, loaded again when next asked.
				if at, ok := droppedAt[res.ICAO]; ok && res.Err == nil && st.dropped.Load() != at {
					st.cache.Invalidate(res.ICAO)
					res.Err = fmt.Errorf("%s: %d messages dropped while it loaded (Options.QueueSize): load it again", res.ICAO, st.dropped.Load()-at)
				}
				delete(droppedAt, res.ICAO)
				if res.Err == nil {
					res.Layout = st.loadedLayout(res.Layout) // the overlay's data (Options.Overlay); res.Raw kept as the simulator gave it
				}
				if res.Err != nil {
					tlog.printf("%s: airport not loaded: %v", res.ICAO, res.Err)
				} else {
					tlog.printf("%s: airport loaded: %d runways, %d stands, %d taxi points", res.ICAO, len(res.Layout.Runways), len(res.Layout.Parking), len(res.Layout.TaxiPoints))
				}
				if res.Err != nil {
					fmt.Fprintf(stdout, "❌ %v\n", res.Err)
				} else {
					l := res.Layout
					fmt.Fprintf(stdout, "🏁 %s %s: %d runways, %d parking, %d taxi points, %d taxi paths, %d names\n",
						l.ICAO, l.Name, len(l.Runways), len(l.Parking), len(l.TaxiPoints), len(l.TaxiPaths), len(l.TaxiNames))
					if l.HasTower {
						fmt.Fprintf(stdout, "🗼 %s tower %.5f, %.5f at %.0f m (airport %.0f m)\n", l.ICAO, l.Tower.Lat, l.Tower.Lon, l.TowerAltitude, l.Altitude)
					}
					if dumpDir != "" {
						writeDump(dumpDir, res.Raw)
					}
					st.dump(l.ICAO, dumpLayout, res.Raw)
					sc.writeLayout(res.Raw)
					st.core.requestILS(navLoader, l)
				}
				feed.Layout(res.ICAO, res.Layout, res.Err)
				continue
			}
			if types.SIMCONNECT_RECV_ID(msg.DwID) == types.SIMCONNECT_RECV_ID_EVENT_FRAME {
				lastFrame = traffic.Now()
				cc.clock.Frame() // the simulator standing still (a model loading): the traffic too
				cam.tick(lastFrame)
				continue
			}
			if cam.handle(msg) {
				continue
			}
			if act != nil && act.handle(msg) {
				continue
			}
			sc.noteEnumeration(msg)
			if cc.handle(msg) {
				sc.flushModels(cc)
				continue
			}

			switch types.SIMCONNECT_RECV_ID(msg.DwID) {
			case types.SIMCONNECT_RECV_ID_EXCEPTION:
				e := msg.AsException()
				fmt.Fprintf(stdout, "⚠️  SimConnect exception %d (sendID=%d, index=%d)\n", e.DwException, e.DwSendID, e.DwIndex)
				// In the log too, at most excLogPerMinute a minute: what the
				// simulator refused (a host may not show stderr).
				if traffic.Since(excWindow) > time.Minute {
					excWindow, excLogged = traffic.Now(), 0
				}
				if excLogged++; excLogged <= excLogPerMinute {
					tlog.printf("simconnect exception %d (send %d, index %d)", e.DwException, e.DwSendID, e.DwIndex)
				}

			case types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA:
				d := msg.AsSimObjectData()
				if uint32(d.DwRequestID) != reqAircraft {
					continue
				}
				a := engine.CastDataAs[aircraftRaw](&d.DwData)
				userID = uint32(d.DwObjectID) // the user aircraft's real object ID, as by-type scans report it
				com1 := ""
				if a.Com1 > 0 {
					com1 = airport.FormatMHz(a.Com1)
				}
				feed.UserAircraft(Aircraft{Latitude: a.Latitude, Longitude: a.Longitude, Heading: a.Heading,
					GroundKts: a.GroundKts, OnGround: a.OnGround != 0, Camera: int(a.Camera), CamView: int(a.CamView), ZuluSec: a.Zulu, LocalSec: a.Local,
					ZuluDay: int(a.Day), ZuluMonth: int(a.Month), ZuluYear: int(a.Year), DayPart: int(a.DayPart),
					EnginesRunning: a.Eng1+a.Eng2+a.Eng3+a.Eng4 > 0, ObjectID: userID}, a.SimRate, com1)

			case types.SIMCONNECT_RECV_ID_EVENT:
				if e := msg.AsEvent(); uint32(e.UEventID) == evPause {
					feed.Paused(e.DwData != 0)
				}

			case types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA_BYTYPE:
				d := msg.AsSimObjectDataBType()
				if uint32(d.DwRequestID) == reqTrafficNames {
					nm := engine.CastDataAs[trafficNameRaw](&d.DwData)
					names.name(uint32(d.DwObjectID), engine.BytesToString(nm.Title[:]), engine.BytesToString(nm.AtcID[:]), nm.SpanFt*0.3048)
					if uint32(d.DwEntryNumber) >= uint32(d.DwOutOf) {
						if named, ok := names.namesDone(); ok {
							feed.Traffic(named) // the second's scan, waiting for these
						}
					}
					continue
				}
				if uint32(d.DwRequestID) != reqTraffic {
					continue
				}
				t := engine.CastDataAs[trafficRaw](&d.DwData)
				id, now := uint32(d.DwObjectID), traffic.Now()
				if t.GS < 0.5 {
					t.GS = derivedKts(lastPos[id], t.Lat, t.Lon, now)
				}
				vs := derivedFpm(lastPos[id], t.AltFt, now)
				lastPos[id] = fix{lat: t.Lat, lon: t.Lon, at: now, altFt: t.AltFt, vs: vs}
				if uint32(d.DwEntryNumber) <= 1 {
					scan = scan[:0] // a new scan
					// Its positions' time (scanTime): when it was asked,
					// the simulator answering on its next frame, not when
					// this loop got to its first entry, which a slow loop
					// takes frames later (offline under -race: 200 to
					// 400 ms, an overflight taken out of the simulator
					// then flew on virtually 50 to 100 m behind itself).
					at := cc.clock.Now()
					if !scanAsked.IsZero() && !scanAsked.After(at) && at.Sub(scanAsked) < scanStale {
						at = scanAsked
					}
					cc.core.scanFrom.Store(at.UnixNano())
				}
				// Named, and an invisible jetway helper (#572) left out, as the
				// scan ends (trafficNames.fill): the scan still ends on a
				// helper (a scan whose last object was one was never handed
				// on: live, LKPR, no aircraft on the map while jetways were
				// docked).
				scan = append(scan, Traffic{
					ObjectID: uint32(d.DwObjectID),
					State:    engine.BytesToString(t.State[:]), Latitude: t.Lat, Longitude: t.Lon, AGL: t.AGL, GroundKts: t.GS,
					Heading: t.Heading, VerticalFpm: vs, OnGround: t.OnGround != 0, Gear: t.Gear, Lights: lights(t), Alt: t.AltFt, User: uint32(d.DwObjectID) == userID || uint32(d.DwObjectID) == types.SIMCONNECT_OBJECT_ID_USER,
				})
				if uint32(d.DwEntryNumber) >= uint32(d.DwOutOf) {
					out, ask := names.complete(scan)
					if out != nil {
						feed.Traffic(out)
					}
					if ask {
						client.RequestDataOnSimObjectType(reqTrafficNames, defTrafficNames, trafficRadius, types.SIMCONNECT_SIMOBJECT_TYPE_AIRCRAFT)
					}
					scan = nil
					for k, f := range lastPos {
						if now.Sub(f.at) > time.Minute {
							delete(lastPos, k) // gone from the scans (#85)
							names.forget(k)
						}
					}
				}
			}
		}
	}
}

// writeDump saves the raw facility records, the format pkg/airport tests and
// -file read.
func writeDump(dir string, raw airport.RawAirport) {
	path := filepath.Join(dir, raw.ICAO+".json")
	b, err := json.MarshalIndent(raw, "", "  ")
	if err == nil {
		err = os.WriteFile(path, b, 0o644)
	}
	if err != nil {
		fmt.Fprintf(stdout, "❌ Dump %s: %v\n", path, err)
		return
	}
	fmt.Fprintf(stdout, "💾 Wrote %s\n", path)
}

// ── HTTP side ──────────────────────────────────────────────────────────────

// load returns a cached layout or fetches it from the simulator.
func (s *state) load(ctx context.Context, icao string, refresh bool, requests chan<- string) (*airport.Layout, error) {
	if l, ok := s.cache.Layout(icao); ok && !refresh {
		s.wantProcedures(l.ICAO) // a layout the host put in the cache: its procedures too
		return l, nil
	}
	if refresh {
		s.markRefresh(icao) // from the simulator, not the disk cache
	}
	s.mu.Lock()
	if !s.live {
		s.mu.Unlock()
		return nil, fmt.Errorf("simulator not connected and %s not loaded from file", icao)
	}
	done := make(chan error, 1)
	first := len(s.waiters[icao]) == 0
	s.waiters[icao] = append(s.waiters[icao], done)
	s.mu.Unlock()

	// Given up: no longer waiting, so the next load asks again (#71: a first
	// waiter cancelled before its request stayed, and the airport could never
	// be loaded again).
	leave := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		ws := s.waiters[icao]
		for i, w := range ws {
			if w == done {
				ws = append(ws[:i:i], ws[i+1:]...)
				break
			}
		}
		if len(ws) == 0 {
			delete(s.waiters, icao)
		} else {
			s.waiters[icao] = ws
		}
	}
	if first {
		select {
		case requests <- icao:
		case <-ctx.Done():
			leave()
			return nil, ctx.Err()
		}
	}
	select {
	case err := <-done:
		if err != nil {
			return nil, err
		}
		l, _ := s.cache.Layout(icao)
		return l, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

// Register serves the traffic engine's HTTP API (/api/...) on mux: the
// airport map's API, also what a remote client of the World calls.
func (w *World) Register(mux *http.ServeMux) {
	st, requests := w.st, w.st.requests
	icaoParam := func(r *http.Request) string {
		return strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("icao")))
	}

	mux.HandleFunc("GET /api/airport", func(w http.ResponseWriter, r *http.Request) {
		icao := icaoParam(r)
		if icao == "" || len(icao) > 8 {
			http.Error(w, "icao query parameter required", http.StatusBadRequest)
			return
		}
		l, err := st.load(r.Context(), icao, r.URL.Query().Get("refresh") != "", requests)
		if err != nil {
			status := http.StatusBadGateway
			if !st.isLive() {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		st.mu.Lock()
		at := st.fetched[icao]
		st.mu.Unlock()
		writeJSON(w, airportResponse{Layout: l, FetchedAt: at, Bridges: l.TaxiwayBridges()})
	})

	// GET /api/geojson?icao=LKPR — the layout as a GeoJSON FeatureCollection.
	registerControl(mux, st)
	registerProcedures(mux, st)
	registerGame(mux, st)
	registerAirportInfo(mux, st)
	// GET /api/overlay?name=LKPR-A1-24-after — a GeoJSON overlay from the
	// review folder (<dump-dir>/review), drawn with ?overlay= on the page:
	// push and taxi-start paths written by the tests, for review.
	mux.HandleFunc("GET /api/overlay", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		if name == "" || strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			http.Error(w, "bad overlay name", http.StatusBadRequest)
			return
		}
		b, err := os.ReadFile(filepath.Join(st.reviewDir, name+".geojson"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/geo+json")
		w.Write(b)
	})
	registerPush(mux)
	registerCamera(mux, st)
	registerTowers(mux, st)
	registerCircuits(mux, st.core, func() *controlCenter { st.mu.Lock(); defer st.mu.Unlock(); return st.control })
	registerVFRPoints(mux, st.core)
	registerDeicing(mux, st)
	registerWorld(mux, st)
	registerSchedule(mux, st)
	registerScheduleTuning(mux, st)
	registerReal(mux, st)
	registerTCAS(mux, st)
	registerSequence(mux, st)
	registerSeparation(mux, st)
	registerRunways(mux, st)
	registerStaffed(mux, w)
	registerLighting(mux, st)
	registerEmergency(mux, st)
	registerPlaceUser(mux, w)
	// GET /api/ground-titles: every ground vehicle title the simulator
	// offers (what vehicles a feature can use: real data only).
	mux.HandleFunc("GET /api/ground-titles", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		cc := st.control
		st.mu.Unlock()
		var list []string
		if cc != nil {
			cc.mu.Lock()
			list = append(list, cc.groundTitles...)
			cc.mu.Unlock()
		}
		writeJSON(w, map[string]any{"titles": list})
	})
	registerApproach(mux, st)
	registerStatus(mux, st)
	registerPushback(mux, st)
	registerStations(mux, st)
	registerPlayer(mux, st)
	registerClosures(mux, w)       // the runways closed (closures.go)
	registerHold(mux, st)          // the traffic held for a replay (hold.go)
	registerSeed(mux, st)          // a real-world snapshot placed at the start (seed.go)
	registerVehicles(mux, w)       // the ground vehicles by kind on or off (vehicles.go)
	registerVehicleRadio(mux, w)   // the vehicles on the radio or quiet (vehicles.go)
	registerModelRules(mux, w)     // models never used (model_rules.go)
	registerStandRules(mux, w)     // stops moved per stand (stand_rules.go)
	registerParked(mux, st)        // aircraft parked on the stands (parked.go)
	registerModelProviders(mux, w) // models by provider (providers.go)
	registerJetways(mux, w)        // jetways for our traffic (jetways.go)
	registerWeatherOps(mux, w)     // weather operations: LVP, runway surface, cells (weatherops.go)
	registerFlowOps(mux, w)        // flow operations: slots and start-up delays (flowops.go)
	registerGroundOps(mux, w)      // ground disruptions: inspections, debris, birds (groundops.go)
	registerRealismOps(mux, w)     // realism extras: noise runways, blocked transmissions, longer runways (realismops.go)
	registerViolationOps(mux, w)   // the AI's errors and the user aircraft's violations (violationops.go)
	registerSpecialOps(mux, w)     // VIP and military movements (specialops.go)
	registerCorridor(mux, st)

	mux.HandleFunc("GET /api/geojson", func(w http.ResponseWriter, r *http.Request) {
		l, ok := st.cache.Layout(icaoParam(r))
		if !ok {
			http.Error(w, "airport not loaded", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/geo+json")
		json.NewEncoder(w).Encode(l.FeatureCollection())
	})

	// GET /api/route?icao=LKPR&from=18&to=24 — departure route from a parking
	// index to a runway end, computed with pkg/airport.
	mux.HandleFunc("GET /api/route", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		g, err := st.cache.Graph(icaoParam(r))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		from, err := strconv.Atoi(q.Get("from"))
		if err != nil {
			http.Error(w, "from must be a parking index", http.StatusBadRequest)
			return
		}
		opts, err := routeOptions(g, q)
		if err != nil {
			routeError(w, err)
			return
		}
		route, err := g.RouteToRunwayEntry(from, q.Get("to"), q.Get("entry"), opts)
		if err != nil {
			routeError(w, err)
			return
		}
		writeJSON(w, route)
	})

	// GET /api/node?icao=LKPR&lat=..&lon=.. — the taxi node nearest to a
	// point, for picking via points of a custom route (#340).
	mux.HandleFunc("GET /api/node", func(w http.ResponseWriter, r *http.Request) {
		g, err := st.cache.Graph(icaoParam(r))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		lat, _ := strconv.ParseFloat(r.URL.Query().Get("lat"), 64)
		lon, _ := strconv.ParseFloat(r.URL.Query().Get("lon"), 64)
		n, names, d := nearestNode(g, airport.LatLon{Lat: lat, Lon: lon})
		if n.ID < 0 || d > 150 {
			http.Error(w, "no taxiway near this point", http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{"id": n.ID, "position": n.Position, "taxiways": names, "distance": d})
	})

	// GET /api/entries?icao=LKPR&runway=24 — entries onto a runway end for
	// departures ("24 at B"), full length first.
	mux.HandleFunc("GET /api/entries", func(w http.ResponseWriter, r *http.Request) {
		g, err := st.cache.Graph(icaoParam(r))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		entries, err := g.RunwayEntries(r.URL.Query().Get("runway"))
		if err != nil {
			routeError(w, err)
			return
		}
		type entry struct {
			airport.RunwayEntry
			Position airport.LatLon `json:"position"` // where the entry meets the runway
			// With ?model=: the runway the type needs to take off here
			// (traffic.RequiredTakeoffRun at this elevation) and whether the
			// entry leaves enough of it.
			Required float64 `json:"required,omitempty"`
			OK       bool    `json:"ok"`
		}
		need := 0.0
		if model := r.URL.Query().Get("model"); model != "" {
			title, _, _ := strings.Cut(model, liverySep)
			need = traffic.RequiredTakeoffRun(traffic.TakeoffProfileFor(title),
				traffic.TakeoffConditions{ElevationFt: convert.MetersToFeet(g.Layout.Altitude)})
		}
		out := make([]entry, len(entries))
		for i, e := range entries {
			out[i] = entry{e, g.Nodes[e.RunwayNode].Position, need, e.Remaining >= need}
		}
		writeJSON(w, out)
	})

	// GET /api/exits?icao=LKPR&runway=24 — exits for aircraft landing on a
	// runway end, nearest the threshold first.
	mux.HandleFunc("GET /api/exits", func(w http.ResponseWriter, r *http.Request) {
		g, err := st.cache.Graph(icaoParam(r))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		exits, err := g.RunwayExits(r.URL.Query().Get("runway"))
		if err != nil {
			routeError(w, err)
			return
		}
		type exit struct {
			airport.RunwayExit
			Position airport.LatLon `json:"position"` // where the exit leaves the runway
		}
		out := make([]exit, len(exits))
		for i, e := range exits {
			out[i] = exit{e, g.Nodes[e.RunwayNode].Position}
		}
		writeJSON(w, out)
	})

	// GET /api/arrival?icao=LKPR&runway=24&to=18[&exit=3] — taxi-in route from
	// a runway exit to a parking index. exit is an index into /api/exits;
	// without it the exit is chosen as the arrival controller would.
	mux.HandleFunc("GET /api/arrival", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		g, err := st.cache.Graph(icaoParam(r))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		to, err := strconv.Atoi(q.Get("to"))
		if err != nil {
			http.Error(w, "to must be a parking index", http.StatusBadRequest)
			return
		}
		ro, err := routeOptions(g, q)
		if err != nil {
			routeError(w, err)
			return
		}
		opts := traffic.ArrivalOptions{Route: ro}
		if s := q.Get("exit"); s != "" {
			exits, err := g.RunwayExits(q.Get("runway"))
			if err != nil {
				routeError(w, err)
				return
			}
			i, err := strconv.Atoi(s)
			if err != nil || i < 0 || i >= len(exits) {
				http.Error(w, "exit must be an index into /api/exits", http.StatusBadRequest)
				return
			}
			opts.Exit = &exits[i]
		}
		plan, err := traffic.PlanArrival(g, q.Get("runway"), to, opts)
		if err != nil {
			routeError(w, err)
			return
		}
		writeJSON(w, struct {
			Route  *airport.Route     `json:"route"`
			Exit   airport.RunwayExit `json:"exit"`
			Vacate airport.LatLon     `json:"vacate"` // where the aircraft stops clear of the runway
			Stop   airport.LatLon     `json:"stop"`   // reference point on the stand
		}{plan.Route, plan.Exit, plan.Route.Points[plan.VacateIndex], plan.Stop})
	})

	// GET /api/traffic — every aircraft within MaxScanRadiusMeters (200 km) of the user aircraft.
	mux.HandleFunc("GET /api/traffic", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		t, at := st.traffic, st.trafficAt
		st.mu.Unlock()
		if traffic.Since(at) > 5*time.Second {
			t = nil
		}
		if t == nil {
			t = []Traffic{}
		}
		st.mu.Lock()
		cc := st.control
		st.mu.Unlock()
		st.mu.Lock()
		sched := st.schedule
		st.mu.Unlock()
		var routes map[uint32][]airport.LatLon
		if sched != nil {
			routes = sched.enrouteRoutes()
		}
		if cc != nil {
			t = cc.labelled(t)
			for i := range t {
				t[i].Route = pointsAhead(airport.LatLon{Lat: t[i].Latitude, Lon: t[i].Longitude}, routes[t[i].ObjectID]) // ours flown by MSFS AI: the way it still goes
			}
			if sched != nil {
				t = append(t, sched.virtualTraffic(cc.clock.Now())...) // and those with no object (#1482)
				t = append(t, cc.specialTraffic(cc.clock.Now())...)    // the military crossings (specialops.go)
			}
		}
		writeJSON(w, t)
	})

	// POST /api/sim?action=pause|resume|faster|slower — the simulation from
	// the map; its state comes with /api/aircraft (paused, simRate).
	mux.HandleFunc("POST /api/sim", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		f := st.sim
		st.mu.Unlock()
		if f == nil {
			http.Error(w, "not connected to the simulator", http.StatusServiceUnavailable)
			return
		}
		if err := f(r.URL.Query().Get("action")); err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /api/aircraft", func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		a := st.aircraft
		st.mu.Unlock()
		if a == nil || traffic.Since(a.Updated) > 5*time.Second {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, a)
	})
}

func (s *state) isLive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

// lights summarises the light SimVars as letters: L landing, T taxi,
// S strobe, B beacon, N nav.
func lights(t *trafficRaw) string {
	var b strings.Builder
	for _, l := range []struct {
		on     float64
		letter byte
	}{{t.Landing, 'L'}, {t.Taxi, 'T'}, {t.Strobe, 'S'}, {t.Beacon, 'B'}, {t.Nav, 'N'}} {
		if l.on != 0 {
			b.WriteByte(l.letter)
		}
	}
	return b.String()
}

// routeError maps pkg/airport routing errors to HTTP statuses.
// routeOptions are the route query's options (#340): runwayPaths, the
// custom route (via=node,node… and taxiways=A,B…, checked against the
// airport) and the aircraft's size from model=, so a custom route never
// takes it where it does not fit.
func routeOptions(g *airport.Graph, q url.Values) (airport.RouteOptions, error) {
	o := airport.RouteOptions{UseRunwayPaths: q.Get("runwayPaths") != ""}
	for _, v := range strings.Split(q.Get("via"), ",") {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return o, fmt.Errorf("via: %q is not a node", v)
		}
		o.Via = append(o.Via, airport.NodeID(n))
	}
	for _, t := range strings.Split(q.Get("taxiways"), ",") {
		if t = strings.ToUpper(strings.TrimSpace(t)); t != "" {
			o.Taxiways = append(o.Taxiways, t)
		}
	}
	if m := q.Get("model"); m != "" {
		model, _, _ := strings.Cut(m, liverySep)
		o.HalfSpan = traffic.MotionProfileFor(model).SpanMeters / 2
	}
	return o, g.ValidateRouteOptions(o)
}

// nearestNode is the taxi node nearest to p (stands excluded), with the
// names of the taxiways meeting there.
func nearestNode(g *airport.Graph, p airport.LatLon) (airport.Node, []string, float64) {
	best, bd := airport.Node{ID: -1}, math.Inf(1)
	for _, n := range g.Nodes {
		if n.Kind == airport.NodeParking {
			continue
		}
		if d := calc.HaversineMeters(p.Lat, p.Lon, n.Position.Lat, n.Position.Lon); d < bd {
			best, bd = n, d
		}
	}
	var names []string
	if best.ID >= 0 {
		for _, e := range g.Adj[best.ID] {
			if e.Name != "" && !slices.Contains(names, e.Name) {
				names = append(names, e.Name)
			}
		}
	}
	return best, names, bd
}

func routeError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, airport.ErrNoRoute) {
		status = http.StatusUnprocessableEntity
	}
	http.Error(w, err.Error(), status)
}

// fix is an aircraft position at a time.
type fix struct {
	lat, lon float64
	at       time.Time
	altFt    float64 // feet MSL
	vs       float64 // vertical speed derived so far (fpm)
}

// derivedFpm is the vertical speed from the altitude change since the last
// fix, smoothed: VERTICAL SPEED is wrong for the aircraft we place (live, an
// arrival descending on final read +700 fpm and showed climbing).
func derivedFpm(prev fix, altFt float64, now time.Time) float64 {
	dt := now.Sub(prev.at).Seconds()
	if prev.at.IsZero() || dt < 0.2 || dt > 10 {
		return 0
	}
	return 0.5*prev.vs + 0.5*(altFt-prev.altFt)/dt*60
}

// derivedKts is the ground speed from the distance moved since the last
// fix, in knots; 0 without a usable previous fix.
func derivedKts(prev fix, lat, lon float64, now time.Time) float64 {
	dt := now.Sub(prev.at).Seconds()
	if prev.at.IsZero() || dt < 0.2 || dt > 10 {
		return 0
	}
	return calc.HaversineMeters(prev.lat, prev.lon, lat, lon) / dt / 0.514444
}

// typeOfTitle is the ICAO type designator of a model title ("FSLTL_B738_RYR"
// → "B738", traffic.ProfileFor), remembered per title; "" when unknown.
func typeOfTitle(title string) string {
	typeTitlesMu.Lock()
	defer typeTitlesMu.Unlock()
	if t, ok := typeTitles[title]; ok {
		return t
	}
	t := traffic.ProfileFor(title).Type
	typeTitles[title] = t
	return t
}

var (
	typeTitlesMu sync.Mutex
	typeTitles   = map[string]string{}
)

// excLogPerMinute: SimConnect exceptions written to the traffic log a
// minute at most.
const excLogPerMinute = 20

// loaderTimeout: an airport load not answered by then ends in
// airport.ErrTimeout, before the 30 s its callers wait (a director's
// SetSchedule saw only "context deadline exceeded").
const loaderTimeout = 25 * time.Second

// recoverTick runs f, one part of the World's second, and logs a panic in
// it with its stack (once a minute per part) instead of ending the World.
func recoverTick(part string, f func()) {
	defer func() {
		if r := recover(); r != nil {
			tickPanics.Lock()
			defer tickPanics.Unlock()
			if traffic.Since(tickPanics.at[part]) < time.Minute {
				return
			}
			tickPanics.at[part] = traffic.Now()
			tlog.printf("world: %s panicked: %v", part, r)
			fmt.Fprintf(stdout, "❌ world: %s panicked: %v\n%s\n", part, r, debug.Stack())
		}
	}()
	f()
}

// tickPanics: when each part last logged a panic.
var tickPanics = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

// removeLogWait: how long a World stopping waits, on the wall clock, for
// its removed aircraft's last events to be logged, and again for the
// second's work under way to end.
const removeLogWait = 5 * time.Second

// eventsTaken waits until each item's events are all taken and logged
// (its "→ cancelled"), at most d in all: RunOn returned before them, and
// a World started next got its predecessor's lines in its own log
// (#1701).
func eventsTaken(items []*controlled, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	for _, it := range items {
		if it.eventsDone == nil {
			continue
		}
		select {
		case <-it.eventsDone:
		case <-t.C:
			return
		}
	}
}

// removeOurs removes every aircraft (and with them their tugs and service
// vehicles) and en route flight of ours from the simulator, on the
// connection's own goroutine — the World stopped (RunOn's ctx ended) while
// the connection lives on: a host that restarts its traffic on the same
// connection found the old aircraft left frozen where they were. Errors
// are ignored: a connection already gone has nothing to remove.
func removeOurs(cc *controlCenter, sched *scheduler) {
	cc.mu.Lock()
	items := make([]*controlled, 0, len(cc.items))
	for _, it := range cc.items {
		items = append(items, it)
	}
	cc.mu.Unlock()
	for _, it := range items {
		it.mu.Lock()
		it.managed = nil
		it.mu.Unlock()
		_ = it.act("remove", -1)
		it.removeOnce.Do(func() { close(it.removed) })
	}
	eventsTaken(items, removeLogWait)
	cc.removeRescue()
	if sched == nil {
		return
	}
	sched.mu.Lock()
	var enroute []uint32
	for _, e := range sched.enroute {
		if e.objectID != 0 {
			enroute = append(enroute, e.objectID)
		}
	}
	sched.mu.Unlock()
	for _, id := range enroute {
		_ = cc.sim.RemoveObject(id, reqRemoveEnroute)
	}
}

// wantProcedures asks the connection for icao's procedures when a layout
// is in the cache without them (a host's Options.Cache: the app put its
// own layouts there, and every departure failed "procedures of LROP not
// loaded"). Once an airport, while connected.
func (s *state) wantProcedures(icao string) {
	icao = strings.ToUpper(icao)
	s.mu.Lock()
	_, have := s.procedures[icao]
	if have || !s.live || s.procRequests == nil || s.procAsked[icao] {
		s.mu.Unlock()
		return
	}
	if s.procAsked == nil {
		s.procAsked = map[string]bool{}
	}
	s.procAsked[icao] = true
	s.mu.Unlock()
	select {
	case s.procRequests <- icao:
	default: // the loop is busy: asked again next time
		s.mu.Lock()
		delete(s.procAsked, icao)
		s.mu.Unlock()
	}
}
