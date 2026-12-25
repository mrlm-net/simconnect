package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Aerodrome lighting as controller state (#1765, VECTOR.PRO #138): the
// runway and approach lights of each runway end, the stop bar of each
// runway (and intermediate) holding point and, where the airport data has
// them, taxiway centre line lights, each switched by the position that owns
// it, the AI switching those of every position the player does not work.
//
// Ownership: the aerodrome control tower operates the aerodrome lighting;
// stop bars are switched by ATC (Annex 14, Volume I, 5.3.20). Runway
// lighting and the stop bars of runway holding points are the tower's, the
// taxiway lights and the stop bars of intermediate holding points (a
// holding point near no runway) ground's; delivery and approach only read
// them. Which PANS-ATM (Doc 4444) paragraph gives the tower the panel is
// not confirmed here: nothing below quotes it.
//
// The AI's rule, for a position no player works (and for one a player
// works until they switch something): runway lighting on at night (the sun
// below civil twilight at the field, traffic.Daylight) or in low visibility
// on that end (controlCenter.lowVisibility, the predicate the router holds
// departures at the ILS holds by), each system at its top step where the
// data gives steps; a stop bar lit where it is in service for the
// visibility procedure (the CAT II/III hold under LVP, else the runway
// holding position, §31 VECTOR.PRO) and no clearance takes an aircraft
// past it; taxiway centre line lights on at night or in low visibility.
// So the lights are on whenever a pilot depends on them, and nothing
// changes for traffic until a player switches something.
//
// A player's switch stands while they work the owning position; given
// back to the AI, the position's lighting is the rule again.

// Lighting systems of a runway end (LightingSwitch.System).
const (
	LightEdge          = "edge"
	LightCentreline    = "centreline"
	LightTouchdownZone = "touchdownZone"
	LightApproach      = "approach"
	LightPAPI          = "papi" // a PAPI or a VASI
)

// lightSystems are the systems in the order served.
var lightSystems = []string{LightEdge, LightCentreline, LightTouchdownZone, LightApproach, LightPAPI}

// systemsOf is the systems an end has as its data gives them, with their
// step counts; all of them on/off only when the data says nothing (fitted
// false).
func systemsOf(e airport.RunwayEnd) (steps map[string]int, fitted bool) {
	steps = map[string]int{}
	if e.Lights == nil {
		for _, s := range lightSystems {
			steps[s] = 0
		}
		return steps, false
	}
	for s, ls := range map[string]*airport.LightSystem{
		LightEdge: e.Lights.Edge, LightCentreline: e.Lights.Centreline, LightTouchdownZone: e.Lights.TouchdownZone,
		LightApproach: e.Lights.Approach, LightPAPI: e.Lights.PAPI,
	} {
		if ls != nil {
			steps[s] = max(ls.Steps, 0)
		}
	}
	return steps, true
}

// LightingView is GET /api/lighting: an airport's lighting as it is now.
type LightingView struct {
	ICAO string `json:"icao"`
	// Night: the sun below civil twilight at the field on the traffic
	// clock; LVP: low visibility procedures on any runway end.
	Night bool `json:"night"`
	LVP   bool `json:"lvp"`
	// Runways: each runway end's systems. StopBars: every holding point's
	// bar. Taxiways: the taxi paths with centre line lights in the data
	// (none when the data does not say).
	Runways  []RunwayEndLights `json:"runways"`
	StopBars []StopBarLight    `json:"stopBars"`
	Taxiways []TaxiwayLight    `json:"taxiways"`
}

// RunwayEndLights is one runway end's lighting.
type RunwayEndLights struct {
	End    string `json:"end"`    // "24"
	Runway string `json:"runway"` // "06/24"
	// Owner is the position that switches it ("tower"); AI: no player works
	// it, the AI's rule sets it.
	Owner string `json:"owner"`
	AI    bool   `json:"ai"`
	// Needed: night, or low visibility on this end: the rule has it on, an
	// arrival does not land on it with its edge lights off, nor (at night) a
	// departure take off.
	Needed bool `json:"needed"`
	// Fitted: the airport data lists the end's systems; false, it says
	// nothing and every system is listed, on/off only.
	Fitted  bool         `json:"fitted"`
	Systems []LightState `json:"systems"`
}

// LightState is one lighting system's state.
type LightState struct {
	System string `json:"system"`
	On     bool   `json:"on"`
	// Step is its intensity step when on (1..Steps), Steps how many its
	// control has in the data; both absent: on/off only.
	Step  int `json:"step,omitempty"`
	Steps int `json:"steps,omitempty"`
	// Set: as a player switched it; otherwise as the rule has it.
	Set bool `json:"set,omitempty"`
}

// StopBarLight is a holding point's stop bar: the bar as GET /api/holds
// has it (released by a clearance taking an aircraft past), whether it is
// in service for the visibility procedure, and lit.
type StopBarLight struct {
	HoldBar
	Owner string `json:"owner"`
	AI    bool   `json:"ai"`
	// Series: the lowest node of the holds standing one behind the other on
	// its entrance (its own node alone). InService: the hold the visibility
	// procedure uses on that entrance.
	Series    airport.NodeID `json:"series"`
	InService bool           `json:"inService"`
	// Lit: burning. By the rule, in service and not released; as a player
	// set it (Set), on or off whatever the clearances. A crew cleared past
	// a bar a player keeps lit stops at it and calls.
	Lit bool `json:"lit"`
	Set bool `json:"set,omitempty"`
}

// TaxiwayLight is one taxi path's centre line lights.
type TaxiwayLight struct {
	Path  int            `json:"path"`
	Name  string         `json:"name,omitempty"`
	From  airport.LatLon `json:"from"`
	To    airport.LatLon `json:"to"`
	Owner string         `json:"owner"`
	AI    bool           `json:"ai"`
	On    bool           `json:"on"`
	Set   bool           `json:"set,omitempty"`
}

// LightingSwitch is POST /api/lighting: one switch. Runway with System
// ("24", "edge"), or StopBar (a node), or Taxiway (a taxi path index); On
// with Step (1..steps, only for a system the data gives steps; 0 its top
// step), or Auto, back to the rule.
type LightingSwitch struct {
	Runway  string `json:"runway,omitempty"`
	System  string `json:"system,omitempty"`
	StopBar *int   `json:"stopBar,omitempty"`
	Taxiway *int   `json:"taxiway,omitempty"`
	On      *bool  `json:"on,omitempty"`
	Step    int    `json:"step,omitempty"`
	Auto    bool   `json:"auto,omitempty"`
}

// lightSet is a player's switch.
type lightSet struct {
	on   bool
	step int
}

// fieldLights are the player's switches at one airport.
type fieldLights struct {
	runway map[string]lightSet // by end + " " + system
	bars   map[airport.NodeID]bool
	taxi   map[int]bool
}

func (f *fieldLights) empty() bool {
	return f == nil || len(f.runway) == 0 && len(f.bars) == 0 && len(f.taxi) == 0
}

// lightingStore keeps the players' switches, by airport (zero value
// ready). It outlives a connection, as the staffed stations do.
type lightingStore struct {
	mu     sync.Mutex
	fields map[string]*fieldLights
}

// field is icao's switches, made when make; nil none. s.mu held.
func (s *lightingStore) field(icao string, make bool) *fieldLights {
	f := s.fields[icao]
	if f == nil && make {
		if s.fields == nil {
			s.fields = map[string]*fieldLights{}
		}
		f = &fieldLights{runway: map[string]lightSet{}, bars: map[airport.NodeID]bool{}, taxi: map[int]bool{}}
		s.fields[icao] = f
	}
	return f
}

// any reports whether a player has switched anything anywhere.
func (s *lightingStore) any() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.fields {
		if !f.empty() {
			return true
		}
	}
	return false
}

// has reports whether a player has switched anything at icao.
func (s *lightingStore) has(icao string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.field(icao, false).empty()
}

// barSet is a player's switch of the bar at node of icao.
func (s *lightingStore) barSet(icao string, node airport.NodeID) (on, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.field(icao, false); f != nil {
		on, ok = f.bars[node]
	}
	return on, ok
}

// runwaySet is a player's switch of system of runway end end at icao.
func (s *lightingStore) runwaySet(icao, end, system string) (lightSet, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.field(icao, false); f != nil {
		v, ok := f.runway[end+" "+system]
		return v, ok
	}
	return lightSet{}, false
}

// forget drops icao's switches of owner's lighting: given back to the AI.
func (s *lightingStore) forget(icao string, owner traffic.Position, barOwner func(airport.NodeID) traffic.Position) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.field(icao, false)
	if f.empty() {
		return
	}
	if owner == traffic.PosTower {
		clear(f.runway)
	}
	if owner == traffic.PosGround {
		clear(f.taxi)
	}
	for n := range f.bars {
		if barOwner(n) == owner {
			delete(f.bars, n)
		}
	}
}

// barOwner is the position that switches the bar of holding point n: the
// tower for a runway holding point, ground for an intermediate one.
func barOwner(g *airport.Graph, n airport.NodeID) traffic.Position {
	if n >= 0 && int(n) < len(g.Nodes) && g.Nodes[n].HoldShort != nil {
		return traffic.PosTower
	}
	return traffic.PosGround
}

// lightingWorked is the station a player works for owner at icao, ok
// false when the AI works it: the whole position staffed, or one of its
// stations by name.
func (cc *controlCenter) lightingWorked(icao string, owner traffic.Position) (StaffedStation, bool) {
	if cc.core == nil {
		return StaffedStation{}, false
	}
	list := cc.core.staff.list()
	if !slices.ContainsFunc(list, func(s StaffedStation) bool { return s.ICAO == icao }) {
		return StaffedStation{}, false
	}
	name, _ := cc.stationOf(icao, owner)
	if s, ok := cc.core.staffedAt(icao, owner, name); ok {
		return s, true
	}
	for _, st := range cc.stations(icao) {
		if st.Position != owner {
			continue
		}
		if s, ok := cc.core.staffedAt(icao, owner, st.Name); ok {
			return s, true
		}
	}
	return StaffedStation{}, false
}

// lightNight reports night at g's field on the traffic clock: the sun
// below civil twilight (traffic.Daylight). No clock: day.
func (cc *controlCenter) lightNight(g *airport.Graph) bool {
	now := cc.lightTime
	if now == nil && cc.clock != nil {
		now = cc.clock.Now
	}
	if now == nil {
		return false
	}
	return !traffic.Daylight(airport.LatLon{Lat: g.Layout.Latitude, Lon: g.Layout.Longitude}, now())
}

// lightsNeeded reports whether runway end end of g needs its lights now:
// night, or low visibility on it.
func (cc *controlCenter) lightsNeeded(g *airport.Graph, end string, night bool) bool {
	return night || cc.lowVisibility(g, end)
}

// lighting is g's airport's lighting now. Switches of a position no player
// works are forgotten first.
func (cc *controlCenter) lighting(g *airport.Graph) LightingView {
	icao := g.Layout.ICAO
	st := &cc.core.lights
	_, towerOK := cc.lightingWorked(icao, traffic.PosTower)
	_, groundOK := cc.lightingWorked(icao, traffic.PosGround)
	owners := func(n airport.NodeID) traffic.Position { return barOwner(g, n) }
	if !towerOK {
		st.forget(icao, traffic.PosTower, owners)
	}
	if !groundOK {
		st.forget(icao, traffic.PosGround, owners)
	}
	worked := func(p traffic.Position) bool {
		return p == traffic.PosTower && towerOK || p == traffic.PosGround && groundOK
	}
	night := cc.lightNight(g)
	// The ends landed on (PAPI by day too, below).
	landing := map[string]bool{}
	for _, e := range cc.runwaysInUse(g, true) {
		landing[e.Name] = true
	}
	out := LightingView{ICAO: icao, Night: night, Runways: []RunwayEndLights{}, StopBars: []StopBarLight{}, Taxiways: []TaxiwayLight{}}
	for _, r := range g.Layout.Runways {
		for _, e := range []airport.RunwayEnd{r.Primary, r.Secondary} {
			lvp := cc.lowVisibility(g, e.Name)
			out.LVP = out.LVP || lvp
			need := night || lvp
			steps, fitted := systemsOf(e)
			re := RunwayEndLights{End: e.Name, Runway: r.Name(), Owner: string(traffic.PosTower), AI: !towerOK, Needed: need, Fitted: fitted, Systems: []LightState{}}
			for _, s := range lightSystems {
				n, ok := steps[s]
				if !ok {
					continue
				}
				on := need
				// A PAPI or VASI serves day and night (EASA CS-ADR-DSN Issue 2,
				// CS ADR-DSN.M.645(c)(1): "The system should be suitable for
				// both day and night operations"): on for an end landed on by
				// day too (VECTOR.PRO #149: dark from the tower in daylight).
				if s == LightPAPI && landing[e.Name] {
					on = true
				}
				ls := LightState{System: s, On: on, Steps: n}
				if on && n > 0 {
					ls.Step = n // the top step, by day and by night as before
				}
				if v, ok := st.runwaySet(icao, e.Name, s); ok && towerOK {
					ls.On, ls.Step, ls.Set = v.on, 0, true
					if v.on && n > 0 {
						ls.Step = v.step
					}
				}
				re.Systems = append(re.Systems, ls)
			}
			out.Runways = append(out.Runways, re)
		}
	}
	lvpOf := func(rwy int) bool {
		if rwy < 0 || rwy >= len(g.Layout.Runways) {
			return false
		}
		return cc.lowVisibility(g, g.Layout.Runways[rwy].Primary.Name)
	}
	series, inService := stopBarSeries(g, lvpOf)
	for _, b := range cc.holdBars(g) {
		owner := barOwner(g, b.Node)
		sb := StopBarLight{HoldBar: b, Owner: string(owner), AI: !worked(owner), Series: series[b.Node], InService: inService[b.Node]}
		sb.Lit = sb.InService && !b.Released
		if on, ok := st.barSet(icao, b.Node); ok && worked(owner) {
			sb.Lit, sb.Set = on, true
		}
		out.StopBars = append(out.StopBars, sb)
	}
	st.mu.Lock()
	var taxiSet map[int]bool
	if f := st.field(icao, false); f != nil {
		taxiSet = maps.Clone(f.taxi)
	}
	st.mu.Unlock()
	for i, p := range g.Layout.TaxiPaths {
		if !p.CentrelineLights || p.EndsAtParking() || int(p.Start) >= len(g.Layout.TaxiPoints) || int(p.End) >= len(g.Layout.TaxiPoints) || p.Start < 0 || p.End < 0 {
			continue
		}
		tl := TaxiwayLight{Path: i, Name: g.Layout.PathName(p), From: g.Layout.TaxiPoints[p.Start].Position, To: g.Layout.TaxiPoints[p.End].Position,
			Owner: string(traffic.PosGround), AI: !groundOK, On: night || out.LVP}
		if on, ok := taxiSet[i]; ok && groundOK {
			tl.On, tl.Set = on, true
		}
		out.Taxiways = append(out.Taxiways, tl)
	}
	return out
}

// Refusals of a switch (POST /api/lighting), as a clearance is refused:
// 403 for a position the player does not hold.
var (
	// ErrLightingNotWorked: the owning position is the AI's.
	ErrLightingNotWorked = errors.New("world: its position is not staffed by the player")
	// ErrLightingNotYours: the owning position is another's (?as=).
	ErrLightingNotYours = errors.New("world: the lighting is another position's")
)

// maySwitch reports whether a client working position as may switch
// owner's lighting at icao, what naming it for the reply: only with owner
// staffed, and then as mayClear lets a client clear an aircraft on it (no
// ?as= or "all": the host's; a player's own station by who staffs it;
// else the position played must be owner).
func (cc *controlCenter) maySwitch(icao string, owner traffic.Position, as, what string) (int, error) {
	s, ok := cc.lightingWorked(icao, owner)
	if !ok {
		return http.StatusForbidden, fmt.Errorf("%s is %s's: %w", what, owner, ErrLightingNotWorked)
	}
	switch {
	case as == "" || as == "all":
	case s.By != "" && s.By == as:
	case s.By == "" && as == string(owner):
	default:
		return http.StatusForbidden, fmt.Errorf("%s is %s's (%s): %w", what, owner, as, ErrLightingNotYours)
	}
	return 0, nil
}

// switchLighting applies sw at g's airport for a client working as: the
// HTTP status and error of a refusal (0, nil done).
func (cc *controlCenter) switchLighting(g *airport.Graph, sw LightingSwitch, as string) (int, error) {
	icao := g.Layout.ICAO
	if sw.On == nil && !sw.Auto {
		return http.StatusBadRequest, errors.New("lighting: give on (true or false) or auto")
	}
	picked := 0
	for _, b := range []bool{sw.Runway != "", sw.StopBar != nil, sw.Taxiway != nil} {
		if b {
			picked++
		}
	}
	if picked != 1 {
		return http.StatusBadRequest, errors.New("lighting: give one of runway (with system), stopBar or taxiway")
	}
	st := &cc.core.lights
	switch {
	case sw.Runway != "":
		_, e, ok := g.Layout.RunwayEnd(sw.Runway)
		if !ok {
			return http.StatusNotFound, fmt.Errorf("lighting: no runway end %q at %s", sw.Runway, icao)
		}
		steps, _ := systemsOf(e)
		n, ok := steps[sw.System]
		if !ok {
			return http.StatusNotFound, fmt.Errorf("lighting: runway %s has no %q lighting (%s)", e.Name, sw.System, strings.Join(slices.Sorted(maps.Keys(steps)), ", "))
		}
		if sw.Step != 0 && (n == 0 || sw.Step < 1 || sw.Step > n) {
			if n == 0 {
				return http.StatusBadRequest, fmt.Errorf("lighting: runway %s %s is on/off only: the airport data gives it no intensity steps", e.Name, sw.System)
			}
			return http.StatusBadRequest, fmt.Errorf("lighting: runway %s %s step %d: 1 to %d", e.Name, sw.System, sw.Step, n)
		}
		if code, err := cc.maySwitch(icao, traffic.PosTower, as, "runway "+e.Name+" lighting"); err != nil {
			return code, err
		}
		st.mu.Lock()
		f := st.field(icao, true)
		if sw.Auto {
			delete(f.runway, e.Name+" "+sw.System)
		} else {
			step := sw.Step
			if step == 0 {
				step = n
			}
			f.runway[e.Name+" "+sw.System] = lightSet{on: *sw.On, step: step}
		}
		st.mu.Unlock()
		cc.log.printf("lighting %s: runway %s %s %s", icao, e.Name, sw.System, switchSaid(sw))
	case sw.StopBar != nil:
		n := airport.NodeID(*sw.StopBar)
		if _, ok := holdPointOf(g, n); !ok {
			return http.StatusNotFound, fmt.Errorf("lighting: node %d is no holding point of %s", n, icao)
		}
		owner := barOwner(g, n)
		if code, err := cc.maySwitch(icao, owner, as, fmt.Sprintf("the stop bar at node %d", n)); err != nil {
			return code, err
		}
		st.mu.Lock()
		f := st.field(icao, true)
		if sw.Auto {
			delete(f.bars, n)
		} else {
			f.bars[n] = *sw.On
		}
		st.mu.Unlock()
		cc.log.printf("lighting %s: stop bar %d %s", icao, n, switchSaid(sw))
	default:
		i := *sw.Taxiway
		if i < 0 || i >= len(g.Layout.TaxiPaths) || !g.Layout.TaxiPaths[i].CentrelineLights {
			return http.StatusNotFound, fmt.Errorf("lighting: taxi path %d of %s has no centre line lights in the airport data", i, icao)
		}
		if sw.Step != 0 {
			return http.StatusBadRequest, errors.New("lighting: taxiway centre line lights are on/off only")
		}
		if code, err := cc.maySwitch(icao, traffic.PosGround, as, fmt.Sprintf("taxi path %d lighting", i)); err != nil {
			return code, err
		}
		st.mu.Lock()
		f := st.field(icao, true)
		if sw.Auto {
			delete(f.taxi, i)
		} else {
			f.taxi[i] = *sw.On
		}
		st.mu.Unlock()
		cc.log.printf("lighting %s: taxi path %d %s", icao, i, switchSaid(sw))
	}
	return 0, nil
}

// switchSaid is sw's setting for the log.
func switchSaid(sw LightingSwitch) string {
	switch {
	case sw.Auto:
		return "auto"
	case *sw.On && sw.Step > 0:
		return fmt.Sprintf("on (step %d)", sw.Step)
	case *sw.On:
		return "on"
	}
	return "off"
}

// registerLighting serves the lighting (#1765).
func registerLighting(mux *http.ServeMux, st *state) {
	center := func(w http.ResponseWriter) *controlCenter {
		st.mu.Lock()
		cc := st.control
		st.mu.Unlock()
		if cc == nil {
			http.Error(w, "not connected to the simulator", http.StatusServiceUnavailable)
		}
		return cc
	}
	// GET /api/lighting?icao=LKPR — the airport's lighting (LightingView).
	mux.HandleFunc("GET /api/lighting", func(w http.ResponseWriter, r *http.Request) {
		cc := center(w)
		if cc == nil {
			return
		}
		g, err := st.cache.Graph(strings.ToUpper(r.URL.Query().Get("icao")))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		writeJSON(w, cc.lighting(g))
	})
	// POST /api/lighting?icao=LKPR[&as=tower] LightingSwitch — one switch;
	// the lighting after it. Refused (403) for a position the player does
	// not work, or works as another player.
	mux.HandleFunc("POST /api/lighting", func(w http.ResponseWriter, r *http.Request) {
		cc := center(w)
		if cc == nil {
			return
		}
		g, err := st.cache.Graph(strings.ToUpper(r.URL.Query().Get("icao")))
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		var sw LightingSwitch
		if err := json.NewDecoder(r.Body).Decode(&sw); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if code, err := cc.switchLighting(g, sw, positionOf(r)); err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		writeJSON(w, cc.lighting(g))
	})
}

// Stop bars in service (§31 VECTOR.PRO, ported from its host's
// internal/host/stopbars.go, where the game drew them from until now): at
// LKPR the CAT I runway-holding position and the CAT II/III holding
// position stand one behind the other on TWY E, F and Z, 60 m apart; under
// LVP the CAT II/III one is used (LKPR AIP AD 2.22.4.5.3.4), otherwise the
// CAT I one, as the router holds a departure (airport RunwayEntry.holdFor),
// and the bar of the other stays dark.

// seriesFactor and seriesSlackM bound how much longer than the step toward
// the runway the taxiway between two holds of one entrance may be: E/F/Z
// at LKPR run 59-66 m for a 57-61 m step; side-by-side entrances (LKPR 24
// at A and Z, 13 m apart in offset) are 282 m of taxiway apart.
// seriesReachM is how far along the taxiways a series is looked for.
const (
	seriesFactor = 1.5
	seriesSlackM = 15.0
	seriesReachM = 300.0
)

// stopBarSeries is, for every holding point of g, the lowest node of the
// holds standing one behind the other on its entrance (its own alone), and
// whether it is the one in service: under LVP on its runway (lvp) the
// series' ILS (CAT II/III) hold nearest the runway where it has one, else
// its hold nearest the runway. A holding point near no runway stands alone
// and is in service.
func stopBarSeries(g *airport.Graph, lvp func(rwy int) bool) (map[airport.NodeID]airport.NodeID, map[airport.NodeID]bool) {
	parent := map[airport.NodeID]airport.NodeID{}
	var find func(airport.NodeID) airport.NodeID
	find = func(n airport.NodeID) airport.NodeID {
		if parent[n] != n {
			parent[n] = find(parent[n])
		}
		return parent[n]
	}
	series := map[airport.NodeID]airport.NodeID{}
	inService := map[airport.NodeID]bool{}
	var holds []airport.NodeID
	for i, n := range g.Nodes {
		if n.Kind != airport.NodeHoldShort {
			continue
		}
		id := airport.NodeID(i)
		if n.HoldShort == nil {
			series[id], inService[id] = id, true
			continue
		}
		holds = append(holds, id)
		parent[id] = id
	}
	for _, h := range holds {
		hs := g.Nodes[h].HoldShort
		for k, d := range holdsWithin(g, h, seriesReachM) {
			ks := g.Nodes[k].HoldShort
			if ks == nil || ks.Runway != hs.Runway {
				continue
			}
			if d <= seriesFactor*math.Abs(ks.Offset-hs.Offset)+seriesSlackM {
				a, b := find(h), find(k)
				parent[max(a, b)] = min(a, b)
			}
		}
	}
	groups := map[airport.NodeID][]airport.NodeID{}
	for _, h := range holds {
		r := find(h)
		groups[r] = append(groups[r], h)
	}
	for root, members := range groups {
		for _, n := range members {
			series[n] = root
		}
		inService[holdInService(g, members, lvp(g.Nodes[root].HoldShort.Runway))] = true
	}
	return series, inService
}

// holdsWithin is every holding point reachable from hold h by taxi edges
// within reachM without passing another holding point, with its distance.
func holdsWithin(g *airport.Graph, h airport.NodeID, reachM float64) map[airport.NodeID]float64 {
	dist := map[airport.NodeID]float64{h: 0}
	queue := []airport.NodeID{h}
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		if int(u) >= len(g.Adj) {
			continue
		}
		for _, e := range g.Adj[u] {
			d := dist[u] + e.Length
			if d > reachM {
				continue
			}
			if old, ok := dist[e.To]; ok && old <= d {
				continue
			}
			dist[e.To] = d
			if g.Nodes[e.To].Kind != airport.NodeHoldShort {
				queue = append(queue, e.To)
			}
		}
	}
	out := map[airport.NodeID]float64{}
	for n, d := range dist {
		if n != h && g.Nodes[n].Kind == airport.NodeHoldShort {
			out[n] = d
		}
	}
	return out
}

// holdInService is the hold of a series the visibility procedure uses.
func holdInService(g *airport.Graph, series []airport.NodeID, lvp bool) airport.NodeID {
	best := airport.NodeID(-1)
	better := func(n airport.NodeID) bool {
		return best < 0 || g.Nodes[n].HoldShort.Offset < g.Nodes[best].HoldShort.Offset
	}
	if lvp {
		for _, n := range series {
			if g.Nodes[n].HoldShort.ILS && better(n) {
				best = n
			}
		}
		if best >= 0 {
			return best
		}
	}
	for _, n := range series {
		if better(n) {
			best = n
		}
	}
	return best
}
