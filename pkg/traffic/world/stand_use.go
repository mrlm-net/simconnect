package world

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Stand use (#833): which stands a flight takes, by what the scenery says
// each parking spot is (its TYPE: gate, GA ramp, cargo ramp, military):
// an airline's passenger flight a gate first, then another ramp when the
// gates are full, never a cargo or military stand; GA and business flights
// a GA ramp first; a cargo airline a cargo stand first. Live, LKPR: TVS
// flights stood on the north GA ramps (N51–N58) with gates free, the
// scheduler having asked for no type at all.
const (
	standAirline = ""      // passenger airline: gates first
	standGA      = "ga"    // light aircraft, business jets: GA ramps first
	standCargo   = "cargo" // cargo airline: cargo stands first
)

var (
	gateStands = []types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE{
		types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_SMALL, types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_MEDIUM,
		types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_HEAVY, types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_EXTRA,
	}
	cargoStands = []types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE{types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_RAMP_CARGO}
	// civilStands are every civil stand but the cargo ones: gates, GA
	// ramps and the untyped (a scenery that types nothing).
	civilStands = append(append([]types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE{types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_NONE,
		types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_DOCK_GA}, gateStands...), gaRamps...)
)

// standPreferences are the stand types a use tries, in order.
func standPreferences(use string) [][]types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE {
	switch use {
	case standGA:
		return [][]types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE{gaRamps, civilStands}
	case standCargo:
		return [][]types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE{cargoStands, gaRamps, civilStands}
	}
	return [][]types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE{gateStands, civilStands}
}

// standFits reports whether l has a stand that assignStand could give an
// aircraft of model (a title, with or without its livery, or a type) for
// use: one of use's stand types wide enough for the half span spawn gives
// the allocator (traffic.StandHalfSpan, traffic.ParksOn). Free or not.
func standFits(l *airport.Layout, model, use string) bool {
	m, _, _ := strings.Cut(model, liverySep)
	half := traffic.StandHalfSpan(m)
	for _, kinds := range standPreferences(use) {
		if traffic.ParksOn(l, half, kinds...) {
			return true
		}
	}
	return false
}

// standFreeFor reports whether one of the stands standFits finds is free
// now, or held only by parked aircraft, which give one up for a flight of
// ours (traffic.StandAllocator.FreeOrParked).
func standFreeFor(alloc *traffic.StandAllocator, l *airport.Layout, model, use string) bool {
	m, _, _ := strings.Cut(model, liverySep)
	half := traffic.StandHalfSpan(m)
	for _, kinds := range standPreferences(use) {
		for _, i := range l.SuitableStands(half, kinds...) {
			if alloc.FreeOrParked(i, half) {
				return true
			}
		}
	}
	return false
}

// assignStand gives req a stand of use's types, the first that has one
// free; the last error when none has.
func assignStand(alloc *traffic.StandAllocator, req traffic.StandRequirements, use string) (int, error) {
	err := traffic.ErrNoStand
	prefs := standPreferences(use)
	if req.NoJetway && use == standAirline {
		// Its own airstairs: every civil stand at once, so the allocator's
		// remote-first order (StandRequirements.NoJetway) chooses among
		// gates and ramps alike. Gates first, it only ever chose a gate
		// (live, LKPR: every CRJ7 on a jetway gate).
		prefs = [][]types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE{civilStands}
	}
	for _, kinds := range prefs {
		r := req
		r.Types = kinds
		var s int
		if s, err = alloc.Assign(r); err == nil {
			return s, nil
		}
	}
	return -1, err
}

// reachableStand is stand s, assigned to req.Owner for an arrival off
// runway (an end), if runway has a way in to it (StandAllocator.TaxiIn),
// else another assigned as assignStand does with s and every other
// without one avoided, each told to skipped; an error when none is left.
// Never a stand only to be refused when its taxi-in is planned
// (VECTOR.PRO #132 f: KJFK, "arrival DAL817 could not be spawned:
// airport: no route: node 252 to node 3298"; 8 of its 248 stands no
// runway reaches).
func reachableStand(alloc *traffic.StandAllocator, req traffic.StandRequirements, use string, s int, runway string, skipped func(int)) (int, error) {
	for alloc.TaxiIn(runway, s) < 0 {
		skipped(s)
		alloc.ReleaseOwner(req.Owner)
		req.Avoid = append(slices.Clone(req.Avoid), s)
		var err error
		if s, err = assignStand(alloc, req, use); err != nil {
			return -1, fmt.Errorf("no stand runway %s has a way in to: %w", runway, err)
		}
	}
	return s, nil
}
