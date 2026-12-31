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
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// A host with its own simulator connection runs the World on it (#710):
// it feeds every message of the connection (Feed, never blocking) and runs
// the World on the client (RunOn). The World's SimConnect IDs are listed in
// docs/traffic-world.md; the host keeps its own clear of them.

// DefaultQueueSize is how many fed messages wait for the World before
// Feed drops them.
const DefaultQueueSize = 4096

// Feed hands the World one message of the host's connection, copied
// (Detach; the host may release it at once), without blocking: with the
// queue full it is dropped and counted (Snapshot.Dropped). A dropped
// facility reply is asked again when its loader expires. Call it for every
// message, from the host's dispatch.
func (w *World) Feed(msg engine.Message) {
	q := w.queue()
	// Its own copy: the host's dispatcher reuses the message's buffer once
	// its handler returns, before the World reads it (#404; live, MyCrew:
	// facility data lost, a garbage simulation rate).
	msg = msg.Detach()
	w.inFlight.Add(1)
	select {
	case q <- msg:
	default:
		w.inFlight.Add(-1)
		w.st.dropped.Add(1)
	}
}

// Queued is how many fed messages wait for the World now (Feed): 0 once
// it has taken every one.
func (w *World) Queued() int { return len(w.queue()) }

// InFlight is how many fed messages the World has not finished with: those
// waiting (Queued) and the one it is handling now. 0 once it has handled
// every one: a test stepping a manual clock waits for it, so the time does
// not move on while a message is being handled (a frame placed with the
// time before and after a step apart).
func (w *World) InFlight() int { return int(w.inFlight.Load()) }

func (w *World) queue() chan engine.Message {
	w.qOnce.Do(func() {
		n := w.opts.QueueSize
		if n <= 0 {
			n = DefaultQueueSize
		}
		w.q = make(chan engine.Message, n)
	})
	return w.q
}

// RunOn runs the traffic on the host's connected client until ctx ends:
// its messages come through Feed. All the World's SimConnect calls are made
// in RunOn's goroutine. Run it again on the next connection.
func (w *World) RunOn(ctx context.Context, client engine.Client) error {
	if w.opts.SimlessAI {
		client = traffic.NewSimlessAI(client) // no simulator AI: flown in the core
	}
	err := runOn(ctx, w.st, client, w.queue(), func() { w.inFlight.Add(-1) }, w.reqs, w.opts.DumpDir)
	if err == context.Canceled {
		return nil
	}
	return err
}

// Snapshot is the World's picture now, as data.
type Snapshot struct {
	At        time.Time `json:"at"`        // traffic time (the simulation rate, stopped while paused)
	Connected bool      `json:"connected"` // the traffic is running
	// Aircraft are ours: state, ATC position and frequency, routes, the
	// clearances available (Actions) and the ground vehicles.
	Aircraft []ControlView `json:"aircraft"`
	// Player is the user aircraft's place in a landing sequence while the
	// host has cleared it to land (ClearPlayer); nil otherwise.
	Player *PlayerPlace `json:"player,omitempty"`
	// Virtual are the overflights flown with no simulator object now
	// (OverflightTiers, #1482): each with Virtual, ObjectID a World-given
	// one.
	Virtual []Traffic `json:"virtual,omitempty"`
	// Dropped is how many fed messages were dropped (Feed).
	Dropped uint64 `json:"dropped"`
	// Link is the director link of an actuator (LinkDirector, #779):
	// "dialling", "attached", "gone"; "" none (the World decides).
	Link string `json:"link,omitempty"`
}

// PlayerPlace is where the user aircraft is in its runway's landing
// sequence: "number 2, follow the Airbus A320".
type PlayerPlace struct {
	ICAO   string `json:"icao"`
	Runway string `json:"runway"`
	Number int    `json:"number"` // 1 lands first
	// Leader is the call sign landing before it ("" none); LeaderType its
	// type as said ("Airbus A320"), "" when not one of ours.
	Leader     string  `json:"leader,omitempty"`
	LeaderType string  `json:"leaderType,omitempty"`
	SpacingNM  float64 `json:"spacingNM,omitempty"`
	// DistanceToGoNM: the player's, and the leader's (-1 none).
	DistanceToGoNM       float64 `json:"distanceToGoNM"`
	LeaderDistanceToGoNM float64 `json:"leaderDistanceToGoNM"`
}

// Snapshot is the picture now. The rest — an airport's runways in use,
// ATIS, ILS and weather, the landing sequences, the stands, the schedule —
// is in the API: Get("/api/airportinfo?icao=LKPR", &v), as a remote client
// reads it (docs/traffic-world.md).
func (w *World) Snapshot() Snapshot {
	out := Snapshot{At: traffic.Now(), Aircraft: []ControlView{}, Dropped: w.st.dropped.Load()}
	w.st.mu.Lock()
	cc := w.st.control
	w.st.mu.Unlock()
	if cc != nil {
		out.Connected, out.At, out.Aircraft = true, cc.clock.Now(), cc.views()
		out.Player = cc.playerPlace()
	}
	w.st.mu.Lock()
	sched := w.st.schedule
	w.st.mu.Unlock()
	if cc != nil && sched != nil {
		out.Virtual = sched.virtualTraffic(out.At)
	}
	w.st.mu.Lock()
	if h, ok := w.st.actLink.(*hubLink); ok {
		h.mu.Lock()
		out.Link = h.state
		h.mu.Unlock()
	}
	w.st.mu.Unlock()
	return out
}

// Now is the World's traffic time, as Snapshot().At, without building
// every aircraft's view (Snapshot does, under the lock the traffic's tick
// needs): for a host that only reads the clock.
func (w *World) Now() time.Time {
	w.st.mu.Lock()
	cc := w.st.control
	w.st.mu.Unlock()
	if cc == nil {
		return traffic.Now()
	}
	return cc.clock.Now()
}

// PlayerPlace is Snapshot().Player, the user aircraft's place in its
// landing sequence (nil none), without the aircraft's views.
func (w *World) PlayerPlace() *PlayerPlace {
	w.st.mu.Lock()
	cc := w.st.control
	w.st.mu.Unlock()
	if cc == nil {
		return nil
	}
	return cc.playerPlace()
}

// Vehicles are our aircraft's ground vehicles by call sign (ControlView.Tail), as
// Snapshot().Aircraft[i].Vehicles, without the rest of their views.
func (w *World) Vehicles() map[string][]VehicleView {
	out := map[string][]VehicleView{}
	w.st.mu.Lock()
	cc := w.st.control
	w.st.mu.Unlock()
	if cc == nil {
		return out
	}
	cc.mu.Lock()
	defer cc.mu.Unlock()
	for _, it := range cc.items {
		var vs []VehicleView
		if rd, ok := it.dep.(*remoteDep); ok && cc.remoteVehicles != nil {
			vs = append(vs, cc.remoteVehicles(rd.t)...)
		} else {
			if it.tug != nil {
				vs = append(vs, tugVehicleView(it.tug))
			}
			if it.fuel != nil {
				vs = append(vs, vehicleView("fuel", it.fuel.ObjectID(), it.fuel.Title(), it.fuel.State(), it.fuel.Track))
			}
			vs = append(vs, it.serviceViews()...)
		}
		if len(vs) > 0 {
			out[it.Tail] = append(out[it.Tail], vs...)
		}
	}
	return out
}

// Do runs one call of the World's HTTP API in process — the same API a
// remote client calls: method, path with its query ("/api/schedule"), and
// a body sent as JSON (nil none). It returns the reply's body; an error
// status is an error with the reply's text.
func (w *World) Do(method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, rd)
	r.RemoteAddr = "127.0.0.1:0" // in process: the host itself
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	w.handler().ServeHTTP(rec, r)
	if rec.Code >= 400 {
		return nil, fmt.Errorf("%s %s: %d %s", method, path, rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	return rec.Body.Bytes(), nil
}

// Get is Do("GET", path) decoded into v.
func (w *World) Get(path string, v any) error {
	b, err := w.Do(http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

func (w *World) handler() http.Handler {
	w.hOnce.Do(func() {
		mux := http.NewServeMux()
		w.Register(mux)
		w.h = mux
	})
	return w.h
}

// Heard tells the World that someone outside it — the host's own ATC —
// said t on t.Frequency at t.Airport: the World's traffic waits for the
// frequency instead of talking over it. t.At is when it started (zero:
// now); it lasts as long as its text takes to say.
func (w *World) Heard(t traffic.Transmission) {
	w.st.mu.Lock()
	cc := w.st.control
	w.st.mu.Unlock()
	if cc == nil || t.Frequency == "" {
		return
	}
	at := t.At
	if at.IsZero() {
		at = cc.clock.Now()
	}
	cc.radio.Occupy(t.Airport, t.Frequency, at.Add(traffic.SpeakingTime(t.Text)+time.Second))
}

// PlayerPhase is what the host's ATC cleared the user aircraft to do.
type PlayerPhase string

const (
	// On the ground (#739): pushing back (ours near its stand wait), taxiing
	// to Runway, holding short of it (its place in the departure queue).
	PlayerPushback     PlayerPhase = "pushback"
	PlayerTaxi         PlayerPhase = "taxi"
	PlayerHoldingShort PlayerPhase = "holding_short"
	PlayerLineUp       PlayerPhase = "lineup"  // line up and wait
	PlayerTakeoff      PlayerPhase = "takeoff" // cleared for take-off
	PlayerLanding      PlayerPhase = "landing" // on approach to (or cleared to land on) the runway
	// PlayerCrossing: cleared to cross Runway while taxiing; ends on its own
	// once the user aircraft has been on it and is off again.
	PlayerCrossing PlayerPhase = "crossing"
	PlayerVacated  PlayerPhase = "vacated" // off the runway: it is free again
)

// PlayerClearance is a clearance the host's ATC gave the user aircraft.
type PlayerClearance struct {
	ICAO   string      `json:"icao"`
	Runway string      `json:"runway"` // runway end ("24")
	Phase  PlayerPhase `json:"phase"`
	// Callsign and Model: the user aircraft as said and its model (for its
	// wake and speed in a landing sequence); optional.
	Callsign string `json:"callsign,omitempty"`
	Model    string `json:"model,omitempty"`
	// Stand: the stand the user aircraft is parked on, pushes from or taxis
	// to (its label, "C22"); held for it, so none of ours is given it (an
	// arrival of ours not yet landed is moved to another).
	Stand string `json:"stand,omitempty"`
}

// ClearPlayer tells the World what the host cleared the user aircraft to
// (the World never controls nor calls it). Pushing back, ours on stands
// near it wait to push; holding short of Runway, it takes its place in the
// departure queue (ours behind it wait for it). While it lines up, takes off or
// lands on a runway, the World clears none of its traffic onto it; landing,
// it is in that runway's landing sequence, as "Player" unless Callsign is
// given, so its traffic fits behind or ahead of it. PlayerVacated ends it.
func (w *World) ClearPlayer(c PlayerClearance) {
	w.st.core.setPlayer(c)
}

// player is the host's clearance of the user aircraft (#710), and where
// the user aircraft is (the feed).
type playerState struct {
	mu sync.Mutex
	c  *PlayerClearance
	at airport.LatLon
	// localSec: the sim's local time at the user aircraft, seconds of the
	// day (0 unknown).
	localSec float64
	// since: when the clearance c was given; onRunway: the user aircraft
	// was seen on its runway since (a crossing ends once it is off again).
	since    time.Time
	onRunway bool
	// ask: the host's ATC's last landing question (PlayerRunway), the end
	// it asked for at its airport and when: the user aircraft coming in
	// there (player_opposite.go).
	ask playerAsk
}

// setLocalSec keeps the sim's local time of day.
func (k *core) setLocalSec(s float64) {
	k.player.mu.Lock()
	k.player.localSec = s
	k.player.mu.Unlock()
}

// localHour is the sim's local hour at the user aircraft; false unknown.
func (k *core) localHour() (int, bool) {
	k.player.mu.Lock()
	defer k.player.mu.Unlock()
	if k.player.localSec <= 0 {
		return 0, false
	}
	return int(k.player.localSec/3600) % 24, true
}

// userAt is where the user aircraft is (zero: not known yet).
func (k *core) userAt() airport.LatLon {
	k.player.mu.Lock()
	defer k.player.mu.Unlock()
	return k.player.at
}

// setUserAt keeps where the user aircraft is.
func (k *core) setUserAt(p airport.LatLon) {
	k.player.mu.Lock()
	k.player.at = p
	k.player.mu.Unlock()
}

// playerPushingNear reports whether the user aircraft pushes back at icao
// within m meters of p (#739).
func (k *core) playerPushingNear(icao string, p airport.LatLon, m float64) bool {
	k.player.mu.Lock()
	defer k.player.mu.Unlock()
	c := k.player.c
	return c != nil && c.Phase == PlayerPushback && c.ICAO == icao && calc.HaversineMeters(k.player.at.Lat, k.player.at.Lon, p.Lat, p.Lon) < m
}

// playerClearance is the host's clearance of the user aircraft, if any.
func (k *core) playerClearance() (PlayerClearance, bool) {
	k.player.mu.Lock()
	defer k.player.mu.Unlock()
	if c := k.player.c; c != nil {
		return *c, true
	}
	return PlayerClearance{}, false
}

func (k *core) setPlayer(c PlayerClearance) {
	k.player.mu.Lock()
	defer k.player.mu.Unlock()
	if c.Phase == PlayerVacated || c.Phase == "" {
		k.player.c = nil
		return
	}
	c.ICAO = strings.ToUpper(c.ICAO)
	k.player.c = &c
	k.player.since, k.player.onRunway = traffic.Now(), false
}

// playerOn is the user aircraft's clearance onto icao's runway rwy (a
// runway end "24" or the runway "06/24": the host gives an end), if it
// lines up, takes off or lands there.
func (k *core) playerOn(icao, rwy string) (PlayerClearance, bool) {
	k.player.mu.Lock()
	defer k.player.mu.Unlock()
	onIt := func(c *PlayerClearance) bool {
		return c.Runway == rwy || slices.Contains(strings.Split(rwy, "/"), c.Runway)
	}
	if c := k.player.c; c != nil && c.ICAO == icao && onIt(c) && (c.Phase == PlayerLineUp || c.Phase == PlayerTakeoff || c.Phase == PlayerLanding || c.Phase == PlayerCrossing) {
		return *c, true
	}
	return PlayerClearance{}, false
}

// playerLanding is the user aircraft's landing clearance, if it has one.
func (k *core) playerLanding() (PlayerClearance, bool) {
	k.player.mu.Lock()
	defer k.player.mu.Unlock()
	if c := k.player.c; c != nil && c.Phase == PlayerLanding {
		return *c, true
	}
	return PlayerClearance{}, false
}

// playerPlace is the user aircraft's place in its landing sequence.
func (cc *controlCenter) playerPlace() *PlayerPlace {
	p, ok := cc.core.playerLanding()
	if !ok || cc.sequencesAt == nil {
		return nil
	}
	cs := p.Callsign
	if cs == "" {
		cs = "Player"
	}
	seq := cc.sequencesAt(p.ICAO)[p.Runway]
	for _, e := range seq {
		if e.Callsign != cs {
			continue
		}
		out := &PlayerPlace{ICAO: p.ICAO, Runway: p.Runway, Number: e.Number, Leader: e.Leader, SpacingNM: e.SpacingNM, DistanceToGoNM: e.DistanceToGoNM, LeaderDistanceToGoNM: -1}
		for _, l := range seq {
			if l.Callsign == e.Leader && e.Leader != "" {
				out.LeaderDistanceToGoNM = l.DistanceToGoNM
			}
		}
		if it := cc.byTail(e.Leader); it != nil && e.Leader != "" {
			it.mu.Lock()
			out.LeaderType = typeSaid(traffic.ProfileFor(it.view.Model).Type)
			it.mu.Unlock()
		}
		return out
	}
	return nil
}

// ScheduleSettings start or stop the scheduled traffic (POST /api/schedule).
type ScheduleSettings struct {
	Enabled     bool    `json:"enabled"`
	ICAO        string  `json:"icao"`
	Density     float64 `json:"density,omitempty"`     // 1: the timetable as it is
	MaxAircraft int     `json:"maxAircraft,omitempty"` // 0: no limit
	// MaxObjects: our objects in view at an airport at once, aircraft and
	// their ground vehicles (0: as it is; negative: no limit).
	MaxObjects int `json:"maxObjects,omitempty"`
	// OverflightsPerHour in the peak hour at density 1 (0: 10), scaled by
	// Density; MaxOverflights at once (0: 20), on top of MaxAircraft.
	OverflightsPerHour float64 `json:"overflightsPerHour,omitempty"`
	MaxOverflights     int     `json:"maxOverflights,omitempty"`
	// The overflights' distance tiers (#1482, OverflightTiers): within
	// OverflightMaterialiseNM of the viewer an overflight is created in
	// the simulator, beyond OverflightDematerialiseNM it is flown
	// virtually (0: 10 NM past the other); MaxOverflights then counts those
	// in the simulator, MaxVirtualOverflights all at once (0: 200). 0 keeps
	// what is set (Options.Overflights, off by default); a negative
	// materialise range turns the tiers off.
	OverflightMaterialiseNM   float64 `json:"overflightMaterialiseNM,omitempty"`
	OverflightDematerialiseNM float64 `json:"overflightDematerialiseNM,omitempty"`
	MaxVirtualOverflights     int     `json:"maxVirtualOverflights,omitempty"`
	Seed                      uint64  `json:"seed,omitempty"`
	// SeedByHourOfDay: the same day on any date (#1763): the timetable's
	// hours seeded by Seed and the local hour of day only, the parked
	// aircraft by Seed, not the date. nil keeps what is set; false the
	// default, each date its own day.
	SeedByHourOfDay *bool `json:"seedByHourOfDay,omitempty"`
	// Airports are several scheduled airports (ICAO, with ICAO).
	Airports []string `json:"airports,omitempty"`
	// IFR, VFR: the airline and the light aircraft flights (nil: as
	// they are). Generator false: only flights added (AddFlights, #738).
	IFR       *bool `json:"ifr,omitempty"`
	VFR       *bool `json:"vfr,omitempty"`
	Generator *bool `json:"generator,omitempty"`
	// OffsetMin: the airline timetable this many minutes later (or
	// earlier) is flown now (#738); VFR flights keep the daylight of now.
	OffsetMin *float64 `json:"offsetMin,omitempty"`
	// Others: "respect" or "ignore" the traffic not ours.
	Others string `json:"others,omitempty"`
	// The overflight and transit traffic (#1483–#1487): each off when not
	// given.
	OverflightTraffic
	// StartStands: the departures put on their stands per airport when
	// its traffic begins, NightStops those parked there through the night
	// (#1677), for this session: 0 (absent) keeps what is set (default
	// half the aircraft limit, NightStops the schedule tuning's), negative
	// none. Sent as 0 in a raw POST /api/schedule, the default again.
	StartStands int `json:"startStands,omitempty"`
	NightStops  int `json:"nightStops,omitempty"`

	// Ties tie scheduled airports whose codes say nothing of where they
	// are (an airport the player built) to the timetable, by code
	// (#1678): Region, the ICAO region its airlines serve it by; Like, a
	// real airport at the same place whose bases, region and stands'
	// airlines it takes (traffic.AirportTie). nil (absent) keeps what is
	// set; each airport not named is served by its code, as before. A raw
	// POST /api/schedule with "ties": {} clears them.
	Ties map[string]traffic.AirportTie `json:"ties,omitempty"`
}

// SetSchedule starts or stops the scheduled traffic.
func (w *World) SetSchedule(s ScheduleSettings) error {
	_, err := w.Do(http.MethodPost, "/api/schedule", s)
	return err
}

// AddFlights adds flights at chosen times (#737): each with a callsign,
// origin and destination (one a scheduled airport, SetSchedule), STD and
// STA in traffic time, and an airline or type (default A320). The manager
// spawns them as the timetable's.
func (w *World) AddFlights(flights []traffic.Flight) error {
	_, err := w.Do(http.MethodPost, "/api/flights", flights)
	return err
}

// Clear gives one of ours (ControlView.ID) a clearance from its Actions:
// pushback, startup, taxi, lineup, takeoff, land, goaround, remove, …
// One held, the runway not free, is ErrClearanceHeld.
func (w *World) Clear(id int, action string) error {
	b, err := w.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/%s", id, action), nil)
	if err != nil || len(b) == 0 {
		return err
	}
	// Held, not given (#1680, #1688): the runway not free.
	var h HeldReply
	if json.Unmarshal(b, &h) == nil && h.Held != "" {
		return fmt.Errorf("%w: %s for %s, %s", ErrClearanceHeld, h.Held, h.For, h.Said)
	}
	return nil
}

// ErrClearanceHeld: a clearance taken but not given, the runway not free
// (HeldReply, #1680, #1688). Given again once it is.
var ErrClearanceHeld = errors.New("clearance held")

// ClearanceAmend changes a departure clearance before delivery gives it
// (#1164): another runway (with the SID off it from the same fix, or SID),
// another SID, or an initial climb lower than the SID's (LevelFt, feet).
// Zero values keep what was filed.
type ClearanceAmend struct {
	Runway  string  `json:"runway,omitempty"`
	SID     string  `json:"sid,omitempty"`
	LevelFt float64 `json:"levelFt,omitempty"`
}

// GiveClearance gives the departure clearance of one of ours waiting on a
// staffed delivery, amended by a (Clear(id, "clearance") as filed).
func (w *World) GiveClearance(id int, a ClearanceAmend) error {
	q := url.Values{}
	if a.Runway != "" {
		q.Set("runway", a.Runway)
	}
	if a.SID != "" {
		q.Set("sid", a.SID)
	}
	if a.LevelFt > 0 {
		q.Set("level", strconv.FormatFloat(a.LevelFt, 'f', 0, 64))
	}
	_, err := w.Do(http.MethodPost, fmt.Sprintf("/api/control/%d/clearance?%s", id, q.Encode()), nil)
	return err
}

// ClearancePhrase is what a clearance would say (Phrase): the
// controller's transmission, its Text worded as the engine says it, and
// the crew's readback (nil when it has none).
type ClearancePhrase struct {
	Controller traffic.Transmission  `json:"controller"`
	Readback   *traffic.Transmission `json:"readback,omitempty"`
}

// Phrase is what giving one of ours (ControlView.ID) the clearance action
// would say, without giving it: the same intent, params and phraseology
// as Clear (runway, taxi route, wind, the traffic to line up behind …).
func (w *World) Phrase(id int, action string) (ClearancePhrase, error) {
	var p ClearancePhrase
	err := w.Get(fmt.Sprintf("/api/control/%d/%s/phrase", id, action), &p)
	return p, err
}

// Approach acts on an arrival in icao's sequence: slow, direct, goaround.
func (w *World) Approach(icao, callsign, action string) error {
	_, err := w.Do(http.MethodPost, fmt.Sprintf("/api/approach/%s/%s/%s", icao, callsign, action), nil)
	return err
}

// ApproachDescend has an arrival on its STAR descend to ft (feet), said
// against the airport's transition altitude (#1164); never a climb.
func (w *World) ApproachDescend(icao, callsign string, ft float64) error {
	_, err := w.Do(http.MethodPost, fmt.Sprintf("/api/approach/%s/%s/descend", icao, callsign), map[string]float64{"ft": ft})
	return err
}

// registerPlayer serves the host's clearance of the user aircraft (#739):
// POST /api/player a PlayerClearance (as ClearPlayer; phase "vacated"
// ends it), GET /api/player the clearance now ({} none).
func registerPlayer(mux *http.ServeMux, st *state) {
	mux.HandleFunc("GET /api/player", func(w http.ResponseWriter, r *http.Request) {
		c, _ := st.core.playerClearance()
		writeJSON(w, c)
	})
	mux.HandleFunc("POST /api/player", func(w http.ResponseWriter, r *http.Request) {
		var c PlayerClearance
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		st.core.setPlayer(c)
		st.core.log.printf("player: %s %s %s", c.Phase, strings.ToUpper(c.ICAO), c.Runway)
		w.WriteHeader(http.StatusNoContent)
	})
	// The player's queries over HTTP too (a host linked to a director in
	// multiplayer asks the director's World): POST /api/player/runway a
	// PlayerQuery → a RunwayAnswer; GET /api/player/traffic?callsign=&icao=
	// → []PlayerTrafficInfo; GET /api/player/circuit?icao=&runway=&lat=&lon=
	// → {"config": CircuitConfig, "leg": "downwind"}.
	world := &World{st: st}
	mux.HandleFunc("POST /api/player/runway", func(w http.ResponseWriter, r *http.Request) {
		var q PlayerQuery
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, world.PlayerRunway(q))
	})
	mux.HandleFunc("GET /api/player/traffic", func(w http.ResponseWriter, r *http.Request) {
		out := world.PlayerTraffic(r.URL.Query().Get("callsign"), r.URL.Query().Get("icao"))
		if out == nil {
			out = []PlayerTrafficInfo{}
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /api/player/circuit", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		lat, _ := strconv.ParseFloat(q.Get("lat"), 64)
		lon, _ := strconv.ParseFloat(q.Get("lon"), 64)
		cfg, leg, err := world.PlayerCircuitJoin(q.Get("icao"), q.Get("runway"), airport.LatLon{Lat: lat, Lon: lon})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"config": cfg, "leg": leg})
	})
}
