package world

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Violations (docs/traffic-violations.md): our AI traffic makes errors for
// a controller to catch — a runway incursion at a holding point, a level
// bust, a wrong turn on the taxi route, a VFR flight in the control zone
// without a clearance, a wrong or missed readback — each seen by the
// controller (the AI's ATC, or a player on a staffed station), corrected
// in the words of UK CAA CAP 413 and complied with, never forcing a
// collision; and the user aircraft's own violations are reported as events
// for an app to score. Opt-in: with none set (nil, or mode off) the
// traffic is exactly as without them. The rules and words are traffic's
// (violations.go, incursion.go, radio_slips.go).

// ViolationOps is the violations a host or game sets (SetViolationOps,
// PUT /api/violation-ops). Every item set overrides the mode on its own.
type ViolationOps struct {
	Mode traffic.ViolationMode `json:"mode"`
	// Level: the shares of mode random: fun, standard ("" too) or
	// simulation.
	Level traffic.WxLevel `json:"level,omitempty"`
	// Seed: the same seed, the same errors.
	Seed uint64 `json:"seed,omitempty"`
	// Errors: by kind (traffic.AIErrorKinds), the host's setting of each
	// AI error; a kind not set as the mode has it.
	Errors map[traffic.ViolationKind]AIErrorSetting `json:"errors,omitempty"`
	// Player: the user aircraft's checks; nil all on, with the defaults.
	Player *PlayerChecks `json:"player,omitempty"`
}

// AIErrorSetting is one AI error's setting.
type AIErrorSetting struct {
	// Off: none of it, whatever the mode.
	Off bool `json:"off,omitempty"`
	// Share of the chances (traffic.AIErrorShare): nil, the level's in mode
	// random, none in scripted.
	Share *float64 `json:"share,omitempty"`
	// Flights: call signs that make it at their first chance.
	Flights []string `json:"flights,omitempty"`
	// Meters: an incursion's distance past the line (0:
	// traffic.IncursionMeters). Feet: a level bust's overshoot (0:
	// traffic.LevelBustOvershootFt).
	Meters float64 `json:"meters,omitempty"`
	Feet   float64 `json:"feet,omitempty"`
	// SelfCorrectSec: on a station a player works, the crew finds its own
	// error this long after (0: traffic.SelfCorrectSec; below 0 never).
	SelfCorrectSec float64 `json:"selfCorrectSec,omitempty"`
}

// PlayerChecks are the user aircraft's checks and their thresholds (0:
// the defaults in traffic/violations.go).
type PlayerChecks struct {
	// Off: kinds not checked (traffic.PlayerViolationKinds).
	Off []traffic.ViolationKind `json:"off,omitempty"`
	// Classes: the airspace classes it needs a clearance in (nil:
	// traffic.ControlledClasses).
	Classes []traffic.AirspaceClass `json:"classes,omitempty"`
	// LevelBustFt off its cleared level for LevelBustSec.
	LevelBustFt  float64 `json:"levelBustFt,omitempty"`
	LevelBustSec float64 `json:"levelBustSec,omitempty"`
	// SpeedLimitKts below SpeedBelowFt, more than SpeedMarginKts over it
	// for SpeedSec.
	SpeedLimitKts  float64 `json:"speedLimitKts,omitempty"`
	SpeedBelowFt   float64 `json:"speedBelowFt,omitempty"`
	SpeedMarginKts float64 `json:"speedMarginKts,omitempty"`
	SpeedSec       float64 `json:"speedSec,omitempty"`
	// PastLineM: past a holding point's line by more than this (0:
	// traffic.IncursionPastLineM).
	PastLineM float64 `json:"pastLineM,omitempty"`
	// TaxiDeviationSec on a taxiway not on its route.
	TaxiDeviationSec float64 `json:"taxiDeviationSec,omitempty"`
}

// PlayerATC is what the host's ATC (or a network's) has cleared the user
// aircraft to, for its checks (SetPlayerATC, PUT /api/violations/player).
// Its runway clearances are ClearPlayer's.
type PlayerATC struct {
	// Rules: "IFR" or "VFR" ("" VFR): the speed limit's exemption of IFR
	// in class C.
	Rules string `json:"rules,omitempty"`
	// AirspaceCleared: cleared into the controlled airspace it is in or
	// enters (a zone transit, an IFR clearance).
	AirspaceCleared bool `json:"airspaceCleared,omitempty"`
	// ClearedAltFt (feet, QNH) or ClearedFL (a flight level, wins): the
	// level last cleared; both 0: none.
	ClearedAltFt float64 `json:"clearedAltFt,omitempty"`
	ClearedFL    int     `json:"clearedFL,omitempty"`
	// SpeedExempt: allowed more than the speed limit (CAP 493 S1 Ch2 §3A.5
	// (3)–(8): authorised, a display, a state aircraft).
	SpeedExempt bool `json:"speedExempt,omitempty"`
	// IASKts: its indicated airspeed, as the simulator gives it (0: worked
	// out from its ground speed, an estimate); kept 10 s.
	IASKts float64 `json:"iasKts,omitempty"`
	// TaxiICAO and TaxiRoute: the airport and the taxiways it is cleared
	// along ("A", "F"); none: no taxi check.
	TaxiICAO  string   `json:"taxiIcao,omitempty"`
	TaxiRoute []string `json:"taxiRoute,omitempty"`
}

// ViolationEvent is one violation: an AI error or the user aircraft's.
type ViolationEvent struct {
	ID       int                   `json:"id"`
	Kind     traffic.ViolationKind `json:"kind"`
	Callsign string                `json:"callsign"`
	// Player: the user aircraft's; else one of ours.
	Player   bool           `json:"player,omitempty"`
	At       time.Time      `json:"at"`
	ICAO     string         `json:"icao,omitempty"`
	Position airport.LatLon `json:"position"`
	AltFt    float64        `json:"altFt,omitempty"`
	Severity string         `json:"severity"`
	// Rule: the rule broken and its source.
	Rule   string `json:"rule"`
	Detail string `json:"detail,omitempty"`
	// Value and Limit: the number broken and its limit (feet, knots,
	// metres), where there is one.
	Value float64 `json:"value,omitempty"`
	Limit float64 `json:"limit,omitempty"`
	// Controller: for an AI error, who catches it: "ai" (the World's ATC)
	// or "player" (a staffed station, theirs to catch).
	Controller string `json:"controller,omitempty"`
	// Corrected: the controller (or, on a player's station, the crew
	// itself) put it right, at CorrectedAt; Said what was said.
	Corrected   bool       `json:"corrected,omitempty"`
	CorrectedAt *time.Time `json:"correctedAt,omitempty"`
	Said        string     `json:"said,omitempty"`
}

// violationsKept: the most events kept.
const violationsKept = 500

// normalized is o checked and tidied, nil when it does nothing.
func (o *ViolationOps) normalized() (*ViolationOps, error) {
	if o == nil {
		return nil, nil
	}
	c := *o
	var err error
	if c.Mode, err = traffic.ParseViolationMode(string(c.Mode)); err != nil {
		return nil, err
	}
	if !c.Mode.Active() {
		return nil, nil
	}
	if c.Level, err = traffic.ParseWxLevel(string(c.Level)); err != nil {
		return nil, err
	}
	errs := map[traffic.ViolationKind]AIErrorSetting{}
	for k, s := range c.Errors {
		kk, err := traffic.ParseViolationKind(string(k))
		if err != nil || !slices.Contains(traffic.AIErrorKinds, kk) {
			return nil, fmt.Errorf("violation ops: %q is no AI error (%v)", k, traffic.AIErrorKinds)
		}
		if p := s.Share; p != nil && (*p < 0 || *p > 1 || math.IsNaN(*p)) {
			return nil, fmt.Errorf("violation ops: %s share %v: 0 to 1", k, *p)
		}
		if s.Meters < 0 || s.Feet < 0 {
			return nil, fmt.Errorf("violation ops: %s: a size below 0", k)
		}
		fl := []string{}
		for _, cs := range s.Flights {
			if cs = strings.ToUpper(strings.TrimSpace(cs)); cs != "" {
				fl = append(fl, cs)
			}
		}
		s.Flights = fl
		errs[kk] = s
	}
	c.Errors = errs
	if c.Player != nil {
		p := *c.Player
		for _, k := range p.Off {
			if !slices.Contains(traffic.PlayerViolationKinds, k) {
				return nil, fmt.Errorf("violation ops: player check %q not known (%v)", k, traffic.PlayerViolationKinds)
			}
		}
		for _, v := range []float64{p.LevelBustFt, p.LevelBustSec, p.SpeedLimitKts, p.SpeedBelowFt, p.SpeedMarginKts, p.SpeedSec, p.PastLineM, p.TaxiDeviationSec} {
			if v < 0 || math.IsNaN(v) {
				return nil, fmt.Errorf("violation ops: player threshold %v below 0", v)
			}
		}
		for i, cl := range p.Classes {
			p.Classes[i] = traffic.AirspaceClass(strings.ToUpper(string(cl)))
		}
		c.Player = &p
	}
	return &c, nil
}

// errorOf is the setting of AI error k.
func (c *ViolationOps) errorOf(k traffic.ViolationKind) AIErrorSetting {
	return c.Errors[k]
}

// share is AI error k's share in force: off none; the host's; the level's
// in mode random; none in scripted.
func (c *ViolationOps) share(k traffic.ViolationKind) float64 {
	s := c.errorOf(k)
	switch {
	case s.Off:
		return 0
	case s.Share != nil:
		return *s.Share
	case c.Mode == traffic.ViolationsRandom:
		return traffic.AIErrorShare(k, c.Level)
	}
	return 0
}

// named reports whether call sign cs is one of AI error k's flights.
func (c *ViolationOps) named(k traffic.ViolationKind, cs string) bool {
	s := c.errorOf(k)
	return !s.Off && slices.Contains(s.Flights, strings.ToUpper(cs))
}

// selfCorrect is how long after an error on a player's station its crew
// finds it; false never.
func (c *ViolationOps) selfCorrect(k traffic.ViolationKind) (time.Duration, bool) {
	s := c.errorOf(k).SelfCorrectSec
	switch {
	case s < 0:
		return 0, false
	case s == 0:
		s = traffic.SelfCorrectSec
	}
	return time.Duration(s * float64(time.Second)), true
}

// checks is the player's checks in force (the defaults filled in).
func (c *ViolationOps) checks() PlayerChecks {
	var p PlayerChecks
	if c.Player != nil {
		p = *c.Player
	}
	def := func(v *float64, d float64) {
		if *v == 0 {
			*v = d
		}
	}
	def(&p.LevelBustFt, traffic.LevelBustFt)
	def(&p.LevelBustSec, traffic.LevelBustSec)
	def(&p.SpeedLimitKts, traffic.SpeedLimitKts)
	def(&p.SpeedBelowFt, traffic.SpeedLimitBelowFt)
	def(&p.SpeedMarginKts, traffic.SpeedMarginKts)
	def(&p.SpeedSec, traffic.SpeedSec)
	def(&p.PastLineM, traffic.IncursionPastLineM)
	def(&p.TaxiDeviationSec, traffic.TaxiDeviationSec)
	if p.Classes == nil {
		p.Classes = traffic.ControlledClasses
	}
	return p
}

// on reports whether the player check k is on.
func (p PlayerChecks) on(k traffic.ViolationKind) bool { return !slices.Contains(p.Off, k) }

// violationOps is the violations of a World.
type violationOps struct {
	mu     sync.Mutex
	cfg    *ViolationOps // never changed once set: replaced whole
	events []ViolationEvent
	nextID int
	// chances: by kind and call sign, the chances to make it it has had;
	// made: the errors made (one of each kind a flight).
	chances map[traffic.ViolationKind]map[string]int
	made    map[traffic.ViolationKind]map[string]bool
	// due: drawn to make it, not made yet (no chance it could take).
	due map[traffic.ViolationKind]map[string]bool
	// The errors under way, by call sign.
	incursions map[string]*aiError
	busts      map[string]*bustError
	wrongTurns map[string]*wrongTurn
	infringers map[string]*infringer
	// ours: our aircraft by call sign, as the last tick saw them (for the
	// radio's slips, which take no other lock).
	ours map[string]*controlled
	// slips: the radio's slips not yet made events.
	slips []slipNote
	// player: the host's clearances of the user aircraft and the checks'
	// state.
	player    PlayerATC
	playerAt  time.Time
	playerNew bool
	ps        playerCheckState
}

// aiError is an AI error made: its event and whether it was seen.
type aiError struct {
	event int
	since time.Time
	seen  time.Time
	// stopped: an incursion's crew told to hold position (its clearance
	// waits until then).
	stopped bool
}

// bustError is a level bust under way: the level cleared (ft, as said)
// and the controller's.
type bustError struct {
	aiError
	ft     float64
	said   string
	player bool
	peak   float64
}

// wrongTurn is a wrong turn under way: the route it should have taxied.
type wrongTurn struct {
	aiError
	route []airport.LatLon
}

// infringer is a VFR arrival silent in the zone: its call, made late.
type infringer struct {
	aiError
	call   func()
	inZone time.Time
	called bool
}

// slipNote is a readback slip the radio made.
type slipNote struct {
	kind      traffic.ViolationKind
	t, said   traffic.Transmission
	corrected bool
}

func (k *core) violations() *violationOps {
	k.violOnce.Do(func() { k.violX = &violationOps{} })
	return k.violX
}

// config is the violations in force, nil none.
func (x *violationOps) config() *ViolationOps {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.cfg
}

// SetViolationOps sets the violations (ViolationOps); nil or mode off:
// none, the traffic as without them. An error for a mode, level, kind,
// share or threshold not known: nothing changes then.
func (w *World) SetViolationOps(o *ViolationOps) error {
	c, err := o.normalized()
	if err != nil {
		return err
	}
	x := w.st.core.violations()
	x.mu.Lock()
	x.cfg = c
	x.chances, x.made, x.due = map[traffic.ViolationKind]map[string]int{}, map[traffic.ViolationKind]map[string]bool{}, map[traffic.ViolationKind]map[string]bool{}
	x.incursions, x.busts, x.wrongTurns = map[string]*aiError{}, map[string]*bustError{}, map[string]*wrongTurn{}
	var held []func()
	for _, f := range x.infringers {
		if !f.called && f.call != nil {
			f.called = true
			held = append(held, f.call)
		}
	}
	x.infringers = map[string]*infringer{}
	x.ps = playerCheckState{}
	if c == nil {
		x.events, x.slips = nil, nil
	}
	x.mu.Unlock()
	// Calls held back for an infringement go out now.
	for _, f := range held {
		f()
	}
	if c == nil {
		w.st.core.log.printf("violation ops: off")
	} else {
		w.st.core.log.printf("violation ops: %s, level %s", c.Mode, c.Level)
	}
	w.st.mu.Lock()
	cc := w.st.control
	w.st.mu.Unlock()
	if cc != nil {
		cc.violationsRadio()
	}
	return nil
}

// ViolationOps is the violations set, nil none.
func (w *World) ViolationOps() *ViolationOps {
	c := w.st.core.violations().config()
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// SetPlayerATC tells the World what the host's ATC has cleared the user
// aircraft to (PlayerATC), for its checks; the zero value: nothing.
func (w *World) SetPlayerATC(p PlayerATC) {
	p.TaxiICAO = strings.ToUpper(strings.TrimSpace(p.TaxiICAO))
	route := []string{}
	for _, tw := range p.TaxiRoute {
		if tw = strings.ToUpper(strings.TrimSpace(tw)); tw != "" {
			route = append(route, tw)
		}
	}
	p.TaxiRoute = route
	x := w.st.core.violations()
	x.mu.Lock()
	// playerAt is stamped by the next tick, on the World's clock.
	x.player, x.playerAt = p, time.Time{}
	x.playerNew = true
	x.mu.Unlock()
}

// Violations are the violations since id (0: all kept), oldest first.
func (w *World) Violations(since int) []ViolationEvent {
	x := w.st.core.violations()
	x.mu.Lock()
	defer x.mu.Unlock()
	out := []ViolationEvent{}
	for _, e := range x.events {
		if e.ID > since {
			out = append(out, e)
		}
	}
	return out
}

// ViolationOpsView is GET /api/violation-ops: the settings, the shares in
// force, the player's clearances and the events.
type ViolationOpsView struct {
	ViolationOps
	SharesInUse map[traffic.ViolationKind]float64 `json:"sharesInUse"`
	Checks      *PlayerChecks                     `json:"checksInUse,omitempty"`
	PlayerATC   PlayerATC                         `json:"playerAtc"`
	Events      []ViolationEvent                  `json:"events"`
}

// ViolationOpsNow is the view of GET /api/violation-ops.
func (w *World) ViolationOpsNow() ViolationOpsView {
	x := w.st.core.violations()
	x.mu.Lock()
	c, p := x.cfg, x.player
	events := slices.Clone(x.events)
	x.mu.Unlock()
	v := ViolationOpsView{SharesInUse: map[traffic.ViolationKind]float64{}, PlayerATC: p, Events: events}
	if v.Events == nil {
		v.Events = []ViolationEvent{}
	}
	if c == nil {
		v.Mode = traffic.ViolationsOff
		return v
	}
	v.ViolationOps = *c
	for _, k := range traffic.AIErrorKinds {
		v.SharesInUse[k] = c.share(k)
	}
	ch := c.checks()
	v.Checks = &ch
	return v
}

func registerViolationOps(mux *http.ServeMux, w *World) {
	// The violations (violationops.go): GET the settings and the events,
	// PUT new ones ({"mode": "off"} or null: none); the user aircraft's
	// clearances for its checks; the events since an id.
	mux.HandleFunc("GET /api/violation-ops", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, w.ViolationOpsNow())
	})
	mux.HandleFunc("PUT /api/violation-ops", func(rw http.ResponseWriter, r *http.Request) {
		var o *ViolationOps
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.SetViolationOps(o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.ViolationOpsNow())
	})
	mux.HandleFunc("PUT /api/violations/player", func(rw http.ResponseWriter, r *http.Request) {
		var p PlayerATC
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		w.SetPlayerATC(p)
		writeJSON(rw, w.ViolationOpsNow().PlayerATC)
	})
	mux.HandleFunc("GET /api/violations", func(rw http.ResponseWriter, r *http.Request) {
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		writeJSON(rw, w.Violations(since))
	})
}

// record keeps event e, its id given; the id.
func (x *violationOps) record(e ViolationEvent) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.recordLocked(e)
}

func (x *violationOps) recordLocked(e ViolationEvent) int {
	x.nextID++
	e.ID = x.nextID
	x.events = append(x.events, e)
	if len(x.events) > violationsKept {
		x.events = x.events[len(x.events)-violationsKept:]
	}
	return e.ID
}

// corrected marks event id corrected at at, said said.
func (x *violationOps) corrected(id int, at time.Time, said string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for i := len(x.events) - 1; i >= 0; i-- {
		if e := &x.events[i]; e.ID == id {
			t := at
			e.Corrected, e.CorrectedAt = true, &t
			if said != "" {
				e.Said = said
			}
			return
		}
	}
}

// chance reports whether call sign cs makes AI error k at this chance: a
// host's flight at its first, else at the share, seeded; one of each kind
// a flight. false without violations.
func (x *violationOps) chance(k traffic.ViolationKind, cs string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	c := x.cfg
	if c == nil || x.made[k][cs] {
		return false
	}
	if x.chances[k] == nil {
		x.chances[k] = map[string]int{}
	}
	n := x.chances[k][cs]
	x.chances[k][cs] = n + 1
	if c.named(k, cs) || x.due[k][cs] {
		return true // a host's flight, or drawn: at its first chance it can take
	}
	// One draw a flight: a chance looked at again (every second at its
	// holding point) is the same chance.
	if n > 0 || !traffic.ViolationRoll(c.Seed, k, cs, 0, c.share(k)) {
		return false
	}
	if x.due[k] == nil {
		x.due[k] = map[string]bool{}
	}
	x.due[k][cs] = true
	return true
}

// madeBy notes AI error k made by cs.
func (x *violationOps) madeBy(k traffic.ViolationKind, cs string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.made[k] == nil {
		x.made[k] = map[string]bool{}
	}
	x.made[k][cs] = true
}
