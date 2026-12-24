package traffic

import (
	"errors"
	"time"
)

// Refuelling on the stand (#582): TaxiRequest.Fuel comes FuelStartDelay
// after the departure is waiting on its stand, when there is at least
// FuelMinService before it must be off the wing (fuelLeaveBy), refuels for
// FuelServiceTime (twice for a widebody) and leaves; the pushback, or the
// taxi out of a self-manoeuvring stand, waits until it is off the wing.

// widebodySpanMeters: an aircraft this wide (ICAO code E and up) takes
// twice as long to refuel.
const widebodySpanMeters = 52.0

// fuelLeaveBy is when the fuel vehicle must be off the wing:
// FuelClearMargin before the tug comes (TugLeadTime before the crew asks
// for the push).
func (c *TaxiController) fuelLeaveBy() time.Time {
	if c.gateAt.IsZero() {
		return time.Time{}
	}
	return c.gateAt.Add(-TugLeadTime - FuelClearMargin)
}

// fuelDriveTimer is a fuel vehicle that knows its way in
// (SimObjectFuelTruck.DriveIn).
type fuelDriveTimer interface {
	DriveIn(pose GroundPose) time.Duration
}

// updateFuel sends the fuel vehicle while the aircraft waits on its stand
// and drives it until it has left.
func (c *TaxiController) updateFuel(dt float64) {
	f := c.req.Fuel
	if f == nil {
		return
	}
	if f.Done() {
		c.give(VehicleFuel)
		return
	}
	now := c.now()
	stand := c.req.Graph.Layout.Parking[c.req.Parking]
	pose := GroundPose{Position: StandPointSide(stand, c.req.NoseOffset, c.req.StandSide), Heading: stand.Heading}
	if c.mover != nil {
		pose = c.mover.Pose()
	}
	if !c.fuelAttached {
		if c.state != TaxiAwaitingPushback || c.pushCleared || !c.pushAt.IsZero() {
			return
		}
		if c.fuelWaitFrom.IsZero() {
			c.fuelWaitFrom = now
			if d, ok := f.(fuelDriveTimer); ok {
				c.fuelDriveIn = d.DriveIn(pose)
			}
		}
		// Only with FuelMinService left once it is there (live, OKKQT on the
		// far S apron: sent 5.5 minutes before, 8 minutes' drive).
		left := c.fuelLeaveBy().Sub(now)
		if now.Before(c.fuelWaitFrom.Add(FuelStartDelay)) || left < FuelMinService+c.fuelDriveIn {
			return
		}
		// With time to spare: just in time (#1723).
		if !c.gateAt.IsZero() && left > c.fuelService(DwellJitter)+c.fuelDriveIn+FuelJustInTime {
			return
		}
		if !c.take(VehicleFuel) {
			return // none free: tried again until too late to fuel
		}
		c.fuelAttached = true
		c.giveTraffic(f)
		c.note("fuel truck", nil)
		if err := f.Attach(pose); err != nil {
			c.fuelErr(err)
			c.fuelErr(f.Remove())
		}
		return
	}
	if c.fuelUntil.IsZero() && f.Fuelling() {
		c.fuelUntil = now.Add(c.fuelService(DwellJitter * (2*c.rng.Float64() - 1)))
		if by := c.fuelLeaveBy(); by.Before(c.fuelUntil) {
			c.fuelUntil = by
		}
	}
	leave := c.state != TaxiAwaitingPushback || c.pushCleared || !c.pushAt.IsZero() ||
		!now.Before(c.fuelLeaveBy()) || !c.fuelUntil.IsZero() && !now.Before(c.fuelUntil)
	c.fuelErr(f.Update(pose, leave, dt))
}

// fuelService is how long the aircraft is refuelled: FuelServiceTime, twice
// for a widebody, by the factor 1+jitter.
func (c *TaxiController) fuelService(jitter float64) time.Duration {
	d := FuelServiceTime
	if c.profile().SpanMeters >= widebodySpanMeters {
		d *= 2
	}
	return time.Duration(float64(d) * (1 + jitter))
}

// fuelClear reports that no fuel vehicle is at the wing: none, never sent,
// gone, or driving off. One still there after FuelClearTimeout is removed.
func (c *TaxiController) fuelClear() bool {
	f := c.req.Fuel
	if f == nil || !c.fuelAttached || f.Done() || f.Clear() {
		return true
	}
	now := c.now()
	if c.fuelClearFrom.IsZero() {
		c.fuelClearFrom = now
	}
	if now.Sub(c.fuelClearFrom) < FuelClearTimeout {
		return false
	}
	c.fuelErr(errors.New("the fuel truck did not leave: removed"))
	c.fuelErr(f.Remove())
	return true
}

// giveTraffic lets a service vehicle give way to the aircraft around
// (trafficAware): the departure's ground picture, without itself.
func (c *TaxiController) giveTraffic(v any) {
	if a, ok := v.(trafficAware); ok && c.picture != nil {
		a.SetTraffic(c.picture, c.objectID, c.now)
	}
}

// fuelDriving reports that the fuel vehicle is on its way in or out: the
// aircraft's frames move it, so they come at the full rate meanwhile.
func (c *TaxiController) fuelDriving() bool {
	f := c.req.Fuel
	return f != nil && c.fuelAttached && !f.Done() && !f.Fuelling()
}

// removeFuel takes the fuel vehicle away (cancel, failure).
func (c *TaxiController) removeFuel() {
	if c.req.Fuel != nil {
		c.note("fuel truck", c.req.Fuel.Remove())
	}
	c.give(VehicleFuel)
}

// fuelErr reports a fuel vehicle error as an event; the departure goes on
// without it.
func (c *TaxiController) fuelErr(err error) {
	c.serviceErr("fuel truck", err)
}

// serviceErr reports an error of a departure's stand service what (the
// fuel truck, its stairs, GPU or a bus) as an event, as a ServiceError;
// the departure goes on without it. Before, every one read "fuel truck"
// (VECTOR.PRO #134 d: "traffic: fuel truck: the bus did not leave").
func (c *TaxiController) serviceErr(what string, err error) {
	if err != nil {
		c.emit(&ServiceError{What: what, Err: err}, true)
	}
}

// ServiceError is an error of a stand service (What: "fuel truck",
// "stairs", "GPU", "bus") the aircraft goes on without: nothing for its
// controller to act on.
type ServiceError struct {
	What string
	Err  error
}

func (e *ServiceError) Error() string { return "traffic: " + e.What + ": " + e.Err.Error() }

func (e *ServiceError) Unwrap() error { return e.Err }
