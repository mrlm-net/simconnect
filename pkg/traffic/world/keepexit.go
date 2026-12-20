package world

import (
	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// plainExit is whether arrival it is planned off its runway by an exit
// ahead, not back along it (ArrivalPlan.EndTurn, Backtrack): its way off
// is that exit (#1719).
func plainExit(it *controlled) bool {
	plan := it.arr.Plan()
	return plan != nil && !(plan.EndTurn || plan.Backtrack)
}

// lookable is whether arrival it's way off is looked at (keepWayOffClear):
// before it touches down, and one off by an exit ahead on its roll too,
// which may still be sent off by another one ahead (#1719).
func lookable(it *controlled) bool {
	if beforeTouchdown(it) {
		return true
	}
	return it.arr.State() == traffic.ArrivalRollout && plainExit(it)
}

// takenFor is where arrival it's way off must keep clear of: for one off
// by an exit ahead (plain), where aircraft stand on the ground already
// (standingTaken; one taxiing there stops short of it,
// GroundPicture.ReportWayOff); where departures hold short or will
// otherwise (wayOffTaken).
func takenFor(it *controlled, items []*controlled, plain bool) []airport.Occupied {
	if plain {
		return standingTaken(it, items)
	}
	return wayOffTaken(it, items)
}

// standingTaken are the places where aircraft at it's airport stand on
// the ground off their stands: departures holding short, pushed back and
// waiting for their taxi, or stopped taxiing; arrivals waiting for their
// taxi or holding short clear of their runway, or stopped taxiing in.
// Before, only departures holding short were looked for (#1719), and an
// arrival was planned off by an exit where one of the others stood: at
// TFFJ one pushed back onto B beside 10/28 waiting for its tug, or an
// arrival off by B stopped behind the departures queued for C. It stood
// on the runway at B's mouth, and the departures held for it (VECTOR.PRO
// #133).
func standingTaken(it *controlled, items []*controlled) []airport.Occupied {
	var occ []airport.Occupied
	for _, o := range items {
		if o == it || o.ICAO != it.ICAO {
			continue
		}
		var holding, waiting, taxiing bool
		switch {
		case o.dep != nil:
			st := o.dep.State()
			holding, waiting, taxiing = st == traffic.TaxiHoldingShort, st == traffic.TaxiAwaitingTaxi, st == traffic.TaxiTaxiing
		case o.arr != nil:
			st := o.arr.State()
			holding, waiting, taxiing = st == traffic.ArrivalHoldingShort, st == traffic.ArrivalAwaitingTaxi, st == traffic.ArrivalTaxiing
		}
		if !holding && !waiting && !taxiing {
			continue
		}
		o.mu.Lock()
		pos, model := o.view.Position, o.view.Model
		stands := holding || waiting && o.onStand() == "" || taxiing && o.stoppedBy != ""
		o.mu.Unlock()
		if !stands || pos == (airport.LatLon{}) {
			continue
		}
		occ = append(occ, airport.Occupied{Points: []airport.LatLon{pos}, HalfSpan: traffic.MotionProfileFor(model).SpanMeters / 2})
	}
	return occ
}
