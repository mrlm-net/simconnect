package traffic

import "testing"

// TestBusDoors (#1770): a bus at its spot opens its doors over
// BusDoorSeconds; told to leave it closes them first and moves only once
// they are closed; closing half way and stopped again, they open from
// where they were. Its doors are on its left, facing the aircraft.
func TestBusDoors(t *testing.T) {
	b := NewSimObjectBus(nil, nil, "Bus", 1, 0, DefaultMotionProfile())
	if d, side := b.Doors(); d != BusDoorsClosed || side != "left" {
		t.Fatalf("new bus: %s on its %s", d, side)
	}
	b.openDoors(1)
	if d, _ := b.Doors(); d != BusDoorsOpening {
		t.Fatalf("after 1 s at its spot: %s", d)
	}
	b.openDoors(BusDoorSeconds)
	if d, _ := b.Doors(); d != BusDoorsOpen {
		t.Fatalf("after %v s: %s", 1+BusDoorSeconds, d)
	}
	if b.closeDoors(1) {
		t.Fatal("moves 1 s after its doors began to close")
	}
	if d, _ := b.Doors(); d != BusDoorsClosing {
		t.Fatalf("leaving: %s", d)
	}
	b.openDoors(0.5) // stopped again: 1 s closed, 2 s to open again
	if b.doorT != BusDoorSeconds-1+0.5 {
		t.Errorf("reopening from %v s, want %v", b.doorT, BusDoorSeconds-1+0.5)
	}
	b.openDoors(BusDoorSeconds)
	steps := 0
	for !b.closeDoors(0.5) {
		steps++
	}
	if d, _ := b.Doors(); d != BusDoorsClosed || float64(steps+1)*0.5 < BusDoorSeconds {
		t.Errorf("closed after %v s: %s", float64(steps+1)*0.5, d)
	}
}
