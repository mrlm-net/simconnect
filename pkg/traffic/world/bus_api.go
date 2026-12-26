package world

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// A host's passenger system drives the apron buses (#1767–#1769):
//
//	POST /api/control/{id}/passengers {"count": n}
//	POST /api/control/{id}/busgate {"lat", "lon", "heading"}
//	POST /api/control/{id}/bus/{trip}/loaded | empty
//
// {id} is the aircraft's ControlView.ID or its call sign. Without these the
// buses run as before.

// busCapacity is how many passengers a bus of title carries (#1767); 0 not
// known. GSX's Cobus: "up to 110 passengers … (according to IATA AHM 950)",
// COBUS Industries' page of its full-size apron bus (the Cobus Icon L, read
// 2026-12-25; the Cobus 3000's own page could not be read). The Neoplan and
// MSFS's own "Bus Apron 02": no source read, not known.
func busCapacity(title string) int {
	if title == gsxBusEurope {
		return 110
	}
	return 0
}

// busLoads is how many loads n passengers make in buses of capacity cap
// (#1767): ceil(n/cap); with cap not known, one a bus of the flight's
// buses as before.
func busLoads(n, cap, buses int) int {
	if cap <= 0 || n <= 0 {
		return buses
	}
	return (n + cap - 1) / cap
}

// busesOf are its buses: boarding (deboard false) or deboarding.
func (it *controlled) busesOf(deboard bool) []*traffic.SimObjectBus {
	it.mu.Lock()
	defer it.mu.Unlock()
	var out []*traffic.SimObjectBus
	for _, s := range it.services {
		if b, ok := s.v.(*traffic.SimObjectBus); ok && s.kind == "bus" && s.deboard == deboard {
			out = append(out, b)
		}
	}
	return out
}

// errNoBuses: the aircraft has no apron buses.
var errNoBuses = errors.New("no apron buses for this aircraft")

// setPassengers gives its buses its passenger count (#1767): its loads by
// the buses' capacity, shared out among its buses (each further load by a
// bus coming back), and each bus then waits for its host's word (#1769).
// A departure's count is its boarding buses'; an arrival's (and a
// turnaround's deboarding buses, whose count is the arrival's) its
// deboarding buses'.
func (it *controlled) setPassengers(n int) error {
	list := it.busesOf(it.arr != nil)
	if len(list) == 0 {
		return errNoBuses
	}
	loads := busLoads(n, busCapacity(list[0].Title()), len(list))
	for _, b := range list {
		b.SetLoads(loads, len(list), true)
	}
	// A turnaround's deboarding buses wait for the host too, their loads
	// as they are.
	if it.arr == nil {
		if deb := it.busesOf(true); len(deb) > 0 {
			for _, b := range deb {
				b.SetLoads(len(deb), len(deb), true)
			}
		}
	}
	return nil
}

// setBusGate gives each of its buses its stop, the bus gate's door
// (#1768).
func (it *controlled) setBusGate(door airport.LatLon, heading float64) error {
	list := append(it.busesOf(false), it.busesOf(true)...)
	if len(list) == 0 {
		return errNoBuses
	}
	for _, b := range list {
		b.SetStop(door, heading)
	}
	return nil
}

// busSignal tells its buses that load trip is loaded or empty (#1769).
func (it *controlled) busSignal(trip int, what string) error {
	list := append(it.busesOf(false), it.busesOf(true)...)
	if len(list) == 0 {
		return errNoBuses
	}
	for _, b := range list {
		b.Signal(trip, what)
	}
	return nil
}

// registerBuses adds the bus routes (#1767–#1769).
func registerBuses(mux *http.ServeMux, center func(http.ResponseWriter) *controlCenter) {
	find := func(w http.ResponseWriter, r *http.Request) *controlled {
		cc := center(w)
		if cc == nil {
			return nil
		}
		key := r.PathValue("id")
		var it *controlled
		if id, err := strconv.Atoi(key); err == nil {
			cc.mu.Lock()
			it = cc.items[id]
			cc.mu.Unlock()
		} else {
			it = cc.byTail(strings.ToUpper(key))
		}
		if it == nil {
			http.Error(w, "no such aircraft", http.StatusNotFound)
		}
		return it
	}
	answer := func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, errNoBuses):
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		case err != nil:
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}
	mux.HandleFunc("POST /api/control/{id}/passengers", func(w http.ResponseWriter, r *http.Request) {
		it := find(w, r)
		if it == nil {
			return
		}
		var req struct {
			Count int `json:"count"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Count <= 0 {
			http.Error(w, "count: a number of passengers above 0", http.StatusBadRequest)
			return
		}
		answer(w, it.setPassengers(req.Count))
	})
	mux.HandleFunc("POST /api/control/{id}/busgate", func(w http.ResponseWriter, r *http.Request) {
		it := find(w, r)
		if it == nil {
			return
		}
		var req struct {
			Lat     *float64 `json:"lat"`
			Lon     *float64 `json:"lon"`
			Heading float64  `json:"heading"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Lat == nil || req.Lon == nil {
			http.Error(w, "lat, lon: the bus gate door's apron side; heading: out of the building", http.StatusBadRequest)
			return
		}
		answer(w, it.setBusGate(airport.LatLon{Lat: *req.Lat, Lon: *req.Lon}, req.Heading))
	})
	mux.HandleFunc("POST /api/control/{id}/bus/{trip}/{what}", func(w http.ResponseWriter, r *http.Request) {
		it := find(w, r)
		if it == nil {
			return
		}
		trip, err := strconv.Atoi(r.PathValue("trip"))
		what := r.PathValue("what")
		if err != nil || trip < 1 || what != "loaded" && what != "empty" {
			http.Error(w, "bus/{trip}/loaded or empty, trip 1 the flight's first load", http.StatusBadRequest)
			return
		}
		answer(w, it.busSignal(trip, what))
	})
}
