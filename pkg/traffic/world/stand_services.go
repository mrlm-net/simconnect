package world

import (
	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// serviceVehicle is a stand service that says where it is (#1766).
type serviceVehicle interface {
	ObjectID() uint32
	Title() string
	State() traffic.VehicleState
	Track() (traffic.GroundPose, []airport.LatLon, bool)
}

// standService is one of a departure's stand services: kind "stairs",
// "gpu" or "bus"; for a bus n (0: the first) and deboard (taking an
// arrival's passengers off, a turnaround's).
type standService struct {
	kind    string
	n       int
	deboard bool
	v       serviceVehicle
}

// addServices keeps its stand services as made: the stairs, GPU, the
// boarding buses and the deboarding ones (#1766). nil ones are left out.
func (it *controlled) addServices(stairs, gpu traffic.FuelService, buses, deboard []traffic.FuelService) {
	var add []standService
	if v, ok := stairs.(serviceVehicle); ok {
		add = append(add, standService{kind: "stairs", v: v})
	}
	if v, ok := gpu.(serviceVehicle); ok {
		add = append(add, standService{kind: "gpu", v: v})
	}
	for _, list := range []struct {
		buses   []traffic.FuelService
		deboard bool
	}{{deboard, true}, {buses, false}} {
		for i, b := range list.buses {
			if v, ok := b.(serviceVehicle); ok {
				if bus, ok := b.(*traffic.SimObjectBus); ok && list.deboard {
					bus.SetDeboarding(true) // its trips the other way (#1767)
				}
				add = append(add, standService{kind: "bus", n: i, deboard: list.deboard, v: v})
			}
		}
	}
	if len(add) == 0 {
		return
	}
	it.mu.Lock()
	it.services = append(it.services, add...)
	it.mu.Unlock()
}

// serviceViews are its stand services as VehicleViews (#1766): kind,
// object, state, where and the way still to drive; a bus's N (1: the
// first) and Deboard.
func (it *controlled) serviceViews() []VehicleView {
	it.mu.Lock()
	list := append([]standService(nil), it.services...)
	it.mu.Unlock()
	var out []VehicleView
	for _, s := range list {
		v := vehicleView(s.kind, s.v.ObjectID(), s.v.Title(), s.v.State(), s.v.Track)
		if s.kind == "bus" {
			v.N, v.Deboard = s.n+1, s.deboard
			if d, ok := s.v.(interface {
				Doors() (traffic.BusDoors, string)
			}); ok {
				v.Doors, v.DoorSide = d.Doors()
			}
			if b, ok := s.v.(*traffic.SimObjectBus); ok {
				v.Capacity = busCapacity(b.Title())
				v.Trip, v.Trips = b.Trip()
			}
		}
		out = append(out, v)
	}
	return out
}

// deboardServices are the stairs and buses taking an arrival's passengers
// off once it has parked on a remote stand (#1771): an airliner landing
// injected that no turnaround's departure takes off (that one brings its
// own, r.adopt). nil none: on a gate, or none in the simulator. Kept for
// ControlView.Vehicles, as a departure's.
func (cc *controlCenter) deboardServices(r SpawnRequest, g *airport.Graph, reqBase uint32, prof traffic.MotionProfile) (traffic.FuelService, []traffic.FuelService) {
	if r.Kind != "arrival" || r.Turnaround || r.AILanding {
		return nil, nil
	}
	d := r
	d.Kind = "departure" // the stairs as a departure's on the same stand
	s := cc.stairs(d, g, reqBase, prof)
	if s == nil {
		return nil, nil
	}
	return s, cc.buses(g, reqBase, prof, s)
}
