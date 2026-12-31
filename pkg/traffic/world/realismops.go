package world

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Realism extras (docs/traffic-realism.md): a noise-abatement runway
// preferred at night (UK CAA CAP 493 S2 Ch1 §23A), transmissions blocked
// by two stations at once (CAP 413 §2.79–2.81) and crews asking for a
// longer runway (CAP 493 §23A.4 (4)). Opt-in: with none set (nil, or mode
// off) the traffic is exactly as without them. The rules are traffic's
// (realism.go, radio_blocked.go) and nav's (RunwayLimits.NoiseDeparture).

// RealismOps is the realism extras a host or game sets (SetRealismOps, PUT
// /api/realism-ops). Every item set overrides the mode on its own.
type RealismOps struct {
	Mode traffic.RealismMode `json:"mode"`
	// Level: the shares of mode random: fun, standard ("" too) or
	// simulation.
	Level traffic.WxLevel `json:"level,omitempty"`
	// Seed: the same seed, the same blocks and requests.
	Seed uint64 `json:"seed,omitempty"`
	// Noise: by airport, its noise-abatement runways and their night. In
	// either mode only where set: no airport's are known otherwise.
	Noise map[string]NoiseRunways `json:"noise,omitempty"`
	// BlockedCrews: the share of crew calls made over another crew's call
	// that block (§2.80); nil: traffic.BlockedCrewShare by the level in
	// mode random, none in scripted.
	BlockedCrews *float64 `json:"blockedCrews,omitempty"`
	// BlockedController: the share of clearances blocked for their crew
	// (§2.81); nil: traffic.BlockedControllerShare (random), none
	// (scripted).
	BlockedController *float64 `json:"blockedController,omitempty"`
	// LongerRunway: the share of departures with a reason that ask for a
	// longer runway; nil: traffic.LongerRunwayShare (random), none
	// (scripted).
	LongerRunway *float64 `json:"longerRunway,omitempty"`
	// LongerRunwayFlights: call signs whose crew asks for a longer runway
	// where one is there, with a reason or not.
	LongerRunwayFlights []string `json:"longerRunwayFlights,omitempty"`
}

// NoiseRunways are an airport's runway ends nominated for noise abatement
// (§23A.1), in order, preferred From to Until (UTC, "HH:MM"; both "":
// traffic.NoiseNightFrom to NoiseNightUntil, an estimate) while their
// crosswind and tailwind, gusts included, are within MaxCrosswindKts and
// MaxTailwindKts (0: 15 and 5 kt, §23A.3). Arrival nil: the Departure
// ends; empty: none. An arrival end only with glide path guidance (an ILS,
// a PAPI or an approach procedure to it, §23A.2).
type NoiseRunways struct {
	Departure       []string `json:"departure,omitempty"`
	Arrival         []string `json:"arrival"`
	From            string   `json:"from,omitempty"`
	Until           string   `json:"until,omitempty"`
	MaxCrosswindKts float64  `json:"maxCrosswindKts,omitempty"`
	MaxTailwindKts  float64  `json:"maxTailwindKts,omitempty"`
	from, until     int
}

// normalized is o checked and tidied, nil when it does nothing.
func (o *RealismOps) normalized() (*RealismOps, error) {
	if o == nil {
		return nil, nil
	}
	c := *o
	var err error
	if c.Mode, err = traffic.ParseRealismMode(string(c.Mode)); err != nil {
		return nil, err
	}
	if !c.Mode.Active() {
		return nil, nil
	}
	if c.Level, err = traffic.ParseWxLevel(string(c.Level)); err != nil {
		return nil, err
	}
	for name, p := range map[string]*float64{"blockedCrews": c.BlockedCrews, "blockedController": c.BlockedController, "longerRunway": c.LongerRunway} {
		if p != nil && (*p < 0 || *p > 1 || math.IsNaN(*p)) {
			return nil, fmt.Errorf("realism ops: %s %v: 0 to 1", name, *p)
		}
	}
	if c.Noise != nil {
		m := map[string]NoiseRunways{}
		for icao, n := range c.Noise {
			icao = strings.ToUpper(strings.TrimSpace(icao))
			if n, err = n.normalized(icao); err != nil {
				return nil, err
			}
			m[icao] = n
		}
		c.Noise = m
	}
	fl := make([]string, 0, len(c.LongerRunwayFlights))
	for _, cs := range c.LongerRunwayFlights {
		if cs = strings.ToUpper(strings.TrimSpace(cs)); cs != "" {
			fl = append(fl, cs)
		}
	}
	c.LongerRunwayFlights = fl
	return &c, nil
}

func (n NoiseRunways) normalized(icao string) (NoiseRunways, error) {
	ends := func(in []string) []string {
		if in == nil {
			return nil
		}
		out := []string{}
		for _, e := range in {
			if e = strings.ToUpper(strings.TrimSpace(e)); e != "" {
				out = append(out, e)
			}
		}
		return out
	}
	n.Departure, n.Arrival = ends(n.Departure), ends(n.Arrival)
	if len(n.Departure) == 0 && len(n.Arrival) == 0 {
		return n, fmt.Errorf("realism ops: noise %s: no runway", icao)
	}
	from, until := n.From, n.Until
	if from == "" && until == "" {
		from, until = traffic.NoiseNightFrom, traffic.NoiseNightUntil
	}
	var err error
	if n.from, err = traffic.ParseClock(from); err != nil {
		return n, fmt.Errorf("realism ops: noise %s from: %w", icao, err)
	}
	if n.until, err = traffic.ParseClock(until); err != nil {
		return n, fmt.Errorf("realism ops: noise %s until: %w", icao, err)
	}
	n.From, n.Until = from, until
	if n.MaxCrosswindKts < 0 || n.MaxTailwindKts < 0 {
		return n, fmt.Errorf("realism ops: noise %s: wind limits below 0", icao)
	}
	return n, nil
}

// share is p, or by the level f in mode random, else none.
func (c *RealismOps) share(p *float64, f func(traffic.WxLevel) float64) float64 {
	switch {
	case p != nil:
		return *p
	case c.Mode == traffic.RealismRandom:
		return f(c.Level)
	}
	return 0
}

// realismOps is the realism extras of a World.
type realismOps struct {
	mu  sync.Mutex
	cfg *RealismOps // never changed once set: replaced whole
	// asks: the longer-runway requests made, the latest last.
	asks []LongerRunwayAsk
	// procs: by airport, its procedures (setProcedures): an approach to an
	// end is glide path guidance for a noise arrival end.
	procs map[string]airport.Procedures
	// clock: the traffic's clock (the simulator's time) once connected.
	clock atomic.Pointer[traffic.SimClock]
}

// longerAsksKept: the most longer-runway requests kept for the view.
const longerAsksKept = 200

// LongerRunwayAsk is a crew's request for a longer runway and its answer.
type LongerRunwayAsk struct {
	Callsign string    `json:"callsign"`
	Airport  string    `json:"airport"`
	From     string    `json:"from"`
	Runway   string    `json:"runway"`
	Reason   string    `json:"reason"`
	At       time.Time `json:"at"`
	// Answer: "given", "unable", "" none yet.
	Answer string `json:"answer,omitempty"`
}

func (k *core) realism() *realismOps {
	k.realismOnce.Do(func() { k.realismX = &realismOps{} })
	return k.realismX
}

// config is the realism extras in force, nil none.
func (x *realismOps) config() *RealismOps {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.cfg
}

// now is the traffic's time: the simulator's once connected.
func (x *realismOps) now() time.Time {
	if c := x.clock.Load(); c != nil {
		return c.Now()
	}
	return traffic.Now()
}

// noteProcedures keeps icao's procedures p.
func (x *realismOps) noteProcedures(icao string, p airport.Procedures) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.procs == nil {
		x.procs = map[string]airport.Procedures{}
	}
	x.procs[strings.ToUpper(icao)] = p
}

// SetRealismOps sets the realism extras (RealismOps); nil or mode off:
// none, the traffic as without them. An error for a mode, level, share,
// time or wind limit not known: nothing changes then.
func (w *World) SetRealismOps(o *RealismOps) error {
	c, err := o.normalized()
	if err != nil {
		return err
	}
	x := w.st.core.realism()
	x.mu.Lock()
	x.cfg = c
	if c == nil {
		x.asks = nil
	}
	x.mu.Unlock()
	if c == nil {
		w.st.core.log.printf("realism ops: off")
	} else {
		w.st.core.log.printf("realism ops: %s, level %s, noise at %d airports", c.Mode, c.Level, len(c.Noise))
	}
	w.st.mu.Lock()
	cc := w.st.control
	w.st.mu.Unlock()
	if cc != nil {
		cc.realismRadio()
	}
	return nil
}

// RealismOps is the realism extras set, nil none.
func (w *World) RealismOps() *RealismOps {
	c := w.st.core.realism().config()
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// RealismOpsView is GET /api/realism-ops: the settings, the noise runways
// in force now and the longer-runway requests.
type RealismOpsView struct {
	RealismOps
	NoiseNow     []NoiseNowView    `json:"noiseNow"`
	LongerAsks   []LongerRunwayAsk `json:"longerRunwayAsks"`
	SharesInUse  RealismShares     `json:"sharesInUse"`
	NoiseDefault string            `json:"noiseDefaultNight"`
}

// RealismShares are the shares in force (the host's or the level's).
type RealismShares struct {
	BlockedCrews      float64 `json:"blockedCrews"`
	BlockedController float64 `json:"blockedController"`
	LongerRunway      float64 `json:"longerRunway"`
}

// NoiseNowView is an airport's noise runways now: Night, its window in
// force; Departure and Arrival the ends nominated then (arrivals with glide
// path guidance), each used while within its wind limits.
type NoiseNowView struct {
	ICAO      string   `json:"icao"`
	Night     bool     `json:"night"`
	Departure []string `json:"departure,omitempty"`
	Arrival   []string `json:"arrival,omitempty"`
}

// RealismOpsNow is the view of GET /api/realism-ops.
func (w *World) RealismOpsNow() RealismOpsView {
	k := w.st.core
	x := k.realism()
	x.mu.Lock()
	c := x.cfg
	asks := slices.Clone(x.asks)
	x.mu.Unlock()
	v := RealismOpsView{NoiseNow: []NoiseNowView{}, LongerAsks: asks, NoiseDefault: traffic.NoiseNightFrom + "-" + traffic.NoiseNightUntil}
	if v.LongerAsks == nil {
		v.LongerAsks = []LongerRunwayAsk{}
	}
	if c == nil {
		v.Mode = traffic.RealismOff
		return v
	}
	v.RealismOps = *c
	v.SharesInUse = RealismShares{c.share(c.BlockedCrews, traffic.BlockedCrewShare), c.share(c.BlockedController, traffic.BlockedControllerShare),
		c.share(c.LongerRunway, traffic.LongerRunwayShare)}
	icaos := make([]string, 0, len(c.Noise))
	for icao := range c.Noise {
		icaos = append(icaos, icao)
	}
	slices.Sort(icaos)
	for _, icao := range icaos {
		nv := NoiseNowView{ICAO: icao}
		var r nav.RunwayLimits
		l, _ := w.st.cache.Layout(icao)
		if k.noiseLimits(l, icao, &r) {
			nv.Night, nv.Departure, nv.Arrival = true, r.NoiseDeparture, r.NoiseArrival
		}
		v.NoiseNow = append(v.NoiseNow, nv)
	}
	return v
}

func registerRealismOps(mux *http.ServeMux, w *World) {
	// The realism extras (realismops.go): GET the settings and what they
	// did, PUT new ones ({"mode": "off"} or null: none).
	mux.HandleFunc("GET /api/realism-ops", func(rw http.ResponseWriter, r *http.Request) {
		writeJSON(rw, w.RealismOpsNow())
	})
	mux.HandleFunc("PUT /api/realism-ops", func(rw http.ResponseWriter, r *http.Request) {
		var o *RealismOps
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.SetRealismOps(o); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.RealismOpsNow())
	})
}

// noiseLimits puts icao's noise runways in force now into r (nav's
// RunwayLimits.NoiseDeparture): none outside their window, none with the
// runway made the one in use (ChangeNow, a supervisor's choice), and an
// arrival end only with glide path guidance (§23A.2). It reports whether
// the window is in force. The wind limits of r are never changed.
func (k *core) noiseLimits(l *airport.Layout, icao string, r *nav.RunwayLimits) bool {
	x := k.realism()
	x.mu.Lock()
	cfg := x.cfg
	p, hasProcs := x.procs[strings.ToUpper(icao)]
	x.mu.Unlock()
	if cfg == nil || r.ChangeNow {
		return false
	}
	n, ok := cfg.Noise[strings.ToUpper(icao)]
	if !ok || !traffic.InWindow(x.now(), n.from, n.until) {
		return false
	}
	arr := n.Arrival
	if arr == nil {
		arr = n.Departure
	}
	var guided []string
	for _, e := range arr {
		if glidePathGuided(l, e, p, hasProcs) {
			guided = append(guided, e)
		}
	}
	r.NoiseDeparture, r.NoiseArrival = slices.Clone(n.Departure), guided
	r.NoiseMaxCrosswindKts, r.NoiseMaxTailwindKts = n.MaxCrosswindKts, n.MaxTailwindKts
	return true
}

// glidePathGuided reports glide path guidance to runway end name (§23A.2:
// "visual or instrument"): an ILS or a PAPI in the layout, or an approach
// procedure to it (taken as guided; estimate: the data does not say which
// approaches have vertical guidance).
func glidePathGuided(l *airport.Layout, name string, p airport.Procedures, hasProcs bool) bool {
	if hasProcs && len(p.ApproachesFor(name)) > 0 {
		return true
	}
	if l == nil {
		return false
	}
	_, e, ok := l.RunwayEnd(name)
	return ok && (e.ILS != "" || e.Lights != nil && e.Lights.PAPI != nil)
}

// realismRadio sets the radio's blocked transmissions from the realism
// extras: none when off.
func (cc *controlCenter) realismRadio() {
	k := cc.core
	cfg := k.realism().config()
	if cfg == nil {
		cc.radio.SetBlocking(nil)
		return
	}
	shareOf := func(pick func(c *RealismOps) *float64, f func(traffic.WxLevel) float64) func(string) float64 {
		return func(string) float64 {
			c := k.realism().config()
			if c == nil {
				return 0
			}
			return c.share(pick(c), f)
		}
	}
	cc.radio.SetBlocking(&traffic.RadioBlocking{Seed: cfg.Seed,
		Crews:      shareOf(func(c *RealismOps) *float64 { return c.BlockedCrews }, traffic.BlockedCrewShare),
		Controller: shareOf(func(c *RealismOps) *float64 { return c.BlockedController }, traffic.BlockedControllerShare),
		StationOf:  func(icao string, pos traffic.Position) string { n, _ := cc.stationOf(icao, pos); return n },
		// Nothing blocked on a station a player works, nor for an
		// emergency.
		Skip: func(icao string, pos traffic.Position, cs string) bool {
			if k.prio.has(cs) {
				return true
			}
			name, _ := cc.stationOf(icao, pos)
			_, staffed := k.staffedAt(strings.ToUpper(icao), pos, name)
			return staffed
		}})
}

// has reports priority for tail.
func (p *priorities) has(tail string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.by[tail]
}

// longerRunway is the runway the crew of departure it asks for instead of
// its own, a longer one, and why (traffic.LongerRunway*); "" when it does
// not ask. It asks (a host's call sign, or at the share with a reason: a
// take-off run tight on its own runway, that runway wet or contaminated, a
// heavy type) for the nearest take-off end with
// traffic.LongerRunwayMinGainM more run available than its own, open, its
// runway suiting the type, a SID to the same fix where it flies one, and
// no more tailwind than the wind limits allow (gusts included). it.mu held.
func (it *controlled) longerRunway() (string, string) {
	if it.dep == nil || it.graph == nil || it.cc == nil || it.cc.core == nil {
		return "", ""
	}
	cfg := it.cc.core.realism().config()
	if cfg == nil {
		return "", ""
	}
	asked := slices.Contains(cfg.LongerRunwayFlights, strings.ToUpper(it.Tail))
	share := cfg.share(cfg.LongerRunway, traffic.LongerRunwayShare)
	if !asked && (share <= 0 || !traffic.LongerRunwayRoll(cfg.Seed, it.Tail, share)) {
		return "", ""
	}
	g := it.graph
	ownR, ownE, ok := g.Layout.RunwayEnd(it.view.Runway)
	if !ok {
		return "", ""
	}
	model := it.view.Model
	reason := ""
	switch w := traffic.WakeFor(model).ICAO; {
	case model != "" && traffic.RunwayEndTight(model, ownR, ownE, g.Layout.Altitude/0.3048):
		reason = traffic.LongerRunwayPerformance
	case it.cc.wxops().wetEnd(it.ICAO, ownE.Name):
		reason = traffic.LongerRunwayWet
	case model != "" && (w == traffic.WakeHeavy || w == traffic.WakeSuper):
		reason = traffic.LongerRunwayHeavy
	}
	if reason == "" {
		if !asked {
			return "", ""
		}
		reason = traffic.LongerRunwayPerformance
	}
	var procs *airport.Procedures
	if it.cc.procedures != nil {
		if p, ok := it.cc.procedures(it.ICAO); ok {
			procs = &p
		}
	}
	var wx *nav.Weather
	if it.cc.weather != nil {
		wx = it.cc.weather()
	}
	shut := nav.RunwayLimits{Closed: it.cc.core.closed(it.ICAO)}
	need := ownE.TORA(ownR.Length) + traffic.LongerRunwayMinGainM
	best, bestD := "", math.Inf(1)
	for _, r := range g.Layout.Runways {
		for _, e := range []airport.RunwayEnd{r.Primary, r.Secondary} {
			switch {
			case e.Name == "" || e.Name == ownE.Name || !e.ForTakeoff() || shut.ClosedEnd(e.Name) || !traffic.RunwaySuits(model, r):
				continue
			case it.view.Procedure != "" && procs != nil && sameFix(procs.SIDsFor(e.Name), it.view.Procedure) == nil:
				continue
			}
			if wx != nil {
				kts := max(wx.WindKts, wx.GustKts)
				if !wx.Variable && kts*math.Cos((wx.WindDirTrue-e.Heading)*math.Pi/180) < -nav.DefaultMaxTailwindKts {
					continue // a tailwind too strong
				}
			}
			if e.TORA(r.Length) < need {
				continue
			}
			if d := calc.HaversineMeters(it.view.Position.Lat, it.view.Position.Lon, e.Threshold.Lat, e.Threshold.Lon); d < bestD {
				best, bestD = e.Name, d // the nearest of them
			}
		}
	}
	if best == "" {
		return "", ""
	}
	it.cc.core.realism().noteAsk(LongerRunwayAsk{Callsign: it.Tail, Airport: it.ICAO, From: ownE.Name, Runway: best, Reason: reason, At: it.cc.clock.Now()})
	it.cc.log.printf("%-6s crew: longer runway %s asked (%s, own %s)", it.Tail, best, reason, ownE.Name)
	return best, reason
}

// noteAsk keeps a longer-runway request.
func (x *realismOps) noteAsk(a LongerRunwayAsk) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.asks = append(x.asks, a)
	if len(x.asks) > longerAsksKept {
		x.asks = x.asks[len(x.asks)-longerAsksKept:]
	}
}

// answered notes ground's answer to cs's longer-runway request for
// runway, if it made one (grantRunway).
func (x *realismOps) answered(cs, runway string, given bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for i := len(x.asks) - 1; i >= 0; i-- {
		if a := &x.asks[i]; a.Callsign == cs && a.Runway == runway && a.Answer == "" {
			a.Answer = map[bool]string{true: "given", false: "unable"}[given]
			return
		}
	}
}

// wetEnd reports runway end end at icao wet or contaminated by the weather
// operations (their runway state); false without them.
func (x *wxOps) wetEnd(icao, end string) bool {
	if x == nil {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return false
	}
	a := x.air[strings.ToUpper(icao)]
	if a == nil {
		return false
	}
	s, ok := a.state[end]
	return ok && s.Surface() != traffic.RunwayDry
}
