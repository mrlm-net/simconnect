package traffic

import (
	"time"

	"github.com/mrlm-net/simconnect/pkg/engine"
)

// Deboarding an arrival on a remote stand (#1771, ArrivalRequest.Stairs and
// Deboard): once it has parked, StandServiceStartDelay on the stairs come
// to the door, BusAfterStairs after them the buses, each next one once the
// one before is at its spot; each bus stays BusDeboardTime at the aircraft,
// and the stairs leave once every bus has. With no stairs free in the
// fleet, nothing comes; a bus not free is left out. The parked aircraft's
// frames drive them, as the follow-me car's (#890).

// arrivalDeboard is where the deboarding stand services are.
type arrivalDeboard struct {
	parkedAt time.Time
	stairs   standService
	buses    []standService
	// done: all of them home (or none came); the frames may stop.
	done bool
}

// deboarding reports that the parked arrival still drives its deboarding
// services.
func (c *ArrivalController) deboarding() bool {
	return c.req.Stairs != nil && !c.deboard.done
}

// handleDeboard passes msg to the deboarding services.
func (c *ArrivalController) handleDeboard(msg engine.Message) bool {
	if c.req.Stairs == nil {
		return false
	}
	if c.deboard.stairs.attached && c.req.Stairs.Handle(msg) {
		return true
	}
	for i, b := range c.req.Deboard {
		if i < len(c.deboard.buses) && c.deboard.buses[i].attached && b.Handle(msg) {
			return true
		}
	}
	return false
}

// updateDeboard drives the deboarding services on a parked frame at pose.
func (c *ArrivalController) updateDeboard(pose GroundPose, dt float64) {
	if !c.deboarding() {
		return
	}
	d := &c.deboard
	now := c.now()
	if d.parkedAt.IsZero() {
		d.parkedAt = now
		d.buses = make([]standService, len(c.req.Deboard))
	}
	st := &d.stairs
	if !st.attached {
		if now.Before(d.parkedAt.Add(StandServiceStartDelay)) {
			return
		}
		if !c.takeDeboard(VehicleStairs, c.req.Tail) {
			// None free: the passengers walk, nobody waits for one.
			c.giveDeboardBack(VehicleStairs, c.req.Tail)
			d.done = true
			return
		}
		st.attached, st.attachedAt = true, now
		c.giveDeboardTraffic(c.req.Stairs)
		if err := c.req.Stairs.Attach(pose); err != nil {
			c.deboardErr("stairs", err)
			c.deboardErr("stairs", c.req.Stairs.Remove())
		}
	}
	busy := false
	for i, b := range c.req.Deboard {
		s := &d.buses[i]
		if !s.attached {
			if s.owner == "-" {
				continue // none was free
			}
			if now.Before(st.attachedAt.Add(BusAfterStairs)) || !c.req.Stairs.Fuelling() {
				busy = true
				continue
			}
			if i > 0 {
				if p := c.req.Deboard[i-1]; d.buses[i-1].attached && !p.Fuelling() && !p.Done() {
					busy = true // drives past its spot: in once it is there
					continue
				}
			}
			if !c.takeDeboard(VehicleBus, busOwner(c.req.Tail, i)) {
				c.giveDeboardBack(VehicleBus, busOwner(c.req.Tail, i)) // not waited for
				s.owner = "-"
				continue
			}
			s.owner, s.attached, s.attachedAt = busOwner(c.req.Tail, i), true, now
			c.giveDeboardTraffic(b)
			if err := b.Attach(pose); err != nil {
				c.deboardErr("bus", err)
				c.deboardErr("bus", b.Remove())
			}
		}
		if b.Done() {
			c.giveDeboardBack(VehicleBus, s.owner)
			continue
		}
		busy = true
		if s.arrivedAt.IsZero() && b.Fuelling() {
			s.arrivedAt = now
		}
		// One on its own trips leaves when its loads are off (#1769).
		leave := !ownStay(b) && !s.arrivedAt.IsZero() && !now.Before(s.arrivedAt.Add(BusDeboardTime))
		c.deboardErr("bus", b.Update(pose, leave, dt))
	}
	if c.req.Stairs.Done() {
		c.giveDeboardBack(VehicleStairs, c.req.Tail)
		if !busy {
			d.done = true
		}
		return
	}
	if st.arrivedAt.IsZero() && c.req.Stairs.Fuelling() {
		st.arrivedAt = now
	}
	// Once the buses have gone; with none come, as long as one would have
	// stayed.
	leave := !busy && (anyAttached(d.buses) || !st.arrivedAt.IsZero() && !now.Before(st.arrivedAt.Add(BusDeboardTime)))
	c.deboardErr("stairs", c.req.Stairs.Update(pose, leave, dt))
}

// anyAttached reports that one of list was sent.
func anyAttached(list []standService) bool {
	for _, s := range list {
		if s.attached {
			return true
		}
	}
	return false
}

// dropDeboard takes the deboarding services away at once (cancel, failure).
func (c *ArrivalController) dropDeboard() {
	if c.req.Stairs == nil || c.deboard.done {
		return
	}
	d := &c.deboard
	if d.stairs.attached {
		c.deboardErr("stairs", c.req.Stairs.Remove())
		c.giveDeboardBack(VehicleStairs, c.req.Tail)
	}
	for i, b := range c.req.Deboard {
		if i < len(d.buses) && d.buses[i].attached {
			c.deboardErr("bus", b.Remove())
			c.giveDeboardBack(VehicleBus, d.buses[i].owner)
		}
	}
	d.done = true
}

func (c *ArrivalController) takeDeboard(kind VehicleKind, owner string) bool {
	return c.services == nil || c.services.Take(kind, owner)
}

func (c *ArrivalController) giveDeboardBack(kind VehicleKind, owner string) {
	if c.services != nil {
		c.services.Give(kind, owner)
	}
}

// giveDeboardTraffic lets v see the ground traffic, as a departure's
// services do.
func (c *ArrivalController) giveDeboardTraffic(v any) {
	if a, ok := v.(trafficAware); ok && c.picture != nil {
		a.SetTraffic(c.picture, c.objectID, c.now)
	}
}

// deboardErr reports a deboarding service's error as its own (ServiceError):
// the arrival goes on without it.
func (c *ArrivalController) deboardErr(what string, err error) {
	if err != nil {
		c.emit(&ServiceError{What: what, Err: err}, true)
	}
}
