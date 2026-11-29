package world

import (
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Fuel vehicles for the schedule (#1723): each managed airport has as many
// as its busiest FuelTruckTurn of departures still to fuel needs
// (traffic.FuelTrucksFor), or more by its stands, sized again every
// fuelSizeEvery and at once on a density change; its limits' number
// (airport.Limits.FuelTrucks) stays. On an actuator's connection the
// director's schedule is not here: its fleets stay by the stands.

// fuelSizeEvery: how often the fuel vehicles are sized for the schedule.
const fuelSizeEvery = 30 * time.Second

// fuelFleetTick sizes the managed airports' fuel vehicles for the
// departures planned there, those not yet pushed back.
func (s *scheduler) fuelFleetTick(now time.Time) {
	ls, ok := s.cc.sim.(*localSim)
	if !ok {
		return
	}
	if !s.fuelResize.Swap(false) && !s.fuelSizedAt.IsZero() && now.Sub(s.fuelSizedAt) < fuelSizeEvery {
		return
	}
	s.fuelSizedAt = now
	pushes := map[string][]time.Time{}
	for _, icao := range s.airports() {
		pushes[icao] = nil
	}
	for _, f := range s.mgr.Flights() {
		if f.Kind != "departure" || f.Rules == "VFR" || f.Status > traffic.FlightBoarding {
			continue
		}
		if at := departurePushAt(f); at.After(now) {
			pushes[f.Airport] = append(pushes[f.Airport], at)
		}
	}
	for icao, p := range pushes {
		ls.setFuelNeed(icao, traffic.FuelTrucksFor(p))
	}
}
