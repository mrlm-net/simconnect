package traffic

import (
	"testing"
	"time"
)

// deboardArrival is a parked arrival with stairs and buses to deboard, on
// a clock stepped a second a frame.
func deboardArrival(fleet *VehicleFleet, stairs FuelService, buses ...FuelService) (*ArrivalController, func(frames int), *time.Time) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	c := &ArrivalController{req: ArrivalRequest{Tail: "AAL895", Stairs: stairs, Deboard: buses}, events: make(chan ArrivalEvent, 1024), now: func() time.Time { return now }}
	if fleet != nil {
		c.services = fleet
	}
	run := func(frames int) {
		for range frames {
			now = now.Add(time.Second)
			c.updateDeboard(GroundPose{}, 1)
		}
	}
	return c, run, &now
}

// TestArrivalDeboards (#1771): an arrival parked on a remote stand with no
// turnaround gets its stairs, then its buses, each next one once the one
// before is at its spot; each bus stays BusDeboardTime, the stairs leave
// once the buses have, and all go back to the fleet.
func TestArrivalDeboards(t *testing.T) {
	fleet := NewVehicleFleet(map[VehicleKind]int{VehicleStairs: 1, VehicleBus: 2})
	stairs := &fakeFuel{arriveAfter: 30, leaveAfter: 30}
	b0, b1 := &fakeFuel{arriveAfter: 60, leaveAfter: 60}, &fakeFuel{arriveAfter: 60, leaveAfter: 60}
	c, run, _ := deboardArrival(fleet, stairs, b0, b1)
	run(5)
	if stairs.attached != 0 {
		t.Fatal("stairs sent before StandServiceStartDelay")
	}
	run(int(StandServiceStartDelay / time.Second))
	if stairs.attached != 1 {
		t.Fatalf("stairs attached %d times", stairs.attached)
	}
	run(int(BusAfterStairs/time.Second) - 5)
	if b0.attached != 0 {
		t.Fatal("bus sent before BusAfterStairs")
	}
	run(10)
	if b0.attached != 1 || b1.attached != 0 {
		t.Fatalf("buses attached %d, %d: want the first only, the second behind it", b0.attached, b1.attached)
	}
	run(70)
	if b1.attached != 1 {
		t.Fatal("second bus not sent once the first is at its spot")
	}
	if stairs.leaveAt != 0 {
		t.Fatal("stairs leaving with the buses still there")
	}
	for i := 0; i < 3600 && c.deboarding(); i++ {
		run(1)
	}
	if c.deboarding() {
		t.Fatal("still deboarding after an hour")
	}
	if b0.leaveAt == 0 || b1.leaveAt == 0 || stairs.leaveAt == 0 {
		t.Fatalf("left at: stairs %d, buses %d %d", stairs.leaveAt, b0.leaveAt, b1.leaveAt)
	}
	if stairs.leaveAt-stairs.arriveAfter < b1.leaveAt-b1.arriveAfter {
		t.Error("stairs left before the last bus")
	}
	if stay := b0.leaveAt - b0.arriveAfter; stay < int(BusDeboardTime/time.Second)-2 {
		t.Errorf("first bus stayed %d s, want %v", stay, BusDeboardTime)
	}
	for _, k := range []VehicleKind{VehicleStairs, VehicleBus} {
		if out, _ := fleet.Out(k); out != 0 {
			t.Errorf("%d of %v still out of the fleet", out, k)
		}
	}
}

// TestArrivalDeboardNoStairs (#1771): with no stairs free nothing comes and
// the parked arrival's frames may stop; nothing is held for it.
func TestArrivalDeboardNoStairs(t *testing.T) {
	fleet := NewVehicleFleet(map[VehicleKind]int{VehicleStairs: 1, VehicleBus: 2})
	fleet.Take(VehicleStairs, "OTHER")
	stairs, b0 := &fakeFuel{arriveAfter: 30, leaveAfter: 30}, &fakeFuel{arriveAfter: 60, leaveAfter: 60}
	c, run, _ := deboardArrival(fleet, stairs, b0)
	run(120)
	if stairs.attached != 0 || b0.attached != 0 || c.deboarding() {
		t.Fatalf("stairs %d, bus %d, deboarding %v: want none and done", stairs.attached, b0.attached, c.deboarding())
	}
}
