package worldtest

import (
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// fuelTitles are GSX's fuel trucks and hydrant dispensers and MSFS's own
// truck: the stock ground list has none, and with none no departure is
// refuelled.
var fuelTitles = []string{"FSDT_FuelTruck_BP", "FSDT_FuelTruck_Shell", "FSDT_Fuel_Hydrant_BP", "FSDT_Fuel_Hydrant_Shell", "Fuel Truck Long"}

// TestFuelFleetForSchedule (#1723): at density 3, up to 40 aircraft, no departure waits for a
// fuel vehicle in its first hour, the fleet sized for the schedule's
// busiest truck turn and those parked long before their push asking just
// in time. By the stands alone LKPR at 07:00Z had 6 trucks and 11 waits
// (17 asks in 3 minutes from the departures parked at the start), TNCM at
// 13:00Z 3 trucks and 5 waits.
func TestFuelFleetForSchedule(t *testing.T) {
	for _, c := range []struct {
		icao  string
		start time.Time
	}{
		{"LKPR", time.Date(2026, 10, 20, 7, 0, 0, 0, time.UTC)},
		{"TNCM", time.Date(2026, 10, 20, 13, 0, 0, 0, time.UTC)},
	} {
		t.Run(c.icao, func(t *testing.T) {
			lg := &lockedLog{}
			o := Options{DataDir: dataDir(t), ICAO: c.icao, Manual: true, FrameRate: 5, Start: c.start,
				GroundTitles: append(append([]string{}, DefaultGroundTitles...), fuelTitles...)}
			o.World.Output = lg
			h, err := Start(o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(h.Close)
			if err := h.World.SetSchedule(world.ScheduleSettings{Enabled: true, Airports: []string{c.icao}, Density: 3, MaxAircraft: 40}); err != nil {
				t.Fatal(err)
			}
			trucks := map[uint32]bool{}
			for range 6 * 60 {
				h.Advance(10 * time.Second)
				for _, ob := range h.Sim.Objects() {
					if ob.Vehicle && isFuelTitle(ob.Title) {
						trucks[ob.ID] = true
					}
				}
			}
			var waits, sized []string
			for _, line := range strings.Split(lg.String(), "\n") {
				if strings.Contains(line, "waits for a fuel truck") {
					waits = append(waits, strings.TrimSpace(line))
				}
				if strings.Contains(line, "ground services at "+c.icao) {
					sized = append(sized, strings.TrimSpace(line))
				}
			}
			t.Logf("%s: %d fuel vehicles out in the hour; %s", c.icao, len(trucks), strings.Join(sized, "; "))
			if len(trucks) == 0 {
				t.Fatal("no departure refuelled")
			}
			if len(waits) > 0 {
				t.Errorf("%d waits for a fuel truck: %s", len(waits), strings.Join(waits, "; "))
			}
		})
	}
}

// isFuelTitle reports whether title is one of fuelTitles.
func isFuelTitle(title string) bool {
	for _, f := range fuelTitles {
		if title == f {
			return true
		}
	}
	return false
}
