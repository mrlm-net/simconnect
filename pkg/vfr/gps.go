package vfr

import (
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/nav"
)

// RoutePLN is route r as a VFR .pln (pkg/nav's PLNPlan.PLN): every
// waypoint in order, an airport (ICAO set) as an Airport point, the rest
// as User points named by Name (double quotes dropped; "" as WPn); the departure and
// destination the first and last point's ICAO or name; the cruise
// altitude the highest waypoint altitude. Whether the simulator's GPS
// takes a plan that starts or ends at a user point is not verified live.
func RoutePLN(r Route, title string) ([]byte, error) {
	if len(r.Waypoints) == 0 {
		return nil, fmt.Errorf("vfr: empty route")
	}
	p := nav.PLNPlan{Title: title, Rules: "VFR", RouteType: "Direct"}
	for i, w := range r.Waypoints {
		id := strings.TrimSpace(strings.ReplaceAll(w.Name, `"`, ""))
		if w.ICAO != "" {
			id = strings.ToUpper(strings.TrimSpace(w.ICAO))
		}
		if id == "" {
			id = fmt.Sprintf("WP%d", i+1)
		}
		pw := nav.PLNWaypoint{ID: id, Type: "User", Position: w.LatLon(), AltFt: w.AltFt}
		if w.ICAO != "" {
			pw.Type, pw.Ident = "Airport", id
		}
		p.Waypoints = append(p.Waypoints, pw)
		p.CruiseFt = math.Max(p.CruiseFt, math.Round(w.AltFt))
	}
	p.Departure, p.Destination = p.Waypoints[0].ID, p.Waypoints[len(p.Waypoints)-1].ID
	if p.Title == "" {
		p.Title = p.Departure + " to " + p.Destination
	}
	return p.PLN()
}

// GPSClient is what LoadIntoGPS needs of a connection (pkg/engine's
// Engine has it).
type GPSClient interface {
	FlightPlanLoad(flightPlanFile string) error
}

// LoadIntoGPS writes route r as a .pln (RoutePLN, the default title) to path and
// has the simulator load it as the user's flight plan (SimConnect's
// FlightPlanLoad), so the aircraft's GPS shows it. Not verified live: how
// the stock Cessna 172's GPS takes a loaded plan of user points, and
// whether path needs to be given with or without its .pln extension.
func LoadIntoGPS(c GPSClient, r Route, path string) error {
	b, err := RoutePLN(r, "")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return fmt.Errorf("vfr: writing %s: %w", path, err)
	}
	return c.FlightPlanLoad(path)
}
