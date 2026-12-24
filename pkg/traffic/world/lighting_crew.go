package world

import (
	"errors"
	"fmt"
	"math"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// The crews and the aerodrome lighting (#1765). Each depends on a light
// only as a player left it: the AI's rule has every light a crew needs on
// and releases a stop bar for every clearance past it, so with nobody
// switching anything the traffic runs as before.
//
//   - An arrival does not land on a runway whose edge lights are off at
//     night or in low visibility on it: at its decision point (crewDecides)
//     it goes around, "runway lights off".
//   - A departure does not take off from a runway whose edge lights are off
//     at night: the take-off clearance is declined ("unable, runway 24
//     lights are off") and refused as a clearance is (422).
//   - A taxiing aircraft stops at a lit stop bar, cleared past it or not,
//     and calls the position switching it; it goes on once the bar is off.
//     A departure cleared onto its runway holds short of its own runway
//     holding point the same way (guardLineUps).
//
// The score: charged to the owning position only for lighting the player
// could see and switch there (the #107 rule): a go-around for runway lights
// a player left off (GameEventLighting, at the go-around's price, the
// rules' noLanding), and the wait at a stop bar a player keeps lit, on the
// position switching it. An AI position never charges the player: it
// never leaves a light off that a crew needs.

// ErrRunwayUnlit: a take-off declined by its crew, the runway's lights off
// at night.
var ErrRunwayUnlit = errors.New("world: the runway lights are off at night")

// runwayLightsOffWhy is the crew's go-around reason for runway lights off.
const runwayLightsOffWhy = "runway lights off"

// stopBarHeld is what a departure's crew holds short of its runway for
// (HoldLineUp, ControlView.departHeld) at its own lit stop bar.
const stopBarHeld = "stop bar"

// runwayUnlit reports whether runway end end at icao has its edge lights
// off while a crew needs them: at night, or (not nightOnly) in low
// visibility on it. Only a player's switch turns them off.
func (cc *controlCenter) runwayUnlit(icao, end string, nightOnly bool) bool {
	if cc.core == nil || cc.graph == nil || end == "" || !cc.core.lights.has(icao) {
		return false
	}
	g, err := cc.graph(icao)
	if err != nil {
		return false
	}
	_, e, ok := g.Layout.RunwayEnd(end)
	if !ok {
		return false
	}
	v, set := cc.core.lights.runwaySet(icao, e.Name, LightEdge)
	if !set || v.on {
		return false
	}
	if _, worked := cc.lightingWorked(icao, traffic.PosTower); !worked {
		return false // the AI's tower: the rule
	}
	if cc.lightNight(g) {
		return true
	}
	return !nightOnly && cc.lowVisibility(g, e.Name)
}

// forcedBar reports whether the stop bar at holding point n of g's airport
// is kept lit by a player: switched on, the owning position theirs.
func (cc *controlCenter) forcedBar(g *airport.Graph, n airport.NodeID) bool {
	if cc.core == nil {
		return false
	}
	on, ok := cc.core.lights.barSet(g.Layout.ICAO, n)
	if !ok || !on {
		return false
	}
	_, worked := cc.lightingWorked(g.Layout.ICAO, barOwner(g, n))
	return worked
}

// barFaces reports whether an aircraft at p meets holding point n's stop
// bar from the side it shows to: from farther off the runway than the bar
// (on its way toward the runway). A bar of an intermediate holding point
// (near no runway) faces both ways.
func barFaces(g *airport.Graph, n airport.NodeID, p airport.LatLon) bool {
	hs := g.Nodes[n].HoldShort
	if hs == nil || hs.Runway < 0 || hs.Runway >= len(g.Layout.Runways) {
		return true
	}
	r := g.Layout.Runways[hs.Runway]
	a, b := r.Primary.Threshold, r.Secondary.Threshold
	return math.Abs(calc.CrossTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon)) > hs.Offset
}

// barAhead is the first stop bar ahead of it, a taxiing aircraft as v
// has it, that it is cleared past and a player keeps lit; -1 none. A
// departure's own runway holding point is guardLineUps'.
func (cc *controlCenter) barAhead(it *controlled, v ControlView) airport.NodeID {
	g := it.graph
	own := ""
	if it.dep != nil {
		if r, ok := runwayOf(g.Layout, v.Runway); ok {
			own = r.Name()
		}
	}
	for _, p := range v.ClearedPast {
		if p.Node < 0 || int(p.Node) >= len(g.Nodes) || own != "" && p.Runway == own {
			continue
		}
		if barFaces(g, p.Node, v.Position) && cc.forcedBar(g, p.Node) {
			return p.Node
		}
	}
	return -1
}

// ownHold is the holding point of its own runway a departure as v has it
// holds at or taxis to; false none.
func ownHold(g *airport.Graph, v ControlView) (HoldPoint, bool) {
	r, ok := runwayOf(g.Layout, v.Runway)
	if !ok {
		return HoldPoint{}, false
	}
	if v.HoldAt != nil && v.HoldAt.Runway == r.Name() {
		return *v.HoldAt, true
	}
	for i := len(v.Nodes) - 1; i >= 0; i-- {
		if p, ok := holdPointOf(g, v.Nodes[i]); ok && p.Runway == r.Name() {
			return p, true
		}
	}
	return HoldPoint{}, false
}

// lineUpBarLit reports whether a departure cleared onto its runway (rwy,
// "06/24") must hold short for its own runway holding point's stop bar,
// kept lit by a player (guardLineUps).
func (cc *controlCenter) lineUpBarLit(it *controlled) bool {
	if it.graph == nil || cc.core == nil || !cc.core.lights.has(it.ICAO) {
		return false
	}
	it.mu.Lock()
	v := it.view
	it.mu.Unlock()
	p, ok := ownHold(it.graph, v)
	return ok && cc.forcedBar(it.graph, p.Node)
}

// stopBarCtl is what stops an aircraft at a stop bar: its departure's or
// arrival's controller.
type stopBarCtl interface {
	HoldAtStopBar(node airport.NodeID) error
	ClearStopBar()
}

func (it *controlled) stopBarCtl() stopBarCtl {
	switch {
	case it.dep != nil:
		return it.dep
	case it.arr != nil:
		return it.arr
	}
	return nil
}

// stopBarNearM: a crew this close to its stop bar and stopped has stopped
// at it (the nose HoldShortStopMeters short of the line; the reference
// point behind the nose).
const stopBarNearM = 60.0

// crewStopBars lets the crews of our taxiing aircraft stop at a lit stop
// bar on their way, cleared past it or not, call the position switching it
// once stopped there, and go on once it is off. Every second.
func (cc *controlCenter) crewStopBars() {
	if cc.core == nil || cc.stopBarsHeld.Load() == 0 && !cc.core.lights.any() {
		return
	}
	cc.mu.Lock()
	items := make([]*controlled, 0, len(cc.items))
	for _, it := range cc.items {
		items = append(items, it)
	}
	cc.mu.Unlock()
	for _, it := range items {
		ctl := it.stopBarCtl()
		if it.graph == nil || ctl == nil {
			continue
		}
		it.mu.Lock()
		v, on, node, said, lineUp := it.view, it.stopBarOn, it.stopBarNode, it.stopBarSaid, it.lineUpHeld == stopBarHeld
		it.mu.Unlock()
		// Held short of its own runway for its lit bar (guardLineUps).
		if lineUp {
			if p, ok := ownHold(it.graph, v); ok && v.State == traffic.TaxiHoldingShort.String() && !said {
				cc.stopBarCall(it, p)
			}
			continue
		}
		taxiing := v.OnGround && !v.Done && (it.dep != nil && (v.State == traffic.TaxiTaxiing.String() || v.State == traffic.TaxiHoldingShort.String()) ||
			it.arr != nil && (v.State == traffic.ArrivalTaxiing.String() || v.State == traffic.ArrivalHoldingShort.String()))
		bar := airport.NodeID(-1)
		if taxiing {
			bar = cc.barAhead(it, v)
		}
		if bar >= 0 {
			if err := ctl.HoldAtStopBar(bar); err != nil {
				if on {
					cc.releaseStopBar(it, ctl, "")
				}
				continue
			}
			if !on || node != bar {
				if !on {
					cc.stopBarsHeld.Add(1)
				}
				it.mu.Lock()
				it.stopBarOn, it.stopBarNode, it.stopBarSaid = true, bar, false
				it.mu.Unlock()
				said = false
				cc.log.printf("%-6s crew: stopping at the lit stop bar at node %d", it.Tail, bar)
			}
			p, _ := holdPointOf(it.graph, bar)
			near := calc.HaversineMeters(v.Position.Lat, v.Position.Lon, p.Position.Lat, p.Position.Lon) < stopBarNearM
			if !said && near && v.GroundSpeed < 1 {
				cc.stopBarCall(it, p)
			}
			continue
		}
		if on {
			cc.releaseStopBar(it, ctl, "the stop bar off, going on")
		} else if v.StopBar != nil {
			it.mu.Lock()
			it.view.StopBar, it.stopBarSaid = nil, false
			it.mu.Unlock()
		}
	}
}

// stopBarCall: its crew, stopped at the lit stop bar p, calls the position
// switching it, and its strip says why it stands (ControlView.stopBar).
func (cc *controlCenter) stopBarCall(it *controlled, p HoldPoint) {
	owner := barOwner(it.graph, p.Node)
	at := ""
	for _, e := range it.graph.Adj[p.Node] {
		if e.Name != "" {
			at = e.Name
			break
		}
	}
	it.mu.Lock()
	it.stopBarSaid = true
	it.view.StopBar = &StopBarHeld{HoldPoint: p, Owner: string(owner)}
	it.mu.Unlock()
	cc.log.printf("%-6s crew: holding at the lit stop bar at node %d (%s)", it.Tail, p.Node, owner)
	it.say(traffic.StopBarLit(owner, it.Tail, at))
}

// releaseStopBar lets it go on past the stop bar it was held at.
func (cc *controlCenter) releaseStopBar(it *controlled, ctl stopBarCtl, why string) {
	ctl.ClearStopBar()
	it.mu.Lock()
	was := it.stopBarOn
	it.stopBarOn, it.stopBarSaid, it.view.StopBar = false, false, nil
	it.mu.Unlock()
	if was {
		cc.stopBarsHeld.Add(-1)
	}
	if why != "" {
		cc.log.printf("%-6s crew: %s", it.Tail, why)
	}
}

// StopBarHeld is the lit stop bar a crew stands at (ControlView.stopBar)
// and the position that switches it: the duty the wait is on.
type StopBarHeld struct {
	HoldPoint
	Owner string `json:"owner"`
}

// crewTakeoffUnlit: a departure's crew declines a take-off from a runway
// whose lights are off at night, and says so; nil when they are on.
func (it *controlled) crewTakeoffUnlit() error {
	it.mu.Lock()
	rwy := it.view.Runway
	it.mu.Unlock()
	if !it.cc.runwayUnlit(it.ICAO, rwy, true) {
		return nil
	}
	it.cc.log.printf("%-6s crew: unable to take off, runway %s lights off at night", it.Tail, rwy)
	it.say(traffic.RunwayUnlit(it.Tail, rwy))
	return fmt.Errorf("takeoff: runway %s: %w", rwy, ErrRunwayUnlit)
}

// scoreLightsOff costs a go-around for runway lights a player left off:
// the controller's error, not the crew's (the go-around's price, noLanding).
func (cc *controlCenter) scoreLightsOff(icao, tail, end string) {
	g := cc.game
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.On && g.ICAO == icao {
		g.event(cc.clock.Now(), GameEventLighting, -g.Rules.NoLanding, tailsOf(tail), "%s went around: runway %s lights off", tail, end)
	}
}
