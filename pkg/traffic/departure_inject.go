package traffic

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Injected departure (#320): with TaxiWithInjector the whole departure is
// driven by position injection — pushback, taxi, line-up, take-off and the
// initial climb — through clearance gates, with the same light rules as
// injected arrivals (groundDrive).

// TaxiWithInjector drives the departure by position injection with inj
// (shared by all controllers; feed it every message as well).
func TaxiWithInjector(inj *Injector) TaxiOption {
	return func(c *TaxiController) { c.inj = inj }
}

// TaxiWithClock runs the departure on clock (e.g. SimClock.Now: the
// simulation rate, stopped while paused) instead of the wall clock (#413).
func TaxiWithClock(clock func() time.Time) TaxiOption {
	return func(c *TaxiController) { c.now = clock }
}

// TaxiWithDetail drives the injected departure on fewer sim frames when it
// is far from the viewer or standing still (#370); on the runway always on
// every frame.
func TaxiWithDetail(d *Detail) TaxiOption {
	return func(c *TaxiController) { c.detail = d }
}

// TaxiWithGroundPicture shares the ground picture with the other aircraft at
// the airport: the injected departure reports itself and, while taxiing,
// stops behind the traffic ahead (#334).
func TaxiWithGroundPicture(p *GroundPicture) TaxiOption {
	return func(c *TaxiController) { c.picture = p }
}

// TaxiWithServices takes the departure's tug and fuel truck from the
// airport's fleet (#830): sent only when one is free.
func TaxiWithServices(f ServiceFleet) TaxiOption {
	return func(c *TaxiController) { c.services = f }
}

// take reserves a vehicle of kind from the fleet (none: always).
func (c *TaxiController) take(kind VehicleKind) bool {
	return c.services == nil || c.services.Take(kind, c.req.Tail)
}

// give returns the departure's vehicle of kind to the fleet.
func (c *TaxiController) give(kind VehicleKind) {
	if c.services != nil {
		c.services.Give(kind, c.req.Tail)
	}
}

// Departure lights by phase: parked with nav lights, beacon on from the
// pushback clearance, taxi light for taxiing, strobes when entering the
// runway, landing lights with the take-off clearance, taxi light off once
// airborne. Runway crossings add strobes and landing lights (groundDrive).
var (
	lightsLineUp  = Lights{Nav: true, Beacon: true, Strobe: true, Taxi: true}
	lightsTakeoff = Lights{Nav: true, Beacon: true, Strobe: true, Taxi: true, Landing: true}
	lightsClimb   = Lights{Nav: true, Beacon: true, Strobe: true, Landing: true}
)

func (c *TaxiController) profile() MotionProfile {
	p := withDefaults(c.req.Profile, DefaultMotionProfile())
	limit := 0.0
	if c.req.Airport != nil {
		limit = c.req.Airport.TaxiMaxKts
	}
	return taxiSpeed(p, c.timing.taxiSpeed, limit)
}

func (c *TaxiController) takeoffProfile() TakeoffProfile {
	if c.toConfig != nil {
		return c.toProfile // chosen for the runway (#1566)
	}
	return withDefaults(c.req.Takeoff, DefaultTakeoffProfile())
}

// note records the send ID of the request just made for exception reports.
func (c *TaxiController) note(desc string, err error) {
	if client := c.fleet.clientOrNil(); client != nil && c.sent != nil {
		if id, idErr := client.GetLastSentPacketID(); idErr == nil {
			noteSent(c.sent, id, desc)
		}
	}
	_ = err
}

// gate reports whether a gate is passed: cleared, or — without
// HoldForClearances — its automatic wait is over.
func (c *TaxiController) gate(cleared bool) bool {
	return cleared || (!c.req.HoldForClearances && !c.now().Before(c.gateAt))
}

// runwayGate is a gate onto the runway (line-up, take-off): with
// HoldForRunway only its clearance passes it (#393).
func (c *TaxiController) runwayGate(cleared bool) bool {
	return cleared || !c.req.HoldForRunway && c.gate(false)
}

// setRequest updates what the crew asks for (TaxiEvent.Request): held for
// a clearance and ready — its automatic wait over, the tug clear for taxi.
func (c *TaxiController) setRequest(now time.Time) {
	req := ""
	if c.req.HoldForClearances && !now.Before(c.gateAt) {
		switch {
		// On its stand, once its doors are closed (crewReady): the call
		// comes with "ready", never during boarding or closing (#117).
		case c.state == TaxiAwaitingPushback && !c.pushCleared && !c.crewReady(now):
		case c.state == TaxiAwaitingPushback && !c.pushCleared && !c.taxiCleared && c.facesOut() && c.aircraft().Light():
			// A light aircraft: its first call is for taxi, no start-up
			// request (CAP 413 4.12).
			req = "taxi"
		case c.state == TaxiAwaitingPushback && !c.pushCleared && c.facesOut():
			req = "start_up" // taxis straight out: no pushback to ask for
		case c.state == TaxiAwaitingPushback && !c.pushCleared:
			req = "pushback"
		case c.state == TaxiAwaitingTaxi && !c.startUpCleared && !c.taxiCleared && c.tugClear():
			req = "start_up" // the tug gone: the crew asks to start
		case c.state == TaxiAwaitingTaxi && !c.taxiCleared && c.tugClear() && c.enginesReady(now):
			req = "taxi"
		}
	}
	if req != c.last.Request {
		c.last.Request = req
		c.emit(nil, true)
	}
}

// crewReady: a departure on its stand is ready for its push, its doors
// closed (TurnaroundReady): at readyAt.
func (c *TaxiController) crewReady(now time.Time) bool {
	if c.boarding {
		return false
	}
	r := c.readyAt()
	return r.IsZero() || !now.Before(r)
}

// readyAt is when the crew is ready for its push: at the end of its
// automatic wait (gateAt), or DoorsCloseTime after a pushback given
// earlier than that (closeFrom), the doors closed from then on; never
// sooner than DoorsCloseTime after its boarding hold ended (boardedAt,
// #117). c.mu held.
func (c *TaxiController) readyAt() time.Time {
	r := c.gateAt
	if !c.closeFrom.IsZero() {
		if e := c.closeFrom.Add(DoorsCloseTime); r.IsZero() || e.Before(r) {
			r = e
		}
	}
	if !c.boardedAt.IsZero() {
		if e := c.boardedAt.Add(DoorsCloseTime); e.After(r) {
			r = e
		}
	}
	return r
}

// HoldBoarding holds a departure on its stand boarding (on), whatever its
// automatic wait says: its turnaround reads TurnaroundBoarding, its crew
// does not call for its push and is not ready for one. Ended (on false),
// the doors close from then: TurnaroundClosing for DoorsCloseTime, then
// ready and the call, no sooner than its gate (VECTOR.PRO #117: a
// departure whose crew still waits for its IFR clearance read "closing"
// from its spawn, minutes before its crew called). The World holds its
// departures so until their clearance is delivered.
func (c *TaxiController) HoldBoarding(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.boarding && !on {
		c.boardedAt = c.now()
	}
	c.boarding = on
}

// setTurnaround updates where a departure on its stand is in its
// turnaround (TaxiEvent.Turnaround): boarding, closing DoorsCloseTime
// before the crew is ready (gateAt), ready.
func (c *TaxiController) setTurnaround(now time.Time) {
	phase, since, ready := c.turnaround(now)
	if phase != c.last.Turnaround || !ready.Equal(c.last.ReadyAt) {
		c.last.Turnaround, c.last.TurnaroundSince, c.last.ReadyAt = phase, since, ready
		c.emit(nil, true)
	}
}

// turnaround is where the departure is in its turnaround now (its step,
// since when, and when its crew is ready), as setTurnaround publishes it.
func (c *TaxiController) turnaround(now time.Time) (phase string, since, ready time.Time) {
	if c.state == TaxiAwaitingPushback && c.pushAt.IsZero() && c.boarding {
		phase = TurnaroundBoarding
	} else if c.state == TaxiAwaitingPushback && c.pushAt.IsZero() {
		// A pushback given before the doors would close: they close now.
		if c.pushCleared && c.closeFrom.IsZero() && !c.gateAt.IsZero() && now.Before(c.gateAt.Add(-DoorsCloseTime)) {
			c.closeFrom = now
		}
		ready = c.readyAt()
		closing := ready.Add(-DoorsCloseTime)
		switch {
		case c.crewReady(now):
			phase, since = TurnaroundReady, ready
		case !now.Before(closing):
			phase, since = TurnaroundClosing, closing
		default:
			phase = TurnaroundBoarding
		}
	}
	return phase, since, ready
}

// openGate starts a gate's automatic wait of about d.
func (c *TaxiController) openGate(d time.Duration) {
	if c.rush {
		d = time.Duration(float64(d) * RushDelayFactor) // expedited: no lingering
	}
	c.gateAt = c.now().Add(time.Duration(float64(d) * (1 + DwellJitter*(2*c.rng.Float64()-1))))
}

// SetPushbackAt re-times the push of a departure still waiting on its
// stand (a real aircraft's, #841): at at, or after the usual short wait
// when at has come. False when it is no longer waiting.
func (c *TaxiController) SetPushbackAt(at time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != TaxiAwaitingPushback || c.pushCleared || !c.pushAt.IsZero() {
		return false
	}
	c.req.PushbackAt = at
	c.openGate(PushbackDelay)
	if at.After(c.gateAt) {
		c.gateAt = at
	}
	return true
}

// Expedite has the crew hurry (#510): the waits before taxi, line-up and
// take-off shrink to RushDelayFactor; a gate already open closes sooner.
// The clearance says it (Rushed).
func (c *TaxiController) Expedite(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if on && !c.rush && !c.gateAt.IsZero() {
		if left := c.gateAt.Sub(c.now()); left > 0 {
			c.gateAt = c.now().Add(time.Duration(float64(left) * RushDelayFactor))
		}
	}
	c.rush = on
}

// startInjectedDeparture takes the aircraft over on the stand.
func (c *TaxiController) startInjectedDeparture() error {
	if err := c.inj.Takeover(c.objectID); err != nil {
		return err
	}
	c.inj.SetModel(c.objectID, c.req.Model)
	c.injector, c.object, c.graph, c.prof = c.inj, c.objectID, c.req.Graph, c.profile()
	c.noLogo = WakeFor(c.req.Model).ICAO == WakeLight
	// Cold on the stand: the engines start once the tug has gone.
	c.note("engines off", c.inj.SetEngines(c.objectID, c.aircraft().EngineCount(), false))
	c.enginesOn = false
	c.holdAtCrossings = c.req.HoldForClearances || c.req.HoldForRunway
	client := c.fleet.clientOrNil()
	if client == nil {
		return ErrNotConnected
	}
	c.monitorStopped = false
	if err := c.requestMonitor(client, types.SIMCONNECT_PERIOD_SIM_FRAME, 0); err != nil {
		return err
	}
	c.last.LimitNode, c.last.OnGround = -1, true // on its stand (#1230)
	c.fast = true
	c.openGate(PushbackDelay)
	if at := c.req.PushbackAt; at.After(c.gateAt) {
		c.gateAt = at // boarding until the STD
	}
	// Its turnaround step with its first event on the stand, not one
	// event later (#117: "" first).
	c.state = TaxiAwaitingPushback
	c.last.Turnaround, c.last.TurnaroundSince, c.last.ReadyAt = c.turnaround(c.now())
	c.setState(TaxiAwaitingPushback, nil)
	return nil
}

// frameDetail sets how often the departure is driven (#370): moving (the
// push, taxiing) by its distance from the viewer, on the runway every
// frame, otherwise standing still. A tug driving (in, pushing, backing off
// and away) is moved on these frames too: every frame, wherever it is — at
// fewer its drive-off after the push stuttered at a still aircraft's rate.
func (c *TaxiController) frameDetail(now time.Time, pos airport.LatLon) {
	if c.detail == nil {
		return
	}
	// Rolling at any speed: every frame (#1735: creeping off at under
	// 0.5 kt it stayed at a standing aircraft's rate).
	rolling, turned := false, false
	if c.mover != nil {
		p := c.mover.Pose()
		rolling, turned = !p.Stopped, c.detailS.moved(p.Position, p.Heading)
	}
	// Driving in from its depot counts too: the aircraft waits still on the
	// stand meanwhile, and at a still aircraft's rate the tug jumped along
	// the road (live, 2026-10-02).
	arriving := false
	if t, ok := c.req.Tug.(interface{ Connected() bool }); ok && c.tugAttached {
		arriving = !t.Connected()
	}
	tugDriving := c.req.Tug != nil && !c.req.Tug.Done() &&
		(c.state == TaxiAwaitingPushback && (!c.tugAttached || !c.pushAt.IsZero() || arriving) || c.state >= TaxiPushback && c.tugAttached)
	tugDriving = tugDriving || c.fuelDriving() || c.stairsDriving()
	moving := c.state == TaxiPushback || rolling || turned || tugDriving
	full := c.state >= TaxiLiningUp || tugDriving
	if n, changed := c.detailS.want(c.detail, now, pos, moving, full); changed {
		if client := c.fleet.clientOrNil(); client != nil {
			c.monitorStopped = false
			c.note("monitor detail", c.requestMonitor(client, types.SIMCONNECT_PERIOD_SIM_FRAME, n))
		}
	}
	c.detail.report(c.objectID, c.detailS.interval)
}

// onDepartureFrame runs the injected departure one sim frame.
func (c *TaxiController) onDepartureFrame(m taxiMonitor) {
	now := c.now()
	// While taxiing the departure follows the traffic ahead (#334); pushed
	// and waiting for the taxi clearance, it shows where it will go (#452).
	c.followTraffic = c.state == TaxiTaxiing
	c.planned = nil
	if c.state == TaxiAwaitingTaxi && c.picture != nil && c.mover != nil {
		c.planned = c.plannedTaxi(c.mover.Pose().Position)
	}
	if c.state < TaxiDeparting {
		pos, hdg := airport.LatLon{Lat: m.Latitude, Lon: m.Longitude}, m.Heading
		if c.mover != nil { // injected: where it is placed
			p := c.mover.Pose()
			pos, hdg = p.Position, p.Heading
		}
		c.reportGround(c.objectID, pos, hdg, now)
		if c.objectID != 0 {
			// Started up on a stand it taxis out of, not moved off it yet: as
			// parked, taxiing traffic passing behind it as the stand is laid
			// out (VECTOR.PRO #134, TNCM: WIA682 started on H1, kept there
			// for WIA212's way in to H2, which then stood behind it).
			onStand := c.state == TaxiAwaitingTaxi && c.facesOut() && (c.mover == nil || c.mover.Pose().Distance < 1)
			c.picture.ReportParked(c.objectID, c.state == TaxiSpawning || c.state == TaxiAwaitingPushback || onStand)
		}
		if c.last.Position == (airport.LatLon{}) {
			c.last.Position, c.last.Heading = pos, hdg // known from the first frame, before it moves
		}
		// On the ground in every state before the take-off roll, driven or
		// not yet (#1230: false on its stand until it first moved).
		c.last.OnGround, c.last.HeightFt = true, 0
		c.frameDetail(now, pos)
		// Placed once as it appears on the stand: on extended struts from
		// there (MovingPitchDeg), not switched at the first push frame (live,
		// SWR1765 +1.3 ft and +1° standing as the push began).
		// Where the push or taxi-out starts from (pushPath, standInPlace).
		if !c.extended && c.state == TaxiAwaitingPushback && c.mover == nil {
			stand := c.req.Graph.Layout.Parking[c.req.Parking]
			at := GroundPose{Position: StandPointSide(stand, c.req.NoseOffset, c.req.StandSide), Heading: stand.Heading}
			if err := c.inj.Place(c.objectID, at); err == nil {
				c.extended = true
			} else if !errors.Is(err, ErrGroundUnknown) {
				c.note("placed on the stand", err)
				c.extended = true
			}
		}
	} else if c.picture != nil {
		c.picture.Forget(c.objectID) // on the take-off roll or airborne
	}
	if !c.lightsSet {
		// Parked: nav lights, logo and wing as the aircraft has them. Parked
		// long before its flight with no one to bring off (a start stand, a
		// night stop): dark until the crew is on board (user, 2026-11-11).
		c.lightsSet = true
		c.lights = m.currentLights()
		if c.state == TaxiAwaitingPushback && len(c.req.Deboard) == 0 && now.Before(c.gateAt.Add(-StandServiceLead)) {
			c.dark = true
			c.setInjectedLights(Lights{}, "lights off: no crew yet")
		} else {
			c.setInjectedLights(LightsParked, "lights parked")
		}
	}
	if c.dark && (c.state != TaxiAwaitingPushback || !now.Before(c.gateAt.Add(-StandServiceLead))) {
		c.dark = false
		c.setInjectedLights(LightsParked, "lights parked: crew on board")
	}
	c.last.Lights = m.currentLights()
	// Flaps move on every frame, whatever the phase.
	if !c.frameAt.IsZero() && c.flaps.step(math.Min(now.Sub(c.frameAt).Seconds(), MaxFrameStepSeconds)) {
		c.note("flaps", c.inj.SetFlaps(c.objectID, c.flaps.pct))
	}
	tugDT := 0.0 // pushing, the tug moves after the aircraft (below)
	if !c.frameAt.IsZero() {
		if tugDT = math.Min(now.Sub(c.frameAt).Seconds(), MaxFrameStepSeconds); c.state != TaxiPushback {
			c.updateTug(tugDT)
		}
		c.updateFuel(math.Min(now.Sub(c.frameAt).Seconds(), MaxFrameStepSeconds))
		c.updateStairs(math.Min(now.Sub(c.frameAt).Seconds(), MaxFrameStepSeconds))
	}
	c.frameAt = now
	c.setRequest(now)
	c.setTurnaround(now)
	switch c.state {
	case TaxiAwaitingPushback:
		// De-icing on the stand: once cleared to push, the treatment first.
		if d := c.req.Deice; d != nil && d.Pad == nil && !c.deiced {
			if c.deiceUntil.IsZero() {
				if !c.gate(c.pushCleared) {
					c.emit(nil, false)
					return
				}
				c.startDeicing(now)
			}
			if now.Before(c.deiceUntil) {
				c.emit(nil, false)
				return
			}
			c.finishDeicing(LightsParked)
		}
		// Not before its doors are closed: a pushback given early is acted
		// on once the crew is ready (#104 VECTOR.PRO: pushed 2 s after the
		// clearance with the cargo doors still closing).
		if c.pushAt.IsZero() && c.gate(c.pushCleared) && !c.pushStopped && c.crewReady(now) {
			// Beacon on, and the push starts BeaconLeadTime later.
			c.lights.Logo = !c.aircraft().Lights.NoLogo // as MSFS AI shows it; aircraft spawn with it off
			c.setInjectedLights(LightsPushback, "lights beacon (pushback)")
			c.pushAt = now.Add(time.Duration(float64(BeaconLeadTime) * f(c.timing.beacon)))
		}
		if !c.pushAt.IsZero() && !now.Before(c.pushAt) {
			// Nobody pushes into traffic: wait while the corridor behind
			// the stand is not clear.
			if !c.facesOut() && c.pushBlocked(now) || !c.fuelClear() || !c.stairsClear() {
				c.emit(nil, false)
				return
			}
			if c.facesOut() {
				// Self-manoeuvring stand: no pushback — engines start on the
				// stand and the aircraft taxis straight out.
				if err := c.standInPlace(); err != nil {
					c.fail(err)
					return
				}
				c.openGate(TaxiAfterPushDelay)
				c.setState(TaxiAwaitingTaxi, nil)
				return
			}
			// The tug drives in from its depot first; the push is planned
			// (planPushbackLater).
			if !c.tugConnected() || c.pushPending {
				c.emit(nil, false)
				return
			}
			// The stands around changed since it was planned: planned again
			// in the background, the push waiting for it (startPushback did
			// it here: live, every aircraft stood still 0.5 s as TVS1072's
			// push began, UAE718 on its take-off roll).
			if c.pushInBackground && c.standsChanged() {
				c.note("stands around changed: pushback planned again", nil)
				c.route = c.origRoute
				c.planPushbackLater()
				c.emit(nil, false)
				return
			}
			if err := c.startPushback(); err != nil {
				c.fail(err)
				return
			}
			c.setState(TaxiPushback, nil)
		}
		c.emit(nil, false)
		return
	case TaxiAwaitingTaxi:
		// The tug gone (or none, on a nose-out stand) and the start-up
		// approved: the engines start, one after the other.
		// A taxi clearance given without one covers the start-up too.
		if !c.enginesOn && c.tugClear() && c.gate(c.startUpCleared || c.taxiCleared) {
			n := c.aircraft().EngineCount()
			c.enginesOn = true
			c.enginesReadyAt = now.Add(time.Duration(float64(n) * float64(EngineStartTime) * f(c.timing.tug)))
			c.note("engines start", c.inj.SetEngines(c.objectID, n, true))
		}
		// Never taxi into the tug: it disconnects, backs off and drives
		// clear first, whatever the clearance says; nor before the engines
		// run.
		if c.moveAt.IsZero() && c.tugClear() && c.enginesReady(now) && c.gate(c.taxiCleared) {
			// Taxi light on, then release the brakes TaxiLightDelay later.
			c.setInjectedLights(LightsTaxi, "lights taxi")
			// Take-off flaps set after engine start, while taxiing out: the
			// configuration for the runway ahead of the entry (#1566).
			c.chooseTakeoff(c.plannedTakeoffRun())
			to := c.toConfig.FlapsPct
			c.flaps = surfaceRamp{target: to, rate: to / (FlapsSetSeconds * f(c.timing.flaps))}
			c.moveAt = now.Add(time.Duration(float64(TaxiLightDelay) * f(c.timing.taxiLight)))
		}
		if !c.moveAt.IsZero() && !now.Before(c.moveAt) {
			if err := c.startTaxiOut(); err != nil {
				c.fail(err)
				return
			}
			c.setState(TaxiTaxiing, nil)
		}
		c.emit(nil, false)
		return
	case TaxiLinedUp:
		// A cancelled take-off clearance holds it lined up until the next
		// ClearForTakeoff, even without held gates.
		if c.runwayGate(c.takeoffCleared) && (c.takeoffCleared || !c.takeoffHeld) {
			c.startTakeoff()
			return
		}
		// Held in place while it waits, as holding short: left alone, the
		// simulator moved it itself (live, LKPR 06: EZY1075's nose came up
		// lined up behind MCR1396).
		if c.mover != nil {
			if _, err := c.advance(); err != nil && !errors.Is(err, ErrGroundUnknown) {
				c.emit(err, true)
			}
		}
		c.emit(nil, false)
		return
	case TaxiDeparting:
		c.onTakeoffFrame()
		return
	}
	if c.mover == nil {
		return
	}
	if c.state == TaxiPushback {
		c.holdPushForTraffic(now)
	}
	pose, err := c.advance()
	// Started to roll on a standing aircraft's frame: every frame from the
	// next one on, not the standing rate's gap later (#1735).
	if !pose.Stopped && c.detailS.interval > 0 {
		c.frameDetail(now, pose.Position)
	}
	// The tug on the nose wheel where the aircraft is now: placed from the
	// frame before, it trailed by a frame's travel, and slid on the wheel
	// as the push braked (live, 2026-11-07).
	if c.state == TaxiPushback && tugDT > 0 {
		c.updateTug(tugDT)
	}
	if err != nil && !errors.Is(err, ErrGroundUnknown) {
		c.emit(err, true)
	}
	if hs := c.giveWayHoldShort(c.track); c.givingWay != c.last.GivingWayTo || hs != c.last.GiveWayHoldShort {
		c.last.GivingWayTo, c.last.GiveWayHoldShort = c.givingWay, hs
		c.emit(nil, true)
	}
	by := map[bool]string{true: c.stoppedBy(pose)}[c.state == TaxiTaxiing]
	if c.state != TaxiHoldingShort {
		c.entryBy = 0
	} else if c.entryBy != 0 {
		by = fmt.Sprintf("traffic ahead #%d", c.entryBy) // its way onto the runway
	}
	if by != c.last.StoppedBy {
		c.last.StoppedBy = by
		c.emit(nil, true)
	}
	c.last.Position, c.last.Heading, c.last.GroundSpeed, c.last.OnGround = pose.Position, pose.Heading, pose.GroundSpeedKts, true
	c.last.Remaining = math.Max(0, c.mover.Path().Length()-pose.Distance)
	if c.state != TaxiPushback {
		// The taxiway it is on: said in its reports ("holding short of
		// runway 12 at F").
		if c.track != nil {
			if seg, _ := c.track.advance(pose.Position); seg >= 0 {
				c.last.Taxiway = c.track.taxiwayAt(seg)
			}
		}
		c.checkCrossing(pose)
	}
	c.last.LimitNode = -1
	if c.hasLimit {
		c.last.LimitNode = c.limitNode
	}
	if at := c.atLimit(pose); at != c.last.AtLimit {
		c.last.AtLimit = at
		c.emit(nil, true) // holding at the clearance limit, or moving on
	}
	if at, past := c.holdPoints(pose); setHolds(at, past, &c.last.HoldAt, &c.last.ClearedPast) {
		c.emit(nil, true) // a stop bar to switch
	}
	switch c.state {
	case TaxiPushback:
		if pose.Arrived && c.towPts != nil && !c.towing {
			// Pushed back: the tug tows the aircraft on forward to where the
			// push ends (planPushPose).
			if err := c.startTow(pose); err != nil {
				c.note("tow after the push", err)
			} else {
				return
			}
		}
		if pose.Arrived {
			c.setPushHeld(false, 0) // the push is done: nothing to hold for any more
			if c.picture != nil {
				// Its way on at once, not a frame later: a neighbour checking
				// now must not see an empty picture and push into it (#466).
				c.picture.ReportPush(c.objectID, nil, 0)
				if planned := c.plannedTaxi(pose.Position); len(planned) > 0 {
					c.picture.ReportPlanned(c.objectID, planned, c.halfSpan())
				}
			}
			c.openGate(TaxiAfterPushDelay)
			c.setState(TaxiAwaitingTaxi, nil)
			return
		}
	case TaxiTaxiing:
		// At the de-icing pad: engines running, taxi light off, treated.
		if c.hasPad && pose.Stopped && pose.Distance >= c.padStop-0.5 {
			if c.deiceUntil.IsZero() {
				c.startDeicing(now)
				c.setInjectedLights(LightsPushback, "lights de-icing (taxi light off)")
			}
			if !now.Before(c.deiceUntil) {
				c.hasPad = false
				c.updateHold()
				c.finishDeicing(LightsTaxi)
			}
			c.emit(nil, false)
			return
		}
		if rwy, ok := c.atCrossingHold(pose); ok {
			c.holdingCrossing = true
			c.last.HoldingShortOf = rwy
			c.setState(TaxiHoldingShort, nil)
			return
		}
		// Cleared for take-off on the way: no stop at the holding point, on
		// into the line-up at its speed (traffic ahead still stops it: the
		// mover keeps its gap).
		if c.takeoffCleared && c.lineUpHeld == "" && !c.hasPad && c.runwayGate(true) && c.mover.Path().Length()-pose.Distance <= rollOnMeters && c.entryTraffic(now) == 0 {
			c.holdingCrossing = false
			c.startLineUp()
			return
		}
		if pose.Arrived {
			c.holdingCrossing = false
			c.last.HoldingShortOf = c.runway.Name()
			c.openGate(LineUpDelay)
			// Without held gates some departures get line-up and take-off in one
			// clearance and roll straight into the take-off.
			if chance := c.req.RollingTakeoffChance; !c.req.HoldForClearances && !c.req.HoldForRunway && chance >= 0 {
				if chance == 0 {
					chance = DefaultRollingTakeoffChance
				}
				c.takeoffCleared = c.takeoffCleared || c.rng.Float64() < chance
			}
			c.setState(TaxiHoldingShort, nil)
			return
		}
	case TaxiHoldingShort:
		if !c.holdingCrossing && c.lineUpHeld == "" && c.runwayGate(c.lineUpCleared || c.takeoffCleared) {
			// Not into one taxiing across its way on (VECTOR.PRO #134, TNCM:
			// WIA682 lined up into WIA212 taxiing past its holding point on
			// H, 1-3 m apart): it waits for that one to be by.
			if c.entryBy = c.entryTraffic(now); c.entryBy != 0 {
				break
			}
			c.startLineUp()
			return
		}
	case TaxiLiningUp:
		if c.takeoffCleared && pose.Distance >= c.alignDist-0.5 {
			c.startTakeoff() // rolling take-off
			return
		}
		if pose.Arrived || (pose.Stopped && pose.Distance >= c.alignDist-0.5) {
			c.openGate(TakeoffDelay)
			c.setState(TaxiLinedUp, nil)
			return
		}
	}
	c.emit(nil, false)
}

// facesOut reports a self-manoeuvring stand (standFacesOut): it taxis out
// without a pushback.
func (c *TaxiController) facesOut() bool {
	return c.faceOut
}

// standFacesOut reports whether the lead-in junction of the route planned
// from the stand lies ahead of the parked aircraft's nose gear, within
// faceOutMaxDeg of its heading. Ahead of the stand's reference point is not
// enough: a junction under the aircraft, behind its nose, is taxied to with
// a turn from a standstill (EDDF B10, KJFK A15: 115°–163°). Decided once,
// from the route to the stand's junction: a push to a pose re-plans the
// route from a taxiway, whose nodes say nothing of the stand.
func (c *TaxiController) standFacesOut() bool {
	if len(c.route.Points) < 2 || !leadInAhead(c.req.Graph, c.req.Parking, c.route.Points[1]) {
		return false
	}
	stand := c.req.Graph.Layout.Parking[c.req.Parking]
	nose := NoseGear(StandPointSide(stand, c.req.NoseOffset, c.req.StandSide), stand.Heading, c.profile())
	j := c.route.Points[1]
	return alongHeading(nose, stand.Heading, j) > 0 && math.Abs(headingDiff(stand.Heading, localBearing(nose, j))) <= faceOutMaxDeg
}

// TugWayInMinMeters: a tug sent with no time left before the crew is ready
// (or after) comes at most this far along the roads; TugAtNoseIn: the
// time its last turn onto the nose and the attach take.
const (
	TugWayInMinMeters = 150.0
	TugAtNoseIn       = 30 * time.Second
)

// tugWayInFor is how far along the roads a tug sent left before the crew
// is ready comes from: as far as it drives at TugRoadKts in that time
// less TugAtNoseIn, within TugWayInMinMeters and TugWayInMaxMeters.
func tugWayInFor(left time.Duration) float64 {
	m := (left - TugAtNoseIn).Seconds() * TugRoadKts * knot
	return math.Min(TugWayInMaxMeters, math.Max(TugWayInMinMeters, m))
}

// TugLeadTime is how long before the pushback request the tug is sent.
var TugLeadTime = 3 * time.Minute

// faceOutMaxDeg: a self-manoeuvring stand's junction lies at most this
// off the nose.
const faceOutMaxDeg = 60.0

// updateTug connects the tug while the aircraft waits for its pushback
// and moves it with the aircraft until it has driven off.
func (c *TaxiController) updateTug(dt float64) {
	t := c.req.Tug
	if t == nil {
		return
	}
	if t.Done() {
		c.give(VehicleTug) // driven off (or given up): free for the next
		return
	}
	stand := c.req.Graph.Layout.Parking[c.req.Parking]
	pose := GroundPose{Position: StandPointSide(stand, c.req.NoseOffset, c.req.StandSide), Heading: stand.Heading}
	if c.mover != nil {
		pose = c.mover.Pose()
	}
	if !c.tugAttached {
		if c.state != TaxiAwaitingPushback || c.facesOut() {
			return
		}
		// Sent TugLeadTime before the crew is due to ask for the push (its
		// departure time), or at once when the push is cleared: not ten
		// minutes early at the nose (live, EZY775 at C29).
		if !c.pushCleared && c.now().Before(c.gateAt.Add(-TugLeadTime)) {
			return
		}
		// Boarding until its clearance (HoldBoarding, #117): it comes once
		// cleared, timed to the doors (below).
		if !c.pushCleared && c.boarding {
			return
		}
		if c.req.TugWait != nil && c.req.TugWait() {
			return // comes once the jetway is home
		}
		if !c.take(VehicleTug) {
			return // all the airport's tugs out: the push waits for one
		}
		c.tugAttached, c.tugAttachedAt = true, c.now()
		// At the nose by the time the crew is ready (#99 VECTOR.PRO: an
		// approved push waited 1 to 3 minutes for a tug driving 1 km in).
		if w, ok := t.(interface{ SetWayInMax(float64) }); ok {
			w.SetWayInMax(tugWayInFor(c.readyAt().Sub(c.now())))
		}
		c.giveTraffic(t)
		if d, ok := t.(disconnectDelayer); ok {
			d.SetDisconnectDelay(TugDisconnectSeconds * f(c.timing.tug))
		}
		if err := t.Attach(pose); err != nil {
			c.tugErr(err)
			c.tugErr(t.Remove()) // none coming: the push goes on without it
		}
		return
	}
	c.tugErr(t.Update(pose, c.state == TaxiAwaitingPushback || c.state == TaxiPushback, dt))
}

// startDeicing starts the treatment: DefaultDeicingDwell (or the
// request's), varied by DwellJitter.
func (c *TaxiController) startDeicing(now time.Time) {
	d := c.req.Deice.Dwell
	if d <= 0 {
		d = DefaultDeicingDwell
	}
	c.deiceUntil = now.Add(time.Duration(float64(d) * (1 + DwellJitter*(2*c.rng.Float64()-1))))
	c.last.Deicing = true
	c.note("de-icing", nil)
	c.emit(nil, true)
}

// finishDeicing ends the treatment and sets the lights to go on with.
func (c *TaxiController) finishDeicing(l Lights) {
	c.deiced, c.last.Deicing = true, false
	c.setInjectedLights(l, "lights after de-icing")
	c.note("de-icing done", nil)
	c.emit(nil, true)
}

// tugConnected reports that the pushback tug is at the nose (or there is
// none): one driving in from its depot (SimObjectTug.Layout) is not yet.
func (c *TaxiController) tugConnected() bool {
	t := c.req.Tug
	if t == nil {
		return true
	}
	if !c.tugAttached {
		return false
	}
	if t.Done() {
		return true // given up, or gone
	}
	if a, ok := t.(interface{ Connected() bool }); ok && !a.Connected() {
		// Not there after its way in and a margin (ArriveWithin, at least
		// TugArriveTimeout: stuck on its way), or never
		// created after TugCreateTimeout: the push goes on without it.
		wait := TugArriveTimeout
		if w, ok := t.(interface{ ArriveWithin() time.Duration }); ok {
			wait = w.ArriveWithin()
		}
		if o, ok := t.(interface{ ObjectID() uint32 }); ok && o.ObjectID() == 0 {
			wait = TugCreateTimeout
		}
		if c.now().Sub(c.tugAttachedAt) < wait {
			return false
		}
		// Never created: once more a little further along its way in.
		if r, ok := t.(interface{ RetryCreate() bool }); ok && wait == TugCreateTimeout && r.RetryCreate() {
			c.tugAttachedAt = c.now()
			c.note("tug created again further along its way", nil)
			return false
		}
		c.tugErr(errors.New("the tug did not arrive: pushing without it"))
		c.tugErr(t.Remove())
	}
	return true
}

// tugClear reports that no pushback tug is at the aircraft any more: none
// was used, or it has driven off.
func (c *TaxiController) tugClear() bool {
	t := c.req.Tug
	if t == nil || !c.tugAttached || t.Done() {
		return true
	}
	// Off the aircraft, on its way home: no need to wait for the depot.
	if a, ok := t.(interface{ Clear() bool }); ok {
		return a.Clear()
	}
	return false
}

// tugErr reports a tug error as an event; the departure goes on without it.
func (c *TaxiController) tugErr(err error) {
	if err != nil {
		c.emit(fmt.Errorf("traffic: pushback tug: %w", err), true)
	}
}

// standInPlace gives an aircraft on a self-manoeuvring stand a stationary
// mover at its parked pose, which the taxi-out starts from.
func (c *TaxiController) standInPlace() error {
	g, prof, route := c.req.Graph, c.profile(), c.route
	stand := g.Layout.Parking[c.req.Parking]
	nose := NoseGear(StandPointSide(stand, c.req.NoseOffset, c.req.StandSide), stand.Heading, prof)
	path, err := NewGroundPath([]airport.LatLon{nose, offsetHeading(nose, stand.Heading, 10), route.Points[len(route.Points)-1]}, prof)
	if err != nil {
		return err
	}
	c.mover = NewGroundMoverFrom(path, moverGear(prof, c.req.Model), stand.Heading, 0)
	c.lastStep = c.now()
	return nil
}

// startPushback builds the push path: the main gear from the stand back to
// the taxiway junction and on along the taxiway, away from the taxi
// direction, so the aircraft ends up facing the way it will taxi.
func (c *TaxiController) startPushback() error {
	// The stands around as they are now: a neighbour taken or freed since
	// the push was planned plans it again.
	if c.standsChanged() {
		c.note("stands around changed: pushback planned again", nil)
		c.route = c.origRoute
		c.planPushback()
		c.track = newRouteTracker(c.route)
	}
	path, err := c.pushPath()
	if err != nil {
		return err
	}
	c.pushPlanned = nil
	c.mover = NewPushbackMover(path, c.pushProfile(), c.req.Graph.Layout.Parking[c.req.Parking].Heading)
	c.lastStep = c.now()
	return nil
}

// startTow starts the tow forward after the push: the nose gear along
// towPts at the tug's pace, from where the push stopped (pose).
func (c *TaxiController) startTow(pose GroundPose) error {
	path, err := NewSmoothPath(c.towPts, c.pushProfile())
	if err != nil {
		return err
	}
	c.mover = NewGroundMoverFrom(path, c.pushProfile(), pose.Heading, 0)
	c.towing = true
	c.lastStep = c.now()
	c.note("pushed back: towing forward onto the taxiway", nil)
	return nil
}

// pushProfile is the aircraft's motion at pushback speed.
func (c *TaxiController) pushProfile() MotionProfile {
	push := c.profile()
	push.CruiseKts, push.MinTurnKts, push.Accel, push.Decel = c.aircraft().PushbackKts*f(c.timing.pushSpeed), 1, 0.15, 0.25
	return push
}

// pushPath is the path the main gear follows during the pushback (planned
// once, the first time it is needed).
func (c *TaxiController) pushPath() (*GroundPath, error) {
	if c.pushPlanned != nil {
		return c.pushPlanned, nil
	}
	g, prof, route := c.req.Graph, c.profile(), c.route
	stand := g.Layout.Parking[c.req.Parking]
	gear := offsetHeading(StandPointSide(stand, c.req.NoseOffset, c.req.StandSide), stand.Heading, -prof.RefAheadMeters)
	pts := []airport.LatLon{gear}
	if c.pushPose != nil {
		path, err := NewSmoothPath(c.pushPts, c.pushProfile())
		if err != nil {
			return nil, err
		}
		c.pushPlanned = path
		return path, nil
	}
	if len(route.Points) > 1 {
		var tail []airport.LatLon
		if len(route.Nodes) > c.pushJunction+1 {
			tail = c.behindJunction(localBearing(gear, route.Points[c.pushJunction]))
		}
		if c.pushPts != nil {
			pts = c.pushPts // up the alley to a later junction
		} else if turn := c.pushTurnPoints(gear); turn != nil {
			pts = turn // push and turn on the apron (#341)
		} else {
			pts = append(pts, pushPlan(g, c.req.Parking, gear, stand.Heading, route.Points[c.pushJunction], tail, prof)...)
		}
	}
	push := c.pushProfile()
	// pushPlan already shaped the arc; the fillet only rounds what is left.
	// Alley pushes and push-and-turns come smooth already.
	var path *GroundPath
	var err error
	if c.pushPts != nil || c.pushTurn {
		path, err = NewSmoothPath(pts, push)
	} else {
		path, err = NewArcPath(pts, push, PushbackMinArcMeters)
	}
	if err != nil {
		return nil, err
	}
	c.pushPlanned = path
	return path, nil
}

// pushCorridor is what the pushback still sweeps from from meters along
// the path: the main gear's path, and the tail beyond its end.
func pushCorridor(path *GroundPath, from float64, prof MotionProfile) []airport.LatLon {
	var pts []airport.LatLon
	end := path.Length()
	for s := math.Max(0, from); s <= end; s += trafficBodyStep {
		pts = append(pts, path.PointAt(s))
	}
	if end > 1 {
		a, b := path.PointAt(end-1), path.PointAt(end)
		h := localBearing(a, b)
		tail := prof.TailMeters
		if tail <= 0 {
			tail = 20.5
		}
		for d := trafficBodyStep; d <= tail; d += trafficBodyStep {
			pts = append(pts, offsetHeading(b, h, d))
		}
	}
	return pts
}

// pushBlocked reports traffic in the corridor of the pushback not started
// yet, and notes when the hold begins and ends.
func (c *TaxiController) pushBlocked(now time.Time) bool {
	if c.picture == nil || now.Sub(c.trafficAt) < TrafficCheckEvery {
		return c.last.PushbackHeld
	}
	c.trafficAt = now
	path, err := c.pushPath()
	if err != nil {
		return false
	}
	by, blocked := c.picture.corridorBlocked(c.objectID, append(pushCorridor(path, 0, c.profile()), c.towPts...), c.halfSpan(), true, now)
	c.setPushHeld(blocked, by)
	return blocked
}

// holdPushForTraffic stops a pushback under way while traffic is in what
// it still has to sweep, and lets it go on once clear.
func (c *TaxiController) holdPushForTraffic(now time.Time) {
	if c.picture == nil || c.mover == nil || now.Sub(c.trafficAt) < TrafficCheckEvery {
		return
	}
	c.trafficAt = now
	pose := c.mover.Pose()
	var rest []airport.LatLon
	if c.towing {
		for s := pose.Distance + 1; s <= c.mover.Path().Length(); s += trafficBodyStep {
			rest = append(rest, c.mover.Path().PointAt(s))
		}
	} else {
		rest = append(pushCorridor(c.mover.Path(), pose.Distance+1, c.profile()), c.towPts...)
	}
	// Under way the push has priority: taxiing traffic sees where it goes
	// and gives way; it stops only for an aircraft actually in the way.
	c.picture.ReportPush(c.objectID, rest, c.halfSpan())
	by, blocked := c.picture.corridorBlocked(c.objectID, rest, c.halfSpan(), false, now)
	if blocked {
		v := pose.GroundSpeedKts * ktsToMS
		c.mover.SetTrafficStop(pose.Distance + v*v/(2*0.25) + 0.2)
	} else {
		c.mover.ClearTrafficStop()
	}
	c.setPushHeld(blocked, by)
}

func (c *TaxiController) setPushHeld(held bool, by uint32) {
	if !held {
		by = 0
	}
	if held == c.last.PushbackHeld && by == c.last.PushbackHeldBy {
		return
	}
	c.last.PushbackHeldBy = by
	c.last.PushbackHeld = held
	if held {
		c.note("pushback holding for traffic behind", nil)
	} else {
		c.note("pushback clear of traffic", nil)
	}
	c.emit(nil, true)
}

func (c *TaxiController) halfSpan() float64 {
	if h := c.profile().SpanMeters / 2; h > 0 {
		return h
	}
	return DefaultHalfSpanMeters
}

// behindJunction chooses where the tail goes after the stand: of the
// taxiway branches at the junction the push can swing onto (at most
// maxPushSwingDeg from the push direction), the one that leaves the nose
// pointing most nearly along the taxi route. It walks that taxiway for a
// pushWalkMeters, taking the straightest continuation at each node
// (segments can be a few meters long), and returns its centreline, which
// pushPlan fits the push to; none keeps the push straight (a dead-end stand).
// pushEdge reports whether a pushback may put the tail onto e: a taxiway,
// not a stand, runway or a path along a runway.
func pushEdge(g *airport.Graph, e airport.Edge) bool {
	return g.Nodes[e.To].Kind != airport.NodeParking && e.Type != types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_PARKING &&
		e.Type != types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_RUNWAY && !e.AlongRunway
}

// planPushback plans the push to a pose on a taxiway (planPushPose); where
// no pose is reachable, it chooses the taxiway branch the tail is pushed
// onto by where the aircraft can go from there: for every branch at the
// stand's junction
// the push can swing onto, the taxi-out is planned from the junction facing
// away from it (RouteToRunwayFrom); the cheapest wins and the route becomes
// stand → junction → that taxi-out. Without it the pushback guessed from
// the route planned from the stand, which at LKPR C17 went on straight
// ahead of the push and left the aircraft facing away from its route.
func (c *TaxiController) planPushback() {
	c.pushGen++ // a plan still being made (planPushbackLater) is dropped
	c.pushPending = false
	if c.origRoute == nil {
		c.origRoute = c.route
	}
	orig := c.route
	excl := map[pushChoice]bool{}
	for try := 0; try < pushPlanTries; try++ {
		c.route, c.pushJunction, c.pushPlanned = orig, 1, nil
		c.pushTurn, c.pushTurnDir, c.havePushBranch, c.pushBranch, c.pushPts, c.pushPose, c.towPts = false, 0, false, 0, nil, nil, nil
		if try == 0 && len(orig.Nodes) >= 3 && !c.facesOut() && c.planPushPose() {
			return
		}
		c.choosePushback(excl)
		if !c.havePushBranch {
			return // a push-and-turn, or straight back: nothing else to choose
		}
		if p, err := c.pushPath(); err == nil && pushPathFits(p) {
			return
		}
		// Tighter than a tug turns the aircraft: another push (EDDF B42: an
		// alley push ending in a 121° swing, a 2 m kink).
		excl[pushChoice{c.pushJunction, c.pushBranch}] = true
	}
	c.pushPlanned = nil
}

// planPushbackLater is planPushback, on a goroutine of its own with
// TaxiWithPushInBackground: planning a
// push takes 0.1-0.8 s (LKPR S20 762 ms), and on the connection's
// goroutine every aircraft stood still that long as a departure spawned
// (live: a 31 m jump at 153 kt on the climb-out). The plan is taken once
// done unless planned again since (pushGen); until then the push waits
// (pushPending), and a test's manual clock stands still (holdTime). c.mu
// is held.
func (c *TaxiController) planPushbackLater() {
	if !c.pushInBackground {
		c.planPushback()
		return
	}
	c.pushGen++
	gen := c.pushGen
	p := &TaxiController{req: c.req, route: c.route, origRoute: c.origRoute, pushJunction: c.pushJunction, timing: c.timing,
		faceOut: c.faceOut, powerOut: c.powerOut, pushFacing: c.pushFacing, havePushFacing: c.havePushFacing}
	c.pushPending = true
	// On a test's manual clock the time stands still until the plan is in,
	// as for a plan taking no time (holdTime).
	held := holdTime()
	go func() {
		defer held()
		// One plan at a time across all departures: several at once (a
		// schedule's spawns) took most of the CPU in bursts, the whole map's
		// frames with it.
		pushPlanning <- struct{}{}
		p.planPushback()
		<-pushPlanning
		c.mu.Lock()
		defer c.mu.Unlock()
		if gen != c.pushGen {
			return // planned again meanwhile: that one stands
		}
		c.pushPending = false
		c.route, c.origRoute, c.pushJunction, c.pushPlanned = p.route, p.origRoute, p.pushJunction, p.pushPlanned
		c.pushTurn, c.pushTurnDir, c.havePushBranch, c.pushBranch = p.pushTurn, p.pushTurnDir, p.havePushBranch, p.pushBranch
		c.pushPts, c.pushPose, c.towPts, c.emptyNear = p.pushPts, p.pushPose, p.towPts, p.emptyNear
		c.track = newRouteTracker(c.route)
		c.emit(nil, true) // the route with its push, for the host to draw
	}()
}

// pushChoice is a candidate push: onto branch at the route's junction at.
type pushChoice struct {
	at     int
	branch airport.NodeID
}

// pushPlanTries bounds how many pushes planPushback builds before it keeps
// the last.
const pushPlanTries = 6

// pushPathFits reports whether a tug can push along p: no turn tighter
// than PushbackMinArcMeters (with the 3 m of slack its test allows).
func pushPathFits(p *GroundPath) bool {
	if p.Length() <= 20 {
		return true
	}
	var pts []airport.LatLon
	for s := 0.0; s <= p.Length(); s += 2 {
		pts = append(pts, p.PointAt(s))
	}
	return tightestTurn(pts) >= PushbackMinArcMeters-3
}

// choosePushback is planPushback's choice, with the pushes in excl left out.
func (c *TaxiController) choosePushback(excl map[pushChoice]bool) {
	g, r := c.req.Graph, c.route
	if len(r.Nodes) < 3 || c.facesOut() {
		return
	}
	j := r.Nodes[1]
	jp := g.Nodes[j].Position
	stand := g.Layout.Parking[c.req.Parking]
	gear := offsetHeading(StandPointSide(stand, c.req.NoseOffset, c.req.StandSide), stand.Heading, -c.profile().RefAheadMeters)
	pushDir := localBearing(gear, jp)
	// Junctions the tail may swing at: the first, and on along the route
	// while it runs straight back behind the stand (LKPR B14: a connector
	// from the junction on JO, which a 777 does not fit, straight back to J).
	cands := []int{1}
	alley := map[int]bool{} // pushed along the route, not straight back
	for i, along := 2, localDist(gear, jp); i < len(r.Points)-1; i++ {
		along += localDist(r.Points[i-1], r.Points[i])
		seg := localBearing(r.Points[i-1], r.Points[i])
		// Up an alley: out of a dead end the tug pushes the aircraft along
		// the taxilane to the next taxiway (LKPR A7, B9), however the lane
		// bends, as long as each bend is gentle.
		if along > pushAlleyMeters || (i > 2 && math.Abs(headingDiff(localBearing(r.Points[i-2], r.Points[i-1]), seg)) > pushAlleyTurnDeg) {
			break
		}
		straight := along <= pushCorridorMeters && math.Abs(headingDiff(pushDir, seg)) <= pushCorridorDeg &&
			math.Abs(alongHeading(gear, pushDir+90, r.Points[i])) <= pushOffAxisMeters
		alley[i] = !straight
		cands = append(cands, i)
	}
	var best *airport.Route
	var bestPts []airport.LatLon
	branch, at, bestCost, bestBlocks, bestBad := airport.NodeID(-1), 1, math.Inf(1), 0, false
	// A wider swing only where no ordinary push leaves the taxiways clear.
	for pass, maxSwing := range []float64{maxPushSwingDeg, maxPushSwingWideDeg} {
		if pass == 1 && best != nil && bestBlocks == 0 {
			break
		}
		for _, i := range cands {
			k, kp := r.Nodes[i], r.Points[i]
			in := localBearing(r.Points[i-1], kp) // the push arriving at k
			pushed := localDist(gear, jp)
			for n := 2; n <= i; n++ {
				pushed += localDist(r.Points[n-1], r.Points[n])
			}
			for _, e := range g.Adj[k] {
				swing := math.Abs(headingDiff(in, localBearing(kp, g.Nodes[e.To].Position)))
				if excl[pushChoice{i, e.To}] || e.To == r.Nodes[i-1] || !pushEdge(g, e) || !g.Fits(e, c.req.Options) || swing > maxSwing || pass == 1 && swing <= maxPushSwingDeg {
					continue
				}
				// Straight on across a taxiway behind the stand leaves the nose
				// facing the stand it came from (LKPR A4: E190s pushed across B1
				// and faced back at the lead-in, a dead end): a tug swings the
				// tail onto the taxiway. Straight on along the lead-in (unnamed:
				// LKPR C17's goes on to J) and up an alley are pushes along it.
				if !alley[i] && swing < minPushSwingDeg && e.Name != "" {
					continue
				}
				// A custom route (Via, Taxiways) goes on from what the push passed.
				opts := g.RemainingOptions(c.req.Options, r.Nodes[:i+1])
				out, err := g.RouteToRunwayFrom(k, e.To, c.req.Runway, c.req.Entry, opts)
				if err != nil || len(out.Nodes) < 2 || turnsBack(out.Nodes, k, e.To) {
					continue // no way on, or only back over the branch it was pushed onto (round a stub: LFPO 11)
				}
				// Pushing is slow: each meter costs pushCostFactor taxi meters; a
				// wide swing and every other taxiway left blocked cost more.
				blocks := c.pushBlocks(k, e)
				if alley[i] {
					blocks += c.alleyBlocks(i)
				}
				cost := out.Cost + pushed*pushCostFactor + float64(blocks)*pushBlockPenalty
				bad := false
				if hairpinAfterPush(out) {
					cost += pushHairpinPenalty
					bad = true
				}
				// Facing the way out: a push that leaves the nose off the first leg
				// of the taxi-out (a turn from a standstill) costs more than the
				// lanes it holds for a minute.
				if misalignedAfterPush(out, g.Nodes[e.To].Position) {
					cost += pushMisalignPenalty
					bad = true
				}
				if swing > maxPushSwingDeg {
					cost += pushWideSwingPenalty
				}
				if cost >= bestCost {
					continue
				}
				var pts []airport.LatLon
				if alley[i] {
					if pts = c.alleyPush(gear, i, e.To); pts == nil {
						continue // too tight or into the neighbours
					}
				}
				best, bestPts, branch, at, bestCost, bestBlocks, bestBad = out, pts, e.To, i, cost, blocks, bad
			}
		}
	}
	// No branch to push the tail onto (the only taxiway at the junction is
	// the way out: LKPR B9), or none that leaves the nose facing the way out
	// (LFPG M6-M14: the lane's alley too tight): push and turn on the apron
	// to face it, where one fits cleanly.
	if best == nil || bestBad && c.cleanPushTurn(gear, stand.Heading+180) {
		far, walked := r.Points[2], 0.0
		for i := 2; i < len(r.Points) && walked < pushRouteLookMeters; i++ {
			walked += localDist(r.Points[i-1], r.Points[i])
			far = r.Points[i]
		}
		c.pushTurn, c.pushTurnDir = true, localBearing(jp, far)
		return
	}
	full, err := g.RouteFromNodes(append(slices.Clone(r.Nodes[:at]), best.Nodes...))
	if err != nil {
		return
	}
	full.Runway, full.RunwayEnd, full.Entry, full.HoldShort = best.Runway, best.RunwayEnd, best.Entry, best.HoldShort
	c.route, c.pushBranch, c.havePushBranch, c.pushJunction, c.pushPts = full, branch, true, at, bestPts
}

// pushBlocks counts the junctions of other taxiways a push onto branch e
// at junction k would leave the aircraft on: its body where the push ends
// — along the lane from k the wheelbase and push tail, then its tail —
// and half its span either side. A junction of the lane itself (named by
// the first taxiway along it: an unnamed stub off the stand that becomes J
// is J), or of the stand's lead-in, is not another taxiway.
func (c *TaxiController) pushBlocks(k airport.NodeID, e airport.Edge) int {
	g, prof := c.req.Graph, c.profile()
	tail := prof.TailMeters
	if tail <= 0 {
		tail = 20.5
	}
	body := walkTaxiway(g, k, e.To, prof.WheelbaseMeters+PushTailMeters+tail)
	reach := c.halfSpan() + 5
	lane := laneName(g, k, e)
	n := 0
	for id, nd := range g.Nodes {
		if nd.Kind == airport.NodeParking || airport.NodeID(id) == k || len(g.Adj[id]) < 3 {
			continue
		}
		other := false
		for _, a := range g.Adj[id] {
			if a.Name != "" && a.Name != lane && g.Nodes[a.To].Kind != airport.NodeParking {
				other = true
			}
		}
		if !other {
			continue
		}
		for _, p := range body {
			if localDist(p, nd.Position) <= reach {
				n++
				break
			}
		}
	}
	return n
}

// plannedTaxi is the way the departure will taxi from pos: along its route
// from the route point nearest to it, sampled every trafficBodyStep up to
// GiveWayLookMeters.
func (c *TaxiController) plannedTaxi(pos airport.LatLon) []airport.LatLon {
	if c.route == nil || len(c.route.Points) < 2 {
		return nil
	}
	pts := c.route.Points
	near := 1
	for i := 1; i < len(pts); i++ {
		if localDist(pts[i], pos) < localDist(pts[near], pos) {
			near = i
		}
	}
	line := append([]airport.LatLon{pos}, pts[near:]...)
	var out []airport.LatLon
	walked := 0.0
	for i := 1; i < len(line) && walked < GiveWayLookMeters; i++ {
		seg := localDist(line[i-1], line[i])
		h := localBearing(line[i-1], line[i])
		for f := trafficBodyStep; f <= seg && walked+f <= GiveWayLookMeters; f += trafficBodyStep {
			out = append(out, offsetHeading(line[i-1], h, f))
		}
		walked += seg
	}
	return out
}

// alleyBlocks counts the junctions of other taxiways a push up the route to
// its point i passes (LKPR A3, live: an A321 pushed 190 m up A1 and along
// Z, across the taxi-out of the aircraft pushed before it, and the two met
// head on): the push holds each of them while it passes, far longer than
// a push ending on one. A dead-end alley passes none.
func (c *TaxiController) alleyBlocks(i int) int {
	g, r := c.req.Graph, c.route
	n := 0
	for j := 1; j <= i && j+1 < len(r.Nodes); j++ {
		id := r.Nodes[j]
		if len(g.Adj[id]) < 3 {
			continue
		}
		// A crossroads of lanes passed or ended on, whatever the branches
		// are called (#489: LKPR A5 for 24 was pushed 134 m west along the B1
		// lanes into their crossroads, and waited there for its taxi).
		if crossroads(g, id) {
			n++
			continue
		}
		if j == i {
			break // the end: pushBlocks counts the taxiways there
		}
		along := map[string]bool{}
		for _, e := range g.Adj[id] {
			if e.To == r.Nodes[j-1] || e.To == r.Nodes[j+1] {
				along[e.Name] = true
			}
		}
		for _, e := range g.Adj[id] {
			if e.Name != "" && !along[e.Name] && g.Nodes[e.To].Kind != airport.NodeParking {
				n++
				break
			}
		}
	}
	return n
}

// crossroads reports a node where three or more taxiway branches meet (the
// ways to stands and runways aside): traffic crosses there whatever the
// branches are called.
func crossroads(g *airport.Graph, id airport.NodeID) bool {
	n := 0
	for _, e := range g.Adj[id] {
		if pushEdge(g, e) && leadsOn(g, id, e.To) {
			n++
		}
	}
	return n >= 3
}

// leadsOn reports whether the branch from over to leads somewhere: to
// another junction or on for crossroadsBranchMeters; a lead-in that ends at
// a stand does not.
func leadsOn(g *airport.Graph, from, to airport.NodeID) bool {
	prev, cur, walked := from, to, 0.0
	for step := 0; step < 20; step++ {
		walked += localDist(g.Nodes[prev].Position, g.Nodes[cur].Position)
		if walked > crossroadsBranchMeters {
			return true
		}
		var next []airport.NodeID
		for _, e := range g.Adj[cur] {
			if e.To != prev && pushEdge(g, e) {
				next = append(next, e.To)
			}
		}
		switch len(next) {
		case 0:
			return false // a dead end: a stand's lead-in
		case 1:
			prev, cur = cur, next[0]
		default:
			return true // another junction
		}
	}
	return true
}

// crossroadsBranchMeters: a branch this long is a way on, not a stub.
const crossroadsBranchMeters = 80.0

// cleanPushTurn reports whether a push-and-turn fits the stand cleanly: a
// tug can turn it (pushPathFits' radius) and it keeps clear of the
// neighbours — not the least-bad one pushTurnPlan falls back to.
func (c *TaxiController) cleanPushTurn(gear airport.LatLon, pushDir float64) bool {
	g, prof := c.req.Graph, c.profile()
	pts := pushTurnPlan(g, c.req.Parking, gear, pushDir, c.route.Points[1:], prof)
	if pts == nil {
		return false
	}
	base := standIntrusion(g, c.req.Parking, []airport.LatLon{offsetHeading(gear, pushDir+180, 1), gear}, prof)
	return tightestTurn(pts) >= PushbackMinArcMeters-3 && standIntrusion(g, c.req.Parking, pts, prof) <= base+pushClearanceSlackMeters
}

// misalignedAfterPush reports a push that leaves the nose off the first
// leg of the taxi-out: the nose points from the branch it was pushed onto
// (from) at the junction, and the taxi-out's first pushMisalignMeters turn
// more than pushMisalignDeg off that line — a turn from a standstill right
// at the end of the push, where the tug should have swung the tail (LKPR
// B14, B15; LFPG, KJFK).
func misalignedAfterPush(out *airport.Route, from airport.LatLon) bool {
	if len(out.Points) < 2 {
		return false
	}
	k := out.Points[0]
	ahead, walked := out.Points[len(out.Points)-1], 0.0
	for i := 1; i < len(out.Points); i++ {
		walked += localDist(out.Points[i-1], out.Points[i])
		if walked >= pushMisalignMeters {
			ahead = out.Points[i]
			break
		}
	}
	return math.Abs(headingDiff(localBearing(from, k), localBearing(k, ahead))) > pushMisalignDeg
}

// hairpinAfterPush reports a taxi-out that turns back sharply (at least
// pushHairpinDeg) within pushHairpinMeters of the push: the push left the
// nose facing away from the way out (LKPR A5, live: KLM594 pushed onto B1
// facing south-east, taxied 80 m and turned 127° back onto B2).
func hairpinAfterPush(out *airport.Route) bool {
	pts := out.Points
	walked := 0.0
	for i := 1; i+1 < len(pts) && walked < pushHairpinMeters; i++ {
		walked += localDist(pts[i-1], pts[i])
		if localDist(pts[i-1], pts[i]) < 0.5 || localDist(pts[i], pts[i+1]) < 0.5 {
			continue
		}
		if math.Abs(headingDiff(localBearing(pts[i-1], pts[i]), localBearing(pts[i], pts[i+1]))) >= pushHairpinDeg {
			return true
		}
	}
	return false
}

// laneName is the taxiway a push onto branch e at k goes along: e's name,
// or where e is unnamed, the first name going on straightest from it.
func laneName(g *airport.Graph, k airport.NodeID, e airport.Edge) string {
	prev, cur, name := k, e.To, e.Name
	for step := 0; name == "" && step < 8; step++ {
		in := localBearing(g.Nodes[prev].Position, g.Nodes[cur].Position)
		var next *airport.Edge
		best := math.Inf(1)
		for i, a := range g.Adj[cur] {
			if a.To == prev || g.Nodes[a.To].Kind == airport.NodeParking {
				continue
			}
			if d := math.Abs(headingDiff(in, localBearing(g.Nodes[cur].Position, g.Nodes[a.To].Position))); d < best {
				best, next = d, &g.Adj[cur][i]
			}
		}
		if next == nil {
			break
		}
		prev, cur, name = cur, next.To, next.Name
	}
	return name
}

// alleyPush is the main gear path of a push up an alley: straight back off
// the stand, back along the route to r.Points[i], then onto the branch
// starting at node to, rounded with arcs (NewArcPath); nil if it turns
// tighter than PushbackMinArcMeters or swings into a neighbouring stand or
// the terminal.
func (c *TaxiController) alleyPush(gear airport.LatLon, i int, to airport.NodeID) []airport.LatLon {
	g, r, prof := c.req.Graph, c.route, c.profile()
	stand := g.Layout.Parking[c.req.Parking]
	pushDir := stand.Heading + 180
	tail := walkTaxiway(g, r.Nodes[i], to, prof.WheelbaseMeters+PushTailMeters)
	if len(tail) == 0 {
		return nil
	}
	// The lane's general line: a tug does not trace metre-long wiggles of
	// the centreline.
	lane := simplifyLine(append(slices.Clone(r.Points[1:i+1]), tail...), pushAlleySimplifyMeters)
	base := standIntrusion(g, c.req.Parking, []airport.LatLon{offsetHeading(gear, stand.Heading, 1), gear}, prof)
	pv := pavementAround(g, gear, pushAlleyMeters)
	ok := func(pts []airport.LatLon) bool {
		return tightestTurn(pts) >= PushbackMinArcMeters-1 && offPavement(pv, pts) <= pushOffPavementMeters &&
			standIntrusion(g, c.req.Parking, pts, prof) <= base+pushClearanceSlackMeters
	}
	// Onto the lane: the widest turn from the stand onto one of its straight
	// stretches (bends right by the stand, LKPR B9, leave no room for arcs
	// cut into the short segments), then back along the lane and onto the
	// branch, rounded with arcs.
	cum := make([]float64, len(lane))
	for n := 1; n < len(lane); n++ {
		cum[n] = cum[n-1] + localDist(lane[n-1], lane[n])
	}
	for rad := PushbackArcMeters; rad >= PushbackMinArcMeters-0.01; rad -= 4 {
		for n := 1; n < len(lane); n++ {
			seg := localDist(lane[n-1], lane[n])
			if seg < pushAlleyStraightMeters || cum[n] > cum[len(cum)-1]-1 && n == len(lane)-1 {
				continue
			}
			dir := localBearing(lane[n-1], lane[n])
			for s := 10.0; s <= seg-5; s += 10 {
				p := offsetHeading(lane[n-1], dir, s)
				entry := dubins(offsetHeading(gear, pushDir, PushStraightMeters), pushDir, p, dir, rad, 0.5)
				if entry == nil {
					continue
				}
				rest, err := NewArcPath(append([]airport.LatLon{p}, lane[n:]...), prof, PushbackArcMeters)
				if err != nil {
					continue
				}
				pts := append(append([]airport.LatLon{gear}, entry...), rest.Points()[1:]...)
				if ok(pts) {
					return pts
				}
			}
			break // only the first straight stretch
		}
	}
	return nil
}

// tightestTurn is the smallest turn radius along a polyline, from the
// heading change over about 4 m (+Inf when straight).
func tightestTurn(pts []airport.LatLon) float64 {
	r := math.Inf(1)
	for i := 1; i+1 < len(pts); i++ {
		j := i
		for j+1 < len(pts) && localDist(pts[i], pts[j]) < 4 {
			j++
		}
		if turn := math.Abs(headingDiff(localBearing(pts[i-1], pts[i]), localBearing(pts[j-1], pts[j]))); turn > 1 {
			r = math.Min(r, localDist(pts[i], pts[j])/(turn*math.Pi/180))
		}
	}
	return r
}

func (c *TaxiController) behindJunction(pushDir float64) []airport.LatLon {
	g, route := c.req.Graph, c.route
	j := route.Nodes[c.pushJunction]
	jp := g.Nodes[j].Position
	// Where the route really goes from the junction: the next node can be a
	// short connector pointing elsewhere (LKPR C17: 34° to the next node,
	// the route heads 316°), which pushed the tail the wrong way.
	far, walked := route.Points[c.pushJunction+1], 0.0
	for i := c.pushJunction + 1; i < len(route.Points) && walked < pushRouteLookMeters; i++ {
		walked += localDist(route.Points[i-1], route.Points[i])
		far = route.Points[i]
	}
	taxiDir := localBearing(jp, far)
	usableEdge := func(e airport.Edge) bool { return pushEdge(g, e) }
	first, bestScore := airport.NodeID(-1), maxNoseOffRouteDeg
	if c.havePushBranch {
		first = c.pushBranch // the taxi-out was planned from it (planPushback)
	}
	for _, e := range g.Adj[j] {
		if first >= 0 && c.havePushBranch {
			break
		}
		if !usableEdge(e) {
			continue
		}
		tailDir := localBearing(jp, g.Nodes[e.To].Position)
		if math.Abs(headingDiff(pushDir, tailDir)) > maxPushSwingDeg {
			continue
		}
		// The nose ends up facing away from the tail.
		if score := math.Abs(headingDiff(tailDir+180, taxiDir)); score < bestScore {
			first, bestScore = e.To, score
		}
	}
	if first < 0 {
		return nil
	}
	return walkTaxiway(g, j, first, pushWalkMeters)
}

// walkTaxiway follows the taxiway from node from over first for up to
// meters, taking the straightest continuation (at most a 60° bend) at each
// node, and returns the points passed, ending exactly meters along.
func walkTaxiway(g *airport.Graph, from, first airport.NodeID, meters float64) []airport.LatLon {
	prev, cur := from, first
	left := meters
	var pts []airport.LatLon
	for left > 0 {
		pp, cp := g.Nodes[prev].Position, g.Nodes[cur].Position
		if d := localDist(pp, cp); d >= left {
			pts = append(pts, offsetHeading(pp, localBearing(pp, cp), left))
			break
		} else {
			pts = append(pts, cp)
			left -= d
		}
		in := localBearing(pp, cp)
		next, bestTurn := airport.NodeID(-1), 60.0 // at most a 60° bend
		for _, e := range g.Adj[cur] {
			if e.To == prev || !pushEdge(g, e) {
				continue
			}
			if turn := math.Abs(headingDiff(in, localBearing(cp, g.Nodes[e.To].Position))); turn < bestTurn {
				next, bestTurn = e.To, turn
			}
		}
		if next < 0 {
			break
		}
		prev, cur = cur, next
	}
	return pts
}

// Pushback geometry: the tail can swing at most maxPushSwingDeg off the
// straight push, and a branch leaving the nose more than maxNoseOffRouteDeg
// off the taxi route is not worth the swing. A wider swing, up to
// maxPushSwingWideDeg, costs pushWideSwingPenalty: taken where the others
// would leave the aircraft blocking other taxiways. Each junction of
// another taxiway the pushed aircraft would sit on costs pushBlockPenalty
// (LKPR A4: pushed onto the B1 lane north, it stood across H; south, in
// the alley, it blocks nothing).
const (
	maxPushSwingDeg      = 100.0
	maxPushSwingWideDeg  = 125.0
	minPushSwingDeg      = 45.0
	pushWideSwingPenalty = 150.0
	pushBlockPenalty     = 400.0
	// A taxi-out turning back by pushHairpinDeg or more within
	// pushHairpinMeters of the push costs pushHairpinPenalty: the push faced
	// the wrong way.
	pushHairpinDeg     = 110.0
	pushHairpinMeters  = 200.0
	pushHairpinPenalty = 1000.0
	// The taxi-out's first pushMisalignMeters more than pushMisalignDeg off
	// the pushed aircraft's nose cost pushMisalignPenalty: a turn from a
	// standstill is impossible, holding a lane for a minute is not.
	pushMisalignDeg     = 60.0
	pushMisalignMeters  = 20.0
	pushMisalignPenalty = 2000.0
	maxNoseOffRouteDeg  = 150.0
	// pushWalkMeters is how much taxiway behind the junction pushPlan may use;
	// pushLineToleranceMeters how far the taxiway may bend from its first
	// direction and still count as straight; pushClearanceSlackMeters how
	// much deeper than the parked aircraft the swing may reach into a
	// neighbouring stand.
	pushWalkMeters           = 120.0
	pushLineToleranceMeters  = 1.5
	pushClearanceSlackMeters = 1.0
	// pushOffAxisMeters: a junction further off the stand axis than this is
	// pushed to abeam, straight, when no arc fits.
	pushOffAxisMeters = 3.0
	// A push-and-turn (pushTurnPlan) stops at most pushTurnBackMeters short
	// of the junction and is at most pushTurnMaxMeters long.
	pushTurnBackMeters = 40.0
	pushTurnMaxMeters  = 160.0
	// A push-and-turn may end up to pushTurnPastMeters past the junction on
	// the taxi-out; ending short of it costs pushTurnShortPenalty meters.
	pushTurnPastMeters   = 100.0
	pushTurnShortPenalty = 40.0
	// The main gear of a push-and-turn stays within pushOffPavementMeters of
	// the pavement (stand circles, taxi path strips).
	pushOffPavementMeters = 3.0
	// pushOffPavementWideMeters: the tolerance tried when no push-and-turn
	// fits within pushOffPavementMeters.
	pushOffPavementWideMeters = 8.0
	// A pushback may continue straight back past the first junction to a
	// later one, while the route stays within pushCorridorDeg of the push
	// direction, up to pushCorridorMeters from the stand.
	pushCorridorMeters = 150.0
	pushCorridorDeg    = 25.0
	// Up an alley the push follows the route up to pushAlleyMeters with no
	// bend over pushAlleyTurnDeg; each meter pushed costs pushCostFactor
	// meters of taxiing (a push is slow).
	pushAlleyMeters         = 250.0
	pushAlleyTurnDeg        = 45.0
	pushCostFactor          = 3.0
	pushAlleySimplifyMeters = 2.0  // the lane's line, within this of its centreline
	pushAlleyStraightMeters = 25.0 // a straight stretch of the lane the push turns onto
	// A push keeps pushTerminalMarginMeters short of the terminal line ahead
	// of the gates' parked noses; the nose is pushNoseFactor wheelbases ahead
	// of the main gear.
	pushTerminalMarginMeters = 5.0
	pushNoseFactor           = 1.35
	pushTerminalDepthMeters  = 40.0 // how deep the terminal zone reaches
	// pushRouteLookMeters is how far along the route from the junction its
	// direction is judged, to pick the side the tail goes.
	pushRouteLookMeters = 40.0
)

// startTaxiOut builds the taxi path from the nose gear to the hold-short
// of the departure runway, with holds short of runway crossings.
func (c *TaxiController) startTaxiOut() error {
	// A runway changed since the push (ChangeRunway): the route from here.
	if c.reroute {
		c.reroute = false
		if err := c.routeFromHere(); err != nil {
			return err
		}
	}
	prof, route := c.profile(), c.route
	pose := c.mover.Pose()
	nose := NoseGear(pose.Position, pose.Heading, prof)
	pts := []airport.LatLon{nose}
	var holds []holdOnPath
	// Start at the first of the next few route points ahead of the nose; after
	// a straight push from a dead-end stand none is, and the path starts with
	// a sharp turn onto the taxiway (after the junction).
	start := min(c.pushJunction+1, len(route.Points)-1)
	for i := c.pushJunction; i < min(c.pushJunction+3, len(route.Points)); i++ {
		if alongHeading(nose, pose.Heading, route.Points[i]) > 1 {
			start = i
			break
		}
	}
	// A push-and-turn ends on the taxi-out itself, up to pushTurnPastMeters
	// past the junction: start on from the route segment nearest the nose,
	// not from a point behind it (LKPR B9, EDDF: a first leg backwards).
	if c.pushTurn || c.pushPose != nil || c.fromHere {
		best := math.Inf(1)
		for i := c.pushJunction + 1; i < len(route.Points); i++ {
			a, b := route.Points[i-1], route.Points[i]
			if localDist(nose, a) > pushTurnPastMeters+pushTurnMaxMeters {
				break
			}
			h := localBearing(a, b)
			along := math.Max(0, math.Min(localDist(a, b), alongHeading(a, h, nose)))
			if d := localDist(nose, offsetHeading(a, h, along)); d < best && alongHeading(nose, pose.Heading, b) > 1 {
				best, start = d, i
			}
		}
	}
	// Out under its own power: the loop round to the side and back past the
	// stand, then the route from its first junction, behind the stand.
	smooth := 0
	if len(c.powerOut) > 0 && !c.fromHere {
		pts = append(pts, c.powerOut...)
		start = c.pushJunction
		if c.powerOutArc {
			smooth = len(pts)
		}
		c.powerOut, c.powerOutArc = nil, false
	}
	apron := apronSpans{g: c.req.Graph}
	for i := start; i < len(route.Points); i++ {
		d := pathLen(pts) + localDist(pts[len(pts)-1], route.Points[i])
		apron.add(route.Nodes[i], d)
		if hs := c.req.Graph.Nodes[route.Nodes[i]].HoldShort; hs != nil && hs.Runway != c.runway.Index {
			holds = append(holds, holdOnPath{runway: hs.Runway, index: i, node: route.Nodes[i], dist: d})
		}
		pts = append(pts, route.Points[i])
	}
	c.crossZones = crossingZones(c.req.Graph, route.Points, holds)
	// End the path HoldShortStopMeters before the hold-short line, so the
	// stop there cannot be lost when crossing holds are cleared: along the
	// path, not only off its last segment (#1570).
	pts = trimPathEnd(pts, HoldShortStopMeters)
	path, err := newGroundPathSmoothStart(pts, min(smooth, len(pts)), prof)
	if err != nil {
		return err
	}
	apron.limit(path, c.req.Airport, prof.Decel)
	// Start where the aircraft is (not a wheelbase along the path), at the
	// speed it has: 0 from a stop, its taxi speed on a re-plan.
	c.mover = NewGroundMoverFrom(path, moverGear(prof, c.req.Model), pose.Heading, pose.GroundSpeedKts)
	c.holdNextCrossing()
	if c.padNode >= 0 && !c.deiced {
		// Stop on the de-icing pad, the nose gear on its node.
		at, off := path.DistanceTo(c.req.Graph.Nodes[c.padNode].Position)
		if off >= 15 {
			// Not on the way any more (passed during the pushback): de-iced
			// here before taxiing, never skipped.
			at = 0
			c.note("de-icing pad not on the taxi path: de-icing here", nil)
		}
		c.padStop, c.hasPad = at, true
		c.updateHold()
	}
	if c.hasPendingLimit {
		c.hasPendingLimit = false
		if err := c.applyPendingLimit(c.pendingLimit); err != nil {
			c.note("clearance limit", err)
			c.emit(err, true) // #337: the caller learns the limit was not applied
		}
	}
	c.lastStep = c.now()
	return nil
}

// trimPathEnd shortens pts by m metres along the path from its end: the
// points within m of it dropped, the last one left moved back on its
// segment. On a layout with nodes close together near the holding point
// (OSM-derived ones, many MSFS ones) the last segment is shorter than m,
// and trimmed off it alone the stop was skipped: the nose gear stopped on
// the hold-short line, past the stop bar (TNCM, #1570). A path no longer
// than m+1 is left as it is.
func trimPathEnd(pts []airport.LatLon, m float64) []airport.LatLon {
	if len(pts) < 2 || pathLen(pts) <= m+1 {
		return pts
	}
	for n := len(pts); n >= 2 && m > 0; n = len(pts) {
		a, b := pts[n-2], pts[n-1]
		l := localDist(a, b)
		if l > m+0.5 {
			pts[n-1] = offsetHeading(b, localBearing(b, a), m)
			return pts
		}
		pts, m = pts[:n-1], m-l
	}
	return pts
}

// startLineUp builds the path onto the runway: from the nose gear to the
// centreline abeam the hold-short, aligned LineUpAlignMeters down the
// runway and on to its end; it stops aligned unless cleared for take-off.
func (c *TaxiController) startLineUp() {
	prof := c.profile()
	pose := c.mover.Pose()
	if c.crept {
		// Past its holding point already, on the line-up's own path
		// (Creep): on along it from where it stands.
		c.lineUpFromCreep()
		return
	}
	if c.Backtracks() {
		if c.startBacktrack(pose, prof) {
			return
		}
	}
	alignKts := LineUpSpeedKts
	if c.takeoffCleared {
		alignKts = LineUpRollingKts
	}
	path, err := c.lineUpPath(pose, prof, alignKts)
	if err != nil {
		c.fail(err)
		return
	}
	c.mover = NewGroundMoverFrom(path, moverGear(prof, c.req.Model), pose.Heading, pose.GroundSpeedKts) // rolling on, or from a stop
	if !c.takeoffCleared {
		c.mover.HoldAt(c.alignDist)
	}
	c.lastStep = c.now()
	c.ignoreRunway = c.runway.Index // the phase lights cover the runway now
	c.last.HoldingShortOf = ""
	c.setInjectedLights(lightsLineUp, "lights line-up (strobes)")
	c.setState(TaxiLiningUp, nil)
}

// lineUpPath is the path startLineUp drives onto the runway from pose: from
// the nose gear to the centreline abeam the hold-short, aligned
// LineUpAlignMeters down the runway and on to its end, at alignKts over
// the alignment; c.alignDist is set to where it is aligned.
func (c *TaxiController) lineUpPath(pose GroundPose, prof MotionProfile, alignKts float64) (*GroundPath, error) {
	nose := NoseGear(pose.Position, pose.Heading, prof)
	thr, hdg := c.end.Threshold, c.end.Heading
	// Onto the runway along the entry taxiway's own geometry (entries are
	// often angled, not 90°), then aligned down the centreline.
	pts := []airport.LatLon{nose}
	entry := c.entryPath()
	pts = append(pts, entry...)
	onRunway := nose
	if len(entry) > 0 {
		onRunway = entry[len(entry)-1]
	}
	along := math.Max(0, alongHeading(thr, hdg, onRunway))
	if len(entry) == 0 {
		pts = append(pts, offsetHeading(thr, hdg, along)) // abeam, straight across
	}
	// Lined up no nearer the pavement end than where the take-off starts
	// (#1660: a declared start offset), shift further along the centreline.
	shift := math.Max(0, c.end.TakeoffStartM-along)
	along += shift
	align := offsetHeading(thr, hdg, along+LineUpAlignMeters)
	far := offsetHeading(thr, hdg, math.Max(along+LineUpAlignMeters+50, c.runwayLength))
	pts = append(pts, align, far)
	path, err := NewGroundPath(pts, prof)
	if err != nil {
		return nil, err
	}
	// Taxi speed through the entry, LineUpSpeedKts over the alignment; a
	// rolling take-off (cleared already) aligns briskly and rolls on.
	c.alignDist = pathLen(pts[:len(pts)-2]) + shift + LineUpAlignMeters // on the runway, then aligned
	// Aligned where the path is: its rounded turn onto the centreline can
	// run past the waypoint, and the take-off starts on the runway heading
	// (live at EDDM: lined up 3.5° off, the heading snapped as the roll
	// began).
	c.alignDist = alignedFrom(path, moverGear(prof, c.req.Model), pose.Heading, hdg, c.alignDist)
	path.LimitRange(c.alignDist-LineUpAlignMeters, path.Length(), alignKts, prof.Decel)
	return path, nil
}

// lineUpAlignedDeg: a lined-up aircraft faces within this of the runway.
const lineUpAlignedDeg = 0.5

// alignedFrom is the first distance along path, from s on, where an
// aircraft of prof driven along it (facing startHdg at its start) faces
// within lineUpAlignedDeg of hdg: its body swings in behind the nose wheel
// over a few wheelbases after the path itself is straight (live at EDDM:
// held 3.5° off at the waypoint, the heading snapped as the roll began). A
// dry run of the mover; the path's end less 10 m at most.
func alignedFrom(path *GroundPath, prof MotionProfile, startHdg, hdg, s float64) float64 {
	end := math.Max(0, path.Length()-10)
	m := NewGroundMoverFrom(path, prof, startHdg, 0)
	for i := 0; i < 60*600; i++ {
		p := m.Step(1.0 / 10)
		if p.Distance >= end {
			return end
		}
		if p.Distance >= s && math.Abs(headingDiff(p.Heading, hdg)) <= lineUpAlignedDeg {
			return p.Distance
		}
	}
	return math.Max(s, 0)
}

// PushTurnRadiusCost is what a meter of turn radius below
// PushbackArcMeters is worth in meters of push, choosing a push-and-turn
// (a variable: the review renders compare weights, tools/push-review).
//
// A push to a pose is planned with PushWideRadiusCost (wide turns started
// early, the aircraft ending aligned on the taxiway) unless that makes it
// more than PushWideMaxExtraMeters longer than with PushTurnRadiusCost.
// Reviewed 2026-10-02 at the ten test airports: 3 was better everywhere
// but where it chose a much farther pose (LKPR C21, LFPG B2 and F14, KJFK
// A10: 33–59 m longer). To go back to the round-7 pushes (accepted
// 2026-10-01), set PushWideRadiusCost = PushTurnRadiusCost.
var (
	PushTurnRadiusCost     = 1.5
	PushWideRadiusCost     = 3.0
	PushWideMaxExtraMeters = 25.0
)

// LineUpRollingKts is the alignment's speed for a rolling take-off
// (cleared before lining up): onto the centreline and straight on.
var LineUpRollingKts = 12.0

// rollOnMeters: cleared for take-off while taxiing, the aircraft turns
// onto the runway this far before its holding point instead of stopping.
const rollOnMeters = 40.0

// startTakeoff hands over from the ground mover to the take-off.
func (c *TaxiController) startTakeoff() {
	pose := c.mover.Pose()
	c.chooseTakeoffAt(pose.Position) // for the runway ahead (#1566)
	c.takeoff = NewTakeoffMover(pose.Position, c.end.Heading, pose.GroundSpeedKts, c.takeoffProfile())
	c.takeoff.FromHeading(pose.Heading)
	c.mover = nil
	c.lastStep = c.now()
	c.seq.begin(c.lastStep)
	c.seq.add(c.lastStep, "take-off roll, landing lights on", 0, pose.GroundSpeedKts)
	c.takeoffPhase, c.flapsUpNoted = TakeoffRoll, false
	c.setInjectedLights(lightsTakeoff, "lights take-off (landing)")
	// Take-off thrust: heard spooling up (left alone, the engines idle).
	c.note("take-off thrust", c.inj.SetThrottle(c.objectID, c.aircraft().EngineCount(), c.takeoffThrottlePct()))
	c.setState(TaxiDeparting, nil)
}

// onTakeoffFrame flies the take-off one frame: gear up with a positive
// climb, then hands the aircraft to MSFS AI for the climb-out.
func (c *TaxiController) onTakeoffFrame() {
	now := c.now()
	dt := c.frameStep(now)
	pose := c.takeoff.Step(dt)
	ap := pose.ApproachPose()
	ap.RunwayFt = c.runway.Altitude / 0.3048 // the climb over any terrain
	ap.MainGearBehindM = c.profile().RefAheadMeters
	if err := c.inj.PlaceAir(c.objectID, ap); err != nil && !errors.Is(err, ErrGroundUnknown) {
		c.emit(err, true)
	}
	if c.takeoff.Rejected() {
		c.last.Position, c.last.Heading, c.last.GroundSpeed, c.last.OnGround = pose.Position, pose.Heading, pose.GroundSpeedKts, true
		if c.takeoff.Stopped() {
			if err := c.vacateAfterReject(pose); err != nil {
				c.fail(err)
			}
			return
		}
		c.emit(nil, false)
		return
	}
	c.last.Position, c.last.Heading, c.last.GroundSpeed = pose.Position, pose.Heading, pose.GroundSpeedKts
	c.last.OnGround, c.last.HeightFt = pose.Phase != TakeoffAirborne, pose.HeightFt
	if pose.Phase != c.takeoffPhase {
		c.takeoffPhase = pose.Phase
		switch pose.Phase {
		case TakeoffRotate:
			c.seq.add(now, "rotate", pose.HeightFt, pose.GroundSpeedKts)
		case TakeoffAirborne:
			c.seq.add(now, "lift-off", pose.HeightFt, pose.GroundSpeedKts)
			// Told at once, not with the next progress event a second on: till
			// then the view had it on the runway, climbing (#1243).
			c.emit(nil, true)
		}
	}
	// Past the acceleration altitude the flaps follow the speed schedule:
	// all out at the climb speed, up at the clean speed.
	if fl, tp, tf := c.aircraft().Flaps, c.takeoffProfile(), c.takeoffFlapsPct(); pose.HeightFt > fl.RetractFt && c.flaps.target > 0 {
		to := tf * tp.FlapsShare(pose.GroundSpeedKts)
		if to < c.flaps.target {
			if c.flaps.target == tf {
				c.seq.add(now, "acceleration: flaps retracting", pose.HeightFt, pose.GroundSpeedKts)
			}
			c.flaps.target, c.flaps.rate = to, tf/(FlapsRetractClimbSeconds*f(c.timing.flaps))
		}
	}
	if !c.flapsUpNoted && c.takeoffPhase == TakeoffAirborne && c.flaps.target == 0 && c.flaps.pct == 0 {
		c.flapsUpNoted = true
		c.seq.add(now, "flaps up", pose.HeightFt, pose.GroundSpeedKts)
	}
	// Placed in the air the first time, the simulator sets the aircraft up
	// clean: live, the gear was up at the first airborne frame, 7–12 ft above
	// the runway, whatever the gear-up height (CSA1802, EZY1957, TVS1175,
	// 2026-10-03). Until the crew raises it, the gear is put down again:
	// every frame just after lift-off, then every GearHoldEvery, the gear
	// itself as well as the handle (HoldGearDown), so it is not seen to move.
	// On the roll too: placed without the on-ground flag (Unpinned), the
	// simulator takes it for airborne just the same.
	if !c.gearUp && (pose.Phase != TakeoffAirborne || pose.AirborneSeconds < GearHoldFirstSeconds || now.Sub(c.gearDownSent) >= GearHoldEvery) {
		c.gearDownSent = now
		_ = c.inj.HoldGearDown(c.objectID) // not noted: every frame for a while
	}
	if c.gearUpAt == 0 {
		c.gearUpAt = GearUpFt + c.rng.Float64()*(GearUpMaxFt-GearUpFt)
	}
	if !c.gearUp && pose.HeightFt > c.gearUpAt && pose.AirborneSeconds >= GearUpDelaySeconds*f(c.timing.gearUp) && pose.VerticalFpm >= GearUpFpm { // positive climb
		c.gearUp = true
		c.takeoff.GearUp() // the pitch settles from the climb pitch
		c.note("gear up", c.inj.SetGear(c.objectID, false))
		c.setInjectedLights(lightsClimb, "lights taxi off (gear up)")
		c.seq.add(now, "gear up, taxi light off", pose.HeightFt, pose.GroundSpeedKts)
	}
	// To MSFS AI clean: above the hand-over height with the flaps up (or
	// well above it, whatever the speed).
	// A VFR departure goes at VFRHandoverFt whatever its flaps: a light
	// single climbs below its clean speed, and waited for the margin (live,
	// OKVFD handed over at 2900 ft after 4.5 minutes).
	if pose.HeightFt >= c.handoverFt() && (c.req.VFR || c.flaps.pct == 0 || pose.HeightFt >= c.handoverFt()+HandoverCleanMarginFt) {
		c.seq.add(now, "hand-over to MSFS AI", pose.HeightFt, pose.GroundSpeedKts)
		c.handOverClimb(pose)
		return
	}
	c.emit(nil, false)
}

// handOverClimb releases the aircraft to MSFS AI with climb waypoints.
func (c *TaxiController) handOverClimb(pose TakeoffPose) {
	if !c.gearUp { // handed over below the crew's gear-up height: up now
		c.gearUp = true
		c.note("gear up", c.inj.SetGear(c.objectID, false))
	}
	c.note("flaps up", c.inj.SetFlaps(c.objectID, 0)) // clean for MSFS AI
	wps := TakeoffClimb(pose.Position.Lat, pose.Position.Lon, pose.Heading)
	if c.req.VFR && len(c.req.Departure) > 0 {
		wps = VFRDepartureWaypoints(pose.Position, pose.Heading, c.req.Departure, MaxBankDeg(*c.aircraft()))
	} else if len(c.req.Departure) > 0 {
		alt := convert.MetersToFeet(c.req.Graph.Layout.Altitude) + pose.HeightFt
		wps = DepartureWaypoints(pose.Position, pose.Heading, alt, c.req.Departure)
		// Its corners are the aircraft's turns (roundCorners).
		here := types.SIMCONNECT_DATA_WAYPOINT{Latitude: pose.Position.Lat, Longitude: pose.Position.Lon, KtsSpeed: ProcedureSpeedKts}
		wps = roundCorners(append([]types.SIMCONNECT_DATA_WAYPOINT{here}, wps...), MaxBankDeg(*c.aircraft()))[1:]
	}
	if c.turnAfter != nil && !c.req.VFR { // "after departure turn right heading 135"
		wps = c.turnedClimb(pose, wps)
	}
	if c.climbToFt > 0 { // cleared higher already (ClimbTo)
		field := convert.MetersToFeet(c.req.Graph.Layout.Altitude)
		for i := range wps {
			ft := c.climbToFt
			if wps[i].Flags&uint32(types.SIMCONNECT_WAYPOINT_ALTITUDE_IS_AGL) != 0 {
				ft -= field
			}
			wps[i].Altitude = math.Max(wps[i].Altitude, ft)
		}
	} else if c.climbCapFt > 0 { // "after departure climb to …" (LimitClimb)
		field := convert.MetersToFeet(c.req.Graph.Layout.Altitude)
		for i := range wps {
			ft := c.climbCapFt
			if wps[i].Flags&uint32(types.SIMCONNECT_WAYPOINT_ALTITUDE_IS_AGL) != 0 {
				ft -= field
			}
			wps[i].Altitude = math.Min(wps[i].Altitude, ft)
		}
	}
	// Its waypoints first, released after: unfrozen with no plan yet, the
	// aircraft stood a frame and then jumped three frames on (live, 5.5 m at
	// 208 kt on every hand-over, CSA339 2026-10-17).
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+defOffWaypoints, wps); err != nil {
		c.emit(err, true)
	}
	c.note("release", c.inj.Release(c.objectID))
	c.climb = wps
	c.stopMonitor()
	c.setState(TaxiComplete, nil)
}

// ClearPushback clears an injected departure to push back.
// enginesReady reports that the engines are started and running.
func (c *TaxiController) enginesReady(now time.Time) bool {
	return c.enginesOn && !now.Before(c.enginesReadyAt)
}

// ClearStartUp approves the start-up (with HoldForClearances): once the
// pushback tug has disconnected, the engines start, EngineStartTime each,
// before the taxi. Given with the pushback, it is used once the tug has
// gone. A taxi clearance given without it covers the start-up too.
func (c *TaxiController) ClearStartUp() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.startUpCleared = true
	if c.facesOut() {
		c.pushCleared = true // no pushback: off the stand under its own power
	}
}

// Cleared reports whether a clearance has already been given, named as the
// control API names it. A controller does not say a thing twice, so a host
// builds its offered clearances from this rather than from the taxi state
// alone — the state is the same whether the clearance was given or not, and
// answering from the state offered "pushback" to an aircraft already cleared
// for push-and-start, and "start up" to one already cleared to start.
//
// A CLEARANCE THAT SAYS SOMETHING NEW IS NEVER WITHHELD. A progressive limit
// and a runway crossing move the limit each time, and hold position is always
// sayable, so they are not "already given". Aborting a take-off clears the
// line-up and take-off flags, so those come back on offer by themselves.
//
// TAXI ANSWERS TRUE ONLY WHILE AN UNLIMITED CLEARANCE IS IN FORCE. "Taxi to
// holding point runway 24" said to an aircraft already taxiing there says
// nothing — and it was being said, the identical clearance read back three
// times over (#1269). With a limit in force (ClearUpTo, hold position) it says
// a great deal: the limit is lifted, carry on. So the flag alone is not the
// answer; the flag with no limit left is.
func (c *TaxiController) Cleared(action string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch action {
	case "pushback", "pushstart":
		return c.pushCleared
	case "startup":
		return c.startUpCleared
	case "taxi":
		return c.taxiCleared && !c.hasLimit && !c.hasPendingLimit
	case "lineup", "lineupbehind":
		return c.lineUpCleared
	case "takeoff":
		return c.takeoffCleared
	}
	return false
}

// FacesOut reports a stand the aircraft taxis straight out of, without a
// pushback: its crew asks for start-up, then taxi.
func (c *TaxiController) FacesOut() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.facesOut()
}

func (c *TaxiController) ClearPushback() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pushCleared = true
}

// ClearPushbackFacing clears the pushback to end facing a compass
// direction ("north", "east", "south", "west", or "n", "e", "s", "w"):
// the push is planned again among those ending within 45° of it, if any
// does. Once the push has begun it is ErrTooLate.
func (c *TaxiController) ClearPushbackFacing(dir string) error {
	deg, ok := CompassHeading(dir)
	if !ok {
		return fmt.Errorf("facing %q: north, east, south or west", dir)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state > TaxiAwaitingPushback {
		return ErrTooLate
	}
	prevFacing, prevHave := c.pushFacing, c.havePushFacing
	c.pushFacing, c.havePushFacing = deg, true
	if c.pushPose != nil || c.pushPlanned != nil {
		hadPose := c.pushPose != nil
		c.route = c.origRoute
		c.planPushback()
		if hadPose && c.pushPose == nil {
			// No push ends facing that way: the plan it had stands, the push
			// not cleared, and the caller told so, not yes with no facing
			// (review of 216c3d3).
			c.pushFacing, c.havePushFacing = prevFacing, prevHave
			c.route = c.origRoute
			c.planPushback()
			c.track = newRouteTracker(c.route)
			c.note("pushback facing "+CompassName(deg)+": no push ends so, the planned one stands", nil)
			return fmt.Errorf("facing %s: %w", CompassName(deg), ErrNoPushFacing)
		}
		c.track = newRouteTracker(c.route)
		c.note("pushback facing "+CompassName(deg), nil)
	}
	c.pushCleared = true
	c.emit(nil, true)
	return nil
}

// PushFacing is the compass direction the planned push ends facing
// ("east"); "" without a planned push to a pose.
func (c *TaxiController) PushFacing() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pushPose == nil {
		return ""
	}
	h := c.pushPose.heading
	if len(c.towPts) > 1 {
		n := len(c.towPts)
		h = localBearing(c.towPts[n-2], c.towPts[n-1])
	}
	return CompassName(h)
}

// PushFacingSaid is PushFacing as told to the crew: the nearest of eight
// points ("south-east"), so a push ending at 143° is not told "facing
// south" (live, UAE375 at LKPR C22).
func (c *TaxiController) PushFacingSaid() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pushPose == nil {
		return ""
	}
	h := c.pushPose.heading
	if len(c.towPts) > 1 {
		n := len(c.towPts)
		h = localBearing(c.towPts[n-2], c.towPts[n-1])
	}
	return CompassName8(h)
}

// CompassName8 is the nearest of the eight compass points to heading:
// "north", "north-east", "east" … "north-west".
func CompassName8(heading float64) string {
	i := int(math.Mod(math.Mod(heading, 360)+360+22.5, 360) / 45)
	return [...]string{"north", "north-east", "east", "south-east", "south", "south-west", "west", "north-west"}[i%8]
}

// CompassHeading is the heading of a compass direction: "north" or "n" 0,
// "east" or "e" 90, "south" or "s" 180, "west" or "w" 270.
func CompassHeading(dir string) (float64, bool) {
	switch strings.ToLower(strings.TrimSpace(dir)) {
	case "north", "n":
		return 0, true
	case "east", "e":
		return 90, true
	case "south", "s":
		return 180, true
	case "west", "w":
		return 270, true
	}
	return 0, false
}

// CompassName is the nearest of north, east, south and west to heading.
func CompassName(heading float64) string {
	i := int(math.Mod(math.Mod(heading, 360)+360+45, 360) / 90)
	return [...]string{"north", "east", "south", "west"}[i%4]
}

// HoldPushback keeps an injected departure on its stand (on) — a ground
// stop, e.g. by a traffic manager's situation check — until released
// (off). It stops a pushback not yet begun (beacon not on), even a
// cleared one; once the beacon is on the push goes ahead.
func (c *TaxiController) HoldPushback(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if on && c.pushCleared {
		// Its push approved already: a clearance given stands, it is not
		// held on the stand again without a word (live, WZZ1251 approved,
		// held again 3 s later by the queue and waiting 10 minutes).
		return
	}
	c.pushStopped = on
}

// ClearToTaxi clears an injected departure to taxi to the runway, without a
// limit (removing one given with ClearUpTo).
func (c *TaxiController) ClearToTaxi() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.taxiCleared, c.hasPendingLimit = true, false
	if c.facesOut() {
		c.pushCleared = true
	}
	if c.state == TaxiTaxiing || c.state == TaxiHoldingShort {
		c.clearLimit()
	}
}

// LineUpLeft is how long an injected departure still takes to line up: at
// the holding point of its departure runway its whole way on (the entry
// and the alignment; backtracking, the backtrack too, backtrackLeft), at
// LineUpSpeedKts and lineUpStartIn to move off; lining up, what is left of
// its line-up path as its mover flies it (GroundMover.TimeTo: its speed
// now, the path's speeds and turns); 0 when neither or not known (the
// tower then takes RunwayControllerOptions.LineUpTime). The entries
// differ a lot (offline LKPR: 66–83 s from the clearance to the roll at
// the threshold, the tower counting 30 s). Lining up, what was left at
// LineUpSpeedKts came short by a third in the turn at the end of a
// backtrack (LOWI 26: 38 s told, 45 s flown) and the tower cleared a
// take-off it could not roll before the arrival (VECTOR.PRO #134 a).
func (c *TaxiController) LineUpLeft() time.Duration {
	c.mu.Lock()
	if c.state == TaxiLiningUp && c.mover != nil && c.alignDist > 0 {
		// Lined up where the state machine says so (TaxiLiningUp); flown
		// on a copy, outside the lock (a few ms).
		mv, at := *c.mover, c.alignDist-0.5
		c.mu.Unlock()
		return mv.TimeTo(at, lineUpForecastMax)
	}
	defer c.mu.Unlock()
	var m float64
	switch {
	case c.state == TaxiHoldingShort && c.last.HoldingShortOf == c.runway.Name() && c.mover != nil && c.route != nil && len(c.route.Nodes) > 0 && !c.Backtracks():
		pose := c.mover.Pose()
		pts := append([]airport.LatLon{NoseGear(pose.Position, pose.Heading, c.profile())}, c.entryPath()...)
		along := math.Max(0, alongHeading(c.end.Threshold, c.end.Heading, pts[len(pts)-1]))
		along = math.Max(along, c.end.TakeoffStartM) // where the take-off starts (#1660)
		pts = append(pts, offsetHeading(c.end.Threshold, c.end.Heading, along+LineUpAlignMeters))
		m = pathLen(pts) + lineUpStartIn.Seconds()*LineUpSpeedKts*knot
	case c.state == TaxiHoldingShort && c.last.HoldingShortOf == c.runway.Name() && c.mover != nil && c.route != nil && len(c.route.Nodes) > 0:
		pose := c.mover.Pose()
		return c.backtrackLeft(NoseGear(pose.Position, pose.Heading, c.profile()))
	default:
		return 0
	}
	return time.Duration(m / (LineUpSpeedKts * knot) * float64(time.Second))
}

// entryTraffic is the aircraft standing or taxiing in the departure's way
// from its holding point onto the runway and aligned (entryPath), as the
// ground picture has it, 0 none: it does not start its line-up into it.
// Not one stopped behind it (that one waits for it to go). c.mu held.
func (c *TaxiController) entryTraffic(now time.Time) uint32 {
	if c.picture == nil || c.mover == nil || c.route == nil || len(c.route.Nodes) == 0 {
		return 0
	}
	pose, prof := c.mover.Pose(), c.profile()
	pts := append([]airport.LatLon{NoseGear(pose.Position, pose.Heading, prof)}, c.entryPath()...)
	along := math.Max(0, alongHeading(c.end.Threshold, c.end.Heading, pts[len(pts)-1]))
	along = math.Max(along, c.end.TakeoffStartM)
	pts = append(pts, offsetHeading(c.end.Threshold, c.end.Heading, along+LineUpAlignMeters))
	path, err := NewGroundPath(pts, prof)
	if err != nil {
		return 0
	}
	body, who := c.picture.blocking(c.objectID, path, 0, path.Length(), c.halfSpan(), now)
	if math.IsInf(body, 1) || c.picture.Behind(who.id) == c.objectID {
		return 0
	}
	return who.id
}

// LineUpAtHold is how long the departure's line-up takes from the holding
// point its route ends at (the entry and the alignment; backtracking, the
// backtrack too), as LineUpLeft counts it there; 0 no route yet.
func (c *TaxiController) LineUpAtHold() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.route == nil || len(c.route.Points) == 0 || len(c.route.Nodes) == 0 {
		return 0
	}
	if c.forecastKept(fcHasAtHold) {
		return c.fcAtHold
	}
	at := c.route.Points[len(c.route.Points)-1]
	var d time.Duration
	if c.Backtracks() {
		d = c.backtrackLeft(at)
	} else {
		pts := append([]airport.LatLon{at}, c.entryPath()...)
		along := math.Max(0, alongHeading(c.end.Threshold, c.end.Heading, pts[len(pts)-1]))
		along = math.Max(along, c.end.TakeoffStartM)
		pts = append(pts, offsetHeading(c.end.Threshold, c.end.Heading, along+LineUpAlignMeters))
		m := pathLen(pts) + lineUpStartIn.Seconds()*LineUpSpeedKts*knot
		d = time.Duration(m / (LineUpSpeedKts * knot) * float64(time.Second))
	}
	c.fcAtHold, c.fcHas = d, c.fcHas|fcHasAtHold
	return d
}

// forecastKey is what LineUpAtHold and RollToEnd before the roll are
// forecast from: the route, the runway end and entry, and the line-up
// once laid out (lining up or lined up, from its alignment), and the
// take-off configuration chosen for the runway.
type forecastKey struct {
	route      *airport.Route
	config     *TakeoffConfig
	end, entry string
	align      float64
	lining     bool
}

const (
	fcHasAtHold uint8 = 1 << iota
	fcHasRoll
)

// forecastKept reports whether the forecast what (fcHasAtHold,
// fcHasRoll) is kept for the plan as it is now; a new plan drops both.
// c.mu held.
func (c *TaxiController) forecastKept(what uint8) bool {
	k := forecastKey{route: c.route, config: c.toConfig, end: c.end.Name, entry: c.req.Entry,
		lining: (c.state == TaxiLiningUp || c.state == TaxiLinedUp) && c.mover != nil && c.alignDist > 0}
	if k.lining {
		k.align = c.alignDist
	}
	if k != c.fcKey {
		c.fcKey, c.fcHas = k, 0
	}
	return c.fcHas&what != 0
}

// lineUpStartIn: a departure told to line up moves off this long after.
const lineUpStartIn = 8 * time.Second

// RollToEnd is how long the departure's take-off roll and climb-out take
// until it is past the end of the runway in use (ICAO runway separation,
// RunwayController.TakeoffArrival), as its take-off mover flies them:
// rolling, from where it is (a copy of its mover); before that (on its
// stand, taxiing, holding short, lining up, lined up), from its line-up
// point from a standstill; 0 not known or past it.
func (c *TaxiController) RollToEnd() time.Duration {
	c.mu.Lock()
	if c.runwayLength <= 0 {
		c.mu.Unlock()
		return 0
	}
	thr, hdg, length := c.end.Threshold, c.end.Heading, c.runwayLength
	var m TakeoffMover
	switch {
	case c.state == TaxiDeparting && c.takeoff != nil:
		m = *c.takeoff
	case c.state == TaxiAwaitingPushback || c.state == TaxiAwaitingTaxi || c.state == TaxiTaxiing || c.state == TaxiHoldingShort || c.state == TaxiLiningUp || c.state == TaxiLinedUp:
		if c.forecastKept(fcHasRoll) {
			d := c.fcRoll
			c.mu.Unlock()
			return d
		}
		at, ok := c.lineUpPoint()
		if !ok {
			c.mu.Unlock()
			return 0
		}
		m = *NewTakeoffMover(at, hdg, 0, c.takeoffProfile())
	default:
		c.mu.Unlock()
		return 0
	}
	rolling := c.state == TaxiDeparting
	key := c.fcKey
	c.mu.Unlock()
	left := length - math.Max(0, alongHeading(thr, hdg, m.start))
	const dt = 0.1
	var t time.Duration
	for m.x < left && t < rollToEndMax {
		m.Step(dt)
		t += time.Duration(dt * float64(time.Second))
	}
	if m.x < left {
		t = rollToEndMax
	}
	if !rolling {
		c.mu.Lock()
		if c.fcKey == key { // the plan it was forecast on still
			c.fcRoll, c.fcHas = t, c.fcHas|fcHasRoll
		}
		c.mu.Unlock()
	}
	return t
}

// rollToEndMax: RollToEnd forecasts no further ahead.
const rollToEndMax = 5 * time.Minute

// lineUpPoint is where the departure's take-off roll will start: lining up
// or lined up, the end of its alignment; before, abeam its way on (its
// entry) aligned, as startLineUp lays it out, or for one that backtracks
// at its threshold's take-off start aligned. c.mu held.
func (c *TaxiController) lineUpPoint() (airport.LatLon, bool) {
	thr, hdg := c.end.Threshold, c.end.Heading
	if (c.state == TaxiLiningUp || c.state == TaxiLinedUp) && c.mover != nil && c.alignDist > 0 {
		return c.mover.Path().PointAt(c.alignDist), true
	}
	if c.route == nil || len(c.route.Nodes) == 0 {
		return airport.LatLon{}, false
	}
	along := math.Max(0, c.end.TakeoffStartM)
	if !c.Backtracks() {
		if entry := c.entryPath(); len(entry) > 0 {
			along = math.Max(along, alongHeading(thr, hdg, entry[len(entry)-1]))
		}
	}
	return offsetHeading(thr, hdg, along+LineUpAlignMeters), true
}

// lineUpForecastMax: LineUpLeft forecasts a line-up no further ahead (a
// mover stopped short of its line-up point by itself never gets there).
const lineUpForecastMax = 10 * time.Minute

// ClearToLineUp clears an injected departure holding short of the
// departure runway to line up and wait.
func (c *TaxiController) ClearToLineUp() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lineUpCleared = true
	if c.lineUpAt.IsZero() {
		c.lineUpAt = c.now()
	}
}

// LineUpClearedAt is when the departure was cleared to line up (or for
// take-off before that); zero not cleared. Of two cleared at one runway,
// the first cleared goes first (VECTOR.PRO #118).
func (c *TaxiController) LineUpClearedAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lineUpCleared && !c.takeoffCleared {
		return time.Time{}
	}
	return c.lineUpAt
}

// HoldLineUp keeps the crew of a departure cleared to line up (or for
// take-off) short of the runway while who is on it or entering it ("" to
// go): it stops at its holding point and lines up once told "". The
// clearance stands. Before, a line-up given while the runway was free was
// flown whoever had entered it since (VECTOR.PRO #118: two departures
// lined up side by side, each held for the other).
func (c *TaxiController) HoldLineUp(who string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lineUpHeld = who
}

// LineUpHeld is who HoldLineUp keeps the departure short of the runway
// for; "" none.
func (c *TaxiController) LineUpHeld() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lineUpHeld
}

// lineUpAheadMeters: how far from the holding point a taxiing departure may
// be told to line up (#1331): under a minute away at taxi speed, when the
// sequence at the runway is known. Further out it is not.
const lineUpAheadMeters = 800.0

// RunwayNext says the aircraft is taxiing and the departure runway is the next
// thing it meets, close: no limit and no crossing on the way, lineUpAheadMeters
// or less to go.
func (c *TaxiController) RunwayNext() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mover == nil || c.state != TaxiTaxiing || c.hasLimit || c.hasPendingLimit || c.nextCross < len(c.crossZones) {
		return false
	}
	return c.mover.Path().Length()-c.mover.Pose().Distance <= lineUpAheadMeters
}

// ClearToCross clears an injected departure to cross the runway it holds
// short of (or, given earlier, the next crossing ahead).
func (c *TaxiController) ClearToCross() {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.state == TaxiHoldingShort && c.holdingCrossing:
		c.crossingCleared()
		c.holdingCrossing = false
		c.last.HoldingShortOf = ""
		c.setState(TaxiTaxiing, nil)
	case c.mover != nil && c.state == TaxiTaxiing && c.nextCross < len(c.crossZones):
		c.crossingCleared()
	default:
		c.crossClears++
	}
}

// entryPath is the taxiway from the departure hold-short onto the runway
// centreline: to the entry's first node off the runway and along the
// entry's path to its runway node. Nil when no entry of the runway end
// starts at the hold-short. It leaves onward from where the aircraft holds
// (lineUpOnward): routed on from the node it came by, no leg turning
// lineUpMaxTurnDeg or more; an entry that does is passed over (#1731:
// TNCM 10, C's entry held at D's holding point, routed back up D and
// round, a 140° pivot on the spot).
func (c *TaxiController) entryPath() []airport.LatLon {
	g := c.req.Graph
	n := len(c.route.Nodes)
	hold, from := c.route.Nodes[n-1], airport.NodeID(-1)
	if n > 1 {
		from = c.route.Nodes[n-2]
	}
	entries, err := g.RunwayEntries(c.end.Name)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if !e.HeldAt(hold) {
			continue
		}
		var pts []airport.LatLon
		if e.Node != hold {
			opts := c.req.Options
			opts.Via, opts.Taxiways = nil, nil // the custom route ends at the hold-short
			r, err := g.RouteFrom(hold, from, e.Node, opts)
			if err != nil {
				continue
			}
			pts = append(pts, r.Points[1:]...)
		}
		for _, id := range e.Path[1:] {
			pts = append(pts, g.Nodes[id].Position)
		}
		if !c.lineUpOnward(pts) {
			continue
		}
		return pts
	}
	// No listed entry starts here (a turn past MaxEntryAngle, e.g. a
	// taxiway meeting the runway end square or slightly back): the taxi
	// path itself from the hold-short onto the runway.
	return c.entryPathByGraph(hold, from)
}

// lineUpMaxTurnDeg: a line-up's legs turn less than this, the first from
// the aircraft's heading and each from the one before: the steer the
// ground pose follows (GroundMover.place: the reference point's speed from
// the cosine of the nose wheel's steer, none beyond 90°).
const lineUpMaxTurnDeg = 90.0

// lineUpOnward reports whether pts, from the aircraft's nose wheel where it
// holds, turn less than lineUpMaxTurnDeg from its heading and at each
// point after (legs a metre or more long): no turning back, on the spot or
// further on (#1731: TNCM, C's entry reached from D along the runway and
// back down C, 180°). True with no pose to go by.
func (c *TaxiController) lineUpOnward(pts []airport.LatLon) bool {
	if c.mover == nil {
		return true
	}
	pose := c.mover.Pose()
	at, hdg := NoseGear(pose.Position, pose.Heading, c.profile()), pose.Heading
	for _, p := range pts {
		if localDist(at, p) < 1 {
			continue
		}
		b := localBearing(at, p)
		if math.Abs(headingDiff(hdg, b)) >= lineUpMaxTurnDeg {
			return false
		}
		at, hdg = p, b
	}
	return true
}

// entryPathByGraph is the taxi path from the hold-short node to the first
// node on the departure runway's centreline (breadth first along the taxi
// graph, at most EntrySearchMeters), so the line-up follows the painted
// lead-in; nil when none is found. It does not go back into from (the node
// before the hold-short, -1 none), and leaves onward (lineUpOnward).
func (c *TaxiController) entryPathByGraph(hold, from airport.NodeID) []airport.LatLon {
	g := c.req.Graph
	a, b := c.runway.Primary.Threshold, c.runway.Secondary.Threshold
	onRunway := func(p airport.LatLon) bool {
		along := calc.AlongTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon)
		cross := math.Abs(calc.CrossTrackMeters(a.Lat, a.Lon, b.Lat, b.Lon, p.Lat, p.Lon))
		return along > -30 && along < c.runway.Length+30 && cross < 6 // on the centreline
	}
	type step struct {
		node airport.NodeID
		dist float64
	}
	prev := map[airport.NodeID]airport.NodeID{hold: -1}
	queue := []step{{hold, 0}}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.node != hold && onRunway(g.Nodes[cur.node].Position) {
			var rev []airport.LatLon
			for n := cur.node; n != hold; n = prev[n] {
				rev = append(rev, g.Nodes[n].Position)
			}
			slices.Reverse(rev)
			if c.lineUpOnward(rev) {
				return rev
			}
			continue
		}
		for _, e := range g.Adj[cur.node] {
			if _, seen := prev[e.To]; seen || cur.dist+e.Length > EntrySearchMeters || cur.node == hold && e.To == from {
				continue
			}
			prev[e.To] = cur.node
			queue = append(queue, step{e.To, cur.dist + e.Length})
		}
	}
	return nil
}

// EntrySearchMeters bounds the search for a runway entry from a hold-short.
const EntrySearchMeters = 400.0

// ClearUpTo clears an injected departure to taxi up to a node of its route
// and hold there (progressive taxi, #322): before the taxi starts it is the
// taxi clearance with a limit, while taxiing it moves the limit. ClearToTaxi
// removes the limit.
func (c *TaxiController) ClearUpTo(node airport.NodeID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inj == nil {
		return ErrNotInjected
	}
	if !slices.Contains(c.route.Nodes[1:], node) {
		return ErrNotOnRoute
	}
	// The limit it is already holding to: "taxi up to C4" to an aircraft
	// whose limit IS C4 is the same clearance again, and a controller does
	// not say a thing twice (#1269). A DIFFERENT node is a new limit, nearer
	// or further on, and always goes through.
	if c.hasPendingLimit && c.pendingLimit == node || c.hasLimit && c.limitNode == node {
		return ErrAlreadyCleared
	}
	switch c.state {
	case TaxiAwaitingPushback, TaxiPushback, TaxiAwaitingTaxi:
		c.pendingLimit, c.hasPendingLimit, c.taxiCleared = node, true, true
		return nil
	case TaxiTaxiing, TaxiHoldingShort:
		if c.mover == nil {
			return ErrNotOnRoute
		}
		return c.setLimit(node)
	}
	return ErrNotOnRoute
}

// pushTurnPoints is the push-and-turn of a stand whose only taxiway at the
// junction is the way out (planPushback), nil otherwise.
func (c *TaxiController) pushTurnPoints(gear airport.LatLon) []airport.LatLon {
	if !c.pushTurn {
		return nil
	}
	stand := c.req.Graph.Layout.Parking[c.req.Parking]
	return pushTurnPlan(c.req.Graph, c.req.Parking, gear, stand.Heading+180, c.route.Points[1:], c.profile())
}

// ClimbRoute is what a departure handed to MSFS AI still flies — its SID
// and the climb out — from pos (where it is now: the controller no longer
// follows it), for a map; nil before the hand-over.
func (c *TaxiController) ClimbRoute(pos airport.LatLon) []airport.LatLon {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.climb) == 0 {
		return nil
	}
	var out []airport.LatLon
	for _, w := range c.climb[nextWaypoint(pos, c.climb):] {
		out = append(out, airport.LatLon{Lat: w.Latitude, Lon: w.Longitude})
	}
	return out
}

// ClimbPlan is the rest of a departure handed to MSFS AI as a route with
// its altitudes (feet MSL) and speeds, from pos: for a conflict resolution
// (ResolvedRoute, then Reroute; #639) and its prediction (#657). nil
// before the hand-over.
func (c *TaxiController) ClimbPlan(pos airport.LatLon) []RoutePoint {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.climb) == 0 || c.state != TaxiComplete {
		return nil
	}
	next := nextWaypoint(pos, c.climb)
	// On a heading its next point is the end of the vector, wherever the
	// nearest waypoint is: a level given mid-turn must not undo the turn.
	if c.vectorTo != nil {
		if calc.HaversineNM(pos.Lat, pos.Lon, c.vectorTo.Lat, c.vectorTo.Lon) < vectorEndNM || len(c.climb) < 2 {
			c.vectorTo = nil
		} else {
			best := math.Inf(1)
			for i, w := range c.climb {
				if d := calc.HaversineNM(w.Latitude, w.Longitude, c.vectorTo.Lat, c.vectorTo.Lon); d < best {
					next, best = i, d
				}
			}
		}
	}
	var out []RoutePoint
	for _, w := range c.climb[next:] {
		alt := w.Altitude
		if w.Flags&uint32(types.SIMCONNECT_WAYPOINT_ALTITUDE_IS_AGL) != 0 && c.req.Graph != nil {
			// TakeoffClimb: above the ground under the waypoint, taken as
			// above the field (#657): near enough for a prediction.
			alt += convert.MetersToFeet(c.req.Graph.Layout.Altitude)
		}
		out = append(out, RoutePoint{Position: airport.LatLon{Lat: w.Latitude, Lon: w.Longitude}, AltFt: alt, Kts: w.KtsSpeed})
	}
	return out
}

// DirectTo sends a departure handed to MSFS AI from pos straight to fix, a
// point of its climb route ahead, and on along the route from there (its
// crew asked, #621). The fix keeps the altitude and speed planned for the
// climb waypoint nearest it.
func (c *TaxiController) DirectTo(pos airport.LatLon, altFt, kts float64, fix airport.LatLon) error {
	plan := c.ClimbPlan(pos)
	at, best := -1, math.Inf(1)
	for i, p := range plan {
		if d := calc.HaversineNM(fix.Lat, fix.Lon, p.Position.Lat, p.Position.Lon); d < best {
			at, best = i, d
		}
	}
	if at < 0 || best > 2 {
		return errors.New("traffic: direct: the fix is not on the climb route")
	}
	c.mu.Lock()
	c.vectorTo = nil // off the heading: straight to the fix
	c.mu.Unlock()
	route := []RoutePoint{{Position: pos, AltFt: altFt, Kts: kts}, {Position: fix, AltFt: plan[at].AltFt, Kts: plan[at].Kts}}
	return c.Reroute(append(route, plan[at+1:]...))
}

// AssignSpeed has a departure handed to MSFS AI, at pos at altFt, fly kts for the
// rest of its climb route (#1414); 0 resumes the speeds it was planned at.
func (c *TaxiController) AssignSpeed(pos airport.LatLon, altFt, kts float64) error {
	plan := c.ClimbPlan(pos)
	if len(plan) == 0 {
		return errors.New("traffic: speed: not handed over to MSFS AI")
	}
	c.mu.Lock()
	if kts > 0 && c.plannedKts == nil {
		c.plannedKts = slices.Clone(plan) // what 0 goes back to
	}
	normal := c.plannedKts
	c.mu.Unlock()
	if kts == 0 && normal == nil {
		return nil // not slowed: nothing to resume
	}
	for i := range plan {
		plan[i].Kts = kts
		if kts == 0 {
			plan[i].Kts = nearestKts(normal, plan[i].Position)
		}
	}
	first := plan[0].Kts
	if err := c.Reroute(append([]RoutePoint{{Position: pos, AltFt: altFt, Kts: first}}, plan...)); err != nil {
		return err
	}
	if kts == 0 {
		c.mu.Lock()
		c.plannedKts = nil
		c.mu.Unlock()
	}
	return nil
}

// nearestKts is the speed of the point of plan nearest p.
func nearestKts(plan []RoutePoint, p airport.LatLon) float64 {
	kts, best := 0.0, math.Inf(1)
	for _, q := range plan {
		if d := calc.HaversineNM(p.Lat, p.Lon, q.Position.Lat, q.Position.Lon); d < best {
			kts, best = q.Kts, d
		}
	}
	return kts
}

// vectorEndNM: this near the end of its vector a departure is back on its route.
const vectorEndNM = 5.0

// FlyHeading has a departure handed to MSFS AI, at pos at altFt and kts, fly a
// true heading off its climb route (#1414). Told nothing else it rejoins the
// route after headingLegNM, past the point nearest where it then is.
func (c *TaxiController) FlyHeading(pos airport.LatLon, altFt, kts, heading, trueDeg float64) (Vector, error) {
	return c.FlyHeadingTurn(pos, altFt, kts, heading, trueDeg, "")
}

// FlyHeadingTurn is FlyHeading turning the way it is told: turn TurnLeft or
// TurnRight ("turn right heading 090"), the long way round if that is the
// way (its points laid on a standard turn, turnArc); "" the shorter turn.
// ErrTurn for any other turn.
func (c *TaxiController) FlyHeadingTurn(pos airport.LatLon, altFt, kts, heading, trueDeg float64, turn string) (Vector, error) {
	turn, err := ParseTurn(turn)
	if err != nil {
		return Vector{}, err
	}
	plan := c.ClimbPlan(pos)
	if len(plan) == 0 {
		return Vector{}, errors.New("traffic: heading: not handed over to MSFS AI")
	}
	arc := turnArc(pos, heading, trueDeg, turn, turnArcRadiusM(kts, TurnBankDeg))
	from := pos
	if len(arc) > 0 {
		from = arc[len(arc)-1]
	}
	lat, lon := calc.DisplaceByHeading(from.Lat, from.Lon, trueDeg, headingLegNM*1852)
	p := airport.LatLon{Lat: lat, Lon: lon}
	at, best := 0, math.Inf(1)
	for i, q := range plan {
		if d := calc.HaversineNM(p.Lat, p.Lon, q.Position.Lat, q.Position.Lon); d < best {
			at, best = i, d
		}
	}
	route := []RoutePoint{{Position: pos, AltFt: altFt, Kts: kts}}
	// Round the turn climbing on toward the leg's level, at climbOnFPM:
	// no level-off in the turn.
	alt, prev := altFt, pos
	for _, a := range arc {
		if kts > 0 && plan[at].AltFt > alt {
			alt = math.Min(plan[at].AltFt, alt+climbOnFPM*calc.HaversineNM(prev.Lat, prev.Lon, a.Lat, a.Lon)/kts*60)
		}
		route = append(route, RoutePoint{Position: a, AltFt: alt, Kts: kts})
		prev = a
	}
	route = append(route, RoutePoint{Position: p, AltFt: plan[at].AltFt, Kts: plan[at].Kts})
	if err := c.Reroute(append(route, plan[at+1:]...)); err != nil {
		return Vector{}, err
	}
	c.mu.Lock()
	c.vectorTo = &p
	c.mu.Unlock()
	if turn == "" {
		turn = TurnTo(heading, trueDeg)
	}
	return Vector{HeadingDeg: trueDeg, Turn: turn}, nil
}

// ClimbTo clears a departure handed to MSFS AI to climb to ft (feet MSL),
// from pos at altFt: the rest of its climb route no lower than ft, so it
// climbs on past the top of its SID ("identified, climb to flight level
// 240": live, EZY516 levelled at the SID's 10000 ft for good).
func (c *TaxiController) ClimbTo(pos airport.LatLon, altFt, ft float64) error {
	return c.ClimbExpedited(pos, altFt, ft, 0)
}

// ClimbExpedited is ClimbTo at expeditedFPM as far as throughFt (ft for the
// whole climb, 0 not expedited), on at the usual rate from there (#1331).
func (c *TaxiController) ClimbExpedited(pos airport.LatLon, altFt, ft, throughFt float64) error {
	c.mu.Lock()
	c.climbCapFt = 0 // cleared higher: the restriction after departure ends
	if c.state != TaxiComplete {
		// Cleared before the hand-over (identified on the take-off): its
		// climb waypoints are raised as they are made (handOverClimb).
		c.climbToFt = ft
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	plan := c.ClimbPlan(pos)
	if len(plan) == 0 {
		return errors.New("traffic: climb: not handed over to MSFS AI")
	}
	return c.Reroute(climbRoute(pos, altFt, ft, throughFt, plan))
}

// climbRoute is a climb from altFt to ft on the way to plan: expedited as far
// as throughFt (0 not), then at climbOnFPM, then along the plan.
func climbRoute(pos airport.LatLon, altFt, ft, throughFt float64, plan []RoutePoint) []RoutePoint {
	kts := plan[0].Kts
	route := []RoutePoint{{Position: pos, AltFt: altFt, Kts: kts}}
	if p, ok := expeditePoint(pos, plan[0].Position, altFt, throughFt, kts); ok && throughFt > altFt {
		route = append(route, RoutePoint{Position: p, AltFt: throughFt, Kts: kts})
		pos, altFt = p, throughFt
	}
	// The level reached at a climb's rate on the way to the next point,
	// not by that point: a leg of tens of miles made the climb a few
	// hundred feet a minute (#1096, a staffed departure cleared on).
	if kts > 0 && ft > altFt {
		at := (ft - altFt) / climbOnFPM * kts * 1852 / 60
		if d := calc.HaversineMeters(pos.Lat, pos.Lon, plan[0].Position.Lat, plan[0].Position.Lon); at < d {
			lat, lon := calc.DisplaceByHeading(pos.Lat, pos.Lon, calc.BearingDegrees(pos.Lat, pos.Lon, plan[0].Position.Lat, plan[0].Position.Lon), at)
			route = append(route, RoutePoint{Position: airport.LatLon{Lat: lat, Lon: lon}, AltFt: ft, Kts: kts})
		}
	}
	for _, p := range plan {
		p.AltFt = math.Max(p.AltFt, ft)
		route = append(route, p)
	}
	return route
}

// expeditePoint is where a climb or descent at expeditedFPM from fromFt
// reaches toFt, flying from pos toward next at kts; false when it would not
// before next, or there is no such level (toFt 0).
func expeditePoint(pos, next airport.LatLon, fromFt, toFt, kts float64) (airport.LatLon, bool) {
	if toFt <= 0 || kts <= 0 || toFt == fromFt {
		return airport.LatLon{}, false
	}
	at := math.Abs(toFt-fromFt) / expeditedFPM * kts * 1852 / 60
	if at >= calc.HaversineMeters(pos.Lat, pos.Lon, next.Lat, next.Lon) {
		return airport.LatLon{}, false
	}
	lat, lon := calc.DisplaceByHeading(pos.Lat, pos.Lon, calc.BearingDegrees(pos.Lat, pos.Lon, next.Lat, next.Lon), at)
	return airport.LatLon{Lat: lat, Lon: lon}, true
}

// climbOnFPM: the rate ClimbTo plans the climb at. expeditedFPM: told to
// expedite, the climb or the descent (#1331).
const (
	climbOnFPM   = 2000.0
	expeditedFPM = 3000.0
)

// Reroute sends a departure handed to MSFS AI on route (from where it is
// now, as ResolvedRoute gives it), flown as waypoints like an en route
// flight; ClimbPlan and ClimbRoute follow the new route (#639).
func (c *TaxiController) Reroute(route []RoutePoint) error {
	_, wps, err := EnrouteStart(route)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != TaxiComplete || c.objectID == 0 {
		return errors.New("traffic: reroute: not handed over to MSFS AI")
	}
	if err := c.fleet.SetWaypoints(c.objectID, c.defBase+defOffWaypoints, wps); err != nil {
		return err
	}
	c.climb = wps
	return nil
}

// Power-out (TaxiRequest.PowerOut): a turn of powerOutRadius (the
// arrival's turn-around scaled to the wheelbase, at least
// PowerOutMinRadiusMeters); the loop may lie PowerOutOffPavementMeters off
// the pavement at most.
const (
	PowerOutMinRadiusMeters   = 8.0
	PowerOutOffPavementMeters = 1.0
)

// powerOutAheadDeg: a route whose first junction lies within this of the
// stand's heading leaves straight ahead, without the loop (planPowerOut).
const powerOutAheadDeg = 100.0

// planPowerOut plans the loop out of the stand under the aircraft's own
// power: forward, round to the side and back past the stand towards the
// route's first junction behind it, on whichever side stays on the
// pavement (taxiways and its own stand) and clear of the stands StandOccupied
// reports taken. False when neither side fits.
func (c *TaxiController) planPowerOut() ([]airport.LatLon, bool) {
	c.powerOutArc = false
	if len(c.route.Points) < 2 || c.inj == nil {
		return nil, false
	}
	g, prof := c.req.Graph, c.profile()
	stand := g.Layout.Parking[c.req.Parking]
	h := stand.Heading
	nose := NoseGear(StandPointSide(stand, c.req.NoseOffset, c.req.StandSide), h, prof)
	r := math.Max(PowerOutMinRadiusMeters, TurnAroundMeters*prof.WheelbaseMeters/DefaultMotionProfile().WheelbaseMeters)
	// The route's first junction ahead of the nose: it taxis straight on to
	// it, no loop. Turned round first, it came back round to it, a full
	// circle on the apron (live, LKPR S17: facing 265°, its junction 15 m
	// ahead at 298°, OKVBB's 360).
	if j := c.route.Points[min(c.pushJunction, len(c.route.Points)-1)]; math.Abs(headingDiff(localBearing(nose, j), h)) <= powerOutAheadDeg {
		return []airport.LatLon{offsetHeading(nose, h, 0.3*r)}, true
	}
	all := pavementAround(g, nose, 4*r)
	own := pavement{segs: all.segs, stands: []airport.Parking{stand}}
	loop, ok := c.powerOutLoop(own, stand, func(side float64) []airport.LatLon {
		at := func(u, v float64) airport.LatLon { return offsetHeading(offsetHeading(nose, h, u*r), h+90, v*r*side) }
		return []airport.LatLon{at(0.5, 0), at(1.4, 0.4), at(1.9, 1.2), at(1.6, 2.0), at(0.8, 2.3), at(0, 2.2)}
	})
	if ok || !c.aircraft().Light() {
		return loop, ok
	}
	// A light aircraft where the loop does not fit turns round on its own
	// stand (LOWI stand 14: nose-in, its taxilane behind, no pavement
	// mapped ahead; live, a C172 was pushed round on the spot).
	wb, d := lightTurn(c.req.Model)
	j := c.route.Points[min(c.pushJunction, len(c.route.Points)-1)]
	loop, ok = c.powerOutLoop(own, stand, func(side float64) []airport.LatLon {
		return lightTurnArc(nose, h, wb, d, side, j)
	})
	c.powerOutArc = ok
	return loop, ok
}

// lightTurn is the tight turn a light aircraft (AircraftProfile.Light)
// taxis round on its stand with: its mover's wheelbase wb and the turn's
// centre d off the centreline on the main gear's axle, a half track
// beyond the inner main wheel (turnGearFor). Both main wheels roll, the
// inner at a third of the outer's speed: a rolling turn, not a pivot. The
// nose gear turns on hypot(wb, d) (C172: 1.16 m and 2.37 m, 2.6 m).
func lightTurn(model string) (wb, d float64) {
	g := turnGearFor(model)
	return g.wheelbase, 2 * g.halfTrack
}

// lightTurnArcMaxDeg: lightTurnArc turns at most this far round.
const lightTurnArcMaxDeg = 270.0

// lightTurnArc is the nose gear's way round lightTurn from nose (heading
// h) on side (+1 right, -1 left): points every 5° on the circle about
// the turn's centre, wb behind the nose and d to the side, from the nose
// round until it has turned to head for j, the route's first junction
// (looked at from 90° round); nil if it does not within
// lightTurnArcMaxDeg. The points are already smooth: the taxi path keeps
// them as they are (newGroundPathSmoothStart).
func lightTurnArc(nose airport.LatLon, h, wb, d, side float64, j airport.LatLon) []airport.LatLon {
	r := math.Hypot(wb, d)
	at := func(u, v float64) airport.LatLon { return offsetHeading(offsetHeading(nose, h, u), h+90, v*side) }
	a0 := math.Atan2(-d, wb)
	prev := nose
	var pts []airport.LatLon
	for deg := 5.0; deg <= lightTurnArcMaxDeg; deg += 5 {
		a := a0 + deg*math.Pi/180
		p := at(-wb+r*math.Cos(a), d+r*math.Sin(a))
		pts = append(pts, p)
		if deg >= 90 && side*headingDiff(localBearing(prev, p), localBearing(p, j)) <= 0 {
			return pts
		}
		prev = p
	}
	return nil
}

// powerOutLoop is the way out of planPowerOut that shape gives for a side
// (+1 right, -1 left): the one within PowerOutOffPavementMeters of the
// pavement own and the closer to it, clear of the stands StandOccupied
// reports taken.
func (c *TaxiController) powerOutLoop(own pavement, stand airport.Parking, shape func(side float64) []airport.LatLon) ([]airport.LatLon, bool) {
	g := c.req.Graph
	half := c.halfSpan()
	var best []airport.LatLon
	bestOff := math.Inf(1)
	for _, side := range []float64{1, -1} {
		loop := shape(side)
		if loop == nil {
			continue
		}
		off := offPavement(own, loop)
		if off > PowerOutOffPavementMeters || off >= bestOff {
			continue
		}
		clear := true
		for _, p := range g.Layout.Parking {
			if p.Index == stand.Index || c.req.StandOccupied == nil || !c.req.StandOccupied(p.Index) {
				continue
			}
			for _, q := range loop {
				if localDist(q, p.Position) < p.Radius+half {
					clear = false
				}
			}
		}
		if clear {
			best, bestOff = loop, off
		}
	}
	return best, best != nil
}

// standsChanged reports whether a stand around has been taken or freed
// since the push to a pose was planned (emptyNear): it is planned again.
func (c *TaxiController) standsChanged() bool {
	return c.pushPose != nil && c.req.StandOccupied != nil && !slices.Equal(c.emptyStands(), c.emptyNear)
}

// DelayPushback has a departure still waiting on its stand stay d longer
// (the crew asked, #621): its push request comes d after it otherwise
// would, at the earliest d from now. False when it is no longer waiting.
func (c *TaxiController) DelayPushback(d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != TaxiAwaitingPushback || c.pushCleared || c.inj == nil {
		return false
	}
	now := c.now()
	if c.gateAt.Before(now) {
		c.gateAt = now
	}
	c.gateAt = c.gateAt.Add(d)
	return true
}

// pushPlanning lets one background pushback plan run at a time
// (planPushbackLater).
var pushPlanning = make(chan struct{}, 1)

// LimitClimb restricts a departure not yet handed to MSFS AI to climb no
// higher than ft (feet MSL) after departure, as tower amends it before
// the take-off ("after departure climb to altitude 4000 feet"): its climb
// waypoints are capped at the hand-over, until departure clears it higher
// (ClimbTo). 0 lifts it. False once handed over.
func (c *TaxiController) LimitClimb(ft float64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == TaxiComplete {
		return false
	}
	c.climbCapFt = ft
	return true
}
