//go:build windows
// +build windows

package weather

import (
	"context"
	"fmt"
	"math"
	"time"
)

// MetarHandler is the handler giving a station's METAR; MetarVersion the
// version this wrapper needs.
const (
	MetarHandler = "metar"
	MetarVersion = 1
)

// Metar is a station's METAR as the sim has it: Raw as written, and the
// sim's own decoding. A nil field is not in the METAR (WindDir nil with
// wind: variable).
type Metar struct {
	ICAO string  `json:"icao"`
	Raw  string  `json:"raw"`
	Wx   Decoded `json:"wx"`
}

// Decoded is the sim's decoding of a METAR: wind from (true degrees) and
// its speed and gust in knots, visibility in metres (10,000 with CAVOK),
// QNH in hPa, temperature and dew point in °C.
type Decoded struct {
	WindDir *float64 `json:"windDir"`
	WindKt  *float64 `json:"windKt"`
	GustKt  *float64 `json:"gustKt"`
	VisM    *float64 `json:"visM"`
	QNH     *float64 `json:"qnh"`
	TempC   *float64 `json:"tempC"`
	DewC    *float64 `json:"dewC"`
	CAVOK   bool     `json:"cavok"`
}

// metarExtra: the sim's METAR calls answer from its weather data.
const metarExtra = 2 * time.Second

// Metar is station icao's METAR.
func (w Weather) Metar(ctx context.Context, icao string) (Metar, error) {
	if icao == "" {
		return Metar{}, fmt.Errorf("weather: no station")
	}
	return w.metar(ctx, map[string]any{"icao": icao})
}

// MetarAt is the METAR of the station nearest lat, lon (degrees).
func (w Weather) MetarAt(ctx context.Context, lat, lon float64) (Metar, error) {
	if math.IsNaN(lat) || math.IsNaN(lon) || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
		return Metar{}, fmt.Errorf("weather: position %v, %v", lat, lon)
	}
	return w.metar(ctx, map[string]any{"lat": lat, "lon": lon})
}

func (w Weather) metar(ctx context.Context, req map[string]any) (Metar, error) {
	if err := w.c.Need(ctx, MetarHandler, MetarVersion); err != nil {
		return Metar{}, err
	}
	var res struct {
		ICAO string  `json:"icao"`
		Raw  string  `json:"raw"`
		Wx   Decoded `json:"wx"`
	}
	if err := w.c.CallExtra(ctx, MetarHandler, req, &res, metarExtra); err != nil {
		return Metar{}, err
	}
	return Metar{ICAO: res.ICAO, Raw: res.Raw, Wx: res.Wx}, nil
}
