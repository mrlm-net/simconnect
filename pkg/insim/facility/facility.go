//go:build windows
// +build windows

// Package facility is the typed wrapper of the in-sim add-on API's
// facility handlers (pkg/insim): "airport" (an airport's facility data as
// the sim's JS has it, the city and translated names included, which
// SimConnect's facility data lacks), "magvar" (an airport's magnetic
// variation, its ILSs' first) and "boundaries" (the airspaces near a point,
// which SimConnect has no records of; as pkg/airspace records, so
// Airspace.Shape gives their outline).
package facility

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airspace"
	"github.com/mrlm-net/simconnect/pkg/insim"
)

// The handlers and the versions this wrapper needs.
const (
	AirportHandler    = "airport"
	MagVarHandler     = "magvar"
	BoundariesHandler = "boundaries"
	Version           = 1
)

// DefaultRadiusM is the boundaries' search radius when none is given.
const DefaultRadiusM = 20000

// MaxBoundaries is the most boundaries one search gives (the script's
// cap: a 50 km search over Czechia held 375).
const MaxBoundaries = 500

// The script's own waits: an airport up to 4 s, a nearest search up to
// 10 s (its session 5 s, its answer 5 s), the facility listener up to 1 s.
const (
	airportExtra = 5 * time.Second
	searchExtra  = 12 * time.Second
)

// Airport is an airport's facility data as the sim's JS gives it. The
// names are translated where the sim gives a translation key. Fields the
// sim did not give are zero; which fields it gives for runways is not
// checked live.
type Airport struct {
	ICAO string  `json:"icao"`
	Name string  `json:"name"`
	City string  `json:"city"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	// Altitude as the sim gives it (its unit not checked live).
	Altitude        float64 `json:"altitude"`
	Region          string  `json:"region"`
	IATA            string  `json:"iata"`
	Towered         bool    `json:"towered"`
	TransitionAlt   float64 `json:"transitionAlt"`
	TransitionLevel float64 `json:"transitionLevel"`
	// MagVar east positive, as MagVar gives it; MagVarFrom "ils" or
	// "airport", "" none.
	MagVar      float64     `json:"magvar"`
	MagVarFrom  string      `json:"magvarFrom"`
	Runways     []Runway    `json:"runways"`
	Frequencies []Frequency `json:"frequencies"`
}

// Runway is one runway (both ends) as the sim's JS gives it.
type Runway struct {
	Designation  string  `json:"designation"`
	Direction    float64 `json:"direction"`
	Latitude     float64 `json:"latitude"`
	Longitude    float64 `json:"longitude"`
	Elevation    float64 `json:"elevation"`
	Length       float64 `json:"length"`
	Width        float64 `json:"width"`
	Surface      float64 `json:"surface"`
	PrimaryILS   *ILS    `json:"primaryILS,omitempty"`
	SecondaryILS *ILS    `json:"secondaryILS,omitempty"`
}

// ILS is a runway end's ILS.
type ILS struct {
	Name    string  `json:"name"`
	FreqMHz float64 `json:"freqMHz"`
	MagVar  float64 `json:"magvar"`
	ICAO    string  `json:"icao"`
}

// Frequency is one of the airport's frequencies.
type Frequency struct {
	Name    string  `json:"name"`
	FreqMHz float64 `json:"freqMHz"`
	Type    float64 `json:"type"`
	ICAO    string  `json:"icao"`
}

// MagVar is an airport's magnetic variation, east positive: the median of
// its ILSs' (From "ils"), else the airport's own ("airport"). They can
// disagree: EDDM's own says 2.7° W, its ILS 3.4° E (measured, MSFS 2024
// SU4).
type MagVar struct {
	ICAO   string  `json:"icao"`
	MagVar float64 `json:"magvar"`
	From   string  `json:"from"`
}

// Facility is the wrapper on a Client.
type Facility struct{ c *insim.Client }

// New returns the facility wrapper on c.
func New(c *insim.Client) Facility { return Facility{c} }

// Airport is airport icao's facility data.
func (f Facility) Airport(ctx context.Context, icao string) (Airport, error) {
	if icao == "" {
		return Airport{}, fmt.Errorf("facility: no airport")
	}
	if err := f.c.Need(ctx, AirportHandler, Version); err != nil {
		return Airport{}, err
	}
	var a Airport
	err := f.c.CallExtra(ctx, AirportHandler, map[string]string{"icao": icao}, &a, airportExtra)
	return a, err
}

// MagVar is airport icao's magnetic variation.
func (f Facility) MagVar(ctx context.Context, icao string) (MagVar, error) {
	if icao == "" {
		return MagVar{}, fmt.Errorf("facility: no airport")
	}
	if err := f.c.Need(ctx, MagVarHandler, Version); err != nil {
		return MagVar{}, err
	}
	var m MagVar
	err := f.c.CallExtra(ctx, MagVarHandler, map[string]string{"icao": icao}, &m, airportExtra)
	return m, err
}

// Boundaries are the airspaces within radiusM metres of lat, lon
// (DefaultRadiusM when 0), at most MaxBoundaries, each once: the sim's
// records as pkg/airspace reads them (Type the class or kind, MinAlt and
// MaxAlt the floor and ceiling, Shape the outline).
func (f Facility) Boundaries(ctx context.Context, lat, lon, radiusM float64) ([]airspace.Airspace, error) {
	if math.IsNaN(lat) || math.IsNaN(lon) || math.Abs(lat) > 90 || math.Abs(lon) > 180 || radiusM < 0 {
		return nil, fmt.Errorf("facility: position %v, %v, radius %v", lat, lon, radiusM)
	}
	if radiusM == 0 {
		radiusM = DefaultRadiusM
	}
	if err := f.c.Need(ctx, BoundariesHandler, Version); err != nil {
		return nil, err
	}
	var res struct {
		Boundaries []airspace.Airspace `json:"boundaries"`
	}
	if err := f.c.CallExtra(ctx, BoundariesHandler, map[string]float64{"lat": lat, "lon": lon, "radius": radiusM}, &res, searchExtra); err != nil {
		return nil, err
	}
	return res.Boundaries, nil
}
