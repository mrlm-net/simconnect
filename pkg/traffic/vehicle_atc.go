package traffic

import (
	"math"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// Service vehicles under ATC (#752): on a controlled airport a tug or a
// fuel truck drives onto the manoeuvring area as any other traffic does.
// Before a taxiway it holds and asks ground to proceed; before a runway
// it holds short and asks to cross, and reports vacated once off it. The
// vehicle roads and the aprons need no clearance. Each point is asked of
// a VehicleATC (the World's controllers), again each frame until cleared.

// VehicleGate is what a vehicle asks for.
type VehicleGate string

const (
	GateTaxiway VehicleGate = "taxiway" // proceed via the taxiways ahead
	GateRunway  VehicleGate = "runway"  // cross the runway
)

// VehicleRequest is a vehicle's request at a gate on its way.
type VehicleRequest struct {
	Vehicle  uint32 // its object ID
	Kind     string // "tug", "fuel truck"
	Gate     VehicleGate
	Taxiways []string // GateTaxiway: the taxiways of the stretch, in order
	Runway   string   // GateRunway: the runway ("06/24")
	At       airport.LatLon
}

// VehicleATC clears vehicles (#752): Cleared is asked at each gate until
// it is true (the first ask makes the call); Vacated is told once the
// vehicle is off a runway it crossed.
type VehicleATC interface {
	Cleared(r VehicleRequest) bool
	Vacated(r VehicleRequest)
}

// ATCAware is a vehicle that asks ATC (SimObjectTug, SimObjectFuelTruck).
type ATCAware interface {
	SetATC(atc VehicleATC, l *airport.Layout, kind string)
}

// Where a vehicle holds: VehicleHoldTaxiwayM before a taxiway's edge,
// VehicleHoldRunwayM outside a runway's (its holding point).
const (
	// VehicleTaxiwayAlongM: a vehicle driving this far along taxiways
	// asks for them; a shorter stretch is a road crossing one.
	VehicleTaxiwayAlongM = 30.0
	VehicleHoldTaxiwayM  = 5.0
	// VehicleTaxiwayJoinM: taxiway stretches this close are asked for
	// together.
	VehicleTaxiwayJoinM = 60.0
	VehicleHoldRunwayM  = 40.0
	// VehicleAskAheadM: a vehicle asks for a gate this far before it, not
	// as it sets off (the call heard long before it got there): about 30 s
	// at road speed, as long as an answer takes, so it drives on without
	// stopping (live, LKPR: asked 80 m before, Tug 5 waited up to 27 s at
	// each of four gates and came too late for OKJTE's push).
	VehicleAskAheadM = 250.0
	// VehicleGateAllowance: a vehicle's time to arrive allows this much
	// more for each gate on its way (its call and answer).
	VehicleGateAllowance = 45 * time.Second
	vehicleGateStep      = 2.0
)

// vehicleGate is a gate on a path: from at to end (meters along it).
type vehicleGate struct {
	VehicleRequest
	at, end          float64
	cleared, vacated bool
}

// vehicleGates are the gates on path through l: each taxiway stretch from
// where it starts (a runway crossing inside it a gate of its own), each
// runway VehicleHoldRunwayM before its edge.
func vehicleGates(l *airport.Layout, path *GroundPath) []vehicleGate {
	if l == nil || path == nil {
		return nil
	}
	var out []vehicleGate
	var cur *vehicleGate
	closeCur := func(s float64) {
		if cur != nil {
			cur.end = s
			// A road across a taxiway: given way as on any crossing, no call.
			if cur.Gate == GateRunway || cur.end-cur.at >= VehicleTaxiwayAlongM {
				out = append(out, *cur)
			}
			cur = nil
		}
	}
	for s := 0.0; s <= path.Length(); s += vehicleGateStep {
		p := path.PointAt(s)
		if r, ok := l.RunwayAt(p, VehicleHoldRunwayM); ok {
			if cur == nil || cur.Gate != GateRunway || cur.Runway != r.Name() {
				closeCur(s)
				cur = &vehicleGate{VehicleRequest: VehicleRequest{Gate: GateRunway, Runway: r.Name(), At: p}, at: s}
			}
			continue
		}
		name, on := l.TaxiwayAt(p)
		if !on {
			closeCur(s)
			continue
		}
		if cur == nil || cur.Gate != GateTaxiway {
			closeCur(s)
			// Taxiways a short way after the last ones: the same clearance
			// ("proceed via H1, H, G").
			if n := len(out); n > 0 && out[n-1].Gate == GateTaxiway && s-out[n-1].end <= VehicleTaxiwayJoinM {
				g := out[n-1]
				out, cur = out[:n-1], &g
			} else {
				cur = &vehicleGate{VehicleRequest: VehicleRequest{Gate: GateTaxiway, At: p}, at: math.Max(0, s-VehicleHoldTaxiwayM)}
			}
		}
		if name != "" && (len(cur.Taxiways) == 0 || cur.Taxiways[len(cur.Taxiways)-1] != name) {
			cur.Taxiways = append(cur.Taxiways, name)
		}
	}
	closeCur(path.Length())
	return out
}

// reachesRunway reports whether path comes onto a runway's pavement
// between from and to (meters along it).
func reachesRunway(l *airport.Layout, path *GroundPath, from, to float64) bool {
	if l == nil || path == nil {
		return false
	}
	for s := from; s < to; s += vehicleGateStep {
		if _, on := l.RunwayAt(path.PointAt(s), 0); on {
			return true
		}
	}
	_, on := l.RunwayAt(path.PointAt(to), 0)
	return on
}

// gateStop is where on m's path the vehicle must stop for the first gate
// not cleared (false: none ahead), asking ATC as it comes; a runway
// crossed behind it is reported vacated.
func (y *vehicleYield) gateStop(m *GroundMover) (float64, bool) {
	// Not created yet (no object): it neither drives nor asks.
	if y.atc == nil || m == nil || y.self == 0 {
		return 0, false
	}
	if y.gatesFor != m {
		y.gates, y.gatesFor = vehicleGates(y.layout, m.Path()), m
		// Starting on a taxiway (a tug at the nose after the push): part of
		// the push, no call; holding it where it stands jerked it (#769).
		for i := range y.gates {
			g := &y.gates[i]
			switch {
			case g.at <= VehicleHoldTaxiwayM && g.Gate == GateTaxiway:
				g.cleared = true
			// Starting inside a runway's holding distance on a way that
			// never comes onto it (a tug backing off the nose of one pushed
			// out beside the runway): leaving it, not crossing it, so
			// nothing to ask or report (VECTOR.PRO #133: at TFFJ the tug of
			// each departure pushed onto B beside 10/28 asked to cross it,
			// held at the nose while the runway was busy, and the crew,
			// waiting for its tug, never asked to taxi).
			case g.Gate == GateRunway && g.at < vehicleGateStep && !reachesRunway(y.layout, m.Path(), g.at, g.end):
				g.cleared, g.vacated = true, true
			}
		}
	}
	s := m.Pose().Distance
	for i := range y.gates {
		g := &y.gates[i]
		g.Vehicle, g.Kind = y.self, y.kind
		if g.Gate == GateRunway && g.cleared && !g.vacated && s > g.end {
			g.vacated = true
			y.atc.Vacated(g.VehicleRequest)
		}
		if g.cleared || s > g.at+1 && s > g.end {
			continue
		}
		if s > g.at+1 {
			g.cleared = true // already on it (it started there): on its way
			continue
		}
		if g.at-s > VehicleAskAheadM {
			return g.at, true // asks when it comes up to it, not from afar
		}
		if y.atc.Cleared(g.VehicleRequest) {
			g.cleared = true
			continue
		}
		return g.at, true
	}
	return 0, false
}

// SetATC makes the vehicle ask atc at the gates of its ways through l
// (#752); kind is how it is called ("tug", "fuel truck").
func (y *vehicleYield) SetATC(atc VehicleATC, l *airport.Layout, kind string) {
	y.atc, y.layout, y.kind = atc, l, kind
}
