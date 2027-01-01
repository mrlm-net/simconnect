package airport

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// LatLon is a WGS84 position in decimal degrees.
type LatLon struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// Layout is the ground layout of one airport.
//
// Slices are indexed by SimConnect list index: TaxiPoints[i].Index == i, and
// likewise for Runways, Parking and TaxiPaths. TaxiPath.NameIndex indexes
// TaxiNames.
type Layout struct {
	ICAO       string      `json:"icao"`
	Name       string      `json:"name"`
	Latitude   float64     `json:"lat"` // airport reference point
	Longitude  float64     `json:"lon"`
	Altitude   float64     `json:"alt"` // meters MSL
	Runways    []Runway    `json:"runways"`
	Parking    []Parking   `json:"parking"`
	TaxiPoints []TaxiPoint `json:"taxiPoints"`
	TaxiPaths  []TaxiPath  `json:"taxiPaths"`
	TaxiNames  []string    `json:"taxiNames"`
	// Frequencies are the airport's radio frequencies (#416).
	Frequencies []Frequency `json:"frequencies,omitempty"`
	// Tower is the airport's tower and TowerAltitude the ground there in
	// meters MSL (TOWER_ALTITUDE: LKPR 359 m, the airport 364 m), not the
	// cab; HasTower false when the airport has none.
	Tower         LatLon  `json:"tower,omitempty"`
	TowerAltitude float64 `json:"towerAlt,omitempty"`
	HasTower      bool    `json:"hasTower,omitempty"`
	// TowerSource is where Tower comes from: "" the sim, "osm"
	// OpenStreetMap (simconnect-data fills it where the sim has none).
	// TowerHeightM is the tower's height when the source tags one, else 0.
	TowerSource  string  `json:"towerSource,omitempty"`
	TowerHeightM float64 `json:"towerHeightM,omitempty"`
	// TransitionAltitude and TransitionLevel are the scenery's, meters (0:
	// not given; LimitsFor takes the altitude where no published value is
	// known).
	TransitionAltitude float64 `json:"transitionAlt,omitempty"`
	TransitionLevel    float64 `json:"transitionLevel,omitempty"`
	// RescueStandby are the fire and rescue standby positions a layout
	// builder gives (#1597); none (the zero value): they are derived from
	// the runway's holding positions.
	RescueStandby []RescueStandbyPoint `json:"rescueStandby,omitempty"`
}

// RescueStandbyPoint is a pre-planned standby position for fire and
// rescue vehicles: Runway is the runway end it serves ("" any), Position
// where the vehicle waits and Heading the way it faces (true degrees).
type RescueStandbyPoint struct {
	Runway   string  `json:"runway,omitempty"`
	Position LatLon  `json:"position"`
	Heading  float64 `json:"heading,omitempty"`
}

// RescueStandbyFor are the layout's standby positions for runwayEnd: those
// given for it or for any runway end.
func (l *Layout) RescueStandbyFor(runwayEnd string) []RescueStandbyPoint {
	want := normalizeRunwayEnd(runwayEnd)
	var out []RescueStandbyPoint
	for _, p := range l.RescueStandby {
		if p.Runway == "" || normalizeRunwayEnd(p.Runway) == want {
			out = append(out, p)
		}
	}
	return out
}

// Runway is a runway with both of its ends.
type Runway struct {
	Index    int     `json:"index"`
	Center   LatLon  `json:"center"`
	Altitude float64 `json:"alt"`     // meters MSL
	Heading  float64 `json:"heading"` // degrees true, in the direction of the primary end
	Length   float64 `json:"length"`  // meters
	Width    float64 `json:"width"`   // meters
	// Surface is what it is made of ("concrete", "asphalt", "grass",
	// "gravel", "water", …; "" not known), Hard whether it is paved:
	// concrete, asphalt, bitumen, macadam, tarmac, brick.
	Surface   string    `json:"surface,omitempty"`
	Hard      bool      `json:"hard,omitempty"`
	Primary   RunwayEnd `json:"primary"`
	Secondary RunwayEnd `json:"secondary"`
}

// Name returns the runway name, e.g. "06/24" or "09L/27R".
func (r Runway) Name() string { return r.Primary.Name + "/" + r.Secondary.Name }

// RunwayEnd is one direction of a runway.
type RunwayEnd struct {
	Number     int32                                       `json:"number"` // 1–36, or 37–44 for N, NE, E, SE, S, SW, W, NW
	Designator types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR `json:"designator"`
	Name       string                                      `json:"name"`    // e.g. "06", "27R", "N"
	Heading    float64                                     `json:"heading"` // degrees true, take-off/landing direction
	// Threshold is the start of the runway surface in this direction: where
	// a take-off roll starts (TORA from the pavement end) and what the runway
	// geometry is measured from. A landing uses LandingThreshold.
	Threshold LatLon `json:"threshold"`
	// DisplacedM is how far the landing threshold is displaced in from
	// Threshold along Heading, in meters; 0 when not displaced (#1560).
	DisplacedM float64 `json:"displacedM,omitempty"`
	// TakeoffStartM is how far in from Threshold a take-off roll starts
	// (TakeoffStart); TORAM, ASDAM and LDAM are the declared take-off run,
	// accelerate-stop and landing distances available. 0: not declared, the
	// runway's own (TORA, ASDA, LandingDistance) (#1660).
	TakeoffStartM float64 `json:"takeoffStartM,omitempty"`
	TORAM         float64 `json:"toraM,omitempty"`
	ASDAM         float64 `json:"asdaM,omitempty"`
	LDAM          float64 `json:"ldaM,omitempty"`
	// Use is what the end is used for: take-offs and landings (0), or only
	// one, or neither (#1661; ForTakeoff, ForLanding).
	Use RunwayEndUse `json:"use,omitempty"`
	// Preferred: the airport's preferential end, as the data marks it
	// (RawRunway.PrimaryPreferred); LimitsFor lists it in PreferredRunways.
	Preferred bool `json:"preferred,omitempty"`
	// ILS is the ident of the end's ILS and ILSRegion its region (the
	// facility's VOR record has the frequency), "" without one.
	ILS       string `json:"ils,omitempty"`
	ILSRegion string `json:"ilsRegion,omitempty"`
	// Lights are the end's aerodrome lighting systems as the airport data
	// has them (#1765); nil when the data says nothing about them (the
	// layouts from the simulator's facility data today: its runway
	// APPROACH_LIGHTS and VASI records and runway light flags are not
	// loaded).
	Lights *RunwayLights `json:"lights,omitempty"`
	// TurnPad is the end's turning pad as the data has it (RawRunway
	// PrimaryTurnPad, SecondaryTurnPad); nil none.
	TurnPad *TurnPad `json:"turnPad,omitempty"`
}

// RunwayLights are a runway end's lighting systems (Annex 14, Volume I,
// Chapter 5.3: approach lighting, visual approach slope indicators, runway
// edge, centre line and touchdown zone lights), each nil when not fitted.
type RunwayLights struct {
	Edge          *LightSystem `json:"edge,omitempty"`
	Centreline    *LightSystem `json:"centreline,omitempty"`
	TouchdownZone *LightSystem `json:"touchdownZone,omitempty"`
	Approach      *LightSystem `json:"approach,omitempty"`
	// PAPI: the visual approach slope indicator, a PAPI or a VASI.
	PAPI *LightSystem `json:"papi,omitempty"`
}

// LightSystem is one lighting system as fitted: Steps is how many
// intensity steps its control has as the data gives them, 0 on/off only.
type LightSystem struct {
	Steps int `json:"steps,omitempty"`
}

// LandingThreshold is where a landing on this end crosses the threshold:
// Threshold, or DisplacedM further along Heading when the threshold is
// displaced. The final approach, glide path, aim point and landing distance
// are measured from it; a take-off still starts at Threshold.
func (e RunwayEnd) LandingThreshold() LatLon {
	if e.DisplacedM <= 0 {
		return e.Threshold
	}
	lat, lon := calc.DisplaceByHeading(e.Threshold.Lat, e.Threshold.Lon, e.Heading, e.DisplacedM)
	return LatLon{Lat: lat, Lon: lon}
}

// Parking is a parking spot (gate, ramp or dock).
type Parking struct {
	Index    int                                         `json:"index"`
	Name     types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME `json:"name"`
	Suffix   types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME `json:"suffix"`
	Number   uint32                                      `json:"number"`
	Type     types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE `json:"type"`
	Heading  float64                                     `json:"heading"` // degrees true
	Radius   float64                                     `json:"radius"`  // meters
	BiasX    float64                                     `json:"biasX"`   // meters east of the airport reference point
	BiasZ    float64                                     `json:"biasZ"`   // meters north of the airport reference point
	Position LatLon                                      `json:"position"`
	// Airlines are the codes of the airlines the stand is assigned to (ICAO
	// or IATA, as the scenery defines them); empty for any airline.
	Airlines []string `json:"airlines,omitempty"`
	// LabelText is the stand's real name as free text ("H17-1", "FDX6",
	// "1B A380"), for stands whose name does not fit Name, Number and
	// Suffix; "" (the sim's data) names the stand from those. Label
	// returns it when set (#1556).
	LabelText string `json:"label,omitempty"`
	// RescueVehicles makes a vehicle depot a fire station: the number of
	// rescue and firefighting vehicles it sends to a crash or fire (a
	// layout builder sets it, e.g. from the airport's RFF category). 0 is
	// not given: with no station given, the old default crew is sent
	// (#1587). FireStations lists the depots that have one.
	RescueVehicles int `json:"rescueVehicles,omitempty"`
	// BusStaging makes a parking a bus staging area: apron buses wait there
	// between trips when they have no stop (#1772). BusStagings lists them.
	BusStaging bool `json:"busStaging,omitempty"`
}

// FireStations are the vehicle depots with a RescueVehicles count, by
// parking index; none when the layout gives no count (#1587).
func (l *Layout) FireStations() []int {
	var out []int
	for _, i := range l.VehicleDepots() {
		if l.Parking[i].RescueVehicles > 0 {
			out = append(out, i)
		}
	}
	return out
}

// Label returns the parking spot's short name as shown to pilots and said
// on the radio: LabelText when set, else ComposedLabel ("C22", "S22",
// "22"). Labels are not guaranteed to be unique within an airport.
func (p Parking) Label() string {
	if s := strings.TrimSpace(p.LabelText); s != "" {
		return s
	}
	return p.ComposedLabel()
}

// ComposedLabel returns the name made of the sim's parking fields: a gate
// letter or compass prefix, the number and a suffix letter, e.g. "C22",
// "S22", "22"; the name the sim and add-ons such as GSX use, whatever
// LabelText says.
func (p Parking) ComposedLabel() string {
	return parkingPrefix(p.Name) + strconv.FormatUint(uint64(p.Number), 10) + gateLetter(p.Suffix)
}

// IsGate reports whether the spot is a gate (GATE_SMALL, GATE_MEDIUM,
// GATE_HEAVY or GATE_EXTRA).
func (p Parking) IsGate() bool {
	switch p.Type {
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_SMALL,
		types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_MEDIUM,
		types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_HEAVY,
		types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE_GATE_EXTRA:
		return true
	}
	return false
}

// TaxiPoint is a node of the taxi network.
type TaxiPoint struct {
	Index       int                                       `json:"index"`
	Type        types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE `json:"type"`
	Orientation int32                                     `json:"orientation"`
	BiasX       float64                                   `json:"biasX"`
	BiasZ       float64                                   `json:"biasZ"`
	Position    LatLon                                    `json:"position"`
}

// IsHoldShort reports whether the point is a runway hold-short position,
// including ILS hold-shorts and the NO_DRAW variants without painted markings.
func (t TaxiPoint) IsHoldShort() bool {
	switch t.Type {
	case types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_HOLD_SHORT,
		types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_ILS_HOLD_SHORT,
		types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_HOLD_SHORT_NO_DRAW,
		types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_ILS_HOLD_SHORT_NO_DRAW:
		return true
	}
	return false
}

// IsILSHoldShort reports whether the point is an ILS critical area hold-short.
func (t TaxiPoint) IsILSHoldShort() bool {
	return t.Type == types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_ILS_HOLD_SHORT ||
		t.Type == types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE_ILS_HOLD_SHORT_NO_DRAW
}

// TaxiPath is an edge of the taxi network between two taxi points, or between
// a taxi point and a parking spot for PARKING paths.
type TaxiPath struct {
	Index            int                                         `json:"index"`
	Type             types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE    `json:"type"`
	Width            float64                                     `json:"width"` // meters
	RunwayNumber     int32                                       `json:"runwayNumber"`
	RunwayDesignator types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR `json:"runwayDesignator"`
	// Start is a taxi point index.
	Start int32 `json:"start"`
	// End is a taxi point index, or a parking index when Type is PARKING.
	End       int32  `json:"end"`
	NameIndex uint32 `json:"nameIndex"`
	// CentrelineLights: the path has taxiway centre line lights (the
	// facility's CENTER_LINE_LIGHTED, #1765); false when the data says
	// nothing (the layouts today do not carry it).
	CentrelineLights bool `json:"centrelineLights,omitempty"`
}

// EndsAtParking reports whether End is a parking index rather than a taxi
// point index.
func (p TaxiPath) EndsAtParking() bool {
	return p.Type == types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_PARKING
}

// PathName returns the taxiway name of a path, or "" when it has none.
func (l *Layout) PathName(p TaxiPath) string {
	if int(p.NameIndex) < len(l.TaxiNames) {
		return l.TaxiNames[p.NameIndex]
	}
	return ""
}

// PathEndpoints resolves a path's START and END to positions. ok is false when
// an index is out of range.
func (l *Layout) PathEndpoints(p TaxiPath) (start, end LatLon, ok bool) {
	if p.Start < 0 || int(p.Start) >= len(l.TaxiPoints) || p.End < 0 {
		return start, end, false
	}
	start = l.TaxiPoints[p.Start].Position
	if p.EndsAtParking() {
		if int(p.End) >= len(l.Parking) {
			return start, end, false
		}
		return start, l.Parking[p.End].Position, true
	}
	if int(p.End) >= len(l.TaxiPoints) {
		return start, end, false
	}
	return start, l.TaxiPoints[p.End].Position, true
}

// ParkingByLabel returns every parking spot whose Label matches label,
// ignoring case. When none does, the spots whose ComposedLabel matches: a
// stand with a LabelText is still found by the sim's name for it (a GSX
// gate, an older saved name).
func (l *Layout) ParkingByLabel(label string) []Parking {
	var out []Parking
	for _, p := range l.Parking {
		if strings.EqualFold(p.Label(), label) {
			out = append(out, p)
		}
	}
	if out != nil {
		return out
	}
	for _, p := range l.Parking {
		if strings.TrimSpace(p.LabelText) != "" && strings.EqualFold(p.ComposedLabel(), label) {
			out = append(out, p)
		}
	}
	return out
}

// RunwayEnd finds a runway end by name, e.g. "24", "06", "6" or "RW27R".
func (l *Layout) RunwayEnd(name string) (Runway, RunwayEnd, bool) {
	want := normalizeRunwayEnd(name)
	for _, r := range l.Runways {
		if r.Primary.Name == want {
			return r, r.Primary, true
		}
		if r.Secondary.Name == want {
			return r, r.Secondary, true
		}
	}
	return Runway{}, RunwayEnd{}, false
}

// HoldShortPoints returns every hold-short taxi point.
func (l *Layout) HoldShortPoints() []TaxiPoint {
	var out []TaxiPoint
	for _, t := range l.TaxiPoints {
		if t.IsHoldShort() {
			out = append(out, t)
		}
	}
	return out
}

// runwayEndName formats a RUNWAY_NUMBER and RUNWAY_DESIGNATOR, e.g. "06",
// "27R", "NE".
func runwayEndName(number int32, designator types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR) string {
	var n string
	switch {
	case number >= 1 && number <= 36:
		n = fmt.Sprintf("%02d", number)
	case number >= 37 && number <= 44:
		n = [...]string{"N", "NE", "E", "SE", "S", "SW", "W", "NW"}[number-37]
	default:
		n = "?"
	}
	switch designator {
	case types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR_LEFT:
		n += "L"
	case types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR_RIGHT:
		n += "R"
	case types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR_CENTER:
		n += "C"
	case types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR_WATER:
		n += "W"
	case types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR_A:
		n += "A"
	case types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR_B:
		n += "B"
	}
	return n
}

// normalizeRunwayEnd turns user input such as "rw6l" or "6" into "06L".
func normalizeRunwayEnd(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(s, "RWY"), "RW")) // "RW 24" too (#51)
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 1 {
		s = "0" + s
	}
	return s
}

// parkingPrefix maps a parking NAME to the label prefix pilots see.
func parkingPrefix(n types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME) string {
	switch n {
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_N_PARKING:
		return "N"
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_NE_PARKING:
		return "NE"
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_E_PARKING:
		return "E"
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_SE_PARKING:
		return "SE"
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_S_PARKING:
		return "S"
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_SW_PARKING:
		return "SW"
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_W_PARKING:
		return "W"
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_NW_PARKING:
		return "NW"
	case types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_DOCK:
		return "D"
	}
	return gateLetter(n)
}

// gateLetter returns "A"–"Z" for GATE_A–GATE_Z and "" otherwise.
func gateLetter(n types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME) string {
	if n >= types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_GATE_A && n <= types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_GATE_A+25 {
		return string(rune('A' + int(n-types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME_GATE_A)))
	}
	return ""
}
