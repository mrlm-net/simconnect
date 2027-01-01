package world

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/airport"
)

// The airport data overlay (Options.Overlay): a simconnect-data root whose
// <ICAO>/layout.json adds what the simulator's facility data lacks to every
// layout that enters the World, from the simulator, the disk cache
// (simcache.go), an offline file or an actuator. Only the layout in memory
// gets it: the disk cache and the dumps keep the simulator's records.
//
// Each runway end of the data is matched to the live end of the same
// number and designator; each field is merged on its own (endOverlays),
// only onto a live end without one (an offline layout.json that already
// has it is not given it twice). Turning pads only for now.

// endOverlay merges one field of data's end (primary: its primary end)
// onto an end of runway rw (onPrimary: its primary), reporting whether it
// changed rw; err: refused, left out.
type endOverlay func(icao string, rw *airport.Runway, onPrimary bool, data airport.RawRunway, primary bool) (bool, error)

// endOverlays are the fields the overlay gives a runway end.
var endOverlays = []endOverlay{overlayTurnPad}

// overlayTurnPad gives the live end the data's turning pad, through the
// check BuildLayout makes (airport.CheckTurnPads) on the live runway.
func overlayTurnPad(icao string, rw *airport.Runway, onPrimary bool, data airport.RawRunway, primary bool) (bool, error) {
	pad := data.SecondaryTurnPad
	if primary {
		pad = data.PrimaryTurnPad
	}
	live := &rw.Secondary
	if onPrimary {
		live = &rw.Primary
	}
	if pad == nil || live.TurnPad != nil {
		return false, nil
	}
	check := airport.RawRunway{
		Latitude: rw.Center.Lat, Longitude: rw.Center.Lon, Altitude: rw.Altitude,
		Heading: float32(rw.Heading), Length: float32(rw.Length), Width: float32(rw.Width),
		PrimaryNumber: rw.Primary.Number, PrimaryDesignator: int32(rw.Primary.Designator),
		SecondaryNumber: rw.Secondary.Number, SecondaryDesignator: int32(rw.Secondary.Designator),
	}
	if onPrimary {
		check.PrimaryTurnPad = pad
	} else {
		check.SecondaryTurnPad = pad
	}
	if errs := airport.CheckTurnPads(airport.RawAirport{ICAO: icao, Runways: []airport.RawRunway{check}}); len(errs) > 0 {
		return false, errors.Join(errs...)
	}
	p := *pad
	p.Polygon, p.Guide = slices.Clone(pad.Polygon), slices.Clone(pad.Guide)
	live.TurnPad = &p
	return true, nil
}

// overlayLayout is l with what root's <ICAO>/layout.json adds (the file
// above): l itself when root is "", there is no file, or it adds nothing;
// else a copy (l may already be shared through the cache).
func overlayLayout(root string, l *airport.Layout) *airport.Layout {
	if root == "" || l == nil || l.ICAO == "" {
		return l
	}
	icao := strings.ToUpper(l.ICAO)
	p := filepath.Join(root, icao, dumpLayout)
	b, err := os.ReadFile(p)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			tlog.printf("%s overlay: %v", icao, err)
		}
		return l
	}
	var data airport.RawAirport
	if err := json.Unmarshal(b, &data); err != nil {
		tlog.printf("%s overlay: %s: %v", icao, p, err)
		return l
	}
	var out *airport.Layout
	merged := 0
	for _, d := range data.Runways {
		for _, primary := range []bool{true, false} {
			num, des := d.SecondaryNumber, d.SecondaryDesignator
			if primary {
				num, des = d.PrimaryNumber, d.PrimaryDesignator
			}
			i, onPrimary, ok := findRunwayEnd(l, num, des)
			if !ok {
				continue
			}
			for _, f := range endOverlays {
				// Tried on a copy of the runway: merged only once it takes.
				rw := l.Runways[i]
				if out != nil {
					rw = out.Runways[i]
				}
				changed, err := f(icao, &rw, onPrimary, d, primary)
				if err != nil {
					tlog.printf("%s overlay: %v (left out)", icao, err)
				}
				if !changed {
					continue
				}
				if out == nil {
					c := *l
					c.Runways = slices.Clone(l.Runways)
					out = &c
				}
				out.Runways[i] = rw
				merged++
			}
		}
	}
	if out == nil {
		return l
	}
	tlog.printf("%s overlay: %d runway end fields from %s", icao, merged, p)
	return out
}

// findRunwayEnd is the runway of l with an end numbered num, designator
// des, and whether it is the primary.
func findRunwayEnd(l *airport.Layout, num, des int32) (int, bool, bool) {
	for i, rw := range l.Runways {
		switch {
		case rw.Primary.Number == num && int32(rw.Primary.Designator) == des:
			return i, true, true
		case rw.Secondary.Number == num && int32(rw.Secondary.Designator) == des:
			return i, false, true
		}
	}
	return 0, false, false
}

// overlay is l with the World's overlay (Options.Overlay).
func (s *state) overlay(l *airport.Layout) *airport.Layout {
	return overlayLayout(s.core.hooks.Overlay, l)
}

// keptLayout is icao's layout from the disk cache, with the overlay: the
// cache holds the simulator's records only.
func (s *state) keptLayout(sc *simCache, icao string) (*airport.Layout, airport.RawAirport, bool) {
	l, raw, ok := sc.layout(icao)
	if !ok {
		return l, raw, ok
	}
	return s.overlay(l), raw, true
}

// loadedLayout is a layout the simulator's loader gave (and put in the
// cache), with the overlay: put again when it adds anything.
func (s *state) loadedLayout(l *airport.Layout) *airport.Layout {
	o := s.overlay(l)
	if o != l {
		s.cache.Put(o)
	}
	return o
}
