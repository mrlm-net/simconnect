package nav

import (
	"fmt"
	"math"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/calc"
)

// VFR flight plans (FlightPlanRequest.Rules RulesVFR): direct, or through
// the visual reporting points the data has for the airports
// (airport.VFRFor), with no SID, STAR, approach or airway, at a VFR
// cruising altitude above the ground known along the way and, where it
// can, below the controlled airspace over it.
//
// The cruising altitude follows the direction of flight: the table of
// cruising levels in CAP 493 (Manual of Air Traffic Services Part 1,
// section 1 chapter 2, table 5, 31 October 2025) gives FL30, 50, 70 … for
// a magnetic track less than 180° and FL40, 60, 80 … from 180° to 360°;
// VFR flights cruise 500 ft above those (FL35, 55 … and FL45, 65 …), the
// common convention as LevelRule has it, not checked here against a read
// source (an estimate). The scheme of the departure's country is
// LevelRuleFor's. CAP 493 (section 1 chapter 2, 5.2(2)) asks for the
// table above 3,000 ft amsl outside controlled airspace, and its note 7
// lets a UK VFR flight above 3,000 ft amsl fly other levels: where the
// rule starts is a state's, so VFROptions.LevelRuleFromAGLFt sets it
// (0: the rule always).

// Flight rules (FlightPlanRequest.Rules).
const (
	RulesIFR = "IFR"
	RulesVFR = "VFR"
)

// PointUser is the waypoint kind of a visual reporting point (a user
// waypoint in a .pln).
const PointUser = "U"

// VFR planning parameters.
const (
	// DefaultVFRTerrainMarginFt is how far above the highest ground known
	// along the way a VFR plan cruises at least (VFROptions.MarginFt 0).
	// An estimate, not from a source.
	DefaultVFRTerrainMarginFt = 1000.0
	// VFRCeilingBufferFt: a VFR plan keeps this far below the base of the
	// controlled airspace over the way (VFROptions.CeilingFt). An
	// estimate, not from a source.
	VFRCeilingBufferFt = 500.0
	// VFRPointRadiusNM: a reporting point farther than this from its
	// airport is not flown through. An estimate.
	VFRPointRadiusNM = 30.0
)

// IsVFR reports whether rules names VFR (any case).
func IsVFR(rules string) bool { return strings.EqualFold(strings.TrimSpace(rules), RulesVFR) }

// VFROptions are what a VFR plan is planned with, each optional.
type VFROptions struct {
	// TerrainFt is the highest ground or obstacle along the way the host
	// knows, feet above sea level. The plan has no terrain data of its own:
	// without it, the highest ground it knows is the two airports'.
	TerrainFt float64 `json:"terrainFt,omitempty"`
	// MarginFt is how far above that the plan cruises at least; 0
	// DefaultVFRTerrainMarginFt.
	MarginFt float64 `json:"marginFt,omitempty"`
	// CeilingFt is the base of the controlled airspace over the way
	// (classes B to D: a clearance to enter), feet above sea level, and
	// CeilingName its name; 0 none known. The plan cruises at least
	// VFRCeilingBufferFt below it, off the level rule if need be, when
	// that is still above the terrain; else it keeps the safe level and
	// says in Notes that a clearance is needed.
	CeilingFt   float64 `json:"ceilingFt,omitempty"`
	CeilingName string  `json:"ceilingName,omitempty"`
	// LevelRuleFromAGLFt: a plan whose lowest safe altitude (rounded up to
	// 500 ft) is less than this above the highest ground cruises there,
	// without the level rule (many states apply it only above 3,000 ft:
	// 3000); 0 the level rule always.
	LevelRuleFromAGLFt float64 `json:"levelRuleFromAGLFt,omitempty"`
	// NoReportingPoints plans direct even where the airports have visual
	// reporting points.
	NoReportingPoints bool `json:"noReportingPoints,omitempty"`
}

// planVFR plans a VFR flight (Plan with Rules RulesVFR): from the
// departure runway (or airport), out through the departure's reporting
// point nearest the arrival, in through the arrival's nearest the
// departure (each within VFRPointRadiusNM of its airport, and both left
// out when they stretch the way by more than EnrouteMaxStretch), to the
// arrival runway; direct where the data has none. The player's CruiseFL is
// flown as given (noted when it is not a VFR level for the track); SID,
// STAR, approach and Route are not used (noted).
func planVFR(req FlightPlanRequest) (*FlightPlan, error) {
	depPos, depElev := req.Departure.reference()
	arrPos, arrElev := req.Arrival.reference()
	if depPos == (airport.LatLon{}) {
		return nil, fmt.Errorf("%w: %s", ErrNoAirport, req.Departure.ICAO)
	}
	if arrPos == (airport.LatLon{}) {
		return nil, fmt.Errorf("%w: %s", ErrNoAirport, req.Arrival.ICAO)
	}
	perf := PerformanceFor(req.Type)
	fp := &FlightPlan{Request: req, Rules: RulesVFR, Performance: perf}
	for _, c := range []struct{ what, v string }{{"SID", req.SID}, {"STAR", req.STAR}, {"approach", req.Approach}, {"route", req.Route}} {
		if strings.TrimSpace(c.v) != "" {
			fp.note(fmt.Sprintf("%s %s is not flown: a VFR plan has none", c.what, c.v))
		}
	}

	depRwy, depEnd, _, depOK, err := pickRunway(req.Departure, req.DepartureRunway, req.DepWeather, req.DepLimits, true)
	if err != nil {
		return nil, err
	}
	arrRwy, arrEnd, _, arrOK, err := pickRunway(req.Arrival, req.ArrivalRunway, req.ArrWeather, req.ArrLimits, false)
	if err != nil {
		return nil, err
	}
	fp.DepartureRunway, fp.ArrivalRunway = depRwy, arrRwy
	start := Waypoint{Ident: strings.ToUpper(req.Departure.ICAO), Kind: PointAirport, Position: depPos, Phase: PhaseEnroute}
	if depOK {
		start = Waypoint{Ident: "RW" + depEnd.Name, Kind: PointRunway, Position: depEnd.Threshold, Phase: PhaseEnroute}
		depElev = runwayAltitude(req.Departure.Layout, depEnd.Name, depElev)
	}
	end := Waypoint{Ident: strings.ToUpper(req.Arrival.ICAO), Kind: PointAirport, Position: arrPos, Phase: PhaseEnroute, Airway: Direct}
	if arrOK {
		end = Waypoint{Ident: "RW" + arrEnd.Name, Kind: PointRunway, Position: arrEnd.LandingThreshold(), Phase: PhaseEnroute, Airway: Direct}
		arrElev = runwayAltitude(req.Arrival.Layout, arrEnd.Name, arrElev)
	}

	wps := []Waypoint{start}
	if !req.VFR.NoReportingPoints {
		wps = append(wps, vfrPointsBetween(req.Departure.ICAO, depPos, req.Arrival.ICAO, arrPos)...)
	}
	wps = dedupeWaypoints(append(wps, end))
	for i := 1; i < len(wps); i++ {
		wps[i].DistanceNM = wps[i-1].DistanceNM + dist(wps[i-1].Position, wps[i].Position)
	}
	fp.DistanceNM = wps[len(wps)-1].DistanceNM
	parts := []string{Direct}
	for _, w := range wps[1 : len(wps)-1] {
		parts = append(parts, w.Ident, Direct)
	}
	fp.Route = strings.Join(parts[:max(1, len(parts)-1)], " ")

	magVar := 0.0
	if p := req.Departure.Procedures; p != nil {
		magVar = p.MagVar
	} else if p := req.Arrival.Procedures; p != nil {
		magVar = p.MagVar
	}
	fp.MagneticTrack = math.Mod(calc.BearingDegrees(depPos.Lat, depPos.Lon, arrPos.Lat, arrPos.Lon)+magVar+720, 360)
	depFt, arrFt := depElev*feetPerMeter, arrElev*feetPerMeter
	cruiseFt := fp.vfrCruiseFt(LevelRuleFor(req.Departure.ICAO), depFt, arrFt)
	fp.CruiseFL = int(math.Round(cruiseFt / 100))
	fp.profileAndFuel(wps, perf, cruiseFt, depFt, arrFt)
	return fp, nil
}

// vfrCruiseFt is the VFR plan's cruising altitude (planVFR), feet.
func (fp *FlightPlan) vfrCruiseFt(rule LevelRule, depFt, arrFt float64) float64 {
	o, track := fp.Request.VFR, fp.MagneticTrack
	groundFt := math.Max(math.Max(depFt, arrFt), o.TerrainFt)
	margin := o.MarginFt
	if margin <= 0 {
		margin = DefaultVFRTerrainMarginFt
	}
	safeFt := groundFt + margin
	if fl := fp.Request.CruiseFL; fl > 0 {
		if !rule.Valid(fl, track, true) {
			fp.note(fmt.Sprintf("%d ft is not a VFR cruising level for magnetic track %03.0f°", fl*100, track))
		}
		if float64(fl*100) < safeFt {
			fp.note(fmt.Sprintf("%d ft is below the safe altitude %.0f ft", fl*100, safeFt))
		}
		return float64(fl * 100)
	}
	lowFt := math.Ceil(safeFt/500) * 500
	cruiseFt := lowFt
	switch fl := rule.Above(int(math.Ceil(safeFt/100)), track, true); {
	case o.LevelRuleFromAGLFt > 0 && lowFt < groundFt+o.LevelRuleFromAGLFt:
		fp.note(fmt.Sprintf("%.0f ft is less than %.0f ft above the ground: the level rule not applied", lowFt, o.LevelRuleFromAGLFt))
	case fl == 0:
		fp.note(fmt.Sprintf("no VFR cruising level above the safe altitude %.0f ft", safeFt))
	default:
		cruiseFt = float64(fl * 100)
	}
	if o.CeilingFt > 0 && cruiseFt > o.CeilingFt-VFRCeilingBufferFt {
		name := o.CeilingName
		if name == "" {
			name = "the controlled airspace"
		}
		if below := math.Floor((o.CeilingFt-VFRCeilingBufferFt)/500) * 500; below >= safeFt {
			fp.note(fmt.Sprintf("%.0f ft: below %s from %.0f ft, the level rule not applied", below, name, o.CeilingFt))
			return below
		}
		fp.note(fmt.Sprintf("%s from %.0f ft is too low above the safe altitude %.0f ft: a clearance to enter it is needed", name, o.CeilingFt, safeFt))
	}
	return cruiseFt
}

// vfrPointsBetween are the reporting points a VFR flight dep → arr flies
// through (planVFR): the departure's entry and exit point nearest the
// arrival, the arrival's nearest the departure; none when they stretch the
// way by more than EnrouteMaxStretch.
func vfrPointsBetween(dep string, depPos airport.LatLon, arr string, arrPos airport.LatLon) []Waypoint {
	var out []Waypoint
	add := func(icao string, at, toward airport.LatLon) {
		v, ok := airport.VFRFor(icao)
		if !ok {
			return
		}
		p, ok := v.EntryNearest(toward)
		if !ok || dist(at, p.Position) > VFRPointRadiusNM {
			return
		}
		out = append(out, Waypoint{Ident: strings.ToUpper(p.Name), Kind: PointUser, Position: p.Position, Airway: Direct, Phase: PhaseEnroute})
	}
	add(dep, depPos, arrPos)
	add(arr, arrPos, depPos)
	via, from := 0.0, depPos
	for _, w := range out {
		via += dist(from, w.Position)
		from = w.Position
	}
	via += dist(from, arrPos)
	if direct := dist(depPos, arrPos); direct > 0 && via > EnrouteMaxStretch*direct {
		return nil
	}
	return out
}
