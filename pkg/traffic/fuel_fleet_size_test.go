package traffic

import (
	"testing"
	"time"
)

// TestFuelTrucksFor (#1723): the fuel vehicles are the most pushes within
// one FuelTruckTurn; none for no departures.
func TestFuelTrucksFor(t *testing.T) {
	at := time.Date(2026, 10, 20, 7, 0, 0, 0, time.UTC)
	m := func(min float64) time.Time { return at.Add(time.Duration(min * float64(time.Minute))) }
	if n := FuelTrucksFor(nil); n != 0 {
		t.Errorf("no departures: %d", n)
	}
	turn := FuelTruckTurn.Minutes()
	pushes := []time.Time{m(30), m(0), m(5), m(turn - 1), m(turn), m(turn + 2), m(60)}
	if n := FuelTrucksFor(pushes); n != 4 {
		t.Errorf("%d, want 4: 5, %.0f, %.0f and %.0f within one turn of each other", n, turn-1, turn, turn+2)
	}
}

// TestVehicleFleetSetSize (#1723): resized larger, the next is free at
// once; smaller, those out stay out and the next waits until fewer are.
func TestVehicleFleetSetSize(t *testing.T) {
	f := NewVehicleFleet(map[VehicleKind]int{VehicleFuel: 1})
	if !f.Take(VehicleFuel, "A") || f.Take(VehicleFuel, "B") {
		t.Fatal("one truck: A gets it, B waits")
	}
	f.SetSize(VehicleFuel, 3)
	if !f.Take(VehicleFuel, "B") || !f.Take(VehicleFuel, "C") {
		t.Fatal("three trucks: B and C get one")
	}
	f.SetSize(VehicleFuel, 2)
	if out, size := f.Out(VehicleFuel); out != 3 || size != 2 {
		t.Fatalf("out %d of %d, want 3 of 2", out, size)
	}
	f.Give(VehicleFuel, "A")
	if f.Take(VehicleFuel, "D") {
		t.Error("two out of two: D got one")
	}
	f.Give(VehicleFuel, "B")
	if !f.Take(VehicleFuel, "D") {
		t.Error("one out of two: D still waits")
	}
}
