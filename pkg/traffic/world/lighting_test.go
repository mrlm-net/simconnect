package world

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// LKPR at noon and at midnight in June (UTC): day and night at the field.
var (
	lightDay   = time.Date(2026, 6, 21, 11, 0, 0, 0, time.UTC)
	lightNight = time.Date(2026, 6, 21, 23, 30, 0, 0, time.UTC)
)

// lightingCenter is a control centre at LKPR with the lighting clock at
// at and the weather wx (nil: none known), and the World it is on.
func lightingCenter(t *testing.T, at time.Time, wx *nav.Weather) (*World, *controlCenter, *airport.Graph) {
	t.Helper()
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	l := lkprLayout(t)
	g, err := airport.BuildGraph(l)
	if err != nil {
		t.Fatal(err)
	}
	cc.graph = func(string) (*airport.Graph, error) { return g, nil }
	cc.lightTime = func() time.Time { return at }
	cc.weather = func() *nav.Weather { return wx }
	w.st.cache.Put(l)
	w.st.control = cc
	return w, cc, g
}

// endLights is end's lights in v.
func endLights(t *testing.T, v LightingView, end string) RunwayEndLights {
	t.Helper()
	for _, r := range v.Runways {
		if r.End == end {
			return r
		}
	}
	t.Fatalf("no runway end %s in %+v", end, v.Runways)
	return RunwayEndLights{}
}

func system(r RunwayEndLights, s string) LightState {
	for _, x := range r.Systems {
		if x.System == s {
			return x
		}
	}
	return LightState{}
}

// TestLightingRule (#1765): nobody working the tower, the AI's rule: every
// runway end's five systems (the LKPR layout has no lighting inventory, so
// all listed, on/off only, no steps invented) off by day and on at night
// or in low visibility; stop bars lit where in service and not released,
// exactly one hold in service on each entrance, the CAT II/III one under
// LVP (§31 VECTOR.PRO); no taxiway lights, the data having none.
func TestLightingRule(t *testing.T) {
	lvp := &nav.Weather{VisibilityM: 300, CeilingFt: 100}
	for _, c := range []struct {
		name string
		at   time.Time
		wx   *nav.Weather
		on   bool
	}{
		{"day", lightDay, nil, false},
		{"night", lightNight, nil, true},
		{"day in low visibility", lightDay, lvp, true},
	} {
		_, cc, g := lightingCenter(t, c.at, c.wx)
		v := cc.lighting(g)
		// A PAPI burns by day too on the ends landed on (#1778, CS ADR-DSN.M.645(c)(1)).
		landing := map[string]bool{}
		for _, e := range cc.runwaysInUse(g, true) {
			landing[e.Name] = true
		}
		if len(v.Runways) != 2*len(g.Layout.Runways) {
			t.Fatalf("%s: %d runway ends, want %d", c.name, len(v.Runways), 2*len(g.Layout.Runways))
		}
		for _, r := range v.Runways {
			if r.Owner != "tower" || !r.AI || r.Fitted || r.Needed != c.on || len(r.Systems) != len(lightSystems) {
				t.Errorf("%s: runway %s: %+v", c.name, r.End, r)
			}
			for _, s := range r.Systems {
				want := c.on || s.System == LightPAPI && landing[r.End]
				if s.On != want || s.Steps != 0 || s.Step != 0 || s.Set {
					t.Errorf("%s: runway %s %s: %+v, want on %v and on/off only", c.name, r.End, s.System, s, want)
				}
			}
		}
		if v.Night != (c.at == lightNight) || v.LVP != (c.wx != nil) {
			t.Errorf("%s: night %v lvp %v", c.name, v.Night, v.LVP)
		}
		if len(v.Taxiways) != 0 {
			t.Errorf("%s: %d taxiway lights from data that has none", c.name, len(v.Taxiways))
		}
		if len(v.StopBars) == 0 {
			t.Fatalf("%s: no stop bars", c.name)
		}
		series := map[airport.NodeID][]StopBarLight{}
		for _, b := range v.StopBars {
			series[b.Series] = append(series[b.Series], b)
			if b.Lit != (b.InService && !b.Released) || b.AI != true {
				t.Errorf("%s: bar %d: %+v", c.name, b.Node, b)
			}
			if want := "tower"; b.Runway == "" {
				if b.Owner != "ground" {
					t.Errorf("%s: intermediate bar %d owned by %s", c.name, b.Node, b.Owner)
				}
			} else if b.Owner != want {
				t.Errorf("%s: runway bar %d owned by %s", c.name, b.Node, b.Owner)
			}
		}
		pairs := 0
		for root, bars := range series {
			in := 0
			ils := false
			for _, b := range bars {
				if b.InService {
					in++
					if c.wx != nil && b.ILS {
						ils = true
					}
				}
			}
			if in != 1 {
				t.Errorf("%s: series %d has %d holds in service: %+v", c.name, root, in, bars)
			}
			hasILS := false
			for _, b := range bars {
				hasILS = hasILS || b.ILS
			}
			if len(bars) > 1 && hasILS {
				pairs++
				if c.wx != nil && !ils {
					t.Errorf("%s: under LVP series %d does not use its CAT II/III hold", c.name, root)
				}
				if c.wx == nil {
					for _, b := range bars {
						if b.InService && b.ILS {
							t.Errorf("%s: outside LVP series %d uses its CAT II/III hold %d", c.name, root, b.Node)
						}
					}
				}
			}
		}
		if pairs == 0 {
			t.Errorf("%s: no entrance with a CAT I and a CAT II/III hold at LKPR", c.name)
		}
	}
}

// lightingPost is POST /api/lighting at LKPR as as with body sw.
func lightingPost(t *testing.T, mux *http.ServeMux, as string, sw any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(sw)
	path := "/api/lighting?icao=LKPR"
	if as != "" {
		path += "&as=" + as
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", path, bytes.NewReader(b)))
	return rec
}

func lightingGet(t *testing.T, mux *http.ServeMux) LightingView {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/lighting?icao=LKPR", nil))
	var v LightingView
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &v) != nil {
		t.Fatalf("GET /api/lighting: %d %s", rec.Code, rec.Body)
	}
	return v
}

// TestLightingSwitchOwnership (#1765): the switches are refused as a
// clearance is (403) for a position the player does not work: everything
// with nobody staffed, the tower's runway lights and runway stop bars with
// the player on ground only, and for delivery or approach, who only read
// the state; the player's tower switches them. A malformed switch is 400,
// an unknown one 404, a step on a system the data gives no steps 400.
// Given back to the AI, the tower's switches are forgotten.
func TestLightingSwitchOwnership(t *testing.T) {
	w, _, g := lightingCenter(t, lightNight, nil)
	mux := http.NewServeMux()
	registerLighting(mux, w.st)
	off := false
	edge24 := LightingSwitch{Runway: "24", System: LightEdge, On: &off}
	var runwayBar int = -1
	for i, n := range g.Nodes {
		if n.Kind == airport.NodeHoldShort && n.HoldShort != nil {
			runwayBar = i
			break
		}
	}
	bar := LightingSwitch{StopBar: &runwayBar, On: &off}

	if rec := lightingPost(t, mux, "", edge24); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "not staffed by the player") {
		t.Errorf("nobody staffed: %d %s, want 403", rec.Code, rec.Body)
	}
	w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "ground"}})
	for name, sw := range map[string]LightingSwitch{"runway lights": edge24, "runway stop bar": bar} {
		if rec := lightingPost(t, mux, "", sw); rec.Code != http.StatusForbidden {
			t.Errorf("the player on ground, %s: %d %s, want 403", name, rec.Code, rec.Body)
		}
	}
	w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "tower"}})
	for _, as := range []string{"delivery", "approach", "ground"} {
		if rec := lightingPost(t, mux, as, edge24); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "tower's ("+as+")") {
			t.Errorf("as %s: %d %s, want 403", as, rec.Code, rec.Body)
		}
	}
	for _, c := range []struct {
		name string
		sw   any
		code int
	}{
		{"neither on nor auto", LightingSwitch{Runway: "24", System: LightEdge}, http.StatusBadRequest},
		{"two things", LightingSwitch{Runway: "24", System: LightEdge, StopBar: &runwayBar, On: &off}, http.StatusBadRequest},
		{"no such end", LightingSwitch{Runway: "18", System: LightEdge, On: &off}, http.StatusNotFound},
		{"no such system", LightingSwitch{Runway: "24", System: "strobes", On: &off}, http.StatusNotFound},
		{"a step with none in the data", LightingSwitch{Runway: "24", System: LightEdge, On: new(bool), Step: 3}, http.StatusBadRequest},
		{"no such taxiway lights", LightingSwitch{Taxiway: new(int), On: &off}, http.StatusNotFound},
		{"not JSON", "edge off", http.StatusBadRequest},
	} {
		if rec := lightingPost(t, mux, "tower", c.sw); rec.Code != c.code {
			t.Errorf("%s: %d %s, want %d", c.name, rec.Code, rec.Body, c.code)
		}
	}
	for _, as := range []string{"tower", ""} {
		if rec := lightingPost(t, mux, as, edge24); rec.Code != http.StatusOK {
			t.Fatalf("the player's tower (as %q): %d %s", as, rec.Code, rec.Body)
		}
	}
	if rec := lightingPost(t, mux, "tower", bar); rec.Code != http.StatusOK {
		t.Fatalf("the player's tower, stop bar: %d %s", rec.Code, rec.Body)
	}
	v := lightingGet(t, mux)
	r := endLights(t, v, "24")
	if e := system(r, LightEdge); r.AI || e.On || !e.Set {
		t.Errorf("24 edge after the switch: %+v (%+v)", e, r)
	}
	if e := system(endLights(t, v, "06"), LightEdge); !e.On || e.Set {
		t.Errorf("06 edge switched with 24's: %+v", e)
	}
	for _, b := range v.StopBars {
		if int(b.Node) == runwayBar && (b.Lit || !b.Set || b.AI) {
			t.Errorf("bar %d after the switch off: %+v", b.Node, b)
		}
	}
	// Back to the rule.
	if rec := lightingPost(t, mux, "tower", LightingSwitch{Runway: "24", System: LightEdge, Auto: true}); rec.Code != http.StatusOK {
		t.Fatalf("auto: %d %s", rec.Code, rec.Body)
	}
	if e := system(endLights(t, lightingGet(t, mux), "24"), LightEdge); !e.On || e.Set {
		t.Errorf("24 edge back on auto at night: %+v", e)
	}
	// The tower given back to the AI: its switches gone, the bar's too.
	lightingPost(t, mux, "tower", edge24)
	w.SetStaffed(nil)
	v = lightingGet(t, mux)
	if e := system(endLights(t, v, "24"), LightEdge); !e.On || e.Set {
		t.Errorf("24 edge with the tower the AI's again: %+v", e)
	}
	w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "tower"}})
	if e := system(endLights(t, lightingGet(t, mux), "24"), LightEdge); !e.On || e.Set {
		t.Errorf("24 edge kept from before the AI had the tower: %+v", e)
	}
}

// TestLightingSteps (#1765): a runway end whose data gives its systems
// lists only those, with their step counts; on by the rule at the top
// step, a player's step served as set, one out of range refused.
func TestLightingSteps(t *testing.T) {
	w, cc, g := lightingCenter(t, lightNight, nil)
	for i := range g.Layout.Runways {
		if g.Layout.Runways[i].Secondary.Name == "24" {
			g.Layout.Runways[i].Secondary.Lights = &airport.RunwayLights{Edge: &airport.LightSystem{Steps: 5}, Approach: &airport.LightSystem{}}
		}
	}
	r := endLights(t, cc.lighting(g), "24")
	if !r.Fitted || len(r.Systems) != 2 || system(r, LightEdge).Step != 5 || system(r, LightEdge).Steps != 5 || system(r, LightApproach).Steps != 0 || !system(r, LightApproach).On {
		t.Fatalf("24 from its data: %+v", r)
	}
	w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "tower"}})
	on := true
	if code, err := cc.switchLighting(g, LightingSwitch{Runway: "24", System: LightEdge, On: &on, Step: 6}, ""); code != http.StatusBadRequest {
		t.Errorf("step 6 of 5: %d %v", code, err)
	}
	if code, err := cc.switchLighting(g, LightingSwitch{Runway: "24", System: LightPAPI, On: &on}, ""); code != http.StatusNotFound {
		t.Errorf("a PAPI the data does not have: %d %v", code, err)
	}
	if _, err := cc.switchLighting(g, LightingSwitch{Runway: "24", System: LightEdge, On: &on, Step: 2}, ""); err != nil {
		t.Fatal(err)
	}
	if e := system(endLights(t, cc.lighting(g), "24"), LightEdge); !e.On || e.Step != 2 || !e.Set {
		t.Errorf("24 edge at step 2: %+v", e)
	}
}

// TestCrewGoesAroundRunwayUnlit (#1765): cleared to land on 24 at night
// with its edge lights switched off by the player's tower, the crew goes
// around at its decision point, "runway lights off", charged to the
// player's tower (at the go-around's price). With the lights on (the
// rule), or in daylight with good visibility, it lands; in low visibility
// by day it goes around too. A switch left from a tower now the AI's never
// sends it round, nor charges the player.
func TestCrewGoesAroundRunwayUnlit(t *testing.T) {
	off := false
	for _, c := range []struct {
		name    string
		at      time.Time
		wx      *nav.Weather
		switchd bool // the player's tower switched 24's edge lights off
		aiAfter bool // then the tower given back to the AI
		round   bool
	}{
		{"night, lights by the rule", lightNight, nil, false, false, false},
		{"night, lights off", lightNight, nil, true, false, true},
		{"day, lights off", lightDay, nil, true, false, false},
		{"day in low visibility, lights off", lightDay, &nav.Weather{VisibilityM: 400}, true, false, true},
		{"night, lights off, the tower the AI's since", lightNight, nil, true, true, false},
	} {
		w, cc, g := lightingCenter(t, c.at, c.wx)
		cc.game.On, cc.game.ICAO = true, "LKPR"
		w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "tower"}})
		if c.switchd {
			if _, err := cc.switchLighting(g, LightingSwitch{Runway: "24", System: LightEdge, On: &off}, ""); err != nil {
				t.Fatal(err)
			}
		}
		if c.aiAfter {
			w.SetStaffed(nil)
		}
		tw := newTowers(cc, nil)
		it := &controlled{ID: 1, Tail: "CSA1", ICAO: "LKPR", cc: cc, arr: heldArr{}, spoken: map[string]bool{}, removed: make(chan struct{})}
		it.gates.Store(!c.aiAfter)
		it.landCleared = true
		cc.items[1] = it
		list := []traffic.RunwayUser{{Callsign: "CSA1", Arrival: true, Phase: traffic.RunwayFinal, Established: true, DistanceNM: 0.5, End: "24"}}
		tw.crewDecides("LKPR", list, map[string]*controlled{"CSA1": it})
		tw.mu.Lock()
		round := tw.given["CSA1 goaround"]
		tw.mu.Unlock()
		cc.game.mu.Lock()
		events := strings.Join(cc.game.Events, "\n")
		tally := cc.game.tallied()
		cc.game.mu.Unlock()
		if round != c.round {
			t.Errorf("%s: went around %v, want %v", c.name, round, c.round)
		}
		charged := strings.Contains(events, "CSA1 went around: runway 24 lights off")
		if charged != c.round {
			t.Errorf("%s: charged %v, want %v (%q)", c.name, charged, c.round, events)
		}
		for _, k := range tally {
			if k.Kind == GameEventLighting && c.round && (k.Count != 1 || k.Points != -gameNoLanding) {
				t.Errorf("%s: tally %+v", c.name, k)
			}
			if k.Kind == GameEventNoLanding && k.Count != 0 {
				t.Errorf("%s: charged as no landing clearance: %+v", c.name, k)
			}
		}
	}
}

// takeoffDep is a departure holding short, recording its take-off
// clearance and stop bar holds.
type takeoffDep struct {
	departureCtl
	cleared bool
	bar     airport.NodeID
	barOn   bool
}

func (*takeoffDep) Cleared(string) bool { return false }
func (d *takeoffDep) ClearForTakeoff() error {
	d.cleared = true
	return nil
}
func (d *takeoffDep) HoldAtStopBar(n airport.NodeID) error {
	d.bar, d.barOn = n, true
	return nil
}
func (d *takeoffDep) ClearStopBar() { d.barOn = false }

// lineUpDep is a departure cleared to line up, holding short, recording
// whom its crew holds short for.
type lineUpDep struct {
	takeoffDep
	heldFor string
}

func (*lineUpDep) LineUpClearedAt() time.Time { return lightNight }
func (*lineUpDep) Backtracks() bool           { return false }
func (d *lineUpDep) HoldLineUp(who string)    { d.heldFor = who }

// TestTakeoffDeclinedRunwayUnlit (#1765): at night, runway 24's edge
// lights switched off by the player's tower, the take-off clearance is
// declined by the crew ("unable, runway 24 lights are off") and refused;
// by day, or with the lights on, it is taken.
func TestTakeoffDeclinedRunwayUnlit(t *testing.T) {
	off := false
	for _, c := range []struct {
		name     string
		at       time.Time
		switched bool
		declined bool
	}{
		{"night, lights by the rule", lightNight, false, false},
		{"night, lights off", lightNight, true, true},
		{"day, lights off", lightDay, true, false},
	} {
		w, cc, g := lightingCenter(t, c.at, nil)
		var said []string
		cc.radio = traffic.NewRadio(traffic.RadioOptions{Now: cc.clock.Now, OnTransmission: func(x traffic.Transmission) { said = append(said, x.Text) }})
		w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "tower"}})
		if c.switched {
			if _, err := cc.switchLighting(g, LightingSwitch{Runway: "24", System: LightEdge, On: &off}, ""); err != nil {
				t.Fatal(err)
			}
		}
		d := &takeoffDep{}
		it := &controlled{ID: 1, Tail: "CSA2", ICAO: "LKPR", Kind: "departure", cc: cc, dep: d, graph: g, spoken: map[string]bool{}, removed: make(chan struct{})}
		it.view = ControlView{ID: 1, Tail: "CSA2", ICAO: "LKPR", Kind: "departure", Runway: "24", State: traffic.TaxiLinedUp.String(), OnGround: true}
		cc.items[1] = it
		err := it.act("takeoff", -1)
		if c.declined != errors.Is(err, ErrRunwayUnlit) || d.cleared == c.declined {
			t.Errorf("%s: err %v, cleared %v; want declined %v", c.name, err, d.cleared, c.declined)
		}
		if heard := strings.Contains(strings.Join(said, "\n"), "CSA2, unable, runway 24 lights are off"); heard != c.declined {
			t.Errorf("%s: said %q", c.name, said)
		}
	}
}

// barArr is an arrival taxiing in, recording its stop bar holds.
type barArr struct {
	arrivalCtl
	bar   airport.NodeID
	barOn bool
	holds int
}

func (a *barArr) HoldAtStopBar(n airport.NodeID) error {
	a.bar, a.barOn = n, true
	a.holds++
	return nil
}
func (a *barArr) ClearStopBar() { a.barOn = false }

// runwayBarAt is a runway holding point of g that is no ILS hold, and a
// point 100 m farther from its runway's centreline than it, on the bar's
// side: where an aircraft meets the bar on its way to the runway.
func runwayBarAt(t *testing.T, g *airport.Graph) (HoldPoint, airport.LatLon) {
	t.Helper()
	for i, n := range g.Nodes {
		if n.Kind != airport.NodeHoldShort || n.HoldShort == nil || n.HoldShort.ILS {
			continue
		}
		p, _ := holdPointOf(g, airport.NodeID(i))
		r := g.Layout.Runways[n.HoldShort.Runway]
		// Away from the centreline: across the runway's heading, on the
		// hold's side.
		mid := r.Center
		dLat, dLon := n.Position.Lat-mid.Lat, n.Position.Lon-mid.Lon
		k := 1 + 100/math.Max(n.HoldShort.Offset, 1)
		far := airport.LatLon{Lat: mid.Lat + dLat*k, Lon: mid.Lon + dLon*k}
		if barFaces(g, p.Node, far) {
			return p, far
		}
	}
	t.Fatal("no runway holding point")
	return HoldPoint{}, airport.LatLon{}
}

// TestCrewStopsAtLitStopBar (#1765): an arrival taxiing in, cleared across
// a runway, stops at that runway's stop bar when the player's tower keeps
// it lit, calls the tower once stopped there ("the stop bar is lit"), and
// its wait is the tower's (the player's) until the bar is switched off; it
// goes on then. By the rule (the bar released by its clearance), or with
// the tower the AI's, it never stops and nothing is charged.
func TestCrewStopsAtLitStopBar(t *testing.T) {
	on := true
	for _, c := range []struct {
		name    string
		forced  bool
		aiAfter bool
		stops   bool
	}{
		{"by the rule", false, false, false},
		{"kept lit by the player's tower", true, false, true},
		{"switched on, the tower the AI's since", true, true, false},
	} {
		w, cc, g := lightingCenter(t, lightNight, nil)
		var said []string
		cc.radio = traffic.NewRadio(traffic.RadioOptions{Now: cc.clock.Now, OnTransmission: func(x traffic.Transmission) { said = append(said, x.Text) }})
		w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "tower"}, {ICAO: "LKPR", Position: "ground"}})
		p, far := runwayBarAt(t, g)
		node := int(p.Node)
		if c.forced {
			if _, err := cc.switchLighting(g, LightingSwitch{StopBar: &node, On: &on}, ""); err != nil {
				t.Fatal(err)
			}
		}
		if c.aiAfter {
			w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "ground"}})
		}
		a := &barArr{}
		it := &controlled{ID: 1, Tail: "CSA3", ICAO: "LKPR", Kind: "arrival", cc: cc, arr: a, graph: g, atc: traffic.PosGround, spoken: map[string]bool{}, removed: make(chan struct{})}
		it.view = ControlView{ID: 1, Tail: "CSA3", ICAO: "LKPR", Kind: "arrival", State: traffic.ArrivalTaxiing.String(), OnGround: true,
			Position: far, GroundSpeed: 15, ClearedPast: []HoldPoint{p}, Manual: true, ATC: string(traffic.PosGround)}
		cc.items[1] = it
		cc.crewStopBars()
		if a.barOn != c.stops || a.barOn && a.bar != p.Node {
			t.Fatalf("%s: held at a stop bar %v (node %d), want %v", c.name, a.barOn, a.bar, c.stops)
		}
		// Stopped at the bar.
		it.mu.Lock()
		it.view.Position, it.view.GroundSpeed = p.Position, 0
		it.mu.Unlock()
		cc.crewStopBars()
		cc.crewStopBars()
		it.mu.Lock()
		v := it.view
		it.mu.Unlock()
		calls := strings.Count(strings.Join(said, "\n"), "the stop bar is lit")
		w2, waits := playerWait(v)
		if !c.stops {
			if calls != 0 || v.StopBar != nil || waits && strings.Contains(w2.what, "stop bar") {
				t.Errorf("%s: called %d, stopBar %+v, wait %+v", c.name, calls, v.StopBar, w2)
			}
			continue
		}
		if calls != 1 || v.StopBar == nil || v.StopBar.Node != p.Node || v.StopBar.Owner != "tower" {
			t.Errorf("%s: called %d (%q), stopBar %+v", c.name, calls, said, v.StopBar)
		}
		if !waits || w2.pos != "tower" || !strings.Contains(w2.what, "stop bar") {
			t.Errorf("%s: wait %+v %v, want on the tower for the stop bar", c.name, w2, waits)
		}
		// Switched off: it goes on.
		if _, err := cc.switchLighting(g, LightingSwitch{StopBar: &node, On: new(bool)}, ""); err != nil {
			t.Fatal(err)
		}
		cc.crewStopBars()
		it.mu.Lock()
		v = it.view
		it.mu.Unlock()
		if a.barOn || v.StopBar != nil || cc.stopBarsHeld.Load() != 0 {
			t.Errorf("%s: still held after the bar went off: %v %+v", c.name, a.barOn, v.StopBar)
		}
	}
}

// TestCrewStopBarFacesTheRunway (#1765): a bar is met only on the way
// toward its runway; an aircraft leaving the runway past a lit bar (on the
// runway side of it) does not stop.
func TestCrewStopBarFacesTheRunway(t *testing.T) {
	w, cc, g := lightingCenter(t, lightNight, nil)
	w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "tower"}})
	p, _ := runwayBarAt(t, g)
	node, on := int(p.Node), true
	if _, err := cc.switchLighting(g, LightingSwitch{StopBar: &node, On: &on}, ""); err != nil {
		t.Fatal(err)
	}
	r := g.Layout.Runways[g.Nodes[p.Node].HoldShort.Runway]
	a := &barArr{}
	it := &controlled{ID: 1, Tail: "CSA4", ICAO: "LKPR", Kind: "arrival", cc: cc, arr: a, graph: g, spoken: map[string]bool{}, removed: make(chan struct{})}
	it.view = ControlView{ID: 1, Tail: "CSA4", ICAO: "LKPR", Kind: "arrival", State: traffic.ArrivalTaxiing.String(), OnGround: true,
		Position: r.Center, GroundSpeed: 15, ClearedPast: []HoldPoint{p}}
	cc.items[1] = it
	cc.crewStopBars()
	if a.holds != 0 {
		t.Errorf("held at a bar it leaves the runway past")
	}
}

// TestLineUpHeldAtOwnLitStopBar (#1765): a departure cleared to line up
// holds short of its own runway holding point while the player's tower
// keeps that bar lit (departHeld "stop bar"), and lines up once it is off.
func TestLineUpHeldAtOwnLitStopBar(t *testing.T) {
	w, cc, g := lightingCenter(t, lightNight, nil)
	w.SetStaffed([]StaffedStation{{ICAO: "LKPR", Position: "tower"}})
	r, _ := runwayOf(g.Layout, "24")
	var own HoldPoint
	for i, n := range g.Nodes {
		if n.Kind == airport.NodeHoldShort && n.HoldShort != nil && n.HoldShort.Name == r.Name() {
			own, _ = holdPointOf(g, airport.NodeID(i))
			break
		}
	}
	d := &lineUpDep{}
	it := &controlled{ID: 1, Tail: "CSA5", ICAO: "LKPR", Kind: "departure", cc: cc, dep: d, graph: g, spoken: map[string]bool{}, removed: make(chan struct{})}
	cc.items[1] = it
	tw := newTowers(cc, nil)
	guard := func() string {
		tw.guardLineUps("LKPR", g.Layout, func(string) []traffic.RunwayUser { return nil })
		return d.heldFor
	}
	it.view = ControlView{ID: 1, Tail: "CSA5", ICAO: "LKPR", Kind: "departure", Runway: "24", State: traffic.TaxiHoldingShort.String(), OnGround: true, HoldAt: &own}
	if cc.lineUpBarLit(it) || guard() != "" {
		t.Error("held for its bar by the rule")
	}
	node, on := int(own.Node), true
	if _, err := cc.switchLighting(g, LightingSwitch{StopBar: &node, On: &on}, ""); err != nil {
		t.Fatal(err)
	}
	if !cc.lineUpBarLit(it) || guard() != stopBarHeld {
		t.Errorf("not held for its own lit stop bar (held for %q)", d.heldFor)
	}
	it.mu.Lock()
	departHeld := it.view.DepartHeld
	it.mu.Unlock()
	if departHeld != stopBarHeld {
		t.Errorf("departHeld %q, want %q", departHeld, stopBarHeld)
	}
	if _, err := cc.switchLighting(g, LightingSwitch{StopBar: &node, Auto: true}, ""); err != nil {
		t.Fatal(err)
	}
	if cc.lineUpBarLit(it) || guard() != "" {
		t.Error("held for its bar back on auto")
	}
}

// TestLightingAINeverCharges (#1765): with every position the AI's, a
// night in low visibility, the lights a crew needs are on and every stop
// bar a clearance takes an aircraft past is released: no crew depends on a
// light it does not have, so the AI charges the player nothing.
func TestLightingAINeverCharges(t *testing.T) {
	_, cc, g := lightingCenter(t, lightNight, &nav.Weather{VisibilityM: 200, CeilingFt: 100})
	for _, r := range g.Layout.Runways {
		for _, e := range []string{r.Primary.Name, r.Secondary.Name} {
			if cc.runwayUnlit("LKPR", e, false) || cc.runwayUnlit("LKPR", e, true) {
				t.Errorf("runway %s unlit with the AI's tower", e)
			}
		}
	}
	for i, n := range g.Nodes {
		if n.Kind == airport.NodeHoldShort && cc.forcedBar(g, airport.NodeID(i)) {
			t.Errorf("bar %d kept lit in front of a cleared crew by the AI", i)
		}
	}
	v := cc.lighting(g)
	for _, r := range v.Runways {
		if e := system(r, LightEdge); !e.On || !r.AI {
			t.Errorf("runway %s edge %+v with the AI's tower at night in LVP", r.End, e)
		}
	}
}
