package world

import (
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// Requests and clearances in radio order (#462): the crew asks when it is
// ready (TaxiEvent.Request), the controller answers once the request has
// been said and a moment has passed, the crew reads the clearance back, and
// only then, after a moment of its own, does the aircraft act. Everything
// runs on traffic time.

// The pauses: the controller's before answering, the crew's before acting
// on a clearance read back; each with up to the jitter more.
const (
	atcAnswerDelay   = time.Second // 1 to 5 s
	atcAnswerJitter  = 4 * time.Second
	crewActDelay     = 2 * time.Second
	crewActJitter    = 2 * time.Second
	pendingCheckTick = time.Second
)

// pending runs actions at their traffic time.
type pending struct {
	mu  sync.Mutex
	due []pendingAct
	rng *rand.Rand
}

type pendingAct struct {
	at time.Time
	f  func()
}

func newPending() *pending {
	return &pending{rng: traffic.NewRandom(0x7e9)}
}

// later runs f at (or just after) at.
func (p *pending) later(at time.Time, f func()) {
	p.mu.Lock()
	p.due = append(p.due, pendingAct{at, f})
	p.mu.Unlock()
}

// jitter is up to d, at random.
func (p *pending) jitter(d time.Duration) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return time.Duration(p.rng.Int64N(int64(d) + 1))
}

// run runs what is due at now, in time order.
func (p *pending) run(now time.Time) {
	p.mu.Lock()
	var run, keep []pendingAct
	for _, a := range p.due {
		if now.Before(a.at) {
			keep = append(keep, a)
		} else {
			run = append(run, a)
		}
	}
	p.due = keep
	p.mu.Unlock()
	sort.SliceStable(run, func(i, j int) bool { return run[i].at.Before(run[j].at) })
	for _, a := range run {
		a.f()
	}
}

// clearAt is when the frequency of position pos at the aircraft's airport
// is clear: what is said on it said, readbacks included.
func (it *controlled) clearAt(pos traffic.Position) time.Time {
	_, freq := it.station(pos)
	at := it.cc.radio.ClearAt(it.ICAO, freq)
	if now := it.cc.clock.Now(); at.Before(now) {
		return now
	}
	return at
}

// onRequest is the crew asking (TaxiEvent.Request): the call on the ground
// frequency and, unless the user is the controller, the answer in turn. A
// departure still with delivery asks once its clearance is done. it.mu is
// held.
func (it *controlled) onRequest(req string) {
	if it.dep != nil && !it.delivered {
		it.waiting = req // after the clearance and the transfer to ground
		return
	}
	// Boarding through the jetway (#572): no push call until it has been on
	// a while (live, it docked and went home within 11 s).
	if req == "pushback" {
		if wait := it.boardingLeft(); wait > 0 {
			it.cc.pending.later(it.cc.clock.Now().Add(wait), func() {
				it.mu.Lock()
				defer it.mu.Unlock()
				if it.request == req {
					it.onRequest(req)
				}
			})
			return
		}
		// Its jetway home as the crew asks for the push, not once ground
		// answers (jetwayHolds; live, LKPR 2026-11-08: ground's answer
		// waited for an undock begun only then).
		it.jetwayHolds()
	}
	it.called = req
	switch req {
	case "pushback":
		// The first call to ground: mostly pushback and start-up in one;
		// some crews ask for the pushback first and the start-up with the
		// push under way (docs/traffic-phraseology.md, Doc 4444 12.3.4.3-4).
		info := ""
		if !it.atisSaid && it.cc.atisLetter != nil {
			info, it.atisSaid = it.cc.atisLetter(it.ICAO), true
		}
		station, _ := it.station(traffic.PosGround)
		// Asked separately, the start-up comes once the tug has gone
		// (TaxiEvent.Request "start_up").
		it.pushAndStart = float64(it.cc.pending.jitter(time.Second)) < pushAndStartShare*float64(time.Second)
		if it.pushAndStart {
			it.say(it.initial(traffic.RequestPushbackAndStartUp(station, it.Tail, it.view.Stand, info)))
		} else {
			it.say(it.initial(traffic.RequestPushback(station, it.Tail, it.view.Stand, info)))
		}
	case "start_up":
		if it.view.State == traffic.TaxiAwaitingPushback.String() {
			// A stand it taxis out of: start-up is its first call to ground.
			info := ""
			if !it.atisSaid && it.cc.atisLetter != nil {
				info, it.atisSaid = it.cc.atisLetter(it.ICAO), true
			}
			station, _ := it.station(traffic.PosGround)
			it.say(it.initial(traffic.RequestStartUp(station, it.Tail, it.view.Stand, info)))
			break
		}
		it.say(traffic.RequestStartUp("", it.Tail, "", ""))
	case "taxi":
		if it.dep != nil && it.view.State == traffic.TaxiAwaitingPushback.String() {
			// A light aircraft on its stand: taxi is its first call to
			// ground, no start-up or pushback (CAP 413 4.12).
			info := ""
			if !it.atisSaid && it.cc.atisLetter != nil {
				info, it.atisSaid = it.cc.atisLetter(it.ICAO), true
			}
			station, _ := it.station(traffic.PosGround)
			it.say(it.initial(traffic.RequestTaxiFirst(station, it.Tail, it.view.Stand, info)))
			break
		}
		// A crew asking for a longer runway (realismops.go): answered as
		// any runway asked for (grantRunway).
		if r, why := it.longerRunway(); r != "" {
			it.askedRunway = r
			it.say(traffic.RequestLongerRunway(it.Tail, r, why))
			break
		}
		// Some crews ask for another runway (#621).
		if r := it.crewRunway(); r != "" {
			it.askedRunway = r
			it.say(traffic.RequestTaxiRunway(it.Tail, r))
			break
		}
		// Some crews ask to take the runway from an intersection (#621).
		if e := it.crewEntry(); e != "" {
			it.askedEntry = e
			it.say(traffic.RequestTaxiIntersectionFor(it.Tail, it.view.Runway, e))
			break
		}
		it.say(traffic.RequestTaxiFrom(it.Tail, it.onStand()))
	default:
		return
	}
	// The user answers: under their control, or on a staffed station that
	// checkStaffed has not looked at yet (handed from an unstaffed delivery
	// to a staffed ground a moment ago, gates is still false).
	if it.gates.Load() || it.atc != "" && it.staffedNow(it.atc) {
		return
	}
	it.askGround(req)
}

// setManual puts it under the user's control (on) or back to automatic
// control; back to automatic, a request still waiting is answered. An
// arrival spawned gated waits clear of the runway for its taxi clearance
// under the user's control only, as checkStaffed sets it: before, one
// handed back to automatic kept waiting, and no one cleared it (VECTOR.PRO
// #132 e: LROP, the player on approach alone, TVS1103 "awaiting taxi" for
// 45 minutes after the game handed it back at spawn). A departure needs
// no such change: its clearances are asked for on request either way, and
// the AI answers them (askGround).
func (it *controlled) setManual(on bool) {
	it.gates.Store(on)
	it.mu.Lock()
	it.view.Manual, it.manualSet = on, on
	req := it.request
	it.mu.Unlock()
	if it.arr != nil && it.gatedSpawn {
		it.arr.SetHoldForClearance(on)
	}
	tlog.printf("%-6s %s", it.Tail, map[bool]string{true: "under your control", false: "back to automatic control"}[on])
	if !on && req != "" {
		it.askGround(req)
	}
}

// askGround puts the ground controller's answer to request req on the
// agenda: a vacated arrival's taxi before a departure's, a pushback or
// start-up last; dropped if the crew no longer asks when its turn comes.
func (it *controlled) askGround(req string) {
	prio := prioStand
	if req == "taxi" {
		prio = prioTaxi
		if it.arr != nil {
			prio = prioClearing // in the way at its runway exit
		}
	}
	it.callIf(traffic.PosGround, prio, func() bool {
		it.mu.Lock()
		defer it.mu.Unlock()
		// The user's now, or still with delivery (#1542): not ours to
		// answer; the hand-off replays it.
		return it.request == req && !it.gates.Load() && (it.dep == nil || it.delivered)
	}, nil, func() { it.answer(req) })
}

// answer is the ground controller's clearance for request req, if the
// crew still asks for it; the aircraft acts once it has read it back.
func (it *controlled) answer(req string) {
	// What a ground hold said of an arrival is taken back first, in one
	// place: the hold that holds it now says it again (VECTOR.PRO #148 c:
	// held for one arrival's way in, then for traffic passing behind, it
	// still named the first, its forecast long past).
	it.mu.Lock()
	it.clearArrivalHeld()
	onStandNow := it.view.State == traffic.TaxiAwaitingPushback.String()
	it.mu.Unlock()
	// Its slot first (flowops.go): held on the stand till its start-up
	// time, or its missed slot revised or cancelled.
	if (req == "pushback" || (req == "start_up" || req == "taxi") && onStandNow) && it.holdForSlot(req) {
		return
	}
	// A VIP's runway window (specialops.go): held on the stand till its
	// take-off would come after it.
	if (req == "pushback" || (req == "start_up" || req == "taxi") && onStandNow) && it.holdForSpecial(req) {
		return
	}
	// Traffic taxiing through what the push will sweep: held on the stand
	// till it is by (pushpass.go).
	if req == "pushback" && it.holdPushForPassing(req) {
		return
	}
	// An arrival backtracking to its way off, coming out along the way
	// this one goes (#1563): held till it is by (pushpass.go).
	if (req == "pushback" || req == "taxi") && it.holdForBacktrack(req) {
		return
	}
	// Its holding point on an arrival's way in (VECTOR.PRO #134, TNCM H):
	// kept off it till that one is by (pushpass.go).
	// A start-up on a stand it taxis out of too: started, it stands there
	// as traffic, no longer parked, in the way in it waits for (TNCM: H1
	// beside WIA212's way in to H2).
	it.mu.Lock()
	onStand := it.view.State == traffic.TaxiAwaitingPushback.String()
	it.mu.Unlock()
	if (req == "pushback" || req == "taxi" || req == "start_up" && onStand) && it.holdForWayIn(req) {
		return
	}
	it.mu.Lock()
	if it.request != req {
		it.mu.Unlock()
		return // answered, or no longer asking
	}
	// The user aircraft pushing back near it (#739): ground has it wait,
	// told once, and answers when the user is done.
	// Its jetway home first (#572): ground answers once it is.
	if req == "pushback" && it.jetwayHolds() {
		it.view.GroundHeld = groundHeldJetway // said why (#122 VECTOR.PRO)
		it.mu.Unlock()
		it.cc.pending.later(it.cc.clock.Now().Add(5*time.Second), func() { it.askGround(req) })
		return
	}
	// A ground stop (too many taxiing, or the departure queue at the
	// runway): told to expect a delay, cleared
	// once released (live, four were cleared and then sat for minutes).
	if req == "pushback" && it.groundStop {
		first := !it.spoken["ground stop"]
		it.spoken["ground stop"] = true
		it.view.GroundHeld = "ground stop"
		if it.groundStopWhy != "" {
			it.view.GroundHeld += ": " + it.groundStopWhy
		}
		it.mu.Unlock()
		if first {
			it.say(traffic.Transmission{Position: traffic.PosGround, Callsign: it.Tail, Intent: traffic.IntentStandby,
				Text: it.Tail + ", hold on the stand, expect a few minutes delay"}) // a ground stop or the departure queue
		}
		it.cc.pending.later(it.cc.clock.Now().Add(15*time.Second), func() { it.askGround(req) })
		return
	}
	if req == "pushback" && it.cc.core.playerPushingNear(it.ICAO, it.view.Position, playerPushClearM) {
		first := !it.spoken["standby push"]
		it.spoken["standby push"] = true
		it.view.GroundHeld = groundHeldPlayerPush
		it.mu.Unlock()
		if first {
			it.say(traffic.Transmission{Position: traffic.PosGround, Callsign: it.Tail, Intent: traffic.IntentStandby,
				Text: it.Tail + ", standby, traffic pushing behind"})
		}
		it.cc.pending.later(it.cc.clock.Now().Add(15*time.Second), func() { it.askGround(req) })
		return
	}
	it.view.GroundHeld = "" // answered: held for nothing
	it.spoken[req] = true   // said here: the state change is not said again
	for _, k := range impliedBy(req) {
		it.spoken[k] = true
	}
	it.mu.Unlock()
	switch req {
	case "pushback":
		it.mu.Lock()
		both := it.pushAndStart
		it.mu.Unlock()
		if both {
			it.say(reportReadyForTaxi(traffic.WithFacing(traffic.ClearedPushbackAndStartUp(it.Tail), it.dep.PushFacingSaid()), it.dep))
			// ONE CLEARANCE, NOT TWO ACTS. It was "startup" then "pushback",
			// which is the same pair of calls ClearStartUp+ClearPushback —
			// but act now refuses a clearance already in force (#1269), and
			// at a stand the aircraft taxis out of, ClearStartUp approves
			// the push itself: the second act would have been refused and
			// the aeroplane would have sat on its stand for ever.
			it.actAfterReadback(traffic.PosGround, req, func() error { return it.act("pushstart", -1) })
			return
		}
		it.say(reportReadyForTaxi(traffic.WithFacing(traffic.ClearedPushback(it.Tail), it.dep.PushFacingSaid()), it.dep))
		it.actAfterReadback(traffic.PosGround, req, func() error { return it.act(req, -1) })
		return
	case "start_up":
		it.say(traffic.ClearedStartUp(it.Tail))
		it.actAfterReadback(traffic.PosGround, req, func() error { return it.act("startup", -1) })
		return
	}
	if req == "taxi" {
		it.grantRunway()
		it.grantEntry()
		it.offerEntry() // a queue for the full length: an intersection
		// Round the places other aircraft take now, so the clearance names
		// the route it will taxi.
		if occ := it.cc.occupiedFor(it); len(occ) > 0 {
			// The search here, off the director's loop; only putting it in
			// place on it.
			apply := it.planAvoidOccupied(occ)
			it.cc.do(func() error {
				if apply != nil && apply() {
					it.mu.Lock()
					it.setRoute()
					it.mu.Unlock()
				}
				return nil
			})
		}
		// The way out as it will be cleared, another runway, entry or route
		// than it asked with: paired again (#1641).
		if it.holdForBacktrack(req) {
			it.mu.Lock()
			delete(it.spoken, req) // not said after all
			for _, k := range impliedBy(req) {
				delete(it.spoken, k)
			}
			it.mu.Unlock()
			return
		}
	}
	tx := it.phrase(req, -1) // takes it.mu itself
	if req == "taxi" {
		tx = it.withRemaining(tx)
		it.mu.Lock()
		declining := it.entryDeclined
		it.mu.Unlock()
		if declining {
			// Cleared to the intersection, the crew declines it (#1030): no
			// readback, the full length instead.
			offered := tx
			offered.Params = map[string]string{traffic.ParamNoReadback: "1"}
			for k, v := range tx.Params {
				offered.Params[k] = v
			}
			it.say(offered)
			if it.declineEntry() {
				tx = it.phrase(req, -1)
			}
		}
		// One of ours taxiing ahead on the same way: follow it.
		var r *airport.Route
		if it.dep != nil {
			r = it.dep.Route()
		} else if p := it.arr.Plan(); p != nil {
			r = p.Route
		}
		if lead := it.cc.leaderFor(it, r); lead != nil && it.cc.follow(it, lead) {
			tx = traffic.Joined(tx, traffic.FollowTaxi(it.Tail, it.cc.followSaid(it, lead)))
		}
	}
	it.say(tx)
	it.actAfterReadback(traffic.PosGround, req, func() error { return it.act(req, -1) })
}

// What ground holds a push for, said in ControlView.GroundHeld while it
// does (#122 VECTOR.PRO: TNCM KLM217, LOWI LOT1844 asked for their push
// for 10 minutes and more on the AI's ground with no reason shown). The
// traffic held for is said with its call sign ("traffic passing behind:
// …", "landing traffic to pass: …"), a ground stop with the schedule's
// reason.
const (
	groundHeldJetway      = "its jetway retracting"
	groundHeldPlayerPush  = "traffic pushing behind: the user aircraft"
	groundHeldPassingWhat = "traffic passing behind: "
)

// pushAndStartShare is the share of crews that ask for the pushback and
// the start-up in one call; the others ask for each on its own.
const pushAndStartShare = 0.85

// clearance is the delivery exchange of a departure, in radio order: the
// crew's request (said already), the clearance once it has been heard, the
// readback, "readback correct" and the transfer to ground; then the
// crew's waiting request, if any, to ground (#462).
func (it *controlled) clearance(clr traffic.Transmission) {
	p := it.cc.pending
	it.call(traffic.PosDelivery, prioDelivery, func() {
		it.say(clr) // read back by the crew
		p.later(it.clearAt(traffic.PosDelivery).Add(atcAnswerDelay+p.jitter(atcAnswerJitter)), func() {
			station, freq := it.station(traffic.PosGround)
			it.mu.Lock()
			worked := len(it.view.ClearedEarly) > 0
			it.mu.Unlock()
			// The readback acknowledged and the transfer in one call, "readback
			// correct, contact Ruzyne Ground 121.9" (#1425; CAP 413 2.68); already
			// worked by a player's ground ahead of the clearance (#1308), the
			// acknowledgement alone: no transfer to the position it is with.
			// Ground worked by delivery's own station on its frequency
			// (LOWI's tower at night): nothing to transfer either.
			if worked || it.sameStation(traffic.PosDelivery, traffic.PosGround) {
				it.say(traffic.ReadbackCorrect(traffic.PosDelivery, it.Tail))
			} else {
				it.say(traffic.ReadbackCorrectAndHandoff(traffic.Handoff(it.Tail, traffic.PosDelivery, traffic.PosGround, station, freq)))
			}
			p.later(it.clearAt(traffic.PosDelivery).Add(crewActDelay+p.jitter(crewActJitter)), func() {
				it.mu.Lock()
				it.delivered, it.atc = true, traffic.PosGround
				it.view.ATC, it.view.Frequency = string(traffic.PosGround), freq
				req := it.waiting
				it.waiting = ""
				if req != "" && req == it.request {
					it.onRequest(req)
				}
				boarded := it.boardingHeld
				it.boardingHeld = false
				it.mu.Unlock()
				// Cleared: boarding done, its doors close (#117 VECTOR.PRO).
				if boarded && it.dep != nil {
					it.dep.HoldBoarding(false)
				}
				if req == "" {
					it.maybeStandDelay()
				}
			})
		})
	})
}

// firstContact is an arrival's first call to approach (said already), then
// the approach controller's clearance once it has been heard.
func (it *controlled) firstContact(clr traffic.Transmission) {
	it.firstPending.Store(true)
	it.call(traffic.PosApproach, prioApproach, func() { it.say(clr); it.firstPending.Store(false) })
}

// actAfterReadback runs f in the simulator's goroutine once the clearance
// just said on pos's frequency has been read back and the crew has taken a
// moment.
func (it *controlled) actAfterReadback(pos traffic.Position, what string, f func() error) {
	p := it.cc.pending
	p.later(it.clearAt(pos).Add(crewActDelay+p.jitter(crewActJitter)), func() {
		if err := it.cc.do(f); err != nil {
			it.cc.log.printf("%-6s %s refused: %v", it.Tail, what, err)
		}
	})
}

// playerPushClearM: ours on a stand within this of the user aircraft
// pushing back wait to push (#739).
const playerPushClearM = 150.0

// A departure's crew, now with ground and not yet ready, now and then asks
// to stay on the stand a while (#621): standDelayShare of them, for
// standDelayMin to standDelayMax, for one of standDelayWhy.
const (
	standDelayShare = 0.03
	standDelayMin   = 5 * time.Minute
	standDelayMax   = 15 * time.Minute
)

var standDelayWhy = []string{"waiting for passengers", "waiting for the load sheet", "a technical check", "waiting for catering", ""}

// maybeStandDelay has the crew of it ask ground for a delay on the stand,
// rarely; ground agrees and the push request comes that much later.
func (it *controlled) maybeStandDelay() {
	if it.dep == nil || it.calm || it.gates.Load() || traffic.RandomFloat64() >= standDelayShare {
		return
	}
	d := standDelayMin + time.Duration(traffic.RandomInt64N(int64(standDelayMax-standDelayMin)))
	minutes := int(d.Round(time.Minute).Minutes())
	p := it.cc.pending
	p.later(it.clearAt(traffic.PosGround).Add(crewActDelay+p.jitter(crewActJitter)), func() {
		var ok bool
		if err := it.cc.do(func() error { ok = it.dep.DelayPushback(d); return nil }); err != nil || !ok {
			return // pushing already, or asked: no delay to ask for
		}
		it.mu.Lock()
		stand := it.view.Stand
		it.mu.Unlock()
		station, _ := it.station(traffic.PosGround)
		it.say(traffic.RequestStandDelay(station, it.Tail, stand, minutes, standDelayWhy[traffic.RandomIntN(len(standDelayWhy))]))
		it.cc.log.printf("%-6s crew: delay on the stand, %d minutes", it.Tail, minutes)
		it.call(traffic.PosGround, prioStand, func() { it.say(traffic.StandDelayApproved(it.Tail, it.dep.FacesOut())) })
	})
}
