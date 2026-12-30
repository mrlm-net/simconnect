package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Wind shear and gusts (weather operations, step 3; the rules and numbers
// in traffic/weather_shear.go). Wind shear is on a final where the host
// set it (WeatherOps.WindShear), the generator made it (random), or the
// simulator's gusts are strong (fromSim), and where a crew reported it in
// the last traffic.WxShearReportFor. Our crews on such a final go around
// now and then (traffic.WxShearGoesAround), climbing above their level
// (traffic.WxShearOvershootFt, its rejoin planned with it) and reporting
// the shear (UK CAA CAP 493 S2 Ch4 §5.3); the tower tells every later
// arrival and departure of the runway once, before its landing or take-off
// clearance (§5.2), and the ATIS has it (§6.1). After
// traffic.WxShearChangeAfter of them on one end, the arrivals go to
// another where one suits, and back once the shear is gone. A tailwind is
// said with a question (S2 Ch1 §24.2), and gusts add to the approach
// speed. Without weather operations: nothing of it.

// wxShearAt is an airport's wind shear.
type wxShearAt struct {
	// cond: by landing end, the shear there at the last look (set,
	// generated, the gusts'); reports: those made, oldest first.
	cond    map[string]traffic.WxShear
	reports []traffic.WxShear
	// told: who was told of it (once each); rolled: approaches judged by
	// call sign; round: who went around for it (once each).
	told   map[string]bool
	tail   map[string]bool // told of the tailwind, by call sign and runway
	rolled map[string]int
	round  map[string]bool
	// gas: the wind-shear go-arounds, by landing end, when.
	gas map[string][]time.Time
	// gen: the generated shear (random), genDone looked at; set: the
	// host's entries logged.
	gen     *traffic.WxShear
	genDone bool
	set     map[string]bool
	// moved: the end the arrivals were moved to for it, from the one
	// they left ("" none).
	moved, from string
	// atis: what the ATIS had of it at the last look.
	atis string
}

// shearAt is icao's wind shear (x.mu held).
func (x *wxOps) shearAt(icao string) *wxShearAt {
	icao = strings.ToUpper(icao)
	if x.shear == nil {
		x.shear = map[string]*wxShearAt{}
	}
	s := x.shear[icao]
	if s == nil {
		s = &wxShearAt{cond: map[string]traffic.WxShear{}, told: map[string]bool{}, tail: map[string]bool{}, rolled: map[string]int{}, round: map[string]bool{}, gas: map[string][]time.Time{}, set: map[string]bool{}}
		x.shear[icao] = s
	}
	return s
}

// live is s's reports still standing at now, newest last.
func (s *wxShearAt) live(now time.Time) []traffic.WxShear {
	var out []traffic.WxShear
	for _, r := range s.reports {
		if now.Sub(r.At) < traffic.WxShearReportFor {
			out = append(out, r)
		}
	}
	return out
}

// sameRunway reports whether ends a and b are on one runway of l.
func sameRunway(l *airport.Layout, a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	if l == nil {
		return false
	}
	ra, _, ok := l.RunwayEnd(a)
	rb, _, ok2 := l.RunwayEnd(b)
	return ok && ok2 && ra.Primary.Name == rb.Primary.Name && ra.Secondary.Name == rb.Secondary.Name
}

// shearOn is the shear standing on runway end's runway at icao now (the
// newest report there), ok false none (x.mu held).
func (x *wxOps) shearOn(l *airport.Layout, icao, end string, now time.Time) (traffic.WxShear, bool) {
	s := x.shear[strings.ToUpper(icao)]
	if s == nil || end == "" {
		return traffic.WxShear{}, false
	}
	live := s.live(now)
	for i := len(live) - 1; i >= 0; i-- {
		if sameRunway(l, live[i].Runway, end) {
			return live[i], true
		}
	}
	return traffic.WxShear{}, false
}

// report adds a wind-shear report at icao (x.mu held).
func (x *wxOps) report(icao string, r traffic.WxShear) {
	s := x.shearAt(icao)
	s.reports = append(s.reports, r)
	if len(s.reports) > 32 {
		s.reports = s.reports[len(s.reports)-32:]
	}
}

// shearLook works out icao's wind shear (wxAirport): where it is, the
// host's entries reported once, the reports gone, the ATIS, and the
// runway moved for it or back.
func (cc *controlCenter) shearLook(now time.Time, cfg WeatherOps, icao string, g *airport.Graph, wx *nav.Weather, inUse []string) {
	x := cc.wxops()
	l := g.Layout
	x.mu.Lock()
	s := x.shearAt(icao)
	s.cond = map[string]traffic.WxShear{}
	for _, w := range cfg.WindShear {
		e, at, ok := shearEnd(w.Runway, icao)
		if !ok || at != "" && at != icao {
			continue
		}
		if _, _, ok := l.RunwayEnd(e); !ok {
			continue
		}
		w.Runway = e
		s.cond[e] = w
		// The host's: reported as if by a crew, again while set when no
		// report stands (it is there until taken out).
		if k := fmt.Sprint(w); !s.set[k] {
			s.set[k] = true
			cc.log.printf("weather ops %s: windshear %s set: %s", icao, traffic.ShearWhere(w), traffic.ShearEffect(w))
		}
		if _, ok := x.shearOn(l, icao, e, now); !ok {
			r := w
			r.At = now
			x.report(icao, r)
		}
	}
	if cfg.Mode == traffic.WxRandom && !s.genDone {
		s.genDone = true
		if gs, ok := traffic.GenerateShear(cfg.Seed, cfg.Level, icao); ok {
			s.gen = &gs
			cc.log.printf("weather ops %s: generated windshear on the finals in use: %s", icao, traffic.ShearEffect(gs))
		}
	}
	for _, e := range inUse {
		if _, ok := s.cond[e]; ok {
			continue
		}
		switch {
		case s.gen != nil:
			w := *s.gen
			w.Runway = e
			s.cond[e] = w
		case cfg.Mode == traffic.WxFromSim && wx != nil && wx.GustKts-wx.WindKts >= traffic.WxShearGustKts:
			s.cond[e] = traffic.WxShear{Runway: e, LossKts: math.Round(wx.GustKts - wx.WindKts), AtFt: 500}
		}
	}
	// The ATIS: what stands now.
	live := s.live(now)
	keys := make([]string, 0, len(live))
	for _, r := range live {
		keys = append(keys, r.Runway)
	}
	sort.Strings(keys)
	atis := strings.Join(slices.Compact(keys), ",")
	atisChanged := atis != s.atis
	s.atis = atis
	// Moved for it: back once the end it left has none.
	back, movedTo := "", s.moved
	if s.moved != "" {
		_, condOld := s.cond[s.from]
		_, liveOld := x.shearOn(l, icao, s.from, now)
		if !condOld && !liveOld {
			back, s.moved, s.from = s.from, "", ""
		}
	}
	// Too many go-arounds on one end: another that suits.
	var moveTo, moveFrom string
	if s.moved == "" && back == "" {
		for _, e := range inUse {
			n := 0
			for _, t := range s.gas[e] {
				if now.Sub(t) < traffic.WxShearChangeWithin {
					n++
				}
			}
			if n < traffic.WxShearChangeAfter {
				continue
			}
			if to := cc.shearRunway(g, wx, e, s, now); to != "" {
				moveTo, moveFrom = to, e
				s.moved, s.from = to, e
				break
			}
			if k := icao + " shear stays " + e; !x.once[k] {
				x.once[k] = true
				cc.log.printf("weather ops %s: %d windshear go-arounds on %s, no other runway suits: %s stays", icao, n, e, e)
			}
		}
	}
	x.mu.Unlock()
	switch {
	case back != "":
		if cc.core.usedRunway(icao) == movedTo { // not the host's since
			cc.core.setUsedRunway(icao, "")
		}
		cc.log.printf("weather ops %s: windshear on %s gone: the runway in use by the wind again", icao, back)
	case moveTo != "":
		cc.core.setUsedRunway(icao, moveTo)
		cc.log.printf("weather ops %s: %d windshear go-arounds on %s within %s: arrivals to %s", icao, traffic.WxShearChangeAfter, moveFrom, traffic.WxShearChangeWithin, moveTo)
	}
	if atisChanged && cc.atisRefresh != nil {
		cc.atisRefresh(now, icao)
	}
}

// shearEnd splits a WxShear's runway ("24", "LKPR 24"): the end, the
// airport ("" any), ok false for none.
func shearEnd(s, icao string) (end, at string, ok bool) {
	f := strings.Fields(strings.ToUpper(s))
	switch len(f) {
	case 1:
		return f[0], "", true
	case 2:
		return f[1], f[0], true
	}
	return "", "", false
}

// shearRunway is the landing end the arrivals go to from end for wind
// shear: open, within the airport's wind limits, gusts included (its
// limits as they are), no shear on its runway; "" none (x.mu held).
func (cc *controlCenter) shearRunway(g *airport.Graph, wx *nav.Weather, end string, s *wxShearAt, now time.Time) string {
	if wx == nil {
		return ""
	}
	l := g.Layout
	if u := cc.core.usedRunway(l.ICAO); u != "" {
		return "" // the host's choice: not ours to change
	}
	lim := nav.RunwayLimitsFrom(cc.limitsOf(g))
	maxTail, maxCross := lim.MaxTailwindKts, lim.MaxCrosswindKts
	if maxTail == 0 {
		maxTail = nav.DefaultMaxTailwindKts
	}
	if maxCross <= 0 {
		maxCross = nav.DefaultMaxCrosswindKts
	}
	shut := nav.RunwayLimits{Closed: cc.core.closed(l.ICAO)}
	w := *wx
	w.WindKts = max(wx.WindKts, wx.GustKts)
	x := cc.wxops()
	for _, r := range l.Runways {
		for _, e := range []airport.RunwayEnd{r.Primary, r.Secondary} {
			if e.Name == end || !e.ForLanding() || shut.ClosedEnd(e.Name) {
				continue
			}
			if _, ok := s.cond[e.Name]; ok {
				continue
			}
			if _, ok := x.shearOn(l, l.ICAO, e.Name, now); ok && !sameRunway(l, e.Name, end) {
				continue
			}
			h, xw := w.Components(e.Heading)
			if -h <= maxTail+1e-9 && math.Abs(xw) <= maxCross+1e-9 {
				return e.Name
			}
		}
	}
	return ""
}

// setUsedRunway makes end the runway in use at icao ("" by the wind
// again), as World.UseRunway, logged by the caller.
func (k *core) setUsedRunway(icao, end string) {
	c := k.closures()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.use == nil {
		c.use = map[string]string{}
	}
	if end == "" {
		delete(c.use, strings.ToUpper(icao))
		return
	}
	c.use[strings.ToUpper(icao)] = strings.ToUpper(end)
}

// wxShearGoAround judges cs's approach to end at icao once (crewDecides):
// true when its crew goes around for the wind shear there, with the shear
// met; never a second time for one aircraft.
func (cc *controlCenter) wxShearGoAround(icao, end, cs, model string, now time.Time) (traffic.WxShear, bool) {
	x := cc.wxops()
	if !x.active() {
		return traffic.WxShear{}, false
	}
	g, err := cc.graph(icao)
	if err != nil || g == nil {
		return traffic.WxShear{}, false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	s := x.shearAt(icao)
	w, ok := s.cond[end]
	if !ok {
		if r, live := x.shearOn(g.Layout, icao, end, now); live && !r.Departure && strings.EqualFold(r.Runway, end) {
			w, ok = r, true
		}
	}
	if !ok || s.round[cs] {
		return traffic.WxShear{}, false
	}
	n := s.rolled[cs]
	s.rolled[cs] = n + 1
	if !traffic.WxShearGoesAround(x.cfg.Seed, cs, n, x.cfg.Level) {
		return traffic.WxShear{}, false
	}
	s.round[cs] = true
	s.gas[end] = append(s.gas[end], now)
	met := traffic.WxShear{Runway: end, LossKts: w.LossKts, AtFt: w.AtFt, At: now, Type: traffic.ProfileFor(model).Type}
	if met.LossKts == 0 {
		met.LossKts = 15 // estimate: none known
	}
	if met.AtFt == 0 {
		met.AtFt = 500
	}
	return met, true
}

// wxShearRound: it went around for the shear met (crewDecides; its
// go-around set to climb above its level there, the rejoin planned with
// it): its crew reports the shear after traffic.WxShearReportAfter, the report
// standing from then (ATIS, relayed).
func (cc *controlCenter) wxShearRound(it *controlled, met traffic.WxShear) {
	cc.log.printf("%-6s crew: windshear %s, %s: going around, up to %.0f ft above its level", it.Tail, traffic.ShearWhere(met), traffic.ShearEffect(met), traffic.WxShearOvershootFt)
	cc.pending.later(cc.clock.Now().Add(traffic.WxShearReportAfter), func() {
		if it.finished.Load() {
			return
		}
		station, _ := it.station(traffic.PosTower)
		x := cc.wxops()
		x.mu.Lock()
		if x.cfg == nil {
			x.mu.Unlock()
			return
		}
		x.report(it.ICAO, met)
		x.nowAt = cc.clock.Now()
		s := x.shearAt(it.ICAO)
		s.told[it.Tail] = true // its own
		x.mu.Unlock()
		it.say(traffic.WindShearReport(traffic.PosTower, station, it.Tail, met))
		if cc.atisRefresh != nil {
			cc.atisRefresh(cc.clock.Now(), it.ICAO)
		}
	})
}

// wxShearSaid is what goes before tower's transmission t to it (say): the
// wind shear on its runway, once to each aircraft, before its landing or
// take-off clearance (CAP 493 S2 Ch4 §5.2); ok false nothing. Not on a
// staffed tower (the player's to say) nor at a field without one.
func (it *controlled) wxShearSaid(t traffic.Transmission) (traffic.Transmission, bool) {
	if t.Pilot || t.Intent != traffic.IntentLanding && t.Intent != traffic.IntentTakeoff {
		return traffic.Transmission{}, false
	}
	x := it.cc.wxops()
	if !x.active() || it.gates.Load() {
		return traffic.Transmission{}, false
	}
	if _, nobody := it.cc.uncontrolled(it.ICAO); nobody {
		return traffic.Transmission{}, false // no tower to say it
	}
	rwy := t.Params[traffic.ParamRunway]
	var l *airport.Layout
	if g, err := it.cc.graph(it.ICAO); err == nil && g != nil {
		l = g.Layout
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	s := x.shear[strings.ToUpper(it.ICAO)]
	if s == nil || s.told[it.Tail] {
		return traffic.Transmission{}, false
	}
	r, ok := x.shearOn(l, it.ICAO, rwy, it.cc.clock.Now())
	if !ok {
		return traffic.Transmission{}, false
	}
	s.told[it.Tail] = true
	return traffic.WindShearWarning(t.Position, it.Tail, r), true
}

// wxTailwind tells it, checking in with pos for runway, once, of a
// tailwind there and asks its intentions (CAP 493 S2 Ch1 §24.2), gusts included,
// traffic.WxTailwindSaidKts or more; its crew accepts. Only with weather
// operations, not on a staffed station (the player's to say).
func (it *controlled) wxTailwind(pos traffic.Position, runway string) {
	if !it.cc.wxops().active() || it.gates.Load() || it.staffedNow(pos) || runway == "" || it.cc.weather == nil {
		return
	}
	wx := it.cc.weather()
	g, err := it.cc.graph(it.ICAO)
	if wx == nil || err != nil || g == nil {
		return
	}
	_, e, ok := g.Layout.RunwayEnd(runway)
	if !ok {
		return
	}
	w := *wx
	w.WindKts = max(wx.WindKts, wx.GustKts)
	h, _ := w.Components(e.Heading)
	if -h < traffic.WxTailwindSaidKts {
		return
	}
	// Once for its runway: at the approach check-in, else the tower's (a
	// runway changed on the way).
	x := it.cc.wxops()
	x.mu.Lock()
	sh := x.shearAt(it.ICAO)
	k := it.Tail + " " + e.Name
	told := sh.tail[k]
	sh.tail[k] = true
	x.mu.Unlock()
	if told {
		return
	}
	kts, cs := -h, it.Tail
	it.callAfter(pos, prioCheckInReply, it.clearAt(pos), func() {
		it.say(traffic.TailwindIntentions(pos, cs, kts))
		it.cc.pending.later(it.cc.clock.Now().Add(crewActDelay), func() { it.say(traffic.TailwindAccept(pos, cs, runway)) })
	})
}

// wxGustAdd is what the gusts add to an arrival's approach speed now
// (traffic.WxGustAdd); 0 without weather operations.
func (cc *controlCenter) wxGustAdd() float64 {
	if !cc.wxops().active() {
		return 0
	}
	kts, gust := cc.wind()
	return traffic.WxGustAdd(kts, gust)
}

// ReportWindShear has a wind-shear report made at icao now (as a crew's,
// CAP 493 S2 Ch4 §5.3): on the ATIS and told to every later arrival and
// departure of its runway for traffic.WxShearReportFor, and crews on that
// final meet it. Refused without weather operations, or with no runway.
func (w *World) ReportWindShear(icao string, s traffic.WxShear) error {
	icao = strings.ToUpper(strings.TrimSpace(icao))
	end, at, ok := shearEnd(s.Runway, icao)
	if at != "" {
		icao = at
	}
	if !ok || icao == "" {
		return errors.New("weather ops: windshear needs an airport and a runway")
	}
	now := w.Now()
	x := w.st.core.wxOps()
	x.mu.Lock()
	if x.cfg == nil {
		x.mu.Unlock()
		return errors.New("weather ops: off")
	}
	s.Runway, s.At = end, now
	x.report(icao, s)
	x.nowAt = now
	x.mu.Unlock()
	w.st.core.log.printf("weather ops %s: windshear reported %s: %s", icao, traffic.ShearWhere(s), traffic.ShearEffect(s))
	if cc := w.st.control; cc != nil && cc.atisRefresh != nil {
		cc.atisRefresh(now, icao)
	}
	return nil
}

// registerWeatherShear: POST /api/weather-ops/windshear {"icao", "runway",
// "lossKts", "atFt", "type", "departure"} (ReportWindShear).
func registerWeatherShear(mux *http.ServeMux, w *World) {
	mux.HandleFunc("POST /api/weather-ops/windshear", func(rw http.ResponseWriter, r *http.Request) {
		var b struct {
			ICAO string `json:"icao"`
			traffic.WxShear
		}
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.ReportWindShear(b.ICAO, b.WxShear); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.WeatherOpsNow())
	})
}

// WxShearView is a wind-shear report standing now.
type WxShearView struct {
	ICAO string `json:"icao"`
	traffic.WxShear
	Until time.Time `json:"until"` // when it stops standing, with no later one
}

// shearViews are the reports standing now (x.mu held).
func (x *wxOps) shearViews(now time.Time) []WxShearView {
	out := []WxShearView{}
	icaos := make([]string, 0, len(x.shear))
	for icao := range x.shear {
		icaos = append(icaos, icao)
	}
	sort.Strings(icaos)
	for _, icao := range icaos {
		for _, r := range x.shear[icao].live(now) {
			out = append(out, WxShearView{ICAO: icao, WxShear: r, Until: r.At.Add(traffic.WxShearReportFor)})
		}
	}
	return out
}

// shearATIS is icao's wind shear on its ATIS (x.mu held): each runway's
// newest report standing.
func (x *wxOps) shearATIS(icao string, now time.Time) []nav.ATISShear {
	s := x.shear[strings.ToUpper(icao)]
	if s == nil {
		return nil
	}
	var out []nav.ATISShear
	seen := map[string]bool{}
	live := s.live(now)
	for i := len(live) - 1; i >= 0; i-- {
		r := live[i]
		if seen[r.Runway] {
			continue
		}
		seen[r.Runway] = true
		out = append(out, nav.ATISShear{Runway: r.Runway, Departure: r.Departure})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Runway < out[j].Runway })
	return out
}

// wxGustSet records the gust additive arrival cs flies its approach with
// (set when it appears; 0 drops it).
func (cc *controlCenter) wxGustSet(cs string, add float64) {
	x := cc.wxops()
	x.mu.Lock()
	defer x.mu.Unlock()
	if add <= 0 {
		delete(x.gust, cs)
		return
	}
	if x.gust == nil {
		x.gust = map[string]float64{}
	}
	x.gust[cs] = add
}

// wxGustFor is what the gusts add to cs's final approach speed, for the
// sequencer's and the tower's spacing (its FinalKts): the additive it
// flies with, else (not yet appeared) now's; 0 without weather operations.
func (cc *controlCenter) wxGustFor(cs string, now float64) float64 {
	x := cc.wxops()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return 0
	}
	if add, ok := x.gust[cs]; ok {
		return add
	}
	return now
}
