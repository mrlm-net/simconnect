package world

import (
	"fmt"
	"strings"
	"sync"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Service vehicles under ATC (#752): a tug or fuel truck about to drive
// along taxiways calls ground and goes once told "proceed"; one about to
// cross a runway calls the tower, waits in the tower's crossing queue as
// an aircraft does and crosses once cleared; off it, it reports vacated.

// vehicleATC answers the vehicles of all airports (traffic.VehicleATC
// through vehicleAt, one per airport).
type vehicleATC struct {
	cc    *controlCenter
	mu    sync.Mutex
	reqs  map[string]*vehicleReq
	names map[uint32]string
	n     map[string]int // by kind: the next number
}

type vehicleReq struct {
	icao    string
	r       traffic.VehicleRequest
	name    string
	cleared bool
	waiting bool // a runway crossing in the tower's queue
	given   bool // the tower's clearance said
}

// vehicleAt is the vehicles' ATC at one airport.
type vehicleAt struct {
	v    *vehicleATC
	icao string
}

func (a vehicleAt) Cleared(r traffic.VehicleRequest) bool { return a.v.cleared(a.icao, r) }
func (a vehicleAt) Vacated(r traffic.VehicleRequest)      { a.v.vacated(a.icao, r) }

// vehicles is the control center's vehicle ATC, made once.
func (cc *controlCenter) vehicles() *vehicleATC {
	cc.vehOnce.Do(func() {
		cc.vehATC = &vehicleATC{cc: cc, reqs: map[string]*vehicleReq{}, names: map[uint32]string{}, n: map[string]int{}}
	})
	return cc.vehATC
}

// giveATC has vehicle v (a tug, a fuel truck) ask ATC at icao (#752).
func (cc *controlCenter) giveATC(v any, l *airport.Layout, kind string) {
	if a, ok := v.(traffic.ATCAware); ok && l != nil {
		a.SetATC(vehicleAt{v: cc.vehicles(), icao: l.ICAO}, l, kind)
	}
}

// vehicleWords are the radio words of the kinds giveATC is given.
var vehicleWords = map[string]string{"tug": "Tug", "fuel truck": "Fuel", "stairs": "Stairs", "GPU": "GPU",
	"bus": "Bus", "follow-me": "Follow-me"}

// name is how vehicle id of kind is called: "Tug 3", "Fuel 2",
// "Follow-me 1"; a kind not known is "Vehicle".
func (v *vehicleATC) name(id uint32, kind string) string {
	if n, ok := v.names[id]; ok {
		return n
	}
	word, ok := vehicleWords[kind]
	if !ok {
		word = "Vehicle"
	}
	v.n[word]++
	n := fmt.Sprintf("%s %d", word, v.n[word])
	v.names[id] = n
	return n
}

func reqKey(icao string, r traffic.VehicleRequest) string {
	return fmt.Sprintf("%s %d %s %s %s", icao, r.Vehicle, r.Gate, r.Runway, strings.Join(r.Taxiways, ","))
}

// cleared answers a vehicle's ask at a gate: the first ask makes its call.
func (v *vehicleATC) cleared(icao string, r traffic.VehicleRequest) bool {
	v.mu.Lock()
	k := reqKey(icao, r)
	q := v.reqs[k]
	if q != nil {
		ok := q.cleared
		v.mu.Unlock()
		return ok
	}
	q = &vehicleReq{icao: icao, r: r, name: v.name(r.Vehicle, r.Kind)}
	if r.Gate == traffic.GateRunway {
		q.waiting = true // the tower decides in its turn (crossingUsers, crossCleared)
	}
	v.reqs[k] = q
	v.mu.Unlock()
	// The call itself on the World's pending queue, not here: this runs in
	// the aircraft's frame on the connection's goroutine, and the station
	// lookup and the transmission held every aircraft back 110 ms (live,
	// LKPR: OEZBA's frame each time its tug or fuel truck asked).
	v.cc.pending.later(v.cc.clock.Now(), func() { v.ask(q) })
	return false
}

// ask makes vehicle request q's radio call: a taxiway's answered after
// atcAnswerDelay, a runway crossing left to the tower.
func (v *vehicleATC) ask(q *vehicleReq) {
	cc, icao, r := v.cc, q.icao, q.r
	pos := traffic.PosGround
	if r.Gate == traffic.GateRunway {
		pos = traffic.PosTower
	}
	if v.quiet(icao, pos) {
		// Quiet (the radio off, or the station staffed: #1539): a taxiway
		// is the vehicle's; a crossing waits for the tower in its turn
		// (crossCleared), nothing said.
		if r.Gate == traffic.GateTaxiway {
			v.mu.Lock()
			q.cleared = true
			v.mu.Unlock()
		}
		cc.log.printf("%-6s %s: quiet %s %s%s", q.name, r.Kind, r.Gate, r.Runway, strings.Join(r.Taxiways, ","))
		return
	}
	switch r.Gate {
	case traffic.GateTaxiway:
		station, freq := cc.stationOf(icao, traffic.PosGround)
		via := strings.Join(r.Taxiways, ", ")
		// On the frequency's agenda, after the aircraft's calls: said
		// outside it, the vehicles' calls held aircraft clearances back for
		// minutes (#1762 f: KLAX ground).
		p := cc.pending
		cc.callAt(icao, traffic.PosGround, q.name, prioVehicle, func() {
			cc.radio.Transmit(icao, traffic.Transmission{Position: traffic.PosGround, Frequency: freq, Pilot: true, Callsign: q.name,
				Intent: traffic.IntentVehicleRequest, Params: map[string]string{traffic.ParamVia: via},
				Text: station + ", " + q.name + ", request proceed via " + via})
			cc.callAt(icao, traffic.PosGround, q.name, prioVehicle, func() {
				cc.radio.Transmit(icao, traffic.Transmission{Position: traffic.PosGround, Frequency: freq, Callsign: q.name,
					Intent: traffic.IntentVehicleProceed, Params: map[string]string{traffic.ParamVia: via},
					Text: q.name + ", proceed via " + via})
				cc.radio.Transmit(icao, traffic.Transmission{Position: traffic.PosGround, Frequency: freq, Pilot: true, Callsign: q.name,
					Intent: traffic.IntentReadback, Params: map[string]string{traffic.ParamIntent: string(traffic.IntentVehicleProceed)},
					Text: "Proceed via " + via + ", " + q.name})
				p.later(cc.radio.ClearAt(icao, freq), func() {
					v.mu.Lock()
					q.cleared = true
					v.mu.Unlock()
				})
			})
		})
	case traffic.GateRunway:
		station, freq := cc.stationOf(icao, traffic.PosTower)
		cc.radio.Transmit(icao, traffic.Transmission{Position: traffic.PosTower, Frequency: freq, Pilot: true, Callsign: q.name,
			Intent: traffic.IntentVehicleRequest, Params: map[string]string{traffic.ParamRunway: v.said(icao, r.Runway)},
			Text: station + ", " + q.name + ", request cross runway " + v.said(icao, r.Runway)})
	}
	cc.log.printf("%-6s %s: asks %s %s%s", q.name, r.Kind, r.Gate, r.Runway, strings.Join(r.Taxiways, ","))
}

// quiet reports whether the vehicles say nothing to pos at icao: their
// radio is off, or a player staffs the station (#1539). The player has no
// way to answer a vehicle, so the AI does not answer it on the player's
// frequency: a taxiway is the vehicle's own, a crossing is still
// sequenced by the tower, unsaid.
func (v *vehicleATC) quiet(icao string, pos traffic.Position) bool {
	if v.cc.core.vehicleRadioOff.Load() {
		return true
	}
	station, _ := v.cc.stationOf(icao, pos)
	_, staffed := v.cc.core.staffedAt(icao, pos, station)
	return staffed
}

// said is a runway as the tower says it: the end in use, else the first.
func (v *vehicleATC) said(icao, rwy string) string {
	end, _, _ := strings.Cut(rwy, "/")
	if g, err := v.cc.graph(icao); err == nil {
		inUse := v.cc.activeRunway(g, false)
		if slices := strings.Split(rwy, "/"); inUse != "" && (slices[0] == inUse || len(slices) > 1 && slices[1] == inUse) {
			return inUse
		}
	}
	return end
}

// crossingUsers are the vehicles holding short of icao's runway rwy for
// the tower's queue (Crossing, never a departure).
func (v *vehicleATC) crossingUsers(icao, rwy string) []traffic.RunwayUser {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []traffic.RunwayUser
	for _, q := range v.reqs {
		if q.icao == icao && q.r.Gate == traffic.GateRunway && q.r.Runway == rwy && !q.cleared {
			out = append(out, traffic.RunwayUser{Callsign: q.name, Phase: traffic.RunwayHoldingShort, Crossing: true, Wake: traffic.WakeFor("")})
		}
	}
	return out
}

// crossCleared gives the vehicles in cross their crossing: "Tug 3, cross
// runway 24", read back; it drives once it has read it back.
func (v *vehicleATC) crossCleared(icao string, cross []string) {
	cc := v.cc
	for _, name := range cross {
		v.mu.Lock()
		var q *vehicleReq
		for _, x := range v.reqs {
			if x.icao == icao && x.name == name && x.waiting && !x.given {
				q = x
			}
		}
		if q != nil {
			q.given = true
		}
		v.mu.Unlock()
		if q == nil {
			continue
		}
		if v.quiet(icao, traffic.PosTower) {
			v.mu.Lock()
			q.cleared = true
			v.mu.Unlock()
			continue
		}
		_, freq := cc.stationOf(icao, traffic.PosTower)
		t := traffic.ClearedCross(name, v.said(icao, q.r.Runway))
		t.Position, t.Frequency = traffic.PosTower, freq
		cc.radio.Transmit(icao, t) // read back by the crew (the radio's ReadBack)
		p := cc.pending
		p.later(cc.radio.ClearAt(icao, freq), func() {
			v.mu.Lock()
			q.cleared = true
			v.mu.Unlock()
		})
	}
}

// vacated is a vehicle off the runway it crossed: it reports it.
func (v *vehicleATC) vacated(icao string, r traffic.VehicleRequest) {
	v.mu.Lock()
	name := v.name(r.Vehicle, r.Kind)
	delete(v.reqs, reqKey(icao, r))
	v.mu.Unlock()
	if v.quiet(icao, traffic.PosTower) {
		return
	}
	_, freq := v.cc.stationOf(icao, traffic.PosTower)
	t := traffic.Vacated(name, v.said(icao, r.Runway))
	t.Position, t.Frequency = traffic.PosTower, freq
	v.cc.radio.Transmit(icao, t)
}

// forget drops a vehicle's requests once it is gone.
func (v *vehicleATC) forget(id uint32) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, q := range v.reqs {
		if q.r.Vehicle == id {
			delete(v.reqs, k)
		}
	}
	delete(v.names, id)
}

// runwaysWaiting are the (airport, runway) pairs with a vehicle holding
// short to cross.
func (v *vehicleATC) runwaysWaiting() [][2]string {
	v.mu.Lock()
	defer v.mu.Unlock()
	seen := map[[2]string]bool{}
	var out [][2]string
	for _, q := range v.reqs {
		k := [2]string{q.icao, q.r.Runway}
		if q.r.Gate == traffic.GateRunway && q.waiting && !q.cleared && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}
