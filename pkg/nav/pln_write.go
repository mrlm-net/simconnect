package nav

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
)

// PLN writes p as an MSFS flight plan file (.pln), the way ReadPLN reads
// one back: the title, rules, route type, cruise altitude, departure and
// destination (their positions the first and last waypoint's) and every
// waypoint with its type ("User" when empty), ICAO ident and region, position,
// altitude and airway. Procedures and runways are not written (FlightPlan.PLN
// writes a planned IFR flight's). A waypoint id's double quotes are dropped.
// For a route of user points, such as a VFR flight's.
func (p *PLNPlan) PLN() ([]byte, error) {
	if len(p.Waypoints) == 0 {
		return nil, fmt.Errorf("nav: empty flight plan")
	}
	first, last := p.Waypoints[0], p.Waypoints[len(p.Waypoints)-1]
	rules := p.Rules
	if rules == "" {
		rules = "VFR"
	}
	doc := plnDocument{Type: "AceXML", Version: "1,1", Descr: "AceXML Document", FlightPlan: plnFlightPlan{
		Title:             p.Title,
		FPType:            rules,
		RouteType:         p.RouteType,
		CruisingAlt:       strconv.FormatFloat(p.CruiseFt, 'f', -1, 64),
		DepartureID:       p.Departure,
		DepartureLLA:      FormatLLA(first.Position, first.AltFt),
		DestinationID:     p.Destination,
		DestinationLLA:    FormatLLA(last.Position, last.AltFt),
		Descr:             p.Title,
		DeparturePosition: p.DeparturePosition,
		DepartureName:     p.Departure,
		DestinationName:   p.Destination,
		AppVersion:        plnAppVersion{Major: plnAppVersionMajor, Build: plnAppVersionBuild},
	}}
	for _, w := range p.Waypoints {
		t := w.Type
		if t == "" {
			t = "User"
		}
		id := strings.ReplaceAll(w.ID, `"`, "") // the attribute is written with " unescaped below
		pw := plnWaypoint{ID: id, Type: t, WorldPosition: FormatLLA(w.Position, w.AltFt), ATCAirway: w.Airway}
		if w.Ident != "" {
			pw.ICAO = &plnICAO{Region: w.Region, Ident: w.Ident}
		}
		doc.FlightPlan.Waypoints = append(doc.FlightPlan.Waypoints, pw)
	}
	b, err := xml.MarshalIndent(doc, "", "    ")
	if err != nil {
		return nil, err
	}
	// As FlightPlan.PLN: the coordinates' ' and " written as they are.
	b = bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("&#39;"), []byte("'")), []byte("&#34;"), []byte(`"`))
	return append([]byte(xml.Header), append(b, '\n')...), nil
}
