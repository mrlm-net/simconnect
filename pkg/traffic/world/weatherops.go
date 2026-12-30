package world

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Weather operations (docs/traffic-weather.md): low visibility procedures
// prepared and declared by the RVR and the cloud (GCAA CAAP 44), the
// runway's surface reported per third (UK CAA CAP 493 S2 Ch7), and storm
// cells our airborne traffic flies round (Airbus Safety First #22). Opt-in:
// with none set (nil, or mode off) the traffic is exactly as without them,
// low visibility procedures below an RVR of 550 m as before
// (traffic.LVPVisibilityM). The rules are traffic's (weatherops.go,
// weather_cells.go); here the settings, their effect on the World, and the
// radio.

// WeatherOps is the weather operations a host or game sets (SetWeatherOps,
// PUT /api/weather-ops). Mode says where the weather comes from; every item
// set below overrides it on its own: a scripted RVR in mode fromSim, a cell
// of its own in mode random.
type WeatherOps struct {
	Mode traffic.WxMode `json:"mode"`
	// Level: how hard the generated weather is (mode random): fun,
	// standard ("" too) or simulation.
	Level traffic.WxLevel `json:"level,omitempty"`
	// Seed: the generated weather's seed (mode random): the same seed, the
	// same weather.
	Seed uint64 `json:"seed,omitempty"`
	// Cells: storm cells of the host's own, moving as set.
	Cells []traffic.WxCell `json:"cells,omitempty"`
	// RVR by runway end ("24", or "LKPR 24" for one airport), metres.
	RVR map[string]float64 `json:"rvr,omitempty"`
	// CeilingFt: the cloud's base at every airport; 0 the weather's.
	CeilingFt float64 `json:"ceilingFt,omitempty"`
	// LVP: "auto" ("" too) by the RVR and the ceiling, "on" or "off".
	LVP traffic.LVPMode `json:"lvp,omitempty"`
	// RunwayState by runway end ("24" or "LKPR 24"), its thirds in the
	// direction of use from that end; the other end's is it reversed.
	RunwayState map[string]traffic.RunwayState `json:"runwayState,omitempty"`
	// WindShear: wind shear on a final ("24", or "LKPR 24" for one
	// airport), there while set: reported once when set, crews on that
	// final going around for it now and then (weather_shear.go).
	WindShear []traffic.WxShear `json:"windShear,omitempty"`
	// ArrivalRate is kept for the next steps (arrival slots), not used yet.
	ArrivalRate int `json:"arrivalRate,omitempty"` // arrivals an hour
	// Capabilities: the lowest approach each aircraft may fly ("I", "II",
	// "IIIA", "IIIB", "IIIC"; "III" is IIIB), by call sign, model title, ICAO
	// type designator, or "*" for every other: below its minimum RVR
	// (traffic.ApproachCat.MinRVRM) it holds for the weather. None listed:
	// CAT IIIC, never held for its minima (as without them).
	Capabilities map[string]traffic.ApproachCat `json:"capabilities,omitempty"`
	// HoldingFuelMin: the minutes an aircraft can hold before it must
	// divert, by call sign, model title, type designator or "*"; none:
	// traffic.HoldingFuelMin, seeded by Seed.
	HoldingFuelMin map[string]float64 `json:"holdingFuelMin,omitempty"`
	// DivertIn: arrivals diverted to one of ours from airports unlandable
	// (CAP 493 S3 Ch1 §19); nil none.
	DivertIn *WxDivertIn `json:"divertIn,omitempty"`
}

// normalized is o checked and tidied (keys upper case), nil when it does
// nothing (nil, mode off).
func (o *WeatherOps) normalized() (*WeatherOps, error) {
	if o == nil {
		return nil, nil
	}
	c := *o
	var err error
	if c.Mode, err = traffic.ParseWxMode(string(c.Mode)); err != nil {
		return nil, err
	}
	if !c.Mode.Active() {
		return nil, nil
	}
	if c.Level, err = traffic.ParseWxLevel(string(c.Level)); err != nil {
		return nil, err
	}
	if c.LVP, err = traffic.ParseLVPMode(string(c.LVP)); err != nil {
		return nil, err
	}
	c.Cells = slices.Clone(c.Cells)
	for i, cell := range c.Cells {
		if cell.RadiusNM <= 0 {
			return nil, fmt.Errorf("weather ops: cell %q: radiusNM must be above 0", cell.ID)
		}
		if cell.ID == "" {
			c.Cells[i].ID = fmt.Sprintf("CELL%d", i+1)
		}
	}
	up := func(k string) string { return strings.Join(strings.Fields(strings.ToUpper(k)), " ") }
	if c.RVR != nil {
		m := map[string]float64{}
		for k, v := range c.RVR {
			if v < 0 {
				return nil, fmt.Errorf("weather ops: rvr %s: %v m", k, v)
			}
			m[up(k)] = v
		}
		c.RVR = m
	}
	if c.RunwayState != nil {
		m := map[string]traffic.RunwayState{}
		for k, v := range c.RunwayState {
			if !v.Valid() {
				return nil, fmt.Errorf("weather ops: runway state %s: codes 0 to 6", k)
			}
			m[up(k)] = v
		}
		c.RunwayState = m
	}
	c.WindShear = slices.Clone(c.WindShear)
	for i, s := range c.WindShear {
		if _, _, ok := shearEnd(s.Runway, ""); !ok {
			return nil, fmt.Errorf("weather ops: windshear %d: a runway (\"24\" or \"LKPR 24\")", i)
		}
		c.WindShear[i].Runway = up(s.Runway)
	}
	if c.Capabilities != nil {
		m := map[string]traffic.ApproachCat{}
		for k, v := range c.Capabilities {
			cat, err := traffic.ParseApproachCat(string(v))
			if err != nil {
				return nil, fmt.Errorf("weather ops: capability %s: %w", k, err)
			}
			m[up(k)] = cat
		}
		c.Capabilities = m
	}
	if c.HoldingFuelMin != nil {
		m := map[string]float64{}
		for k, v := range c.HoldingFuelMin {
			if v < 0 {
				return nil, fmt.Errorf("weather ops: holding fuel %s: %v min", k, v)
			}
			m[up(k)] = v
		}
		c.HoldingFuelMin = m
	}
	if c.DivertIn, err = normalizeDivertIn(c.DivertIn); err != nil {
		return nil, err
	}
	return &c, nil
}

// wxOps is the weather operations of a World: the settings and what they
// make of each airport, worked out every traffic.WxMoveEvery (wxTick), read
// cheaply in between.
type wxOps struct {
	mu  sync.Mutex
	cfg *WeatherOps // nil: none
	// cells: the host's cells as they have moved; gen: the generated
	// weather by airport (mode random), its cells moved too.
	cells   []traffic.WxCell
	gen     map[string]*traffic.WxGenerated
	movedAt time.Time
	tickAt  time.Time
	air     map[string]*wxAirport
	// dev: the crews deviating round a cell, by call sign.
	dev map[string]*wxDev
	// once: lines logged once (a cell on a final).
	once map[string]bool
	// closed: by airport, the runways closed by their surface (RWYCC 0),
	// opened again when it is better: never one the host closed.
	closed map[string][]string
	// scan: the cells moved since the deviations were last looked for.
	scan bool
	// holds: the arrivals held for the weather, by call sign; releasedAt:
	// by airport, the last released (weather_holds.go).
	holds      map[string]*wxHold
	releasedAt map[string]time.Time
	// divIn: the diversions coming in (DivertIn), planned once.
	divIn      []*wxDivFlight
	divPlanned bool
	// apiFrom: airports World.DivertIn made unlandable.
	apiFrom map[string]bool
	// shear: by airport, its wind shear (weather_shear.go); nowAt: the
	// time of the last look or report, what the ATIS reads it at.
	shear map[string]*wxShearAt
	nowAt time.Time
	// gust: by call sign, the gust additive an arrival flies its
	// approach with (weather_shear.go).
	gust map[string]float64
}

// now is the time of the last look or report (x.mu held).
func (x *wxOps) now() time.Time { return x.nowAt }

// wxAirport is an airport's weather operations now.
type wxAirport struct {
	lvp     traffic.LVPTracker
	rvr     map[string]float64 // by runway end
	ceiling float64
	state   map[string]traffic.RunwayState // by runway end, its thirds from it
	inUse   []string                       // the landing ends in use
	said    map[string]string              // the surface last broadcast, by end
	// What keeps every arrival from landing (weather_holds.go): every
	// runway closed by its surface, no runway end within the wind limits,
	// a cell over the field or a final (by landing end, its ID).
	surfaceAll, windOut bool
	cellOver            map[string]string
}

// wxDev is a crew's deviation round a cell.
type wxDev struct {
	cell, side, fix string
	last            airport.LatLon // the last point round it
	rejoin          airport.LatLon
	pos             traffic.Position
	flying          bool // approved and flown
	toldDirect      bool // approved "when able proceed direct"
	done            bool
}

func (k *core) wxOps() *wxOps {
	k.wxOnce.Do(func() { k.wx = &wxOps{} })
	return k.wx
}

// wxops is the World's weather operations (nil in a bare test centre).
func (cc *controlCenter) wxops() *wxOps {
	if cc == nil || cc.core == nil {
		return nil
	}
	return cc.core.wxOps()
}

// SetWeatherOps sets the weather operations (WeatherOps); nil or mode off:
// none, the traffic as without them (runways closed by their surface
// opened again). An error for a mode, level or LVP not known, a cell
// without a radius, a negative RVR or a runway code outside 0–6: nothing
// changes then.
func (w *World) SetWeatherOps(o *WeatherOps) error {
	c, err := o.normalized()
	if err != nil {
		return err
	}
	x := w.st.core.wxOps()
	x.mu.Lock()
	reopen := x.closed
	old := WeatherOps{}
	if x.cfg != nil {
		old = *x.cfg
	}
	x.cfg = c
	// Each airport's state (its LVP phase and hysteresis timers, the
	// surface last said) is kept through a new config, worked out again
	// from it at the next look; turned off, the LVP in force is cancelled
	// (said once) and the state dropped.
	var cancel []string
	if c == nil {
		for icao, a := range x.air {
			if a.lvp.Phase == traffic.LVPInForce {
				cancel = append(cancel, icao)
			}
		}
		sort.Strings(cancel)
		x.air = map[string]*wxAirport{}
	} else if x.air == nil {
		x.air = map[string]*wxAirport{}
	}
	x.cells, x.gen, x.dev, x.once, x.closed = nil, nil, map[string]*wxDev{}, map[string]bool{}, nil
	// Holding for the weather (weather_holds.go): kept through a new
	// config, so a script raising the RVR has them released from the
	// bottom; turned off, the sequence releases them as from any hold. The
	// diversions coming in are planned again only for a new DivertIn.
	if c == nil || x.holds == nil {
		x.holds, x.releasedAt = map[string]*wxHold{}, map[string]time.Time{}
	}
	// Wind shear (weather_shear.go): its reports kept through a new config;
	// turned off, gone, and a runway moved for it the wind's again.
	var unmove [][2]string // airport, the end moved to
	if c == nil {
		for icao, s := range x.shear {
			if s.moved != "" {
				unmove = append(unmove, [2]string{icao, s.moved})
			}
		}
		x.shear, x.gust = nil, nil
	} else {
		for _, s := range x.shear {
			s.genDone, s.gen = false, nil // generated again: the seed or level may be new
		}
	}
	switch {
	case c == nil:
		x.divIn, x.divPlanned, x.apiFrom = nil, false, nil
	case fmt.Sprint(c.DivertIn) != fmt.Sprint(old.DivertIn):
		// The config's planned again; World.DivertIn's kept.
		x.divIn = slices.DeleteFunc(x.divIn, func(f *wxDivFlight) bool { return !f.api })
		x.divPlanned = false
	}
	x.movedAt, x.tickAt, x.scan = time.Time{}, time.Time{}, false
	if c != nil {
		x.cells = slices.Clone(c.Cells)
	}
	x.mu.Unlock()
	sort.Slice(unmove, func(i, j int) bool { return unmove[i][0] < unmove[j][0] })
	for _, m := range unmove {
		if w.st.core.usedRunway(m[0]) == m[1] { // not the host's since
			w.st.core.setUsedRunway(m[0], "")
			w.st.core.log.printf("weather ops %s: off, the runway in use by the wind again", m[0])
		}
	}
	for icao, rs := range reopen {
		for _, r := range rs {
			w.st.core.setClosed(icao, r, false)
		}
	}
	if c == nil {
		w.st.core.log.printf("weather ops: off")
		if cc := w.st.control; cc != nil {
			now := w.Now()
			for _, icao := range cancel {
				cc.log.printf("weather ops %s: LVP %s → %s (weather operations off)", icao, traffic.LVPInForce, traffic.LVPNone)
				cc.wxBroadcast(icao, func(pos traffic.Position, station string) traffic.Transmission {
					return traffic.LVPBroadcast(pos, station, false)
				})
				if cc.atisRefresh != nil {
					cc.atisRefresh(now, icao)
				}
			}
		}
		return nil
	}
	w.st.core.log.printf("weather ops: %s, level %s, %d cells, lvp %s", c.Mode, c.Level, len(c.Cells), c.LVP)
	return nil
}

// WeatherOps is the weather operations set (a copy), nil none.
func (w *World) WeatherOps() *WeatherOps {
	x := w.st.core.wxOps()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return nil
	}
	c := *x.cfg
	return &c
}

// WeatherOpsView is GET /api/weather-ops: the settings and what they make
// of each airport now.
type WeatherOpsView struct {
	WeatherOps
	// Cells: every cell where it is now, the generated ones too.
	CellsNow []traffic.WxCell `json:"cellsNow"`
	// Airports: by ICAO, those with traffic of ours.
	Airports map[string]WxAirportView `json:"airports"`
	// Holds: the arrivals holding for the weather (or diverting from it),
	// with their holding fuel; DivertIns: the diversions coming in.
	Holds     []WxHoldView     `json:"holds"`
	DivertIns []WxDivertInView `json:"divertIns"`
	// WindShearNow: the wind-shear reports standing now.
	WindShearNow []WxShearView `json:"windShearNow"`
}

// WxAirportView is an airport's weather operations now.
type WxAirportView struct {
	LVP         traffic.LVPPhase               `json:"lvp"`
	RVR         map[string]float64             `json:"rvr,omitempty"`
	CeilingFt   float64                        `json:"ceilingFt,omitempty"`
	RunwayState map[string]traffic.RunwayState `json:"runwayState,omitempty"`
	Closed      []string                       `json:"closed,omitempty"` // by their surface
	// Unlandable: what keeps every arrival from landing on the runway in
	// use ("surface", "wind", "cell"; "" nothing); CellOver: by landing
	// end, the cell over the field or its final.
	Unlandable traffic.WxHoldReason `json:"unlandable,omitempty"`
	CellOver   map[string]string    `json:"cellOver,omitempty"`
	// ShearOn: by landing end, the wind shear there now (set, generated,
	// the gusts', or reported); ShearGoArounds: the go-arounds for it;
	// ShearMovedTo: the end the arrivals were moved to for it.
	ShearOn        map[string]traffic.WxShear `json:"shearOn,omitempty"`
	ShearGoArounds int                        `json:"shearGoArounds,omitempty"`
	ShearMovedTo   string                     `json:"shearMovedTo,omitempty"`
}

// WeatherOpsNow is the view of GET /api/weather-ops.
func (w *World) WeatherOpsNow() WeatherOpsView {
	x := w.st.core.wxOps()
	x.mu.Lock()
	defer x.mu.Unlock()
	v := WeatherOpsView{CellsNow: x.allCells(), Airports: map[string]WxAirportView{}}
	if x.cfg != nil {
		v.WeatherOps = *x.cfg
	} else {
		v.Mode = traffic.WxOff
	}
	if v.CellsNow == nil {
		v.CellsNow = []traffic.WxCell{}
	}
	for icao, a := range x.air {
		end := ""
		if len(a.inUse) > 0 {
			end = a.inUse[0]
		}
		av := WxAirportView{LVP: a.lvp.Phase, RVR: a.rvr, CeilingFt: a.ceiling, RunwayState: a.state, Closed: slices.Clone(x.closed[icao]),
			Unlandable: a.airportReason(end), CellOver: a.cellOver}
		if s := x.shear[icao]; s != nil {
			if len(s.cond) > 0 {
				av.ShearOn = maps.Clone(s.cond)
			}
			for _, list := range s.gas {
				av.ShearGoArounds += len(list)
			}
			av.ShearMovedTo = s.moved
		}
		v.Airports[icao] = av
	}
	v.Holds, v.DivertIns = x.holdViews(), x.divertInViews()
	v.WindShearNow = x.shearViews(w.Now())
	return v
}

func registerWeatherOps(mux *http.ServeMux, w *World) {
	// The weather operations (weatherops.go): GET the settings and what they
	// make of each airport, PUT new ones ({"mode": "off"} or null: none).
	mux.HandleFunc("GET /api/weather-ops", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, w.WeatherOpsNow())
	})
	mux.HandleFunc("PUT /api/weather-ops", func(rw http.ResponseWriter, r *http.Request) {
		var o *WeatherOps
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.SetWeatherOps(o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.WeatherOpsNow())
	})
	registerWeatherDivertIn(mux, w)
	registerWeatherShear(mux, w)
}

// allCells is every cell now. x.mu held.
func (x *wxOps) allCells() []traffic.WxCell {
	out := slices.Clone(x.cells)
	icaos := make([]string, 0, len(x.gen))
	for icao := range x.gen {
		icaos = append(icaos, icao)
	}
	sort.Strings(icaos) // in the same order every time: the same seed, the same choices
	for _, icao := range icaos {
		out = append(out, x.gen[icao].Cells...)
	}
	return out
}

// active reports weather operations set.
func (x *wxOps) active() bool {
	if x == nil {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.cfg != nil
}

// lookup is m's value for end at icao: "ICAO END", else "END".
func lookup[V any](m map[string]V, icao, end string) (V, bool) {
	if v, ok := m[strings.ToUpper(icao)+" "+strings.ToUpper(end)]; ok {
		return v, true
	}
	v, ok := m[strings.ToUpper(end)]
	return v, ok
}

// phase is icao's LVP phase; ok false without weather operations.
func (x *wxOps) phase(icao string) (traffic.LVPPhase, bool) {
	if x == nil {
		return traffic.LVPNone, false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return traffic.LVPNone, false
	}
	if a := x.air[strings.ToUpper(icao)]; a != nil {
		return a.lvp.Phase, true
	}
	return traffic.LVPNone, true
}

// apply puts icao's weather operations onto the conditions on final of
// runway end end: LVP as declared, the RVR, the ceiling and the surface
// set. Without weather operations c is left as it is.
func (x *wxOps) apply(icao, end string, c *traffic.ApproachConditions) {
	if x == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return
	}
	c.LVPDeclared = true
	a := x.air[strings.ToUpper(icao)]
	if a == nil {
		return
	}
	c.LVPInForce = a.lvp.Phase == traffic.LVPInForce
	if v := a.rvr[end]; v > 0 {
		c.VisibilityM = v
	}
	if a.ceiling > 0 {
		c.CeilingFt = a.ceiling
	}
	if s, ok := a.state[end]; ok {
		c.Surface = s.Surface()
	}
}

// deviating reports cs flying round a cell (asked, approved, not yet clear).
func (x *wxOps) deviating(cs string) bool {
	if x == nil {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	d := x.dev[cs]
	return d != nil && !d.done
}

// near reports a cell within nm of p (from its edge).
func (x *wxOps) near(p airport.LatLon, nm float64) bool {
	if x == nil {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return false
	}
	for _, c := range x.allCells() {
		if calc.HaversineNM(p.Lat, p.Lon, c.Center.Lat, c.Center.Lon)-c.RadiusNM <= nm {
			return true
		}
	}
	return false
}

// cellsNow is every cell now (nil none).
func (x *wxOps) cellsNow() []traffic.WxCell {
	if x == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return nil
	}
	return x.allCells()
}

// atisOps is what icao's ATIS says of its weather operations: LVP in
// force, the RVR of the landing ends in use below wxRVRReportM, the
// surface of those not dry.
func (x *wxOps) atisOps(icao string) nav.ATISOps {
	var o nav.ATISOps
	if x == nil {
		return o
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return o
	}
	o.WindShear = x.shearATIS(icao, x.now()) // before any traffic there too
	a := x.air[strings.ToUpper(icao)]
	if a == nil {
		return o
	}
	o.LVP = a.lvp.Phase == traffic.LVPInForce
	for _, e := range a.inUse {
		if v := a.rvr[e]; v > 0 && v < wxRVRReportM {
			o.RVR = append(o.RVR, nav.ATISRVR{Runway: e, M: v})
		}
		if s, ok := a.state[e]; ok && s.Worst() < 6 {
			o.Runway = append(o.Runway, atisRunway(e, s))
		}
	}
	return o
}

// wxRVRReportM: the RVR is on the ATIS below this (estimate: ICAO Annex 3
// is not read here).
const wxRVRReportM = 2000.0

func atisRunway(end string, s traffic.RunwayState) nav.ATISRunwayCondition {
	r := nav.ATISRunwayCondition{Runway: end, Codes: s.RWYCC, Braking: s.BrakingSaid()}
	d0, d1, d2 := s.DescriptorOf(0), s.DescriptorOf(1), s.DescriptorOf(2)
	if d0 == d1 && d1 == d2 {
		r.Surface = d0
	} else {
		r.Surface = d0 + ", " + d1 + ", " + d2
	}
	return r
}

// conditionsAt are the conditions on final of runway end end at icao in
// the weather: traffic.ConditionsFrom, with the weather operations on them.
func (cc *controlCenter) conditionsAt(icao string, end airport.RunwayEnd, wx nav.Weather) traffic.ApproachConditions {
	c := traffic.ConditionsFrom(wx, end.Heading)
	cc.wxops().apply(icao, end.Name, &c)
	return c
}

// wxEvery: how often the weather operations are worked out (the cells
// move, the LVP phase and the surface checked).
const wxEvery = traffic.WxMoveEvery

// wxTick works out the weather operations of airports (those with our
// traffic) every wxEvery: the cells moved, each airport's RVR, ceiling,
// LVP phase and runway surface; LVP put in force and cancelled said once
// each, a change of surface broadcast, a runway at RWYCC 0 closed, the
// ATIS a new letter on either. Nothing per frame.
func (cc *controlCenter) wxTick(now time.Time, airports []string) {
	x := cc.wxops()
	if x == nil {
		return
	}
	x.mu.Lock()
	if x.cfg == nil || !x.tickAt.IsZero() && now.Sub(x.tickAt) < wxEvery {
		x.mu.Unlock()
		return
	}
	x.tickAt = now
	cfg := *x.cfg
	// The cells move on in a step.
	if !x.movedAt.IsZero() {
		d := now.Sub(x.movedAt)
		for i := range x.cells {
			x.cells[i] = x.cells[i].Moved(d)
		}
		for _, g := range x.gen {
			for i := range g.Cells {
				g.Cells[i] = g.Cells[i].Moved(d)
			}
		}
	}
	x.movedAt, x.scan, x.nowAt = now, true, now
	x.mu.Unlock()

	var wx *nav.Weather
	if cc.weather != nil {
		wx = cc.weather()
	}
	// Ours, and the airports of our arrivals (holds for the weather there,
	// weather_holds.go).
	icaos := slices.Clone(airports)
	cc.mu.Lock()
	for _, it := range cc.items {
		if it.arr != nil && it.ICAO != "" && !slices.Contains(icaos, strings.ToUpper(it.ICAO)) {
			icaos = append(icaos, strings.ToUpper(it.ICAO))
		}
	}
	cc.mu.Unlock()
	sort.Strings(icaos)
	for _, icao := range icaos {
		icao = strings.ToUpper(icao)
		g, err := cc.graph(icao)
		if err != nil || g == nil {
			continue
		}
		cc.wxAirport(now, cfg, icao, g, wx)
	}
	cc.wxDivertIns(now, cfg, airports)
}

// wxAirport works out one airport (wxTick).
func (cc *controlCenter) wxAirport(now time.Time, cfg WeatherOps, icao string, g *airport.Graph, wx *nav.Weather) {
	x := cc.wxops()
	l := g.Layout
	field := airport.LatLon{Lat: l.Latitude, Lon: l.Longitude}
	var inUse []string
	for _, e := range cc.runwaysInUse(g, true) {
		inUse = append(inUse, e.Name)
	}
	x.mu.Lock()
	gen := x.gen[icao]
	if cfg.Mode == traffic.WxRandom && gen == nil {
		from, kts := 0.0, 0.0
		if wx != nil {
			from, kts = wx.WindDirTrue, wx.WindKts
		}
		gg := traffic.GenerateWx(cfg.Seed, cfg.Level, icao, field, from, kts)
		gen = &gg
		if x.gen == nil {
			x.gen = map[string]*traffic.WxGenerated{}
		}
		x.gen[icao] = gen
		cc.log.printf("weather ops %s: generated (seed %d, %s): %d cells, RVR %.0f m, ceiling %.0f ft", icao, cfg.Seed, cfg.Level, len(gen.Cells), gen.RVRM, gen.CeilingFt)
	}
	a := x.air[icao]
	if a == nil {
		a = &wxAirport{said: map[string]string{}}
		x.air[icao] = a
	}
	a.inUse = inUse
	// RVR, ceiling and surface by end: the host's, else the generated, else
	// the simulator's weather.
	a.rvr, a.state = map[string]float64{}, map[string]traffic.RunwayState{}
	ceil := cfg.CeilingFt
	if ceil <= 0 && gen != nil {
		ceil = gen.CeilingFt
	}
	if ceil <= 0 && wx != nil {
		ceil = wx.CeilingFt
	}
	a.ceiling = ceil
	worstRVR := 0.0
	for _, r := range l.Runways {
		for _, pair := range [][2]airport.RunwayEnd{{r.Primary, r.Secondary}, {r.Secondary, r.Primary}} {
			e, o := pair[0], pair[1]
			rvr, ok := lookup(cfg.RVR, icao, e.Name)
			if !ok && gen != nil && gen.RVRM > 0 {
				rvr, ok = gen.RVRM, true
			}
			if !ok && wx != nil && wx.VisibilityM > 0 {
				rvr, ok = wx.VisibilityM, true // RVR ≈ the visibility: SimConnect reports no RVR
			}
			if ok && rvr > 0 {
				a.rvr[e.Name] = rvr
				if worstRVR == 0 || rvr < worstRVR {
					worstRVR = rvr
				}
			}
			if s, ok := lookup(cfg.RunwayState, icao, e.Name); ok {
				a.state[e.Name] = s
			} else if s, ok := lookup(cfg.RunwayState, icao, o.Name); ok {
				a.state[e.Name] = s.Reversed()
			} else if gen != nil && gen.RunwayOK {
				a.state[e.Name] = gen.Runway
			} else if cfg.Mode == traffic.WxFromSim && wx != nil {
				if s, ok := traffic.RunwayStateFrom(traffic.ConditionsFrom(*wx, e.Heading).Surface); ok {
					a.state[e.Name] = s
				}
			}
		}
	}
	before := a.lvp.Phase
	var changed bool
	switch cfg.LVP {
	case traffic.LVPOn:
		changed = a.lvp.Set(traffic.LVPInForce)
	case traffic.LVPOff:
		changed = a.lvp.Set(traffic.LVPNone)
	default:
		changed = a.lvp.Update(now, worstRVR, ceil)
	}
	after := a.lvp.Phase
	// The surface of the ends in use, broadcast on a change.
	type say struct{ end, text string }
	var surface []say
	for _, e := range inUse {
		s, ok := a.state[e]
		text := ""
		if ok && s.Worst() < 6 {
			text = s.Said(e)
		}
		if text != a.said[e] {
			if text != "" {
				surface = append(surface, say{e, text})
			}
			a.said[e] = text
		}
	}
	// A runway at RWYCC 0 on a third is closed; better again, opened.
	var closeNow, openNow []string
	for _, r := range l.Runways {
		s1, ok1 := a.state[r.Primary.Name]
		s2, ok2 := a.state[r.Secondary.Name]
		shut := ok1 && s1.Closed() || ok2 && s2.Closed()
		was := slices.Contains(x.closed[icao], r.Name())
		switch {
		case shut && !was:
			if x.closed == nil {
				x.closed = map[string][]string{}
			}
			x.closed[icao] = append(x.closed[icao], r.Name())
			closeNow = append(closeNow, r.Name())
		case !shut && was:
			x.closed[icao] = slices.DeleteFunc(x.closed[icao], func(s string) bool { return s == r.Name() })
			openNow = append(openNow, r.Name())
		}
	}
	// A cell over the field or a final: the arrivals to it hold
	// (weather_holds.go); logged once a cell.
	var overField []string
	a.cellOver = wxOnFinalCells(l, x.allCells())
	for _, id := range a.cellOver {
		if k := icao + " field " + id; !x.once[k] {
			x.once[k] = true
			overField = append(overField, id)
		}
	}
	sort.Strings(overField)
	overField = slices.Compact(overField)
	x.mu.Unlock()

	for _, r := range closeNow {
		cc.core.setClosed(icao, r, true)
		cc.log.printf("weather ops %s: runway %s closed, its surface RWYCC 0", icao, r)
	}
	for _, r := range openNow {
		cc.core.setClosed(icao, r, false)
		cc.log.printf("weather ops %s: runway %s open again, its surface better", icao, r)
	}
	for _, id := range overField {
		cc.log.printf("weather ops %s: cell %s over the field or a final: arrivals to it hold", icao, id)
	}
	// Nothing lands: every runway closed by its surface, or none within
	// the wind limits (weather_holds.go).
	surfaceAll := len(cc.core.closed(icao)) > 0 && cc.core.allClosed(l)
	windOut := wxWindOut(l, wx, cc.core.closed(icao))
	x.mu.Lock()
	wasWind := a.windOut
	a.surfaceAll, a.windOut = surfaceAll && len(x.closed[icao]) > 0, windOut
	x.mu.Unlock()
	if windOut != wasWind {
		cc.log.printf("weather ops %s: wind outside the limits on every runway: %v", icao, windOut)
	}
	newInfo := len(surface) > 0
	if changed {
		cc.log.printf("weather ops %s: LVP %s → %s (RVR %.0f m, ceiling %.0f ft)", icao, before, after, worstRVR, ceil)
		switch {
		case after == traffic.LVPPreparing && before == traffic.LVPNone:
			// CAAP 44 §8.4: vehicles withdrawn, the ILS sensitive area cleared;
			// departures hold at the ILS holding points from now on.
			cc.log.printf("weather ops %s: LVP preparation: ILS sensitive areas cleared, departures to the ILS holding points", icao)
		case after == traffic.LVPInForce:
			cc.wxBroadcast(icao, func(pos traffic.Position, station string) traffic.Transmission {
				return traffic.LVPBroadcast(pos, station, true)
			})
			newInfo = true
		case before == traffic.LVPInForce:
			cc.wxBroadcast(icao, func(pos traffic.Position, station string) traffic.Transmission {
				return traffic.LVPBroadcast(pos, station, false)
			})
			newInfo = true
		}
	}
	for _, s := range surface {
		tx := traffic.RunwayConditionBroadcast(traffic.PosTower, cc.stationName(icao, traffic.PosTower), s.end, s.text)
		cc.radio.Transmit(icao, tx)
	}
	if newInfo && cc.atisRefresh != nil {
		cc.atisRefresh(now, icao)
	}
	cc.shearLook(now, cfg, icao, g, wx, inUse)
}

// wxFinalNM: a cell this near the field (beyond its radius and the
// terminal margin) lies over the final (estimate: a final of 10 NM).
const wxFinalNM = 10.0

// wxFinalOffNM: a fix this near the final's extended centreline is on the
// final (traffic's finalFixOffNM).
const wxFinalOffNM = 1.0

// wxBroadcast says an all-stations call on the tower's and approach's
// frequencies at icao (CAP 493 S2 Ch1 §6B: the pilots told).
func (cc *controlCenter) wxBroadcast(icao string, tx func(pos traffic.Position, station string) traffic.Transmission) {
	for _, pos := range []traffic.Position{traffic.PosTower, traffic.PosApproach} {
		cc.radio.Transmit(icao, tx(pos, cc.stationName(icao, pos)))
	}
}

// stationName is position pos at icao as said ("Ruzyne Tower").
func (cc *controlCenter) stationName(icao string, pos traffic.Position) string {
	name, _ := cc.stationOf(icao, pos)
	return name
}

// wxMargin is the margin round cell for a flight of airport field.
func wxMargin(field airport.LatLon) func(traffic.WxCell) float64 {
	return func(c traffic.WxCell) float64 {
		return traffic.WxMarginNM(calc.HaversineNM(field.Lat, field.Lon, c.Center.Lat, c.Center.Lon))
	}
}

// wxFieldOf is it's airport's reference point.
func (cc *controlCenter) wxFieldOf(icao string) (airport.LatLon, bool) {
	g, err := cc.graph(icao)
	if err != nil || g == nil {
		return airport.LatLon{}, false
	}
	return airport.LatLon{Lat: g.Layout.Latitude, Lon: g.Layout.Longitude}, true
}

// wxPathClear reports a path clear of every cell (with the margins of a
// flight of icao).
func (cc *controlCenter) wxPathClear(icao string, path []airport.LatLon) bool {
	cells := cc.wxops().cellsNow()
	if len(cells) == 0 {
		return true
	}
	field, ok := cc.wxFieldOf(icao)
	if !ok {
		return true
	}
	return !traffic.WxPathHits(path, cells, wxMargin(field))
}

// weatherDeviations has our airborne crews fly round the cells (Airbus
// SF#22, CAP 493 S1 Ch6 §17A): a route meeting a cell within
// traffic.WxDecideNM, the crew asks to deviate (upwind side), the
// controller approves (when able direct to the first fix clear of it) or
// for traffic offers the other side, the aircraft flies round on its own
// navigation and, clear of weather, says so and is sent on. Arrivals on
// their STAR and departures handed over; the player's are theirs. Looked
// for when the cells have moved (every traffic.WxMoveEvery); those round
// one followed at every look.
func (w *conflictWatch) weatherDeviations(now time.Time, aircraft []traffic.TrackedAircraft, opts traffic.ConflictOptions) {
	cc := w.s.cc
	x := cc.wxops()
	if !x.active() {
		return
	}
	x.mu.Lock()
	scan := x.scan
	x.scan = false
	x.mu.Unlock()
	cells := x.cellsNow()
	for _, a := range aircraft {
		if !a.Ours || a.OnGround {
			continue
		}
		it := cc.byTail(a.Tail)
		if it == nil || it.object() != a.ObjectID || it.gates.Load() || it.tcasRA.Load() {
			continue
		}
		x.mu.Lock()
		d := x.dev[a.Tail]
		x.mu.Unlock()
		if d != nil {
			if !d.done && d.flying {
				w.wxProgress(it, a, d)
			}
			continue
		}
		if !scan || len(cells) == 0 {
			continue
		}
		w.wxLook(now, it, a, cells, aircraft, opts)
	}
}

// wxRoute is it's route ahead with its heights, and the named fixes on it;
// ok false when it is not flying one to deviate from.
func (w *conflictWatch) wxRoute(it *controlled, a traffic.TrackedAircraft) (route []airport.LatLon, alts []float64, fixes []airFix, ok bool) {
	var plan []traffic.RoutePoint
	switch {
	case it.arr != nil && it.arr.State() == traffic.ArrivalApproaching:
		plan = it.arr.ProcedurePlan()
		names := it.arr.FixesAhead()
		it.mu.Lock()
		for _, f := range it.fixes {
			if slices.Contains(names, f.Ident) {
				fixes = append(fixes, f)
			}
		}
		it.mu.Unlock()
	case it.dep != nil:
		plan = it.dep.ClimbPlan(a.Position)
		it.mu.Lock()
		own := it.fixes
		it.mu.Unlock()
		for _, p := range plan {
			route = append(route, p.Position)
		}
		fixes = fixesAhead(own, route)
		route = nil
	default:
		return nil, nil, nil, false
	}
	if len(plan) == 0 {
		return nil, nil, nil, false
	}
	for _, p := range plan {
		route = append(route, p.Position)
		alts = append(alts, p.AltFt)
	}
	return route, alts, fixes, true
}

// wxLook asks for a deviation round the first cell on it's way, when it is
// near enough to decide (weatherDeviations).
func (w *conflictWatch) wxLook(now time.Time, it *controlled, a traffic.TrackedAircraft, cells []traffic.WxCell, aircraft []traffic.TrackedAircraft, opts traffic.ConflictOptions) {
	cc := w.s.cc
	x := cc.wxops()
	route, alts, fixes, ok := w.wxRoute(it, a)
	if !ok {
		return
	}
	field, ok := cc.wxFieldOf(it.ICAO)
	if !ok {
		return
	}
	margin := wxMargin(field)
	hit, ok := traffic.WxRouteHit(a.Position, route, append([]float64{a.AltFt}, alts...), cells, margin)
	if !ok || hit.AheadNM > traffic.WxDecideNM {
		return
	}
	cell := cells[hit.Cell]
	m := margin(cell)
	// The first fix clear of it past where the route leaves it.
	along := func(p airport.LatLon) float64 {
		best, at, sum, prev := math.Inf(1), 0.0, 0.0, a.Position
		for _, q := range route {
			sum += calc.HaversineNM(prev.Lat, prev.Lon, q.Lat, q.Lon)
			prev = q
			if d := calc.HaversineNM(p.Lat, p.Lon, q.Lat, q.Lon); d < best {
				best, at = d, sum
			}
		}
		return at
	}
	// An arrival rejoins its STAR, not its final (a fix on the final's
	// centreline: the turn onto it is the approach's).
	onFinal := func(airport.LatLon) bool { return false }
	if it.arr != nil {
		it.mu.Lock()
		rwy := it.view.Runway
		it.mu.Unlock()
		if g, err := cc.graph(it.ICAO); err == nil && g != nil {
			if _, e, ok := g.Layout.RunwayEnd(rwy); ok {
				t := e.Threshold
				fLat, fLon := calc.DisplaceByHeading(t.Lat, t.Lon, math.Mod(e.Heading+180, 360), 30*1852)
				onFinal = func(p airport.LatLon) bool {
					return math.Abs(calc.CrossTrackMeters(t.Lat, t.Lon, fLat, fLon, p.Lat, p.Lon))/1852 <= wxFinalOffNM &&
						calc.AlongTrackMeters(t.Lat, t.Lon, fLat, fLon, p.Lat, p.Lon) > 0
				}
			}
		}
	}
	var rejoin *airFix
	for i := range fixes {
		f := fixes[i]
		if onFinal(f.LatLon) {
			continue
		}
		if along(f.LatLon) >= hit.ExitNM-0.5 && calc.HaversineNM(f.Lat, f.Lon, cell.Center.Lat, cell.Center.Lon) > (cell.RadiusNM+m)*1.1 {
			rejoin = &fixes[i]
			break
		}
	}
	key := it.Tail + " " + cell.ID
	if rejoin == nil {
		x.mu.Lock()
		first := !x.once[key]
		x.once[key] = true
		x.mu.Unlock()
		if first {
			cc.log.printf("%-6s weather: cell %s on its way with no fix clear of it before the final", it.Tail, cell.ID)
		}
		return
	}
	from, kts := 0.0, 0.0
	if cc.weather != nil {
		if wx := cc.weather(); wx != nil {
			from, kts = wx.WindDirTrue, wx.WindKts
		}
	}
	clear := func(p []airport.LatLon) bool { return !traffic.WxPathHits(p, cells, margin) }
	det, ok := traffic.PlanWxDetour(a.Position, rejoin.LatLon, cell, m, from, kts, clear)
	if !ok {
		x.mu.Lock()
		first := !x.once[key]
		x.once[key] = true
		x.mu.Unlock()
		if first {
			cc.log.printf("%-6s weather: no way round cell %s to %s", it.Tail, cell.ID, rejoin.Ident)
		}
		return
	}
	pos := traffic.PosApproach
	it.mu.Lock()
	switch it.atc {
	case traffic.PosCenter, traffic.PosDeparture, traffic.PosApproach:
		pos = it.atc
	default:
		if it.dep != nil {
			pos = traffic.PosDeparture
		}
	}
	it.mu.Unlock()
	d := &wxDev{cell: cell.ID, side: det.Side, fix: rejoin.Ident, rejoin: rejoin.LatLon, pos: pos, last: det.Via[len(det.Via)-1]}
	x.mu.Lock()
	x.dev[it.Tail] = d
	x.mu.Unlock()
	cs := it.Tail
	magVar := cc.magVar(it.ICAO)
	if it.dep != nil {
		hdg := traffic.HeadingSaid(calc.BearingDegrees(a.Position.Lat, a.Position.Lon, det.Via[0].Lat, det.Via[0].Lon), magVar)
		cc.log.printf("%-6s weather: cell %s %.0f NM ahead, request heading %s (%s side, rejoining at %s)", cs, cell.ID, hit.AheadNM, hdg, det.Side, rejoin.Ident)
		it.say(traffic.RequestWeatherHeading(pos, cs, hdg))
	} else {
		cc.log.printf("%-6s weather: cell %s %.0f NM ahead, request deviation %s of track (%.1f NM round, %.1f direct, rejoining at %s)", cs, cell.ID, hit.AheadNM, det.Side, det.LengthNM, det.DirectNM, rejoin.Ident)
		it.say(traffic.RequestDeviation(pos, cs, det.Side))
	}
	it.call(pos, prioApproach, func() { w.wxAnswer(it, a, d, det, cell, m, from, kts, clear, aircraft, opts) })
}

// wxAnswer is the controller's answer to a crew asking to deviate
// (CAP 493 S1 Ch6 §17A.3: accommodated with the traffic in mind, else an
// alternative offered): approved, the way round clear of traffic, "when
// able proceed direct" its fix; for traffic the other side if that is
// clear; neither, approved all the same ("advise clear of weather"): the
// weather is the crew's to avoid. The way flown is the arrival's route
// (DeviateVia) or the departure's (Reroute), so every plan sees it.
func (w *conflictWatch) wxAnswer(it *controlled, a traffic.TrackedAircraft, d *wxDev, det traffic.WxDetour, cell traffic.WxCell, m, from, kts float64, clear func([]airport.LatLon) bool, aircraft []traffic.TrackedAircraft, opts traffic.ConflictOptions) {
	cc := w.s.cc
	x := cc.wxops()
	cs := it.Tail
	it.mu.Lock()
	pos := it.view.Position
	alt := it.view.AltFt
	gs := it.view.GroundSpeed
	it.mu.Unlock()
	if pos == (airport.LatLon{}) {
		pos = a.Position
	}
	if alt == 0 {
		alt = a.AltFt
	}
	path := func(t traffic.WxDetour) []airport.LatLon {
		return append(append([]airport.LatLon{pos}, t.Via...), d.rejoin)
	}
	chosen, unable := det, ""
	traffOK := traffic.PathClear(a, path(det), aircraft, opts)
	if !traffOK {
		l, r, ok := traffic.WxSides(pos, d.rejoin, cell, m)
		other := l
		if det.Side == "left" {
			other = r
		}
		if ok && clear(path(other)) && traffic.PathClear(a, path(other), aircraft, opts) {
			chosen, unable = other, det.Side
		}
	}
	magVar := cc.magVar(it.ICAO)
	hdgTrue := calc.BearingDegrees(pos.Lat, pos.Lon, chosen.Via[0].Lat, chosen.Via[0].Lon)
	hdg := traffic.HeadingSaid(hdgTrue, magVar)
	turn := traffic.TurnTo(a.Heading, hdgTrue)
	var err error
	if it.arr != nil {
		err = cc.do(func() error { return it.arr.DeviateVia(chosen.Via, d.fix) })
	} else {
		err = cc.do(func() error { return w.wxDepartureReroute(it, pos, alt, gs, chosen.Via, d.rejoin) })
	}
	if err != nil {
		cc.log.printf("%-6s weather: deviation not flown: %v", cs, err)
		x.mu.Lock()
		d.done = true
		x.mu.Unlock()
		it.say(traffic.Acknowledge(d.pos, cs))
		return
	}
	if it.arr != nil {
		if r := it.arr.ProcedureRoute(); len(r) > 0 {
			it.mu.Lock()
			it.approach = r
			it.mu.Unlock()
		}
	}
	x.mu.Lock()
	d.flying, d.side, d.last = true, chosen.Side, chosen.Via[len(chosen.Via)-1]
	x.mu.Unlock()
	switch {
	case it.dep != nil:
		cc.log.printf("%-6s weather: heading %s round cell %s, %s side", cs, hdg, d.cell, chosen.Side)
		it.say(traffic.WeatherHeading(d.pos, cs, turn, hdg))
	case unable != "":
		cc.log.printf("%-6s weather: deviation %s unable for traffic, %s side instead, heading %s", cs, unable, chosen.Side, hdg)
		it.say(traffic.DeviationUnable(d.pos, cs, unable, turn, hdg))
	case traffOK:
		x.mu.Lock()
		d.toldDirect = true
		x.mu.Unlock()
		cc.log.printf("%-6s weather: deviation %s approved, when able direct %s", cs, chosen.Side, d.fix)
		it.say(traffic.DeviationApproved(d.pos, cs, chosen.Side, d.fix))
	default:
		cc.log.printf("%-6s weather: deviation %s approved, traffic about: advise clear of weather", cs, chosen.Side)
		it.say(traffic.DeviationApproved(d.pos, cs, chosen.Side, ""))
	}
}

// wxDepartureReroute flies a departure handed over round a cell: from pos
// through via to the rejoin point on its climb, on along it from there,
// climbing on the way round to the height planned there.
func (w *conflictWatch) wxDepartureReroute(it *controlled, pos airport.LatLon, altFt, kts float64, via []airport.LatLon, rejoin airport.LatLon) error {
	plan := it.dep.ClimbPlan(pos)
	at, best := -1, math.Inf(1)
	for i, p := range plan {
		if d := calc.HaversineNM(rejoin.Lat, rejoin.Lon, p.Position.Lat, p.Position.Lon); d < best {
			at, best = i, d
		}
	}
	if at < 0 || best > 2 {
		return fmt.Errorf("the rejoin point is not on its climb")
	}
	to := plan[at]
	route := []traffic.RoutePoint{{Position: pos, AltFt: altFt, Kts: kts}}
	for i, p := range via {
		k := float64(i+1) / float64(len(via)+1)
		route = append(route, traffic.RoutePoint{Position: p, AltFt: altFt + (math.Max(to.AltFt, altFt)-altFt)*k, Kts: to.Kts})
	}
	return it.dep.Reroute(append(route, plan[at:]...))
}

// wxClearNM: within this of the last point round the cell (or past it),
// the crew is clear of weather (estimate).
const wxClearNM = 2.0

// wxProgress has a crew round its cell report clear of weather and be sent
// on: "clear of weather, proceeding direct …" when approved so, else
// "clear of weather" and the controller's "proceed direct …".
func (w *conflictWatch) wxProgress(it *controlled, a traffic.TrackedAircraft, d *wxDev) {
	cc := w.s.cc
	x := cc.wxops()
	p := a.Position
	toLast := calc.HaversineNM(p.Lat, p.Lon, d.last.Lat, d.last.Lon)
	past := calc.HaversineNM(p.Lat, p.Lon, d.rejoin.Lat, d.rejoin.Lon) < calc.HaversineNM(d.last.Lat, d.last.Lon, d.rejoin.Lat, d.rejoin.Lon)
	if toLast > wxClearNM && !past {
		return
	}
	x.mu.Lock()
	d.done = true
	told := d.toldDirect
	x.mu.Unlock()
	cs := it.Tail
	if told {
		cc.log.printf("%-6s weather: clear of weather, proceeding direct %s", cs, d.fix)
		it.say(traffic.ClearOfWeather(d.pos, cs, d.fix))
		return
	}
	cc.log.printf("%-6s weather: clear of weather", cs)
	it.say(traffic.ClearOfWeather(d.pos, cs, ""))
	if d.fix == "" {
		it.call(d.pos, prioApproach, func() { it.say(traffic.Acknowledge(d.pos, cs)) })
		return
	}
	it.call(d.pos, prioApproach, func() { it.say(traffic.WeatherDirect(d.pos, cs, d.fix)) })
}
