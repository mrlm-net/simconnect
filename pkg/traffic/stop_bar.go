package traffic

import "github.com/mrlm-net/simconnect/pkg/airport"

// Stop bars (#1765): a crew does not cross a lit stop bar, cleared past it
// or not (Annex 14, Volume I, 5.3.20: a stop bar at a runway holding
// point, switched by ATC). The World tells a taxiing aircraft of a lit bar
// on its way (HoldAtStopBar) and lets it go once the bar is switched off
// (ClearStopBar). Unlike a clearance limit (ClearUpTo) no taxi clearance
// lifts it: the crew waits for the light.

// setStopBar holds the aircraft HoldShortStopMeters short of holding
// point node on its path; ErrNotOnRoute when node is not ahead on it (or
// passed). Set again on the same path it changes nothing.
func (d *groundDrive) setStopBar(node airport.NodeID) error {
	if d.mover == nil || int(node) < 0 || int(node) >= len(d.graph.Nodes) {
		return ErrNotOnRoute
	}
	dist, off := d.mover.Path().DistanceTo(d.graph.Nodes[node].Position)
	dist -= HoldShortStopMeters
	if off > 15 || dist < d.mover.Pose().Distance-1 {
		return ErrNotOnRoute
	}
	if d.hasStopBar && d.stopBarNode == node && d.stopBar == dist {
		return nil
	}
	d.stopBar, d.stopBarNode, d.hasStopBar = dist, node, true
	d.updateHold()
	return nil
}

// clearStopBar lets the aircraft past the stop bar it held at.
func (d *groundDrive) clearStopBar() {
	if !d.hasStopBar {
		return
	}
	d.hasStopBar, d.stopBarNode = false, -1
	if d.mover != nil {
		d.updateHold()
	}
}

// HoldAtStopBar stops a taxiing injected departure short of the lit stop
// bar at holding point node on its route, its clearances standing
// (#1765); ClearStopBar lets it go on. ErrNotTaxiing while not taxiing or
// holding short, ErrNotOnRoute for a node not ahead.
func (c *TaxiController) HoldAtStopBar(node airport.NodeID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inj == nil {
		return ErrNotInjected
	}
	if c.mover == nil || c.state != TaxiTaxiing && c.state != TaxiHoldingShort {
		return ErrNotTaxiing
	}
	return c.setStopBar(node)
}

// ClearStopBar lets a departure held at a stop bar (HoldAtStopBar) go on.
func (c *TaxiController) ClearStopBar() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearStopBar()
}

// HoldAtStopBar stops a taxiing injected arrival short of the lit stop
// bar at holding point node on its way in, as TaxiController's.
func (c *ArrivalController) HoldAtStopBar(node airport.NodeID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inj == nil {
		return ErrNotInjected
	}
	if c.mover == nil || c.state != ArrivalTaxiing && c.state != ArrivalHoldingShort {
		return ErrNotTaxiing
	}
	return c.setStopBar(node)
}

// ClearStopBar lets an arrival held at a stop bar (HoldAtStopBar) go on.
func (c *ArrivalController) ClearStopBar() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clearStopBar()
}
