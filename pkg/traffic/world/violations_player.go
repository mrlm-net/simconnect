package world

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The user aircraft's violations (violationops.go): seen as it flies,
// against what the host's ATC cleared it to (SetPlayerATC, ClearPlayer),
// each reported once as an event for an app to score, and again only once
// it has been back within the rule. The World says nothing to it.

// playerCheckState is the checks' memory between seconds.
type playerCheckState struct {
	prev   airport.LatLon // the nose a second ago
	inZone bool           // reported in controlled airspace, not out since
	// The level check: the level (ft, pressure altitude for a flight
	// level) it holds, the side it came from (-1 below, 1 above, 0 at it),
	// reached, off it since, reported.
	level    float64
	side     int
	reached  bool
	offSince time.Time
	levelRep bool
	// speedSince: over the limit since; speedRep reported.
	speedSince time.Time
	speedRep   bool
	// runways reported, by airport and runway ("LKPR 06/24").
	runways map[string]bool
	// taxiSince: off its taxi route since; taxiRep reported.
	taxiSince time.Time
	taxiRep   bool
}

// playerNearNM: the ground checks look at airports this near.
const playerNearNM = 5.0

// playerTick checks the user aircraft: controlled airspace, its level,
// the speed limit, runways and stop bars, its taxi route.
func (cc *controlCenter) playerTick(now time.Time, c *ViolationOps, air []traffic.TrackedAircraft, airports []string) {
	ua := userAircraft(air)
	if ua == nil {
		return
	}
	x := cc.core.violations()
	ch := c.checks()
	x.mu.Lock()
	if x.playerNew {
		x.playerAt, x.playerNew = now, false
	}
	p, pAt, ps := x.player, x.playerAt, x.ps
	x.mu.Unlock()
	pc, hasPC := cc.core.playerClearance()
	cs := "Player"
	if pc.Callsign != "" {
		cs = pc.Callsign
	}
	// The airports it may be at: the schedule's, the one it is at, those
	// of its clearances, of our traffic, and those loaded (the checks
	// look at those near it only).
	airports = slices.Clone(airports)
	near := append([]string{ua.Airport, pc.ICAO, p.TaxiICAO}, cc.ourAirports()...)
	if cc.loaded != nil {
		near = append(near, cc.loaded()...)
	}
	for _, icao := range near {
		if icao != "" && !slices.Contains(airports, icao) {
			airports = append(airports, icao)
		}
	}
	qnh := 0.0
	if cc.weather != nil {
		if wx := cc.weather(); wx != nil {
			qnh = wx.QNHhPa
		}
	}
	var events []ViolationEvent
	add := func(k traffic.ViolationKind, sev, rule, detail string, value, limit float64, at airport.LatLon) {
		events = append(events, ViolationEvent{Kind: k, Callsign: cs, Player: true, At: now, ICAO: ua.Airport, Position: at, AltFt: ua.AltFt,
			Severity: sev, Rule: rule, Detail: detail, Value: value, Limit: limit})
	}
	airborne := !ua.Grounded()
	cl := traffic.ClassG
	if airborne {
		cl = cc.classAt(*ua, airports)
	}
	// Controlled airspace without a clearance (CAP 493 S1 Ch2 §2.5).
	if ch.on(traffic.ViolationAirspace) {
		in := airborne && slices.Contains(ch.Classes, cl)
		cleared := p.AirspaceCleared || hasPC
		switch {
		case in && !cleared && !ps.inZone:
			ps.inZone = true
			add(traffic.ViolationAirspace, traffic.SeverityMajor, ruleAirspace, fmt.Sprintf("class %s without a clearance", cl), 0, 0, ua.Position)
		case !in || cleared:
			ps.inZone = false
		}
	}
	// Its cleared level (CAP 493 S1 Ch6 §10C.1).
	if ch.on(traffic.ViolationLevelBust) && (p.ClearedAltFt > 0 || p.ClearedFL > 0) && airborne {
		level, alt, said := p.ClearedAltFt, ua.AltFt, fmt.Sprintf("%.0f ft", p.ClearedAltFt)
		if p.ClearedFL > 0 {
			level, alt, said = float64(p.ClearedFL)*100, traffic.PressureAltitudeFt(ua.AltFt, qnh), fmt.Sprintf("FL%03d", p.ClearedFL)
		}
		d := alt - level
		if ps.level != level {
			ps.level, ps.side, ps.reached, ps.offSince, ps.levelRep = level, 0, false, time.Time{}, false
			if math.Abs(d) > ch.LevelBustFt {
				ps.side = int(math.Copysign(1, d))
			}
		}
		if math.Abs(d) <= ch.LevelBustFt {
			ps.reached, ps.offSince, ps.levelRep = true, time.Time{}, false
		} else if ps.reached || ps.side < 0 && d > 0 || ps.side > 0 && d < 0 {
			if ps.offSince.IsZero() {
				ps.offSince = now
			}
			if !ps.levelRep && now.Sub(ps.offSince) >= secs(ch.LevelBustSec) {
				ps.levelRep = true
				sev := traffic.SeverityMajor
				if math.Abs(d) > 1000 {
					sev = traffic.SeveritySerious // estimate
				}
				add(traffic.ViolationLevelBust, sev, ruleLevelBust, fmt.Sprintf("cleared %s, %.0f ft off it", said, d), math.Abs(d), ch.LevelBustFt, ua.Position)
			}
		} else {
			ps.offSince = time.Time{}
		}
	}
	// The speed limit below FL100 (CAP 493 S1 Ch2 §3A).
	if ch.on(traffic.ViolationSpeed) && airborne {
		ias := traffic.IASFromGround(ua.GroundKts, ua.AltFt)
		if p.IASKts > 0 && now.Sub(pAt) < 10*time.Second {
			ias = p.IASKts
		}
		over := !p.SpeedExempt && traffic.PressureAltitudeFt(ua.AltFt, qnh) < ch.SpeedBelowFt && traffic.SpeedLimitApplies(cl, p.Rules) &&
			ias > ch.SpeedLimitKts+ch.SpeedMarginKts
		switch {
		case over:
			if ps.speedSince.IsZero() {
				ps.speedSince = now
			}
			if !ps.speedRep && now.Sub(ps.speedSince) >= secs(ch.SpeedSec) {
				ps.speedRep = true
				sev := traffic.SeverityMinor
				if ias > ch.SpeedLimitKts+30 {
					sev = traffic.SeverityMajor // estimate
				}
				add(traffic.ViolationSpeed, sev, ruleSpeed, fmt.Sprintf("%.0f kt IAS below %.0f ft", ias, ch.SpeedBelowFt), ias, ch.SpeedLimitKts, ua.Position)
			}
		case ias <= ch.SpeedLimitKts:
			ps.speedSince, ps.speedRep = time.Time{}, false
		default:
			ps.speedSince = time.Time{}
		}
	}
	// On the ground: runways, stop bars, the taxi route.
	nose := ua.Position
	if !airborne {
		model := pc.Model
		if model == "" {
			model = ua.Title
		}
		nose = traffic.NoseGear(ua.Position, ua.Heading, traffic.MotionProfileFor(model))
		for _, icao := range airports {
			g, err := cc.graph(icao)
			if err != nil || calc.HaversineNM(g.Layout.Latitude, g.Layout.Longitude, ua.Position.Lat, ua.Position.Lon) > playerNearNM {
				continue
			}
			cc.playerOnGround(now, ch, g, ua, nose, &ps, p, pc, hasPC, add)
		}
	} else {
		ps.runways = nil
		ps.taxiSince, ps.taxiRep = time.Time{}, false
	}
	ps.prev = nose
	x.mu.Lock()
	if x.cfg == c {
		x.ps = ps
		for _, e := range events {
			x.recordLocked(e)
		}
	}
	x.mu.Unlock()
	for _, e := range events {
		cc.log.printf("player violation: %s %s (%s)", e.Kind, e.Detail, e.Severity)
	}
}

// ourAirports are the airports of our traffic now.
func (cc *controlCenter) ourAirports() []string {
	var out []string
	for _, it := range cc.snapshotItems() {
		if it.ICAO != "" && !slices.Contains(out, it.ICAO) {
			out = append(out, it.ICAO)
		}
	}
	return out
}

// secs is s seconds.
func secs(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// playerOnGround checks the user aircraft ua on the ground at g's airport:
// on a runway or past its holding point without a clearance (CAP 493 S2
// Ch1 §10C.2), across a lit stop bar (§11A.4), off its taxi route.
func (cc *controlCenter) playerOnGround(now time.Time, ch PlayerChecks, g *airport.Graph, ua *traffic.TrackedAircraft, nose airport.LatLon, ps *playerCheckState,
	p PlayerATC, pc PlayerClearance, hasPC bool, add func(k traffic.ViolationKind, sev, rule, detail string, value, limit float64, at airport.LatLon)) {
	l := g.Layout
	icao := l.ICAO
	clearedOn := func(r airport.Runway) bool {
		if !hasPC || !strings.EqualFold(pc.ICAO, icao) {
			return false
		}
		switch pc.Phase {
		case PlayerLineUp, PlayerTakeoff, PlayerLanding, PlayerCrossing:
		default:
			return false
		}
		cr, ok := runwayOf(l, pc.Runway)
		if !ok {
			return false
		}
		// Its own runway, or one crossing it while it is on its own (a
		// take-off on 24 runs through 12/30).
		return cr.Name() == r.Name() || runwaysCross(cr, r) && onRunwayWithin(cr, ua.Position, 0)
	}
	if ps.runways == nil {
		ps.runways = map[string]bool{}
	}
	for _, r := range l.Runways {
		a, b := r.Primary.Threshold, r.Secondary.Threshold
		along := calc.AlongTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, nose.Lat, nose.Lon)
		onPave := along >= 0 && along <= r.Length && math.Abs(calc.CrossTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, nose.Lat, nose.Lon)) <= r.Width/2
		past := false
		for i := range g.Nodes {
			n := airport.NodeID(i)
			hs := g.Nodes[i].HoldShort
			if hs == nil || hs.Runway != r.Index || calc.HaversineMeters(g.Nodes[i].Position.Lat, g.Nodes[i].Position.Lon, nose.Lat, nose.Lon) > 120 {
				continue
			}
			if !pastHoldLine(g, n, nose, ch.PastLineM) {
				continue
			}
			past = true
			// Across a lit stop bar this second.
			if ch.on(traffic.ViolationStopBar) && ps.prev != (airport.LatLon{}) && !pastHoldLine(g, n, ps.prev, ch.PastLineM) && cc.barLit(g, n) {
				add(traffic.ViolationStopBar, traffic.SeveritySerious, ruleStopBar, fmt.Sprintf("the lit stop bar of runway %s crossed", r.Name()), 0, 0, nose)
			}
		}
		key := icao + " " + r.Name()
		if !onPave && !past {
			delete(ps.runways, key)
			continue
		}
		if !ch.on(traffic.ViolationRunwayIncursion) || clearedOn(r) || ps.runways[key] {
			continue
		}
		ps.runways[key] = true
		sev, where := traffic.SeverityMajor, "past the holding point of runway "+r.Name()
		if onPave {
			sev, where = traffic.SeveritySerious, "on runway "+r.Name()
		}
		add(traffic.ViolationRunwayIncursion, sev, ruleIncursion, where+" without a clearance", 0, 0, nose)
	}
	// Off its taxi route: on a named taxiway not on it.
	if !ch.on(traffic.ViolationTaxiRoute) || len(p.TaxiRoute) == 0 || p.TaxiICAO != "" && p.TaxiICAO != icao || ua.GroundKts < 3 {
		return
	}
	loc, ok := airport.Locate(airport.LocateQuery{Position: ua.Position, OnGround: true}, []*airport.Layout{l})
	off := ok && loc.Feature == airport.OnTaxiway && loc.Name != "" && loc.Meters == 0 && !slices.Contains(p.TaxiRoute, strings.ToUpper(loc.Name))
	if !off {
		ps.taxiSince, ps.taxiRep = time.Time{}, false
		return
	}
	if ps.taxiSince.IsZero() {
		ps.taxiSince = now
	}
	if !ps.taxiRep && now.Sub(ps.taxiSince) >= secs(ch.TaxiDeviationSec) {
		ps.taxiRep = true
		add(traffic.ViolationTaxiRoute, traffic.SeverityMinor, ruleTaxiRoute, fmt.Sprintf("on %s, cleared via %s", loc.Name, strings.Join(p.TaxiRoute, ", ")), 0, 0, ua.Position)
	}
}

// barLit reports whether holding point n's stop bar burns (the lighting
// view: in service and not released, or as a player set it).
func (cc *controlCenter) barLit(g *airport.Graph, n airport.NodeID) bool {
	for _, b := range cc.lighting(g).StopBars {
		if b.Node == n {
			return b.Lit
		}
	}
	return false
}
