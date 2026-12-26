package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The ATC game (v0.10, #272): the player works ground and tower. Traffic
// arrives on STARs and departs on SIDs, every aircraft holding at each
// clearance; the player gives them all (pushback, taxi, line up, take-off,
// crossings, hold position, go around, abort take-off). Handling a flight
// scores, waiting at a clearance, lost separation on the ground, two
// aircraft on a runway and spacing on final below the minimum cost; the
// Approach panel works the arrivals' sequence (#396).

// Scoring.
const (
	gameFlightPoints    = 10               // a departure airborne, an arrival parked
	gameWaitGrace       = 60 * time.Second // waiting for a clearance is free this long…
	gameWaitEvery       = 30 * time.Second // …then costs gameWaitPenalty this often
	gameWaitPenalty     = 1
	gameSeparation      = 50 // wingtip clearance lost on the ground (safe zones overlap)
	gameIncursion       = 100
	gameSpacing         = 25          // closer than the sequence's spacing on final (#396)
	gameNoLanding       = 50          // a crew going around for want of a landing clearance
	gameGapUnused       = 25          // a gap the player asked approach for and left unused (#1780)
	gameGapRefused      = 25          // a gap the player's approach refused while it could open it (#1780)
	gameFinalNM         = 10.0        // … within this of the threshold
	gameConflictRepeat  = time.Minute // the same conflict counts again after this
	gameSafeMarginM     = 3.0
	gameMaxActive       = 8
	gameDefaultInterval = 3 * time.Minute
	// A flight the spawner could not place is tried again this soon, as
	// another of the same kind (another flight, type and stand; the runway
	// in use may have changed), up to gameRetries times before the next
	// interval: a refusal that a runway change or another stand cures does
	// not leave the airport empty for a whole interval (VECTOR.PRO #98,
	// #106).
	gameRetryAfter = 10 * time.Second
	gameRetries    = 3
	// gameFullRetry: a flight held for a free stand (the field full,
	// #119) is tried again this often.
	gameFullRetry = 20 * time.Second
)

// GameRules are the game's scoring and its traffic cap (VECTOR.PRO #124):
// what a handled flight earns, what each fault costs (a positive number,
// taken off the score), the wait's grace and charge period, and how many
// of its flights may be active at once. POST /api/game "rules" overrides
// any of them for the game it starts; GET /api/game "rules" serves those
// in force. DefaultGameRules are the game's own (the airport map's).
type GameRules struct {
	FlightPoints int     `json:"flightPoints"` // a departure airborne, an arrival on its stand
	WaitGraceSec float64 `json:"waitGraceSec"` // waiting for a clearance is free this long…
	WaitEverySec float64 `json:"waitEverySec"` // …then costs WaitPenalty this often
	WaitPenalty  int     `json:"waitPenalty"`
	Separation   int     `json:"separation"` // wingtip clearance lost on the ground
	Incursion    int     `json:"incursion"`  // two aircraft on one runway
	Spacing      int     `json:"spacing"`    // closer than the sequence's spacing on final
	NoLanding    int     `json:"noLanding"`  // a go-around for want of a landing clearance
	GapUnused    int     `json:"gapUnused"`  // a gap asked of approach and not used (#1780)
	GapRefused   int     `json:"gapRefused"` // a gap refused by the player's approach while it could be opened
	MaxActive    int     `json:"maxActive"`  // no new flight while this many are active
}

// DefaultGameRules are the game's rules unless a POST /api/game overrides
// them.
func DefaultGameRules() GameRules {
	return GameRules{
		FlightPoints: gameFlightPoints,
		WaitGraceSec: gameWaitGrace.Seconds(),
		WaitEverySec: gameWaitEvery.Seconds(),
		WaitPenalty:  gameWaitPenalty,
		Separation:   gameSeparation,
		Incursion:    gameIncursion,
		Spacing:      gameSpacing,
		NoLanding:    gameNoLanding,
		GapUnused:    gameGapUnused,
		GapRefused:   gameGapRefused,
		MaxActive:    gameMaxActive,
	}
}

func (r GameRules) waitGrace() time.Duration {
	return time.Duration(r.WaitGraceSec * float64(time.Second))
}

func (r GameRules) waitEvery() time.Duration {
	return time.Duration(r.WaitEverySec * float64(time.Second))
}

// gameRulesOverride is POST /api/game "rules": only those given change.
type gameRulesOverride struct {
	FlightPoints *int     `json:"flightPoints"`
	WaitGraceSec *float64 `json:"waitGraceSec"`
	WaitEverySec *float64 `json:"waitEverySec"`
	WaitPenalty  *int     `json:"waitPenalty"`
	Separation   *int     `json:"separation"`
	Incursion    *int     `json:"incursion"`
	Spacing      *int     `json:"spacing"`
	NoLanding    *int     `json:"noLanding"`
	GapUnused    *int     `json:"gapUnused"`
	GapRefused   *int     `json:"gapRefused"`
	MaxActive    *int     `json:"maxActive"`
}

// over is base with o's overrides, or why they are not rules: points and
// penalties are not negative (a penalty is taken off), the grace not
// negative, a wait charged at most once a second, at least one flight.
func (o *gameRulesOverride) over(base GameRules) (GameRules, error) {
	if o == nil {
		return base, nil
	}
	r := base
	for _, f := range []struct {
		name string
		to   *int
		from *int
	}{
		{"flightPoints", &r.FlightPoints, o.FlightPoints},
		{"waitPenalty", &r.WaitPenalty, o.WaitPenalty},
		{"separation", &r.Separation, o.Separation},
		{"incursion", &r.Incursion, o.Incursion},
		{"spacing", &r.Spacing, o.Spacing},
		{"noLanding", &r.NoLanding, o.NoLanding},
		{"gapUnused", &r.GapUnused, o.GapUnused},
		{"gapRefused", &r.GapRefused, o.GapRefused},
	} {
		if f.from == nil {
			continue
		}
		if *f.from < 0 {
			return base, fmt.Errorf("rules: %s %d: points are given as a positive number", f.name, *f.from)
		}
		*f.to = *f.from
	}
	if o.WaitGraceSec != nil {
		if *o.WaitGraceSec < 0 {
			return base, fmt.Errorf("rules: waitGraceSec %v below 0", *o.WaitGraceSec)
		}
		r.WaitGraceSec = *o.WaitGraceSec
	}
	if o.WaitEverySec != nil {
		if *o.WaitEverySec < 1 {
			return base, fmt.Errorf("rules: waitEverySec %v: the game charges at most once a second", *o.WaitEverySec)
		}
		r.WaitEverySec = *o.WaitEverySec
	}
	if o.MaxActive != nil {
		if *o.MaxActive < 1 {
			return base, fmt.Errorf("rules: maxActive %d below 1", *o.MaxActive)
		}
		r.MaxActive = *o.MaxActive
	}
	return r, nil
}

type game struct {
	log      *trafficLog
	mu       sync.Mutex
	On       bool
	ICAO     string
	Runway   string
	Interval float64 // seconds between new flights (±30 %)
	Score    int
	Handled  int
	Spawned  int
	Started  time.Time
	NextIn   float64
	Events   []string
	// Rules: those in force, DefaultGameRules unless POST /api/game
	// overrode them (#124).
	Rules GameRules

	next      time.Time
	arrival   bool                 // the next spawn is an arrival
	retries   int                  // spawns refused in a row (gameRetries)
	held      *SpawnRequest        // the flight drawn, waiting for a free stand (#119)
	done      map[int]bool         // flights scored
	waitFrom  map[int]time.Time    // waiting for a clearance since
	waitPaid  map[int]time.Time    // last wait penalty
	waitFor   map[int]gameDuty     // what it waits for since waitFrom
	conflicts map[string]time.Time // pair → last counted
	spawned   []*controlled        // the game's flights, back to automatic control at game over
	// waits: who waits on the player now, as the last tick charged them
	// (GET /api/game "waits", VECTOR.PRO #120).
	waits []GameWait
	// The game's events as data (#123): seq numbers them across games,
	// eventLog keeps the last gameEventsKept, tally sums every scoring
	// kind of the game, ended is when it was over (zero: running or none).
	seq      int
	eventLog []GameEvent
	tally    map[string]GameTally
	ended    time.Time
	// EmergencyMeanMin: the mean traffic minutes between the game's
	// emergencies (#125), 0 none; emergencyAt: the next one is due then.
	EmergencyMeanMin float64
	emergencyAt      time.Time
}

// Game event kinds (GameEvent.Kind). The scoring ones are tallied
// (GameTally), in this order.
const (
	GameEventFlight     = "flight"     // a departure airborne, an arrival on its stand
	GameEventWait       = "wait"       // a flight kept waiting for a clearance
	GameEventSeparation = "separation" // wingtip separation lost on the ground
	GameEventIncursion  = "incursion"  // two aircraft on one runway
	GameEventSpacing    = "spacing"    // spacing on final short
	GameEventNoLanding  = "noLanding"  // a go-around for want of a landing clearance
	GameEventLighting   = "lighting"   // a go-around for runway lights a player left off (#1765)
	GameEventGapUnused  = "gapUnused"  // a gap asked of approach and not used (#1780)
	GameEventGapRefused = "gapRefused" // a gap the player's approach refused while it could open it
	GameEventStarted    = "started"
	GameEventOver       = "over"
	GameEventSpawned    = "spawned"   // a new flight
	GameEventFull       = "full"      // no free stand for the flight drawn
	GameEventRefused    = "refused"   // a flight that could not be spawned
	GameEventEmergency  = "emergency" // an arrival declared an emergency (#125)
)

// gameTallied are the scoring kinds, in the order GET /api/game "tally"
// serves them, with their labels.
var gameTallied = []struct{ kind, label string }{
	{GameEventFlight, "Flights handled"},
	{GameEventWait, "Waiting for a clearance"},
	{GameEventSeparation, "Separation lost on the ground"},
	{GameEventIncursion, "Runway incursions"},
	{GameEventSpacing, "Spacing on final"},
	{GameEventNoLanding, "Go-arounds for want of a landing clearance"},
	{GameEventLighting, "Go-arounds for runway lights left off"},
	{GameEventGapUnused, "Gaps asked for and not used"},
	{GameEventGapRefused, "Gaps refused that approach could open"},
}

// gameEventsKept: GET /api/game "eventLog" pages through this many of the
// game's latest events (the tally counts them all).
const gameEventsKept = 1000

// GameEvent is one thing that happened in the game, as data (GET
// /api/game "eventLog", VECTOR.PRO #123): what the "events" lines say,
// for a debrief to read rather than parse.
type GameEvent struct {
	// Seq numbers the events, rising across games: ?since=<seq> pages.
	Seq int `json:"seq"`
	// At is traffic time (GET /api/schedule "now").
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Points int       `json:"points"`
	// Tails: the call signs it is about (two for a conflict, the one
	// behind on final second).
	Tails []string `json:"tails,omitempty"`
	Text  string   `json:"text"`
}

// GameTally is one scoring kind's count and points in a game (GET
// /api/game "tally", #123): the tally's points sum to the score.
type GameTally struct {
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Count  int    `json:"count"`
	Points int    `json:"points"`
}

// tallied is the game's tally, one per scoring kind in gameTallied order
// (a kind that did not happen counts 0). g.mu held.
func (g *game) tallied() []GameTally {
	out := make([]GameTally, 0, len(gameTallied))
	for _, k := range gameTallied {
		t := g.tally[k.kind]
		out = append(out, GameTally{Kind: k.kind, Label: k.label, Count: t.Count, Points: t.Points})
	}
	return out
}

// eventsSince are the kept events after seq. g.mu held.
func (g *game) eventsSince(seq int) []GameEvent {
	i := sort.Search(len(g.eventLog), func(i int) bool { return g.eventLog[i].Seq > seq })
	return append([]GameEvent{}, g.eventLog[i:]...)
}

// GameWait is an aircraft waiting on the player for a clearance, as the
// game charges it (GET /api/game "waits", VECTOR.PRO #120): one per
// aircraft whose wait the game times now, not one held for traffic on the
// runway it was cleared onto, nor a departure before its STD. Times are
// traffic time, the clock the game charges on (GET /api/schedule "now").
// Before, only the event said who had cost a point, once it was gone.
type GameWait struct {
	ID   int    `json:"id"`
	Tail string `json:"tail"`
	// Pos and What: the position it waits on and what for, as the
	// charge's event says them ("delivery", "its IFR clearance").
	Pos  string `json:"pos"`
	What string `json:"what"`
	// Since: waiting for this since (a new duty, a new wait).
	Since time.Time `json:"since"`
	// ChargedFrom: free until then (Since + 60 s); NextChargeAt: the
	// next point is due then (ChargedFrom, then every 30 s after the
	// last), taken at the game's first tick (once a second) after it.
	ChargedFrom  time.Time `json:"chargedFrom"`
	NextChargeAt time.Time `json:"nextChargeAt"`
}

// event scores points for what happened at now (traffic time), of kind
// and about tails, said as format: a line in Events and in the traffic
// log, a GameEvent, and in the tally for a scoring kind. g.mu held.
func (g *game) event(now time.Time, kind string, points int, tails []string, format string, args ...any) {
	g.Score += points
	msg := fmt.Sprintf(format, args...)
	g.seq++
	g.eventLog = append(g.eventLog, GameEvent{Seq: g.seq, At: now, Kind: kind, Points: points, Tails: tails, Text: msg})
	if len(g.eventLog) > gameEventsKept {
		g.eventLog = g.eventLog[len(g.eventLog)-gameEventsKept:]
	}
	for _, k := range gameTallied {
		if k.kind == kind {
			if g.tally == nil {
				g.tally = map[string]GameTally{}
			}
			t := g.tally[kind]
			t.Count++
			t.Points += points
			g.tally[kind] = t
		}
	}
	if points != 0 {
		msg = fmt.Sprintf("%+d  %s", points, msg)
	}
	g.Events = append(g.Events, time.Now().Format("15:04:05")+"  "+msg)
	if len(g.Events) > 200 {
		g.Events = g.Events[len(g.Events)-200:]
	}
	g.log.printf("GAME %s (score %d)", msg, g.Score)
}

// tailsOf is the call signs given, those empty left out (nil: none).
func tailsOf(tails ...string) []string {
	var out []string
	for _, t := range tails {
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// gameFlights is how many draws a game's flight gets to find one the simulator
// has a model for.
const gameFlights = 5

// gameFlight fills r with a flight of the schedule's airlines: its call sign,
// the other end of its route (said in the delivery call, weighed for its stand)
// and a model of the airline's type.
func (cc *controlCenter) gameFlight(r *SpawnRequest, graph *airport.Graph, now time.Time, used map[string]bool) error {
	cfg := traffic.DefaultScheduleConfig()
	airlines := make(map[string]traffic.Airline, len(cfg.Airlines))
	for _, a := range cfg.Airlines {
		airlines[a.ICAO] = a
	}
	opts := traffic.ScheduleOptions{Layouts: map[string]*airport.Layout{r.ICAO: graph.Layout}, Used: used, Ties: cc.core.airportTies()}
	models := cc.modelList()
	drew := false
	for range gameFlights {
		opts.Seed = uint64(traffic.RandomInt64N(1 << 62))
		f, ok := traffic.DrawFlight(cfg, opts, r.ICAO, now, r.Kind == "arrival")
		if !ok {
			continue
		}
		drew = true
		m := traffic.ModelsForFlight(models, f.Airline, airlines[f.Airline].Name, f.Type, f.Callsign, 1)
		if len(m) == 0 {
			continue
		}
		r.Tail, r.Model, r.Other = f.Callsign, m[0], f.Destination
		if r.Kind == "arrival" {
			r.Other = f.Origin
		}
		if airlines[f.Airline].Cargo {
			r.StandUse = standCargo
		}
		return nil
	}
	if !drew {
		return noAirlineError(r.ICAO, graph, opts.Ties[r.ICAO])
	}
	return fmt.Errorf("no model of a flight drawn for %s", r.ICAO)
}

// noAirlineError names the data a game's airport lacks (#1610): no airline
// of the schedule (traffic.DefaultScheduleConfig) has it as a base or its
// region among its regions, with a type of its fleet that fits its runway.
// The region is its tie's when set (#1678).
func noAirlineError(icao string, graph *airport.Graph, tie traffic.AirportTie) error {
	runway := 0.0
	if graph != nil && graph.Layout != nil {
		for _, rw := range graph.Layout.Runways {
			runway = max(runway, rw.Length)
		}
	}
	return fmt.Errorf("no airline flies to %s: the schedule (traffic.DefaultScheduleConfig) has no airline with %s as a base or region %q, flying a type that fits its %.0f m runway",
		icao, icao, tieRegion(icao, tie), runway)
}

// gameTick runs the game once a second, in the connection goroutine.
func (cc *controlCenter) gameTick(now time.Time) {
	g := cc.game
	if g == nil {
		return
	}
	g.mu.Lock()
	on, icao := g.On, g.ICAO
	g.mu.Unlock()
	if !on || cc.graph == nil {
		return
	}
	graph, err := cc.graph(icao)
	if err != nil {
		return
	}
	cc.mu.Lock()
	items := make([]*controlled, 0, len(cc.items))
	for _, it := range cc.items {
		if it.ICAO == icao {
			items = append(items, it)
		}
	}
	scan := cc.scan
	cc.mu.Unlock()
	sort.Slice(items, func(a, b int) bool { return items[a].ID < items[b].ID })

	cc.gameEmergency(now, items)

	g.mu.Lock()
	defer g.mu.Unlock()
	// New traffic.
	active := 0
	used := map[string]bool{}
	for _, it := range items {
		it.mu.Lock()
		if !it.view.Done {
			active++
		}
		used[it.Tail] = true
		it.mu.Unlock()
	}
	if g.Interval > 0 && !now.Before(g.next) && active < g.Rules.MaxActive {
		g.next = now.Add(time.Duration(g.Interval * float64(time.Second) * (0.7 + 0.6*traffic.RandomFloat64())))
		kind := "departure"
		if g.arrival {
			kind = "arrival"
		}
		// Runway "active": the runway in use at spawn time.
		r := SpawnRequest{Kind: kind, ICAO: icao, Stand: -1, Runway: g.Runway,
			Gates: true, Tug: kind == "departure", Procedure: true, Deice: "auto", game: true}
		tail := "A flight"
		var err error
		if held := g.held; held != nil {
			// The flight waiting for a stand (#119): the same one again.
			r, kind, tail = *held, held.Kind, held.Tail
		} else {
			g.arrival = !g.arrival
			if err = cc.gameFlight(&r, graph, now, used); err == nil {
				tail = r.Tail
			}
		}
		drawn := r
		if err == nil {
			var it *controlled
			if it, err = cc.spawn(graph, r); err == nil {
				g.spawned = append(g.spawned, it)
			}
		}
		if err != nil && errors.Is(err, traffic.ErrNoStand) {
			// The field full (VECTOR.PRO #119): the flight waits for a stand
			// to free, said once; no new flight drawn meanwhile. Before,
			// each refusal was tried again as another flight, TFFJ 158
			// refused call signs in 4 sessions.
			if g.held == nil {
				g.event(now, GameEventFull, 0, tailsOf(drawn.Tail), "%s full: no free stand for %s (%s); it comes once a stand frees", icao, tail, kind)
			}
			g.held = &drawn
			g.retries = 0
			g.next = now.Add(gameFullRetry)
		} else if err != nil {
			g.held = nil
			g.event(now, GameEventRefused, 0, tailsOf(drawn.Tail), "%s %s could not be spawned: %v", tail, kind, err)
			if g.retries < gameRetries {
				g.retries++
				g.arrival = kind == "arrival" // the same kind again
				g.next = now.Add(gameRetryAfter)
			} else {
				g.retries = 0
			}
		} else {
			it := g.spawned[len(g.spawned)-1]
			g.held = nil
			g.retries = 0
			g.Spawned++
			it.mu.Lock()
			what := "ready for pushback at " + it.view.Stand
			if kind == "arrival" {
				what = "inbound on " + it.view.Procedure
			}
			it.mu.Unlock()
			g.event(now, GameEventSpawned, 0, tailsOf(tail), "%s %s", tail, what)
		}
	}
	g.NextIn = 0
	if g.Interval > 0 {
		g.NextIn = g.next.Sub(now).Seconds()
	}

	// Flights handled, and waiting for clearances.
	type onRunway struct {
		tail   string
		rwy    int
		manual bool // the player's
	}
	var occupying []onRunway
	views := make([]ControlView, len(items))
	for i, it := range items {
		it.mu.Lock()
		views[i] = it.view
		views[i].startedOnStand = it.dep != nil && it.view.State == traffic.TaxiAwaitingTaxi.String() && it.onStand() != ""
		it.mu.Unlock()
	}
	// On the runway or landing on it: a line-up or take-off the player gave
	// and the engine holds for one of these (ControlView.DepartHeld) waits
	// on nobody until it is gone (#107 VECTOR.PRO: charged "waiting (lined
	// up)" every 30 s while the runway was not free).
	inWay := map[string]bool{}
	for _, v := range views {
		_, on := runwayOccupied(graph, v)
		landing := v.Kind == "arrival" && (v.State == traffic.ArrivalApproaching.String() && !v.OnGround ||
			v.State == traffic.ArrivalLanding.String() || v.State == traffic.ArrivalRollout.String())
		// Or on the runway's surface whatever its state: taxiing along or
		// across it (#118 VECTOR.PRO: TFFJ WIA452 lined up, its take-off
		// held for WIA717 taxiing in over 10/28, charged a wait every 30 s).
		across := v.OnGround && graph.RunwayAt(v.Position, 15) >= 0 // as the towers see one on it (onRunway)
		// Or taxiing in to its stand: a departure the engine keeps on its
		// stand for its way in (holdForWayIn, departHeld) waits on it, not
		// on the player (VECTOR.PRO #134).
		taxiingIn := v.Kind == "arrival" && v.OnGround && v.State != traffic.ArrivalParked.String() && !v.Done
		if on || landing || across || taxiingIn {
			inWay[v.Tail] = true
		}
	}
	g.waits = nil
	for i, it := range items {
		it.mu.Lock()
		pushAt := it.pushAt
		it.mu.Unlock()
		v := views[i]
		switch {
		case !g.done[v.ID] && ((v.Kind == "departure" && v.State == traffic.TaxiComplete.String()) ||
			(v.Kind == "arrival" && v.State == traffic.ArrivalParked.String())):
			g.done[v.ID] = true
			g.Handled++
			verb := "airborne"
			if v.Kind == "arrival" {
				verb = "on stand " + v.Stand
			}
			g.event(now, GameEventFlight, g.Rules.FlightPoints, tailsOf(v.Tail), "%s %s", v.Tail, verb)
		}
		if w, ok := playerWait(v); ok && pastTime(pushAt, now) && !inWay[v.DepartHeld] {
			// A new duty is a new wait: the clearance given, the pushback asked for.
			if g.waitFrom[v.ID].IsZero() || g.waitFor[v.ID] != w {
				g.waitFrom[v.ID], g.waitFor[v.ID] = now, w
			}
			if now.Sub(g.waitFrom[v.ID]) > g.Rules.waitGrace() && now.Sub(g.waitPaid[v.ID]) >= g.Rules.waitEvery() {
				g.waitPaid[v.ID] = now
				g.event(now, GameEventWait, -g.Rules.WaitPenalty, tailsOf(v.Tail), "%s waiting %s on %s for %s", v.Tail, now.Sub(g.waitFrom[v.ID]).Round(time.Second), w.pos, w.what)
			}
			g.waits = append(g.waits, gameWaitOf(v, w, g.waitFrom[v.ID], g.waitPaid[v.ID], g.Rules))
		} else {
			delete(g.waitFrom, v.ID)
			delete(g.waitFor, v.ID)
		}
		if rwy, ok := runwayOccupied(graph, v); ok {
			occupying = append(occupying, onRunway{v.Tail, rwy, v.Manual})
		}
	}
	// Two aircraft on one runway.
	for i := range occupying {
		for j := i + 1; j < len(occupying); j++ {
			// Charged to the player when one of the two is the player's: the
			// AI's tower lining one of its own up behind its landing traffic
			// is no incursion of the player's (#118 VECTOR.PRO: -100 on a
			// player working ground only, as #107 charges waits by duty).
			if occupying[i].rwy == occupying[j].rwy && (occupying[i].manual || occupying[j].manual) && g.newConflict("rwy", occupying[i].tail, occupying[j].tail, now) {
				g.event(now, GameEventIncursion, -g.Rules.Incursion, tailsOf(occupying[i].tail, occupying[j].tail), "runway incursion: %s and %s on runway %s", occupying[i].tail, occupying[j].tail, graph.Layout.Runways[occupying[i].rwy].Name())
			}
		}
	}
	// Wingtips on the ground: charged when the player moves one of the two
	// into the other, as the runway incursion is charged only with one of
	// the player's (VECTOR.PRO #132 b: LOWI, AFR1328 taxiing on the AI's
	// ground past LOT250 boarding on the player's delivery, -50; TFFJ, two
	// on the AI's ground with nobody staffed, -50). Never for a parked or
	// boarding one: standing on its stand, it is nobody's to move.
	byTail := make(map[string]ControlView, len(views))
	for _, v := range views {
		byTail[v.Tail] = v
	}
	var ground []Traffic
	for _, t := range scan {
		if t.OnGround && t.Span > 0 && !t.User {
			ground = append(ground, t)
		}
	}
	for i := range ground {
		for j := i + 1; j < len(ground); j++ {
			a, b := ground[i], ground[j]
			d := calc.HaversineMeters(a.Latitude, a.Longitude, b.Latitude, b.Longitude)
			if d < a.Span/2+b.Span/2+gameSafeMarginM && groundSepCharged(a, b, byTail) &&
				g.newConflict("sep", a.Tail, b.Tail, now) {
				g.event(now, GameEventSeparation, -g.Rules.Separation, tailsOf(a.Tail, b.Tail), "separation lost on the ground: %s and %s %.0f m apart", a.Tail, b.Tail, d)
			}
		}
	}
	g.finalSpacing(cc, icao, items, now)
}

// The game's emergencies (VECTOR.PRO #125), as the 2D Vector rolled them
// in its page (outlays website/vector src/lib/core/emergency.ts
// dueEmergency), now the engine's: none in the first gameEmergencySettle
// of a game, the first at a random time within the mean after that, each
// next within 0.5 to 1.5 means of the last; due, one of the game
// airport's arrivals on its way in (declareEmergency's rule) declares
// one of the six kinds, its level by the kind (traffic.EmergencyLevel).
// With none on its way in, the next is rolled anew rather than kept due
// (kept due, it would fire on the first arrival to reach final). The 2D
// rates: rare 25, occasional 8 traffic minutes (EMERGENCY_MEAN_MIN).
const gameEmergencySettle = 3 * time.Minute // emergency.ts SETTLE_MIN

// gameEmergencyKinds are the kinds a game's emergency is drawn from,
// in the 2D's order (emergency.ts EMERGENCIES).
var gameEmergencyKinds = []traffic.EmergencyKind{
	traffic.EmergencyEngineFailure, traffic.EmergencyFire, traffic.EmergencyPressurisation,
	traffic.EmergencyMedical, traffic.EmergencyFuel, traffic.EmergencyHydraulic,
}

// firstEmergency is when a game started at start with a mean of meanMin
// minutes has its first emergency, r in [0, 1) the roll.
func firstEmergency(start time.Time, meanMin, r float64) time.Time {
	return start.Add(gameEmergencySettle + time.Duration(meanMin*r*float64(time.Minute)))
}

// nextEmergency is when the one after one due at now is.
func nextEmergency(now time.Time, meanMin, r float64) time.Time {
	return now.Add(time.Duration(meanMin * (0.5 + r) * float64(time.Minute)))
}

// emergencyEligible: an arrival on its way in (the state declareEmergency
// takes) not already squawking 7700.
func emergencyEligible(v ControlView) bool {
	return v.Kind == "arrival" && !v.Done && v.State == traffic.ArrivalApproaching.String() && v.Squawk != traffic.EmergencySquawk
}

// gameEmergency has one of items (the game airport's) declare an
// emergency when one is due. Declared outside g.mu: the crew's words go
// out through the radio.
func (cc *controlCenter) gameEmergency(now time.Time, items []*controlled) {
	g := cc.game
	g.mu.Lock()
	mean, due := g.EmergencyMeanMin, g.emergencyAt
	if mean <= 0 || now.Before(due) {
		g.mu.Unlock()
		return
	}
	g.emergencyAt = nextEmergency(now, mean, traffic.RandomFloat64())
	g.mu.Unlock()
	var can []*controlled
	for _, it := range items {
		it.mu.Lock()
		v := it.view
		it.mu.Unlock()
		if it.arr != nil && emergencyEligible(v) {
			can = append(can, it)
		}
	}
	if len(can) == 0 {
		return
	}
	it := can[traffic.RandomIntN(len(can))]
	kind := gameEmergencyKinds[traffic.RandomIntN(len(gameEmergencyKinds))]
	if err := cc.declareEmergency(it, kind, "", false); err != nil {
		cc.log.printf("GAME %s: no emergency declared: %v", it.Tail, err)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.On {
		g.event(now, GameEventEmergency, 0, tailsOf(it.Tail), "%s declared an emergency: %s (%s)", it.Tail, kind, traffic.EmergencyLevel(kind))
	}
}

// groundSepCharged reports whether a and b, on the ground within their
// wingtips' margin, are the player's to pay for (#132 b): one of them
// moving under the player's control (ControlView.Manual) and the other
// not on its stand (onStand).
func groundSepCharged(a, b Traffic, views map[string]ControlView) bool {
	movedBy := func(x, y Traffic) bool {
		v, ok := views[x.Tail]
		return ok && v.Manual && x.GroundKts > 1 && !standingOnStand(y, views)
	}
	return movedBy(a, b) || movedBy(b, a)
}

// standingOnStand reports whether t stands on its stand: one of ours parked,
// boarding or not yet pushed (its view's state); one not ours standing
// still (a parked aircraft of the field's, #132 b).
func standingOnStand(t Traffic, views map[string]ControlView) bool {
	v, ok := views[t.Tail]
	if !ok {
		return t.GroundKts <= 1
	}
	switch v.State {
	case traffic.TaxiAwaitingPushback.String(), traffic.ArrivalParked.String(), "spawning":
		return true
	}
	// Started up and still on its stand (one it taxis out of, not moved
	// off it), as the ground picture has it parked: one parking next door
	// beside it is not the player's to pay for (VECTOR.PRO #134, TNCM: WIA212
	// onto H2 beside WIA682 started on H1, kept there for it).
	return v.startedOnStand
}

// scoreNoLandingClearance costs a go-around for a landing clearance not
// given: the controller's error, not the crew's.
func (cc *controlCenter) scoreNoLandingClearance(icao, tail string) {
	g := cc.game
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.On && g.ICAO == icao {
		g.event(cc.clock.Now(), GameEventNoLanding, -g.Rules.NoLanding, tailsOf(tail), "%s went around: no landing clearance", tail)
	}
}

// finalSpacing costs each of our arrivals within gameFinalNM of the
// threshold closer to the one ahead than its spacing in the sequence. g.mu
// held.
func (g *game) finalSpacing(cc *controlCenter, icao string, items []*controlled, now time.Time) {
	if cc.sequencesAt == nil {
		return
	}
	// Ours, and spaced by the player: the spacing on final is approach's work, so with
	// approach the AI's it is not the player's to pay for (#107 VECTOR.PRO: LKPR, the
	// player on tower alone, charged -25 for the AI approach's spacing). And
	// only one approach has worked: an arrival that came straight onto the
	// tower had nobody to space it (#1764: TFFJ, no approach station, the
	// game's arrivals spawn on a short final).
	ours := map[string]bool{}
	for _, it := range items {
		it.mu.Lock()
		done := it.view.Done || !it.hadApproach
		it.mu.Unlock()
		if done {
			continue
		}
		st, _ := it.station(traffic.PosApproach)
		if _, spaced := cc.core.staffedAt(icao, traffic.PosApproach, st); spaced {
			ours[it.Tail] = true
		}
	}
	for rwy, seq := range cc.sequencesAt(icao) {
		for i := 1; i < len(seq); i++ {
			a, b := seq[i-1], seq[i]
			if !ours[b.Callsign] || b.DistanceToGoNM > gameFinalNM {
				continue
			}
			if gap, short := spacingShort(a, b); short && g.newConflict("final", a.Callsign, b.Callsign, now) {
				g.event(now, GameEventSpacing, -g.Rules.Spacing, tailsOf(a.Callsign, b.Callsign), "spacing on final %s: %s %.1f NM behind %s, %.0f NM needed", rwy, b.Callsign, gap, a.Callsign, b.SpacingNM)
			}
		}
	}
}

// newConflict reports a conflict between a and b not counted within
// gameConflictRepeat, and records it.
func (g *game) newConflict(kind, a, b string, now time.Time) bool {
	if a > b {
		a, b = b, a
	}
	k := kind + "|" + a + "|" + b
	if last, ok := g.conflicts[k]; ok && now.Sub(last) < gameConflictRepeat {
		return false
	}
	g.conflicts[k] = now
	return true
}

// gameDuty is what a flight waits for: the position that owes it and the
// clearance, in words ("delivery", "its IFR clearance").
type gameDuty struct{ pos, what string }

// gameWaitOf is v's wait for w since since, the last point taken for a
// wait of v's at paid (zero: none), under rules.
func gameWaitOf(v ControlView, w gameDuty, since, paid time.Time, rules GameRules) GameWait {
	from := since.Add(rules.waitGrace())
	next := from
	if p := paid.Add(rules.waitEvery()); !paid.IsZero() && p.After(next) {
		next = p
	}
	return GameWait{ID: v.ID, Tail: v.Tail, Pos: w.pos, What: w.what, Since: since, ChargedFrom: from, NextChargeAt: next}
}

// playerWait is what an aircraft waits on the player for, ok false when
// it waits on nobody the player is: a flight on a position the player does
// not work (not under the player's control, ControlView.manual) is the
// AI's to answer, and costs the player nothing (#107 VECTOR.PRO).
func playerWait(v ControlView) (gameDuty, bool) {
	// At a stop bar a player keeps lit (#1765): on the position switching
	// it, the player's whoever works the aircraft (only a player's switch
	// keeps a bar lit in front of a crew cleared past it).
	if v.StopBar != nil {
		return waitingFor(v)
	}
	if !v.Manual {
		return gameDuty{}, false
	}
	return waitingFor(v)
}

// waitingFor is the clearance an aircraft is stopped for, and the
// position it is with. The duty is what the crew asked for, not the state
// it stands in (#107 VECTOR.PRO): a departure that called for its IFR
// clearance waits for delivery, though it stands "awaiting pushback". A
// departure on its stand waits only once its crew has called: before that
// it is boarding, with nobody to answer (#1675); pushed back, likewise
// only once it has asked for its start-up or taxi, not while it starts up.
func waitingFor(v ControlView) (gameDuty, bool) {
	pos := v.ATC
	if pos == "" {
		pos = "ATC"
	}
	if len(v.Actions) > 0 && v.Actions[0] == "clearance" {
		if v.Kind == "arrival" {
			return gameDuty{pos, "its approach clearance"}, true
		}
		return gameDuty{pos, "its IFR clearance"}, true
	}
	if b := v.StopBar; b != nil {
		at := fmt.Sprintf("node %d", b.Node)
		if b.Runway != "" {
			at += " (runway " + b.Runway + ")"
		}
		return gameDuty{b.Owner, "its stop bar at " + at + " switched off"}, true
	}
	asked := func() string { return strings.ReplaceAll(v.Request, "_", "-") }
	switch v.State {
	case traffic.TaxiAwaitingPushback.String():
		if v.Request == "" {
			return gameDuty{}, false
		}
		return gameDuty{pos, asked()}, true
	case traffic.TaxiAwaitingTaxi.String(): // also traffic.ArrivalAwaitingTaxi's name
		if v.Kind == "arrival" {
			return gameDuty{pos, "taxi"}, true // vacated: it calls as it stops
		}
		if v.Request == "" {
			return gameDuty{}, false
		}
		return gameDuty{pos, asked()}, true
	case traffic.TaxiHoldingShort.String(), traffic.ArrivalHoldingShort.String():
		if v.HoldingShortOf != "" {
			return gameDuty{pos, "holding short of " + v.HoldingShortOf}, true
		}
		return gameDuty{pos, "holding short"}, true
	case traffic.TaxiLinedUp.String():
		return gameDuty{pos, "take-off, lined up"}, true
	}
	if v.AtLimit {
		return gameDuty{pos, "at the limit it was given"}, true
	}
	return gameDuty{}, false
}

// spacingShort is the distance follower b is behind leader a on final
// and whether that is short of b's spacing. Only a follower that is
// behind: one nearer the threshold than its leader is a sequence not yet
// re-ordered, not a spacing the player lost (#100 VECTOR.PRO: -25 for
// "THY1 -28.7 NM behind AFR3").
func spacingShort(a, b traffic.SequenceEntry) (float64, bool) {
	gap := b.DistanceToGoNM - a.DistanceToGoNM
	return gap, gap > 0 && gap < b.SpacingNM-0.3
}

// waitingForATC reports an aircraft stopped for a clearance (waitingFor).
func waitingForATC(v ControlView) bool {
	_, ok := waitingFor(v)
	return ok
}

// pastTime reports whether t (a departure's STD) has come by now; zero
// always has. A crew calls DepartureLead before its STD, and is only kept
// waiting from the later of the two (#1675).
func pastTime(t, now time.Time) bool {
	return t.IsZero() || !now.Before(t)
}

// runwayOccupied is the runway an aircraft is on: lining up, lined up or
// rolling for take-off; landing, rolling out or vacating.
func runwayOccupied(g *airport.Graph, v ControlView) (int, bool) {
	switch v.State {
	case traffic.TaxiLiningUp.String(), traffic.TaxiLinedUp.String(), traffic.TaxiDeparting.String(),
		traffic.ArrivalLanding.String(), traffic.ArrivalRollout.String():
	default:
		return 0, false
	}
	if !v.OnGround {
		return 0, false // airborne: above the runway, not on it
	}
	r := g.RunwayAt(v.Position, 50)
	return r, r >= 0
}

// GameFlightRequest is POST /api/game/flight (VECTOR.PRO #130): one
// flight of the game's, spawned now rather than when its interval is due,
// at the game's airport and runway and counted as the game's own (spawned,
// handled, its events, back to automatic control at game over). Kind is
// required; the rest are optional, drawn as the game draws its flights
// when not given.
type GameFlightRequest struct {
	Kind string `json:"kind"` // departure | arrival
	// Model: the simulator title ("" the drawn flight's).
	Model string `json:"model,omitempty"`
	// Tail: the call sign wanted, taken when it is one (2 to 8 letters
	// and digits) and no aircraft of ours flies it; else the drawn
	// flight's (the reply says which).
	Tail string `json:"tail,omitempty"`
	// SpawnNm (arrival): it appears this far out on final, straight in,
	// rather than at its STAR's first fix (SpawnRequest.SpawnNm); 0 on
	// its STAR, as the game's own.
	SpawnNm float64 `json:"spawnNm,omitempty"`
}

// gameFlightNow spawns req as one of the game's flights (#130): drawn as
// gameTick draws one, req's model, call sign and spawn distance over the
// draw's. Run on the connection goroutine (cc.do), g.mu not held.
func (cc *controlCenter) gameFlightNow(req GameFlightRequest) (*controlled, error) {
	g := cc.game
	g.mu.Lock()
	on, icao, runway := g.On, g.ICAO, g.Runway
	g.mu.Unlock()
	if !on {
		return nil, errGameOff
	}
	graph, err := cc.graph(icao)
	if err != nil {
		return nil, err
	}
	used := map[string]bool{}
	cc.mu.Lock()
	for _, it := range cc.items {
		used[it.Tail] = true
	}
	cc.mu.Unlock()
	now := cc.clock.Now()
	r := SpawnRequest{Kind: req.Kind, ICAO: icao, Stand: -1, Runway: runway,
		Gates: true, Tug: req.Kind == "departure", Procedure: true, Deice: "auto", game: true}
	if err := cc.gameFlight(&r, graph, now, used); err != nil && (req.Model == "" || req.Tail == "") {
		return nil, err
	}
	if req.Model != "" {
		r.Model = req.Model
	}
	if tail := strings.ToUpper(strings.TrimSpace(req.Tail)); tail != "" && validTail(tail) && cc.byTail(tail) == nil {
		r.Tail = tail
	}
	if req.SpawnNm > 0 {
		r.SpawnNm, r.Procedure = req.SpawnNm, false
	}
	it, err := cc.spawn(graph, r)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.On || g.ICAO != icao { // over while it spawned: back to automatic
		it.setManual(false)
		return it, nil
	}
	g.spawned = append(g.spawned, it)
	g.Spawned++
	it.mu.Lock()
	what := "ready for pushback at " + it.view.Stand
	if r.Kind == "arrival" {
		what = "inbound on " + it.view.Procedure
		if r.SpawnNm > 0 {
			what = fmt.Sprintf("inbound %.0f NM out on final %s", r.SpawnNm, it.view.Runway)
		}
	}
	it.mu.Unlock()
	g.event(now, GameEventSpawned, 0, tailsOf(r.Tail), "%s %s", r.Tail, what)
	return it, nil
}

var errGameOff = errors.New("no game running: POST /api/game {\"on\": true} first")

// validTail: a call sign as spawn takes one, 2 to 8 letters and digits.
func validTail(t string) bool {
	return len(t) >= 2 && len(t) <= 8 && strings.IndexFunc(t, func(c rune) bool { return (c < 'A' || c > 'Z') && (c < '0' || c > '9') }) < 0
}

// registerGame adds the game API: GET /api/game, POST /api/game
// {"on":true,"icao":"LKPR","runway":"24","intervalSec":180,"rules":{…}};
// "intervalSec": 0 scores the traffic the host makes and spawns none;
// "rules" overrides some of DefaultGameRules for the game started.
func registerGame(mux *http.ServeMux, st *state) {
	get := func(w http.ResponseWriter) *controlCenter {
		st.mu.Lock()
		cc := st.control
		st.mu.Unlock()
		if cc == nil {
			http.Error(w, "simulator not connected", http.StatusServiceUnavailable)
		}
		return cc
	}
	mux.HandleFunc("GET /api/game", func(w http.ResponseWriter, r *http.Request) {
		cc := get(w)
		if cc == nil {
			return
		}
		// ?since=<seq>: every kept event after it; else the last 40.
		since := -1
		if q := r.URL.Query().Get("since"); q != "" {
			n, err := strconv.Atoi(q)
			if err != nil {
				http.Error(w, "since: "+err.Error(), http.StatusBadRequest)
				return
			}
			since = n
		}
		now := cc.clock.Now()
		g := cc.game
		g.mu.Lock()
		defer g.mu.Unlock()
		log := g.eventsSince(since)
		if since < 0 {
			log = log[max(0, len(log)-40):]
		}
		var ended *time.Time
		dur := 0.0
		if !g.Started.IsZero() {
			end := now
			if !g.ended.IsZero() {
				end = g.ended
				ended = &g.ended
			}
			dur = end.Sub(g.Started).Seconds()
		}
		writeJSON(w, map[string]any{
			"tally": g.tallied(), "eventLog": log, "lastSeq": g.seq, "endedAt": ended, "durationSec": dur,
			"on": g.On, "icao": g.ICAO, "runway": g.Runway, "intervalSec": g.Interval, "score": g.Score,
			"handled": g.Handled, "spawned": g.Spawned, "started": g.Started, "nextInSec": g.NextIn,
			"events":           append([]string(nil), g.Events[max(0, len(g.Events)-40):]...),
			"waits":            append([]GameWait{}, g.waits...),
			"rules":            g.Rules,
			"emergencyMeanMin": g.EmergencyMeanMin,
		})
	})
	// POST /api/game/flight: one of the game's flights now (#130).
	mux.HandleFunc("POST /api/game/flight", func(w http.ResponseWriter, r *http.Request) {
		cc := get(w)
		if cc == nil {
			return
		}
		var req GameFlightRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch {
		case req.Kind != "arrival" && req.Kind != "departure":
			http.Error(w, fmt.Sprintf("kind %q: arrival or departure", req.Kind), http.StatusBadRequest)
			return
		case req.SpawnNm < 0 || req.SpawnNm > 0 && req.Kind != "arrival":
			http.Error(w, fmt.Sprintf("spawnNm %v: an arrival's distance out on final", req.SpawnNm), http.StatusBadRequest)
			return
		}
		var it *controlled
		if err := cc.do(func() (e error) { it, e = cc.gameFlightNow(req); return e }); err != nil {
			code := http.StatusUnprocessableEntity
			if errors.Is(err, errGameOff) {
				code = http.StatusConflict
			}
			http.Error(w, err.Error(), code)
			return
		}
		it.mu.Lock()
		defer it.mu.Unlock()
		writeJSON(w, it.view)
	})
	mux.HandleFunc("POST /api/game", func(w http.ResponseWriter, r *http.Request) {
		cc := get(w)
		if cc == nil {
			return
		}
		var req struct {
			On     bool   `json:"on"`
			ICAO   string `json:"icao"`
			Runway string `json:"runway"`
			// IntervalSec omitted: gameDefaultInterval; 0: scored, never spawns
			// (the host drives the traffic, #1152).
			Interval *float64 `json:"intervalSec"`
			// Rules: overrides of DefaultGameRules for the game started
			// (#124); those not given keep their default.
			Rules *gameRulesOverride `json:"rules"`
			// EmergencyMeanMin: the game's arrivals declare emergencies,
			// one every this many traffic minutes on average (#125);
			// omitted or 0, none.
			EmergencyMeanMin *float64 `json:"emergencyMeanMin"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rules, err := req.Rules.over(DefaultGameRules())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if m := req.EmergencyMeanMin; m != nil && *m < 0 {
			http.Error(w, fmt.Sprintf("emergencyMeanMin %v below 0", *m), http.StatusBadRequest)
			return
		}
		g := cc.game
		g.mu.Lock()
		defer g.mu.Unlock()
		if (req.Rules != nil || req.EmergencyMeanMin != nil) && req.On && g.On {
			http.Error(w, "game running: its rules and emergencies are set as it starts", http.StatusConflict)
			return
		}
		if req.On && !g.On {
			g.Rules = rules
			g.ICAO, g.Runway = strings.ToUpper(req.ICAO), req.Runway
			if g.Runway == "" {
				g.Runway = "active"
			}
			g.Interval = gameDefaultInterval.Seconds()
			if req.Interval != nil {
				g.Interval = max(0, *req.Interval)
			}
			g.Score, g.Handled, g.Spawned, g.Events = 0, 0, 0, nil
			g.done, g.waitFrom, g.waitPaid, g.conflicts = map[int]bool{}, map[int]time.Time{}, map[int]time.Time{}, map[string]time.Time{}
			g.waitFor, g.waits = map[int]gameDuty{}, nil
			g.Started, g.next, g.held = cc.clock.Now(), cc.clock.Now(), nil
			g.EmergencyMeanMin = 0
			if m := req.EmergencyMeanMin; m != nil {
				g.EmergencyMeanMin = *m
			}
			g.emergencyAt = firstEmergency(g.Started, g.EmergencyMeanMin, traffic.RandomFloat64())
			g.On, g.tally, g.eventLog, g.ended = true, nil, nil, time.Time{}
			g.event(g.Started, GameEventStarted, 0, nil, "game started at %s, runway %s, traffic every ~%s", g.ICAO, g.Runway, time.Duration(g.Interval*float64(time.Second)))
		} else if !req.On && g.On {
			g.On, g.waits, g.ended = false, nil, cc.clock.Now()
			g.event(g.ended, GameEventOver, 0, nil, "game over: %d points, %d flights handled in %s", g.Score, g.Handled, g.ended.Sub(g.Started).Round(time.Second))
			// Its flights go on under automatic control: none left waiting
			// for a clearance nobody gives (live: RYR232 at B15 for 1 h 26 min).
			for _, it := range g.spawned {
				if !it.finished.Load() {
					it.setManual(false)
				}
			}
			g.spawned = nil
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
