package world

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/nav"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Holding for the weather, holding fuel and diversions (weather
// operations, step 2; docs/traffic-weather.md). Opt-in with the weather
// operations: none set, nothing here runs. An arrival whose runway is below
// its minima (WeatherOps.Capabilities), under a storm cell, out of the wind
// limits or with every runway closed by its surface elects to hold (UK CAA
// CAP 493 S3 Ch1 §17), is held at its STAR's fix with the lowest level kept
// vacant (§17.5), and as its holding fuel runs out asks for the delay,
// diverts, or with nowhere to go declares MINIMUM FUEL and MAYDAY FUEL
// (S1 Ch4 §10A). The weather better, the holding aircraft are released
// from the bottom, WxReleaseGap apart. Diversions from other airports come
// in by WeatherOps.DivertIn (§19). The rules and numbers: traffic's
// weather_holds.go.

// WxDivertIn is arrivals diverted to one of our airports from others made
// unlandable by the weather (CAP 493 S3 Ch1 §19).
type WxDivertIn struct {
	// From: the airports they divert from (ICAO); these are unlandable,
	// never an alternate.
	From []string `json:"from"`
	// To: the airport of ours they divert to; "" the first of ours.
	To string `json:"to,omitempty"`
	// Count: how many (default 3, at most 12).
	Count int `json:"count,omitempty"`
	// WindowMin: spread over this many minutes (default 30).
	WindowMin float64 `json:"windowMin,omitempty"`
	// Types: their ICAO type designators, in turn (default A320, B738, E190).
	Types []string `json:"types,omitempty"`
}

// wxHold is an arrival held for the weather.
type wxHold struct {
	icao, end string
	reason    traffic.WxHoldReason
	fix       string
	hold      traffic.Hold
	altFt     float64   // its level (wxLevel)
	since     time.Time // told to hold
	fuelMin   float64   // holding fuel at since
	leftMin   float64   // holding fuel left, at the last look
	step      traffic.WxFuelStep
	minFuelAt time.Time // MINIMUM FUEL declared
	delayMin  float64   // the delay told then
	// clearSince: since when its reason has been clear (zero: not).
	clearSince time.Time
	eat        time.Time
	to         string // its alternate, diverting
	divertsAt  time.Time
}

// wxDivFlight is a diversion coming in (DivertIn).
type wxDivFlight struct {
	cs, from, to, typ string
	due               time.Time
	spawned           bool
	err               string
	api               bool // World.DivertIn's: kept through a new config
}

// WxHoldView is an arrival held for the weather (WeatherOpsView.Holds).
type WxHoldView struct {
	Callsign string               `json:"callsign"`
	ICAO     string               `json:"icao"`
	Runway   string               `json:"runway,omitempty"`
	Reason   traffic.WxHoldReason `json:"reason"`
	Fix      string               `json:"fix,omitempty"`
	Since    time.Time            `json:"since"`
	// FuelLeftMin: holding fuel left (minutes), at the last look; Fuel its
	// step (holding, delayAsked, minimumFuel, maydayFuel, diverting).
	FuelLeftMin float64            `json:"fuelLeftMin"`
	Fuel        traffic.WxFuelStep `json:"fuel"`
	// EAT: an expected approach time given (a delay of 20 minutes or more).
	EAT       *time.Time `json:"eat,omitempty"`
	Alternate string     `json:"alternate,omitempty"` // diverting to
}

// WxDivertInView is a diversion coming in (WeatherOpsView.DivertIns).
type WxDivertInView struct {
	Callsign string    `json:"callsign"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Type     string    `json:"type"`
	Due      time.Time `json:"due"`
	Spawned  bool      `json:"spawned"`
	Error    string    `json:"error,omitempty"`
}

// normalizeDivertIn checks d and fills its defaults.
func normalizeDivertIn(d *WxDivertIn) (*WxDivertIn, error) {
	if d == nil {
		return nil, nil
	}
	c := *d
	c.From = nil
	for _, f := range d.From {
		if f = strings.ToUpper(strings.TrimSpace(f)); f != "" {
			c.From = append(c.From, f)
		}
	}
	if len(c.From) == 0 {
		return nil, errors.New("weather ops: divertIn: from needs an airport")
	}
	c.To = strings.ToUpper(strings.TrimSpace(c.To))
	if c.Count < 0 || c.WindowMin < 0 {
		return nil, errors.New("weather ops: divertIn: count and windowMin must not be negative")
	}
	if c.Count == 0 {
		c.Count = 3
	}
	c.Count = min(c.Count, wxDivertInMax)
	if c.WindowMin == 0 {
		c.WindowMin = 30
	}
	c.Types = slices.Clone(c.Types)
	return &c, nil
}

// wxDivertInMax: diversions in at most at once (estimate).
const wxDivertInMax = 12

// byAircraft is m's value for an aircraft: its call sign, its model title,
// its ICAO type designator, then "*".
func byAircraft[V any](m map[string]V, cs, model string) (V, bool) {
	for _, k := range []string{cs, model, traffic.ProfileFor(model).Type, "*"} {
		if k == "" {
			continue
		}
		if v, ok := m[strings.ToUpper(strings.TrimSpace(k))]; ok {
			return v, true
		}
	}
	var zero V
	return zero, false
}

// capability is an aircraft's approach category (CatIIIC: none set).
// x.mu held.
func (x *wxOps) capability(cs, model string) traffic.ApproachCat {
	if x.cfg == nil {
		return traffic.CatIIIC
	}
	if c, ok := byAircraft(x.cfg.Capabilities, cs, model); ok {
		return c
	}
	return traffic.CatIIIC
}

// airportReason is what keeps every arrival at an airport from landing on
// runway end end now ("" nothing). x.mu held.
func (a *wxAirport) airportReason(end string) traffic.WxHoldReason {
	switch {
	case a == nil:
		return traffic.WxHoldNone
	case a.surfaceAll:
		return traffic.WxHoldSurface
	case a.windOut:
		return traffic.WxHoldWind
	case a.cellOver[end] != "":
		return traffic.WxHoldCell
	}
	return traffic.WxHoldNone
}

// reasonFor is why arrival cs (model) cannot land on end at icao now (""
// it can). x.mu held.
func (x *wxOps) reasonFor(icao, end, cs, model string) traffic.WxHoldReason {
	a := x.air[strings.ToUpper(icao)]
	if a == nil {
		return traffic.WxHoldNone
	}
	if end == "" && len(a.inUse) > 0 {
		end = a.inUse[0]
	}
	if r := a.airportReason(end); r != "" {
		return r
	}
	if x.capability(cs, model).Below(a.rvr[end]) {
		return traffic.WxHoldMinima
	}
	return traffic.WxHoldNone
}

// unlandable reports an airport no alternate: one diverted from
// (DivertIn) or one of ours where nothing lands now. x.mu held.
func (x *wxOps) unlandable(icao string) bool {
	icao = strings.ToUpper(icao)
	if x.cfg != nil && x.cfg.DivertIn != nil && slices.Contains(x.cfg.DivertIn.From, icao) || x.apiFrom[icao] {
		return true
	}
	a := x.air[icao]
	if a == nil {
		return false
	}
	if a.surfaceAll || a.windOut {
		return true
	}
	for _, e := range a.inUse {
		if a.cellOver[e] != "" {
			return true
		}
	}
	return false
}

// weatherSaid is what is known of icao's weather to pass with a diversion
// (CAP 493 S3 Ch1 §18.2 (5)): its lowest RVR in use below wxRVRReportM,
// "" nothing known. x.mu held.
func (x *wxOps) weatherSaid(icao string) string {
	a := x.air[strings.ToUpper(icao)]
	if a == nil {
		return ""
	}
	low := 0.0
	for _, e := range a.inUse {
		if v := a.rvr[e]; v > 0 && v < wxRVRReportM && (low == 0 || v < low) {
			low = v
		}
	}
	if low == 0 {
		return ""
	}
	return fmt.Sprintf("RVR %.0f metres", low)
}

// fuelFor is cs's holding fuel (minutes). x.mu held.
func (x *wxOps) fuelFor(cs, model string) float64 {
	if x.cfg != nil {
		if v, ok := byAircraft(x.cfg.HoldingFuelMin, cs, model); ok {
			return v
		}
	}
	seed := uint64(0)
	if x.cfg != nil {
		seed = x.cfg.Seed
	}
	return traffic.HoldingFuelMin(seed, cs, model)
}

// heldAt is the number holding for the weather at icao (not diverting).
// x.mu held.
func (x *wxOps) heldAt(icao string) int {
	n := 0
	for _, h := range x.holds {
		if h.icao == icao && h.to == "" {
			n++
		}
	}
	return n
}

// wxOnFinalCells works out which landing ends of l have a cell over the
// field or the final (wxFinalNM out), the cell's radius and the terminal
// margin round it (WxTerminalMarginNM): by end, the cell's ID.
func wxOnFinalCells(l *airport.Layout, cells []traffic.WxCell) map[string]string {
	out := map[string]string{}
	if len(cells) == 0 {
		return out
	}
	field := airport.LatLon{Lat: l.Latitude, Lon: l.Longitude}
	margin := func(traffic.WxCell) float64 { return traffic.WxTerminalMarginNM }
	overField := ""
	for _, c := range cells {
		if calc.HaversineNM(field.Lat, field.Lon, c.Center.Lat, c.Center.Lon) <= c.RadiusNM+traffic.WxTerminalMarginNM {
			overField = c.ID
			break
		}
	}
	for _, r := range l.Runways {
		for _, e := range []airport.RunwayEnd{r.Primary, r.Secondary} {
			if !e.ForLanding() {
				continue
			}
			if overField != "" {
				out[e.Name] = overField
				continue
			}
			t := e.LandingThreshold()
			lat, lon := calc.DisplaceByHeading(t.Lat, t.Lon, math.Mod(e.Heading+180, 360), wxFinalNM*1852)
			path := []airport.LatLon{{Lat: lat, Lon: lon}, t}
			for _, c := range cells {
				if traffic.WxPathHits(path, []traffic.WxCell{c}, margin) {
					out[e.Name] = c.ID
					break
				}
			}
		}
	}
	return out
}

// wxWindOut reports no open landing end of l within the hold wind limits
// (traffic.WxHoldCrosswindKts, WxHoldTailwindKts, gusts included) in wx;
// closed: the runways closed. nil weather: false.
func wxWindOut(l *airport.Layout, wx *nav.Weather, closed []string) bool {
	if wx == nil || l == nil || len(l.Runways) == 0 {
		return false
	}
	shut := nav.RunwayLimits{Closed: closed}
	g := *wx
	g.WindKts = max(wx.WindKts, wx.GustKts)
	open := false
	for _, r := range l.Runways {
		for _, e := range []airport.RunwayEnd{r.Primary, r.Secondary} {
			if !e.ForLanding() || shut.ClosedEnd(r.Primary.Name) || shut.ClosedEnd(r.Secondary.Name) {
				continue
			}
			open = true
			h, x := g.Components(e.Heading)
			if -h <= traffic.WxHoldTailwindKts && math.Abs(x) <= traffic.WxHoldCrosswindKts {
				return false
			}
		}
	}
	return open
}

// wxHolds is the weather's hold of arrival it at icao (absorb): true when
// it took it (holding, released just now, diverting, gone), false to
// sequence it as ever. Without weather operations: false, always.
func (q *sequences) wxHolds(now time.Time, icao string, it *controlled, e traffic.SequenceEntry) bool {
	x := q.cc.wxops()
	if !x.active() {
		return false
	}
	cs := e.Callsign
	it.mu.Lock()
	model, end := it.view.Model, it.view.Runway
	it.mu.Unlock()
	prio := q.cc.core.prio.all()[cs]
	x.mu.Lock()
	h := x.holds[cs]
	reason := x.reasonFor(icao, end, cs, model)
	// Not worked out yet (a new config): nothing changes on it.
	known := x.air[strings.ToUpper(icao)] != nil
	x.mu.Unlock()
	if h == nil {
		if reason == "" || prio {
			return false
		}
		return q.wxEnter(now, icao, it, e, reason, model)
	}
	g, err := q.cc.graph(icao)
	if err != nil {
		return true
	}
	field := airport.LatLon{Lat: g.Layout.Latitude, Lon: g.Layout.Longitude}
	if h.to != "" {
		if q.divertGone(now, it, cs, &closedHold{icao: icao, to: h.to, divertsAt: h.divertsAt}, field) {
			x.mu.Lock()
			delete(x.holds, cs)
			x.mu.Unlock()
		}
		return true
	}
	hold, _, holding := it.arr.Holding()
	if !holding {
		// Out of the hold another way (a controller's, the player's): ours
		// no more.
		x.mu.Lock()
		delete(x.holds, cs)
		x.mu.Unlock()
		return false
	}
	// Its fuel.
	left := h.fuelMin - now.Sub(h.since).Minutes()
	committed := traffic.WxCommittedMin
	if !h.minFuelAt.IsZero() {
		committed -= now.Sub(h.minFuelAt).Minutes()
	}
	alt := ""
	if left <= 0 && h.step != traffic.WxFuelMinimum && h.step != traffic.WxFuelMayday {
		alt = q.wxAlternate(icao, field)
	}
	x.mu.Lock()
	h.leftMin = left
	switch {
	case !known:
	case reason == "":
		if h.clearSince.IsZero() {
			h.clearSince = now
		}
	default:
		h.clearSince = time.Time{}
		h.reason = reason
	}
	step := traffic.WxFuelNext(h.step, left, committed, alt != "", h.delayMin)
	clear, was := h.clearSince, h.step
	if step == traffic.WxFuelMayday && h.step == traffic.WxFuelMinimum && now.Sub(h.minFuelAt) < wxMaydayAfter {
		step = h.step // a moment after the answer, not in the same breath
	}
	x.mu.Unlock()
	if prio && step != traffic.WxFuelMayday {
		// Priority given another way (an emergency): released at once.
		q.wxRelease(now, icao, it, e, h, hold, false)
		return true
	}
	if step != was {
		q.wxFuelStep(now, icao, it, e, h, hold, step, alt, field)
		if step == traffic.WxFuelDiverted || step == traffic.WxFuelMayday {
			return true
		}
	}
	// The weather better: released from the bottom, spaced.
	if !clear.IsZero() && now.Sub(clear) >= traffic.WxClearHold && q.wxNextOut(now, icao, cs) {
		q.wxRelease(now, icao, it, e, h, hold, true)
	}
	return true
}

// heldSet is the call signs holding for the weather or diverting from it
// (nil none): out of the landing sequence until released.
func (x *wxOps) heldSet() map[string]bool {
	if x == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil || len(x.holds) == 0 {
		return nil
	}
	out := make(map[string]bool, len(x.holds))
	for cs := range x.holds {
		out[cs] = true
	}
	return out
}

// wxMaydayAfter: MAYDAY FUEL comes this long after the answer to MINIMUM
// FUEL at the soonest (estimate: the crew works it out).
const wxMaydayAfter = 30 * time.Second

// wxAlternate is the nearest alternate of icao a diversion can land at
// ("" none): q.alternate's, never one unlandable.
func (q *sequences) wxAlternate(icao string, field airport.LatLon) string {
	x := q.cc.wxops()
	return q.alternateWhere(icao, field, func(code string) bool {
		x.mu.Lock()
		defer x.mu.Unlock()
		return !x.unlandable(code)
	})
}

// wxEnter has arrival it elect to hold for reason: the crew asks, approach
// holds it at its STAR's fix, the lowest level of an empty stack vacant
// (CAP 493 S3 Ch1 §17.5); the first at the airport is told "no traffic
// delay expected" (§17.2), the next "delay not determined, n aircraft
// holding for weather improvement" (§17.3). No fix to hold at (on its
// final, no STAR): it goes on as it is, logged once.
func (q *sequences) wxEnter(now time.Time, icao string, it *controlled, e traffic.SequenceEntry, reason traffic.WxHoldReason, model string) bool {
	x := q.cc.wxops()
	cs := e.Callsign
	if cur, alt, holding := it.arr.Holding(); holding {
		// Holding already (a conflict, a controller): held on for the weather.
		it.mu.Lock()
		end := it.view.Runway
		it.mu.Unlock()
		x.mu.Lock()
		x.holds[cs] = &wxHold{icao: icao, end: end, reason: reason, fix: fixName(cur), hold: cur, altFt: alt, since: now, fuelMin: x.fuelFor(cs, model), step: traffic.WxFuelHolding}
		x.mu.Unlock()
		q.cc.log.printf("%-6s weather: holding at %s %.0f ft held on, %s", cs, fixName(cur), alt, reason)
		return true
	}
	h, ok := it.arr.HoldFix(holdFixNM)
	if !ok {
		x.mu.Lock()
		first := !x.once["nohold "+cs]
		x.once["nohold "+cs] = true
		x.mu.Unlock()
		if first {
			q.cc.log.printf("%-6s weather: %s, no fix to hold at: on as it goes", cs, reason)
		}
		return false
	}
	h = q.stack(icao, h).Hold // the fix's racetrack, as any hold there
	level := q.wxLevel(icao, cs)
	it.mu.Lock()
	fromFt, obj := it.view.AltFt, it.objectID
	it.mu.Unlock()
	for _, a := range q.cc.world.Aircraft() {
		if a.ObjectID == obj && a.AltFt > 0 {
			fromFt = a.AltFt
		}
	}
	if p := it.arr.Plan(); fromFt <= 0 && p != nil {
		fromFt = p.Spawn.Altitude
	}
	var entry traffic.HoldEntry
	if err := q.cc.do(func() (err error) { entry, err = it.arr.EnterHold(h, level); return err }); err != nil {
		q.cc.log.printf("%-6s weather: hold failed: %v", cs, err)
		return false
	}
	if r := it.arr.ProcedureRoute(); len(r) > 0 {
		it.mu.Lock()
		it.approach = r
		it.mu.Unlock()
	}
	it.mu.Lock()
	end := it.view.Runway
	it.mu.Unlock()
	x.mu.Lock()
	holding := x.heldAt(icao)
	fuel := x.fuelFor(cs, model)
	x.holds[cs] = &wxHold{icao: icao, end: end, reason: reason, fix: fixName(h), hold: h, altFt: level, since: now, fuelMin: fuel, leftMin: fuel, step: traffic.WxFuelHolding}
	x.mu.Unlock()
	q.cc.log.printf("%-6s weather: %s on runway %s, holding at %s %.0f ft (%d holding already, %.0f min of holding fuel)", cs, reason, end, fixName(h), level, holding, fuel)
	it.say(traffic.RequestWeatherHold(traffic.PosApproach, cs, reason))
	tx := traffic.WeatherHold(cs, fixName(h), entry, level, fromFt, holding, q.cc.taOf(icao))
	it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) })
	return true
}

// wxLevel is a level for cs to hold for the weather at icao: one no other
// holding there for the weather has, at any fix (two stacks a few miles
// apart at one level met when one left), 2000 ft or more above every other
// arrival of ours there and the levels they appear at, so the ones still
// landing pass below the holds (estimate: the project's; the level
// between kept vacant for missed approaches, after CAP 493 S3 Ch1 §17.5).
func (q *sequences) wxLevel(icao, cs string) float64 {
	top := holdBaseFt - 1000
	q.cc.mu.Lock()
	items := make([]*controlled, 0, len(q.cc.items))
	for _, it := range q.cc.items {
		items = append(items, it)
	}
	q.cc.mu.Unlock()
	x := q.cc.wxops()
	x.mu.Lock()
	held := map[string]bool{}
	used := map[float64]bool{}
	for c, h := range x.holds {
		if h.icao == icao && h.to == "" {
			held[c] = true
			used[h.altFt] = true
		}
	}
	x.mu.Unlock()
	for _, it := range items {
		if it.arr == nil || it.Tail == cs || held[it.Tail] || !strings.EqualFold(it.ICAO, icao) {
			continue
		}
		it.mu.Lock()
		v := it.view
		it.mu.Unlock()
		if v.OnGround || v.Done {
			continue
		}
		top = max(top, v.AltFt)
		if p := it.arr.Plan(); p != nil {
			top = max(top, p.Spawn.Altitude)
		}
	}
	if it := q.cc.byTail(cs); it != nil && it.arr != nil {
		if p := it.arr.Plan(); p != nil {
			top = max(top, p.Spawn.Altitude)
		}
	}
	level := math.Ceil(top/1000)*1000 + 2000
	for used[level] {
		level += 1000
	}
	return level
}

// wxNextOut reports cs the next to be released at icao: the lowest of
// those whose weather has been clear WxClearHold, WxReleaseGap after the
// last released there.
func (q *sequences) wxNextOut(now time.Time, icao, cs string) bool {
	x := q.cc.wxops()
	x.mu.Lock()
	last := x.releasedAt[icao]
	type cand struct {
		cs    string
		since time.Time
	}
	var cands []cand
	for c, h := range x.holds {
		if h.icao == icao && h.to == "" && !h.clearSince.IsZero() && now.Sub(h.clearSince) >= traffic.WxClearHold {
			cands = append(cands, cand{c, h.since})
		}
	}
	x.mu.Unlock()
	if !last.IsZero() && now.Sub(last) < traffic.WxReleaseGap {
		return false
	}
	best, bestAlt := "", math.Inf(1)
	var bestSince time.Time
	for _, c := range cands {
		alt := math.Inf(1)
		if o := q.cc.byTail(c.cs); o != nil && o.arr != nil {
			if _, a, ok := o.arr.Holding(); ok {
				alt = a
			}
		}
		if alt < bestAlt || alt == bestAlt && c.since.Before(bestSince) {
			best, bestAlt, bestSince = c.cs, alt, c.since
		}
	}
	return best == cs
}

// wxRelease releases it from its weather hold: the crew's intention to
// land (CAP 493 S3 Ch1 §17.2) when spaced, approach's "leave …, continue
// the arrival", those above stepped down; the ones still waiting told an
// expected approach time when theirs is WxEATFrom or more away (§16.2,
// §17.4).
func (q *sequences) wxRelease(now time.Time, icao string, it *controlled, e traffic.SequenceEntry, h *wxHold, hold traffic.Hold, spaced bool) {
	cs := e.Callsign
	x := q.cc.wxops()
	if spaced {
		it.say(traffic.WeatherApproach(traffic.PosApproach, cs))
	}
	if err := q.leaveHold(icao, it, hold, e, q.cc.do); err != nil {
		return
	}
	x.mu.Lock()
	delete(x.holds, cs)
	if spaced {
		x.releasedAt[icao] = now
	}
	// The rest waiting, by their place in the stack.
	type wait struct {
		cs string
		h  *wxHold
	}
	var rest []wait
	for c, o := range x.holds {
		if o.icao == icao && o.to == "" && !o.clearSince.IsZero() && o.eat.IsZero() {
			rest = append(rest, wait{c, o})
		}
	}
	x.mu.Unlock()
	q.cc.log.printf("%-6s weather: released from %s, %s held %s", cs, h.fix, h.reason, now.Sub(h.since).Round(time.Second))
	sort.Slice(rest, func(i, j int) bool {
		ai, aj := q.wxAltOf(rest[i].cs), q.wxAltOf(rest[j].cs)
		if ai != aj {
			return ai < aj
		}
		return rest[i].h.since.Before(rest[j].h.since)
	})
	for k, w := range rest {
		eat := now.Add(time.Duration(k+1) * traffic.WxReleaseGap)
		if eat.Sub(now) < traffic.WxEATFrom {
			continue
		}
		o := q.cc.byTail(w.cs)
		if o == nil {
			continue
		}
		x.mu.Lock()
		w.h.eat = eat
		x.mu.Unlock()
		tx := traffic.ApproachTime(w.cs, eat)
		o.call(traffic.PosApproach, prioApproach, func() { o.say(tx) })
		q.cc.log.printf("%-6s weather: expected approach time %s", w.cs, eat.UTC().Format("1504"))
	}
}

// wxAltOf is cs's holding altitude (+Inf not holding).
func (q *sequences) wxAltOf(cs string) float64 {
	if o := q.cc.byTail(cs); o != nil && o.arr != nil {
		if _, a, ok := o.arr.Holding(); ok {
			return a
		}
	}
	return math.Inf(1)
}

// wxDelayMin is approach's estimated delay for cs holding at icao
// (minutes): its place among those whose weather is clear times
// WxReleaseGap; -1 not determined (the weather not better).
func (q *sequences) wxDelayMin(now time.Time, icao, cs string) float64 {
	x := q.cc.wxops()
	x.mu.Lock()
	h := x.holds[cs]
	if h == nil || h.clearSince.IsZero() {
		x.mu.Unlock()
		return -1
	}
	var ahead []string
	for c, o := range x.holds {
		if c != cs && o.icao == icao && o.to == "" && !o.clearSince.IsZero() {
			ahead = append(ahead, c)
		}
	}
	last := x.releasedAt[icao]
	x.mu.Unlock()
	mine, n := q.wxAltOf(cs), 0
	for _, c := range ahead {
		if q.wxAltOf(c) < mine {
			n++
		}
	}
	d := time.Duration(n) * traffic.WxReleaseGap
	if wait := traffic.WxClearHold - now.Sub(h.clearSince); wait > 0 {
		d += wait
	}
	if !last.IsZero() {
		if wait := traffic.WxReleaseGap - now.Sub(last); wait > 0 && n == 0 {
			d += wait
		}
	}
	return math.Ceil(d.Minutes())
}

// wxFuelStep has a holding crew take its next fuel step (traffic.WxFuelNext):
// ask for the delay; divert (the alternate's weather passed when known,
// CAP 493 S3 Ch1 §18.2); MINIMUM FUEL answered with the delay in minutes
// (S1 Ch4 §10A.4); MAYDAY FUEL, priority (§10A.8) and released at once.
func (q *sequences) wxFuelStep(now time.Time, icao string, it *controlled, e traffic.SequenceEntry, h *wxHold, hold traffic.Hold, step traffic.WxFuelStep, alt string, field airport.LatLon) {
	x := q.cc.wxops()
	cs := e.Callsign
	x.mu.Lock()
	h.step = step
	left, n := h.leftMin, x.heldAt(icao)
	x.mu.Unlock()
	switch step {
	case traffic.WxFuelAsked:
		d := q.wxDelayMin(now, icao, cs)
		q.cc.log.printf("%-6s weather: %.0f min of holding fuel left, asks for the delay (%v)", cs, left, d)
		it.say(traffic.RequestDelay(traffic.PosApproach, cs, math.Max(1, math.Round(left))))
		var eat time.Time
		if d >= 0 {
			eat = now.Add(time.Duration(d * float64(time.Minute)))
		}
		tx := traffic.DelayEstimate(cs, d, max(n, 1), eat)
		it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) })
	case traffic.WxFuelDiverted:
		refs := map[string]traffic.AirportRef{}
		if q.cc.airportRefs != nil {
			refs = q.cc.airportRefs()
		}
		r, ok := refs[alt]
		if !ok {
			return
		}
		if err := q.cc.do(it.arr.LeaveHold); err != nil {
			q.cc.log.printf("%-6s weather: leaving the hold to divert failed: %v", cs, err)
			x.mu.Lock()
			h.step = traffic.WxFuelAsked // tried again
			x.mu.Unlock()
			return
		}
		q.stackRelease(icao, hold, cs)
		_ = q.cc.do(func() error { _, _, err := it.arr.DirectTo(divertPoint(field, r.Position)); return err })
		x.mu.Lock()
		h.to, h.divertsAt = alt, now
		said := x.weatherSaid(alt)
		x.mu.Unlock()
		q.cc.log.printf("%-6s weather: holding fuel out after %s (%s), diverting to %s", cs, now.Sub(h.since).Round(time.Minute), h.reason, alt)
		it.say(traffic.RequestDiversion(traffic.PosApproach, cs, alt))
		tx := traffic.WeatherDivert(cs, icao, alt, said)
		it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) })
	case traffic.WxFuelMinimum:
		d := q.wxDelayMin(now, icao, cs)
		if d < 0 {
			d = traffic.WxUnknownDelayMin // a general indication (§10A.5)
		}
		x.mu.Lock()
		h.minFuelAt, h.delayMin = now, d
		x.mu.Unlock()
		q.cc.log.printf("%-6s weather: no alternate to divert to, MINIMUM FUEL; delay %.0f min", cs, d)
		it.say(traffic.MinimumFuel(traffic.PosApproach, cs))
		tx := traffic.MinimumFuelAck(cs, d)
		it.call(traffic.PosApproach, prioApproach, func() { it.say(tx) })
	case traffic.WxFuelMayday:
		if err := q.cc.declareEmergency(it, traffic.EmergencyFuel, traffic.LevelMayday, true); err != nil {
			q.cc.log.printf("%-6s weather: MAYDAY FUEL not declared: %v", cs, err)
			return
		}
		it.mu.Lock()
		rwy := it.view.Runway
		it.mu.Unlock()
		station, _ := it.station(traffic.PosApproach)
		q.cc.log.printf("%-6s weather: MAYDAY FUEL, priority, released from %s", cs, h.fix)
		it.say(traffic.MaydayFuel(traffic.PosApproach, station, cs, rwy))
		ack := traffic.AcknowledgeEmergency(traffic.PosApproach, cs, traffic.LevelMayday, rwy)
		it.call(traffic.PosApproach, prioApproach, func() { it.say(ack) })
		q.wxRelease(now, icao, it, e, h, hold, false)
	}
}

// wxDivertIns spawns the diversions due (DivertIn), each on the STAR of the
// runway in use nearest the airport it comes from, calling "diverting to
// LKPR due weather at LKMT" on its first call (CAP 493 S3 Ch1 §19). Planned
// on the first look, spawned as they fall due (every wxEvery). x.mu not
// held.
func (cc *controlCenter) wxDivertIns(now time.Time, cfg WeatherOps, ours []string) {
	x := cc.wxops()
	x.mu.Lock()
	if d := cfg.DivertIn; d != nil && !x.divPlanned && (d.To != "" || len(ours) > 0) {
		to := d.To
		if to == "" {
			to = strings.ToUpper(ours[0])
		}
		x.divPlanned = true
		x.divIn = append(x.divIn, planDivertIn(now, cfg.Seed, *d, to)...)
	}
	var due []*wxDivFlight
	for _, f := range x.divIn {
		if !f.spawned && f.err == "" && !now.Before(f.due) {
			f.spawned = true
			due = append(due, f)
		}
	}
	x.mu.Unlock()
	for _, f := range due {
		go cc.wxSpawnDivert(f)
	}
}

// planDivertIn is d's flights to the airport of ours to ("" d.To), spread
// over its window, the first two minutes from now; call signs seeded.
func planDivertIn(now time.Time, seed uint64, d WxDivertIn, to string) []*wxDivFlight {
	if d.To != "" {
		to = d.To
	}
	ops := []string{"CSA", "DLH", "AFR", "KLM", "BAW", "AUA", "SWR", "LOT", "EZY", "WZZ"}
	types := d.Types
	if len(types) == 0 {
		types = []string{"A320", "B738", "E190"}
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "%d %s %v", seed, to, d.From)
	r := h.Sum64()
	var out []*wxDivFlight
	for i := range d.Count {
		r = r*6364136223846793005 + 1442695040888963407
		cs := fmt.Sprintf("%s%d", ops[(r>>33)%uint64(len(ops))], 100+(r>>40)%900)
		at := now.Add(2*time.Minute + time.Duration(float64(i)*d.WindowMin/float64(d.Count)*float64(time.Minute)))
		out = append(out, &wxDivFlight{cs: cs, from: d.From[i%len(d.From)], to: to, typ: types[i%len(types)], due: at})
	}
	return out
}

// wxSpawnDivert spawns a diversion coming in.
func (cc *controlCenter) wxSpawnDivert(f *wxDivFlight) {
	fail := func(err error) {
		x := cc.wxops()
		x.mu.Lock()
		f.err = err.Error()
		x.mu.Unlock()
		cc.log.printf("%-6s weather: diversion from %s to %s not spawned: %v", f.cs, f.from, f.to, err)
	}
	g, err := cc.graph(f.to)
	if err != nil || g == nil {
		fail(fmt.Errorf("no airport %s: %v", f.to, err))
		return
	}
	ends := cc.runwaysInUse(g, true)
	if len(ends) == 0 {
		fail(errors.New("no runway in use"))
		return
	}
	rwy := ends[0].Name
	star := ""
	if cc.airportRefs != nil {
		if r, ok := cc.airportRefs()[f.from]; ok {
			star = cc.starToward(g, rwy, r.Position)
		}
	}
	model := f.typ
	if m := traffic.ModelsForFlight(cc.modelList(), f.cs[:3], "", f.typ, f.cs, 1); len(m) > 0 {
		model = m[0]
	}
	req := SpawnRequest{Kind: "arrival", ICAO: f.to, Tail: f.cs, Runway: rwy, Stand: -1, Model: model, InjectApproach: true, Procedure: true, ProcName: star, divertFrom: f.from}
	if err := cc.do(func() error { _, e := cc.spawn(g, req); return e }); err != nil {
		fail(err)
		return
	}
	cc.log.printf("%-6s weather: diverting to %s due weather at %s (%s, STAR %s); the aerodrome operator told (CAP 493 S3 Ch1 §19.1)", f.cs, f.to, f.from, f.typ, orUnknown(star))
}

// starToward is the STAR of runway rwy at g whose first point is nearest
// from ("" none: the spawn's own choice).
func (cc *controlCenter) starToward(g *airport.Graph, rwy string, from airport.LatLon) string {
	if cc.procedures == nil {
		return ""
	}
	p, ok := cc.procedures(g.Layout.ICAO)
	if !ok {
		return ""
	}
	best, bestNM := "", math.Inf(1)
	for _, s := range p.STARsFor(rwy) {
		pts, _, _, err := cc.procedureFor(g, SpawnRequest{Kind: "arrival", Runway: rwy, Procedure: true, ProcName: s.Name})
		if err != nil || len(pts) == 0 {
			continue
		}
		q := pts[0].Position
		if d := calc.HaversineNM(q.Lat, q.Lon, from.Lat, from.Lon); d < bestNM {
			best, bestNM = s.Name, d
		}
	}
	return best
}

// DivertIn sends count arrivals (0: 3) diverting to to (an airport of ours)
// from from over window (0: 30 minutes), as WeatherOps.DivertIn does, from
// is unlandable from then on; an error without weather operations or with
// no from.
func (w *World) DivertIn(to, from string, count int, window time.Duration) error {
	d, err := normalizeDivertIn(&WxDivertIn{From: []string{from}, To: to, Count: count, WindowMin: window.Minutes()})
	if err != nil {
		return err
	}
	now := w.Now()
	x := w.st.core.wxOps()
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg == nil {
		return errors.New("weather ops: off")
	}
	if d.To == "" {
		return errors.New("weather ops: divert in: to needs an airport")
	}
	// From is unlandable from now on, and these kept through a new config,
	// until weather operations are turned off.
	if x.apiFrom == nil {
		x.apiFrom = map[string]bool{}
	}
	x.apiFrom[d.From[0]] = true
	for _, f := range planDivertIn(now, x.cfg.Seed+uint64(len(x.divIn)), *d, d.To) {
		f.api = true
		x.divIn = append(x.divIn, f)
	}
	w.st.core.log.printf("weather ops: %d diverting to %s from %s over %s", d.Count, d.To, d.From[0], time.Duration(d.WindowMin*float64(time.Minute)))
	return nil
}

// registerWeatherDivertIn serves POST /api/weather-ops/divert-in {to, from,
// count, windowMin}: World.DivertIn (400 on an error).
func registerWeatherDivertIn(mux *http.ServeMux, w *World) {
	mux.HandleFunc("POST /api/weather-ops/divert-in", func(rw http.ResponseWriter, r *http.Request) {
		var req struct {
			To        string  `json:"to"`
			From      string  `json:"from"`
			Count     int     `json:"count"`
			WindowMin float64 `json:"windowMin"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if err := w.DivertIn(req.To, req.From, req.Count, time.Duration(req.WindowMin*float64(time.Minute))); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(rw, w.WeatherOpsNow())
	})
}

// holdViews are the weather holds now, by call sign. x.mu held.
func (x *wxOps) holdViews() []WxHoldView {
	out := []WxHoldView{}
	for cs, h := range x.holds {
		v := WxHoldView{Callsign: cs, ICAO: h.icao, Runway: h.end, Reason: h.reason, Fix: h.fix, Since: h.since, FuelLeftMin: math.Round(h.leftMin*10) / 10, Fuel: h.step, Alternate: h.to}
		if !h.eat.IsZero() {
			t := h.eat
			v.EAT = &t
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Callsign < out[j].Callsign })
	return out
}

// divertInViews are the diversions coming in. x.mu held.
func (x *wxOps) divertInViews() []WxDivertInView {
	out := []WxDivertInView{}
	for _, f := range x.divIn {
		out = append(out, WxDivertInView{Callsign: f.cs, From: f.from, To: f.to, Type: f.typ, Due: f.due, Spawned: f.spawned, Error: f.err})
	}
	return out
}
