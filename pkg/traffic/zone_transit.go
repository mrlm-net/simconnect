package traffic

import (
	"fmt"
	"strings"
)

// A VFR flight crossing a control zone (the counterpart of the zone calls
// in vfr_zone.go), worded as CAP 413 (1 July 2026) 6.71 "Clearance to
// enter Control Zones (CTR)" and 9.8 (a glider's transit on a track):
//
//	Greenfield Approach, G-ABCD, request Traffic Service and zone transit
//	G-ABCD, Greenfield Approach, pass your message
//	G-ABCD, Cessna 172, from Seaton to Borton, overhead Selden, altitude
//	  2500 feet Wessex 998 hectopascals, estimating Hampton 03, request
//	  Traffic Service and zone transit
//	G-CD, remain outside controlled airspace, expect joining clearance at
//	  45. Time is 40 — Wilco, G-CD
//	G-ABCD, cleared to cross the Greenfield Zone, routing via Hampton and
//	  Littletown, VFR not above altitude 2500 feet Greenfield QNH 1002 —
//	  read back in full
//	G-CD, report at Hampton (ReportAt) … G-CD, overhead Littletown (AtPoint)
//	G-CD, Roger, leaving controlled airspace, Traffic Service, Portland 1000
//	  — Traffic Service, Portland 1000, G-CD
//
// The details call follows CAP 413 6.75 (call sign, type, departure,
// destination, position, level, intentions), with the flight rules, which
// its note asks for on crossings of class C, D and E airspace.
const (
	IntentPilotZoneTransit Intent = "pilot_zone_transit"          // pilot: request zone transit [with the details]
	IntentPassYourMessage  Intent = "pass_your_message"           // controller: (station), pass your message
	IntentZoneTransit      Intent = "zone_transit"                // controller: cleared to cross the zone
	IntentRemainOutside    Intent = "remain_outside"              // controller: remain outside controlled airspace [expect …]
	IntentLeavingCAS       Intent = "leaving_controlled_airspace" // controller: roger, leaving controlled airspace [service, pressure]
)

// Zone transit parameters.
const (
	ParamZone     = "zone"     // the zone as said: "Greenfield Zone"
	ParamRouting  = "routing"  // a transit's points as said: "Hampton and Littletown"
	ParamTrack    = "track"    // a transit on a track, as said: "southerly"
	ParamQNHOf    = "qnhOf"    // whose QNH is given: "Greenfield"
	ParamTime     = "time"     // a time check, minutes past the hour: "40"
	ParamService  = "service"  // an ATS outside controlled airspace: "Traffic Service"
	ParamPressure = "pressure" // a regional pressure setting as said: "Portland 1000"
)

// TransitRequest is what a VFR flight passes when asking to cross a zone,
// each as said; "" leaves it out.
type TransitRequest struct {
	Type     string // "Cessna 172"
	From, To string // departure and destination: "Seaton", "Borton"
	Position string // "overhead Selden", "10 miles north of Kladno"
	Level    string // "altitude 2500 feet"
	Pressure string // the setting the level is on: "Wessex 998 hectopascals"
	Estimate string // the next point and its time: "Hampton 03"
	Service  string // an ATS asked for with it: "Traffic Service"
	// Via are the points to cross by: "request zone transit via Hampton
	// and Littletown". Not CAP 413's request wording (its examples ask
	// for the transit alone, or "on a southerly track"); the words are the
	// clearance's routing.
	Via []string
}

// RequestZoneTransit is a VFR flight's request to cross a zone. With only
// the station it is the first call: "Greenfield Approach, OKABC, request
// zone transit"; with a position or level it is the details call, said
// after "pass your message" (station "") or at once: "OKABC, Cessna 172,
// from Seaton to Borton, overhead Selden, altitude 2500 feet Wessex 998
// hectopascals, VFR, estimating Hampton 03, request zone transit".
func RequestZoneTransit(pos Position, station, cs string, r TransitRequest) Transmission {
	parts := []string{cs}
	if station != "" {
		parts = []string{station, cs}
	}
	if r.Type != "" {
		parts = append(parts, r.Type)
	}
	switch {
	case r.From != "" && r.To != "":
		parts = append(parts, "from "+r.From+" to "+r.To)
	case r.From != "":
		parts = append(parts, "from "+r.From)
	case r.To != "":
		parts = append(parts, "to "+r.To)
	}
	if r.Position != "" {
		parts = append(parts, r.Position)
	}
	if lv := strings.TrimSpace(r.Level + " " + r.Pressure); lv != "" {
		parts = append(parts, lv)
	}
	if r.Position != "" || r.Level != "" {
		parts = append(parts, "VFR")
	}
	if r.Estimate != "" {
		parts = append(parts, "estimating "+r.Estimate)
	}
	req := "request zone transit"
	if r.Service != "" {
		req = "request " + r.Service + " and zone transit"
	}
	if len(r.Via) > 0 {
		req += " via " + andList(r.Via)
	}
	parts = append(parts, req)
	p := map[string]string{ParamStation: station, ParamType: r.Type, ParamPosition: r.Position, ParamLevel: r.Level,
		ParamPressure: r.Pressure, ParamService: r.Service, ParamRouting: andList(r.Via)}
	return pilotTx(pos, cs, IntentPilotZoneTransit, p, strings.Join(parts, ", "))
}

// PassYourMessage answers a first call: "OKABC, Greenfield Approach, pass
// your message" (CAP 413 3.28, 6.71; station "" leaves it out).
func PassYourMessage(pos Position, cs, station string) Transmission {
	text := cs + ", pass your message"
	if station != "" {
		text = cs + ", " + station + ", pass your message"
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentPassYourMessage, Params: map[string]string{ParamStation: station}, Text: text}
}

// ZoneTransit is a zone transit clearance (CAP 413 6.71, 9.8).
type ZoneTransit struct {
	Zone  string   // as said: "Greenfield Zone"
	Via   []string // the points routed by: "Hampton", "Littletown"
	Track string   // with no Via, the track held: "southerly"
	MaxFt float64  // VFR not above this altitude, feet; 0 none said
	QNHOf string   // whose QNH: "Greenfield"; "" "QNH" alone
	QNH   string   // hPa: "1002"; "" none said
	// Squawk and ReportAt join the clearance to the squawk and "report
	// at" CAP 413 6.71 gives as calls of their own (as VFRDeparture joins
	// its squawk); "" none.
	Squawk   string
	ReportAt string
}

// ZoneTransitClearance is the controller's clearance to cross the zone:
// "OKABC, cleared to cross the Greenfield Zone, routing via Hampton and
// Littletown, VFR not above altitude 2500 feet, Greenfield QNH 1002",
// read back in full (Readback), the squawk and pressure checked
// (CheckReadback).
func ZoneTransitClearance(pos Position, cs string, z ZoneTransit) Transmission {
	p := map[string]string{ParamZone: z.Zone, ParamRouting: andList(z.Via), ParamQNHOf: z.QNHOf, ParamQNH: z.QNH,
		ParamSquawk: z.Squawk, ParamFix: z.ReportAt}
	if len(z.Via) == 0 {
		p[ParamTrack] = z.Track
	}
	if z.MaxFt > 0 {
		p[ParamLevel] = fmt.Sprintf("altitude %.0f feet", z.MaxFt)
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentZoneTransit, Params: p, Text: cs + ", " + zoneTransitSaid(p, false)}
}

// zoneTransitSaid is the clearance from its parameters, as the controller
// says it or (rb) as the crew reads it back: "wilco" for the report.
func zoneTransitSaid(p map[string]string, rb bool) string {
	zone := "the zone"
	if p[ParamZone] != "" {
		zone = "the " + p[ParamZone]
	}
	parts := []string{"cleared to cross " + zone}
	switch {
	case p[ParamRouting] != "":
		parts = append(parts, "routing via "+p[ParamRouting])
	case p[ParamTrack] != "":
		parts = append(parts, "on a "+p[ParamTrack]+" track")
	}
	vfr := "VFR"
	if p[ParamLevel] != "" {
		vfr += " not above " + p[ParamLevel]
	}
	parts = append(parts, vfr)
	if p[ParamQNH] != "" {
		parts = append(parts, strings.TrimSpace(p[ParamQNHOf]+" QNH "+p[ParamQNH]))
	}
	if p[ParamSquawk] != "" {
		parts = append(parts, "squawk "+p[ParamSquawk])
	}
	if p[ParamFix] != "" {
		if rb {
			parts = append(parts, "wilco")
		} else {
			parts = append(parts, "report at "+p[ParamFix])
		}
	}
	return strings.Join(parts, ", ")
}

// RemainOutside holds a flight out of the zone for now: "OKABC, remain
// outside controlled airspace, expect joining clearance at 45, time is
// 40" (CAP 413 6.71; expect and now are minutes past the hour, "" leaves
// them out: 7.4 omits them where an expected time is not practicable),
// answered "Wilco, OKABC" as in 6.71.
func RemainOutside(pos Position, cs, expect, now string) Transmission {
	text := cs + ", remain outside controlled airspace"
	if expect != "" {
		text += ", expect joining clearance at " + expect
	}
	if now != "" {
		text += ", time is " + now
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentRemainOutside, Params: map[string]string{ParamExpect: expect, ParamTime: now}, Text: text}
}

// LeavingControlledAirspace answers a transit's report at its exit point:
// "OKABC, roger, leaving controlled airspace, Traffic Service, Portland
// 1000" (CAP 413 6.71), the service kept and the regional pressure
// setting given, each "" when not; read back are those two ("Traffic
// Service, Portland 1000, OKABC"), nothing without them. To send it to
// another frequency use FrequencyChangeApproved or ContactFIS.
func LeavingControlledAirspace(pos Position, cs, service, pressure string) Transmission {
	parts := []string{cs, "roger, leaving controlled airspace"}
	for _, s := range []string{service, pressure} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return Transmission{Position: pos, Callsign: cs, Intent: IntentLeavingCAS, Params: map[string]string{ParamService: service, ParamPressure: pressure},
		Text: strings.Join(parts, ", ")}
}

// zoneTransitReadback is the readback of the zone transit calls; ok false
// for the others and for a "leaving controlled airspace" with nothing to
// read back.
func zoneTransitReadback(t Transmission) (string, bool) {
	p := t.Params
	switch t.Intent {
	case IntentZoneTransit:
		return capital(zoneTransitSaid(p, true)), true
	case IntentRemainOutside:
		return "Wilco", true
	case IntentLeavingCAS:
		var parts []string
		for _, s := range []string{p[ParamService], p[ParamPressure]} {
			if s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", "), len(parts) > 0
	}
	return "", false
}

// andList is names as said: "A", "A and B", "A, B and C".
func andList(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
