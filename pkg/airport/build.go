package airport

import (
	"errors"
	"math"
	"strings"

	"github.com/mrlm-net/simconnect/pkg/calc"
	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// ErrNoData is returned when facility data contains no airport, e.g. for an
// unknown ICAO code.
var ErrNoData = errors.New("airport: no facility data")

// RawAirport holds undecoded facility records for one airport, in SimConnect
// list order. Its JSON form matches the dump written by cmd/airport-map.
type RawAirport struct {
	ICAO       string         `json:"icao"`
	Name       string         `json:"name"`
	Latitude   float64        `json:"lat"`
	Longitude  float64        `json:"lon"`
	Altitude   float64        `json:"alt"`
	Runways    []RawRunway    `json:"runways"`
	Parking    []RawParking   `json:"parking"`
	TaxiPoints []RawTaxiPoint `json:"taxiPoints"`
	TaxiPaths  []RawTaxiPath  `json:"taxiPaths"`
	TaxiNames  []string       `json:"taxiNames"`
	// ParkingAirlines are the airline codes assigned to parking spots, by
	// parking index (TAXI_PARKING_AIRLINE child records).
	ParkingAirlines map[int][]string `json:"parkingAirlines,omitempty"`
	// Frequencies are the FREQUENCY records (#416).
	Frequencies []RawFrequency `json:"frequencies,omitempty"`
	// Tower is the airport's tower, nil when it has none (or the data was
	// captured without it).
	Tower *RawTower `json:"tower,omitempty"`
	// TransitionAltitude and TransitionLevel: the AIRPORT record's, meters
	// (0: not given).
	TransitionAltitude float64 `json:"transitionAlt,omitempty"`
	TransitionLevel    float64 `json:"transitionLevel,omitempty"`
	// RescueStandby are the fire and rescue standby positions, set by a
	// layout builder; none: derived. Layout.RescueStandby (#1597).
	RescueStandby []RawRescueStandby `json:"rescueStandby,omitempty"`
}

// RawRescueStandby is a fire and rescue standby position: the runway end
// it serves ("" any), where and facing which way (true degrees).
type RawRescueStandby struct {
	Runway    string  `json:"runway,omitempty"`
	Latitude  float64 `json:"lat"`
	Longitude float64 `json:"lon"`
	Heading   float64 `json:"heading,omitempty"`
}

// RawFrequency is a FREQUENCY record: TYPE
// (SIMCONNECT_FACILITY_FREQUENCY_TYPE), FREQUENCY in Hz, NAME.
// RawTower is the AIRPORT record's tower (TOWER_LATITUDE, _LONGITUDE,
// _ALTITUDE), or one filled in by the data where the sim gives none: Source
// "osm" (OpenStreetMap, OSM its element such as "way/794617342", HeightM
// its tagged height, 0 when untagged); Source "" is the sim's.
type RawTower struct {
	Latitude  float64 `json:"lat"`
	Longitude float64 `json:"lon"`
	Altitude  float64 `json:"alt"`
	Source    string  `json:"source,omitempty"`
	OSM       string  `json:"osm,omitempty"`
	HeightM   float64 `json:"heightM,omitempty"`
}

type RawFrequency struct {
	Type int32  `json:"type"`
	Hz   int32  `json:"hz"`
	Name string `json:"name"`
}

// RawRunway is a RUNWAY record: LATITUDE, LONGITUDE, ALTITUDE, HEADING,
// LENGTH, WIDTH, PRIMARY_NUMBER, PRIMARY_DESIGNATOR, SECONDARY_NUMBER,
// SECONDARY_DESIGNATOR.
type RawRunway struct {
	Latitude            float64 `json:"lat"`
	Longitude           float64 `json:"lon"`
	Altitude            float64 `json:"alt"`
	Heading             float32 `json:"heading"`
	Length              float32 `json:"length"`
	Width               float32 `json:"width"`
	PrimaryNumber       int32   `json:"primaryNumber"`
	PrimaryDesignator   int32   `json:"primaryDesignator"`
	SecondaryNumber     int32   `json:"secondaryNumber"`
	SecondaryDesignator int32   `json:"secondaryDesignator"`
	// Each end's ILS (PRIMARY_ILS_ICAO, _REGION): its ident and region, ""
	// without one.
	PrimaryILS         string `json:"primaryIls,omitempty"`
	PrimaryILSRegion   string `json:"primaryIlsRegion,omitempty"`
	SecondaryILS       string `json:"secondaryIls,omitempty"`
	SecondaryILSRegion string `json:"secondaryIlsRegion,omitempty"`
	// Surface is the SURFACE (SIMCONNECT_FACILITY_RUNWAY_SURFACE_TYPE); nil
	// when not read (data captured before it was).
	Surface *int32 `json:"surface,omitempty"`
	// PrimaryDisplacedM and SecondaryDisplacedM displace each end's landing
	// threshold that many meters in from its pavement end along the
	// centreline; a take-off still starts at the pavement end. The sim does
	// not send them (data repos fill them from the AIP or OSM); 0, absent,
	// negative or not shorter than the runway: not displaced (#1560).
	PrimaryDisplacedM   float32 `json:"primaryDisplacedM,omitempty"`
	SecondaryDisplacedM float32 `json:"secondaryDisplacedM,omitempty"`
	// Declared distances per end (#1660), meters, from the AIP; the sim
	// does not send them. TakeoffStartM: the take-off roll starts that far
	// in from the end's pavement end (where entries and line-up start);
	// TORAM, ASDAM, LDAM: the take-off run, accelerate-stop and landing
	// distances available (TORA from the take-off start, LDA from the
	// landing threshold). 0 or absent: the runway's own (its length less
	// the start or the displacement); a value CheckDeclared refuses
	// (a negative start among them) is left out.
	PrimaryTakeoffStartM   float32 `json:"primaryTakeoffStartM,omitempty"`
	PrimaryTORAM           float32 `json:"primaryToraM,omitempty"`
	PrimaryASDAM           float32 `json:"primaryAsdaM,omitempty"`
	PrimaryLDAM            float32 `json:"primaryLdaM,omitempty"`
	SecondaryTakeoffStartM float32 `json:"secondaryTakeoffStartM,omitempty"`
	SecondaryTORAM         float32 `json:"secondaryToraM,omitempty"`
	SecondaryASDAM         float32 `json:"secondaryAsdaM,omitempty"`
	SecondaryLDAM          float32 `json:"secondaryLdaM,omitempty"`
	// PrimaryUse and SecondaryUse are what each end is used for (#1661,
	// RunwayEndUse): 0 or absent take-offs and landings, 1 take-offs only,
	// 2 landings only, 3 not used.
	PrimaryUse   int32 `json:"primaryUse,omitempty"`
	SecondaryUse int32 `json:"secondaryUse,omitempty"`
	// PrimaryPreferred and SecondaryPreferred mark an end as the airport's
	// preferential one (the AIP's preferred QFU or runway), from the data;
	// the sim does not send them. LimitsFor takes the ends marked as
	// PreferredRunways where KnownLimits gives none.
	PrimaryPreferred   bool `json:"primaryPreferred,omitempty"`
	SecondaryPreferred bool `json:"secondaryPreferred,omitempty"`
	// PrimaryTurnPad and SecondaryTurnPad are each end's turning pad and
	// its guide line (TurnPad), from the data; the sim does not send them.
	// nil: none, the turn round within the runway's width; one
	// CheckTurnPads refuses is left out.
	PrimaryTurnPad   *TurnPad `json:"primaryTurnPad,omitempty"`
	SecondaryTurnPad *TurnPad `json:"secondaryTurnPad,omitempty"`
}

// RawParking is a TAXI_PARKING record: NAME, SUFFIX, NUMBER, TYPE, HEADING,
// RADIUS, BIAS_X, BIAS_Z, plus an optional Label the sim does not send.
type RawParking struct {
	Name    int32   `json:"name"`
	Suffix  int32   `json:"suffix"`
	Number  uint32  `json:"number"`
	Type    int32   `json:"type"`
	Heading float32 `json:"heading"`
	Radius  float32 `json:"radius"`
	BiasX   float32 `json:"biasX"`
	BiasZ   float32 `json:"biasZ"`
	// Label is the stand's real name as free text ("H17-1", "1B A380"),
	// from data outside the sim (the AIP, OSM); "" names the stand from
	// Name, Number and Suffix. Parking.LabelText (#1556).
	Label string `json:"label,omitempty"`
	// RescueVehicles is a vehicle depot's fire and rescue vehicle count,
	// set by a layout builder; 0 not given. Parking.RescueVehicles (#1587).
	RescueVehicles int `json:"rescueVehicles,omitempty"`
	// BusStaging marks a bus staging area, set by a layout builder;
	// Parking.BusStaging (#1772).
	BusStaging bool `json:"busStaging,omitempty"`
}

// rawParkingWire is the TAXI_PARKING record as the sim sends it: all
// fields 4 bytes, so the struct matches the wire layout.
type rawParkingWire struct {
	Name    int32
	Suffix  int32
	Number  uint32
	Type    int32
	Heading float32
	Radius  float32
	BiasX   float32
	BiasZ   float32
}

// raw is the record as a RawParking, without a label.
func (w rawParkingWire) raw() RawParking {
	return RawParking{Name: w.Name, Suffix: w.Suffix, Number: w.Number, Type: w.Type,
		Heading: w.Heading, Radius: w.Radius, BiasX: w.BiasX, BiasZ: w.BiasZ}
}

// RawTaxiPoint is a TAXI_POINT record: TYPE, ORIENTATION, BIAS_X, BIAS_Z.
type RawTaxiPoint struct {
	Type        int32   `json:"type"`
	Orientation int32   `json:"orientation"`
	BiasX       float32 `json:"biasX"`
	BiasZ       float32 `json:"biasZ"`
}

// RawTaxiPath is a TAXI_PATH record: TYPE, WIDTH, RUNWAY_NUMBER,
// RUNWAY_DESIGNATOR, START, END, NAME_INDEX.
type RawTaxiPath struct {
	Type             int32   `json:"type"`
	Width            float32 `json:"width"`
	RunwayNumber     int32   `json:"runwayNumber"`
	RunwayDesignator int32   `json:"runwayDesignator"`
	Start            int32   `json:"start"`
	End              int32   `json:"end"`
	NameIndex        uint32  `json:"nameIndex"`
}

// BuildLayout decodes raw facility records into a Layout, resolving BIAS_X and
// BIAS_Z offsets to positions and computing runway thresholds. It returns
// ErrNoData when raw holds no airport.
func BuildLayout(raw RawAirport) (*Layout, error) {
	if raw.Latitude == 0 && raw.Longitude == 0 && len(raw.Runways) == 0 && len(raw.TaxiPoints) == 0 {
		return nil, ErrNoData
	}
	l := &Layout{
		ICAO:               raw.ICAO,
		Name:               raw.Name,
		Latitude:           raw.Latitude,
		Longitude:          raw.Longitude,
		Altitude:           raw.Altitude,
		TaxiNames:          append([]string(nil), raw.TaxiNames...),
		Frequencies:        frequenciesOf(raw.Frequencies),
		TransitionAltitude: raw.TransitionAltitude,
		TransitionLevel:    raw.TransitionLevel,
	}
	if t := raw.Tower; t != nil {
		l.Tower, l.TowerAltitude, l.HasTower = LatLon{Lat: t.Latitude, Lon: t.Longitude}, t.Altitude, true
		l.TowerSource, l.TowerHeightM = t.Source, t.HeightM
	}
	for _, s := range raw.RescueStandby {
		l.RescueStandby = append(l.RescueStandby, RescueStandbyPoint{
			Runway: s.Runway, Position: LatLon{Lat: s.Latitude, Lon: s.Longitude}, Heading: s.Heading,
		})
	}
	offset := func(x, z float32) LatLon {
		lat, lon := convert.OffsetToLatLon(raw.Latitude, raw.Longitude, float64(x), float64(z))
		return LatLon{Lat: lat, Lon: lon}
	}

	for i, r := range raw.Runways {
		l.Runways = append(l.Runways, buildRunway(i, r))
	}
	for i, p := range raw.Parking {
		l.Parking = append(l.Parking, Parking{
			Index:          i,
			Name:           types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME(p.Name),
			Suffix:         types.SIMCONNECT_FACILITY_TAXI_PARKING_NAME(p.Suffix),
			Number:         p.Number,
			Type:           types.SIMCONNECT_FACILITY_TAXI_PARKING_TYPE(p.Type),
			Heading:        float64(p.Heading),
			Radius:         float64(p.Radius),
			BiasX:          float64(p.BiasX),
			BiasZ:          float64(p.BiasZ),
			Position:       offset(p.BiasX, p.BiasZ),
			Airlines:       raw.ParkingAirlines[i],
			LabelText:      strings.TrimSpace(p.Label),
			RescueVehicles: max(0, p.RescueVehicles),
			BusStaging:     p.BusStaging,
		})
	}
	for i, t := range raw.TaxiPoints {
		l.TaxiPoints = append(l.TaxiPoints, TaxiPoint{
			Index:       i,
			Type:        types.SIMCONNECT_FACILITY_TAXI_POINT_TYPE(t.Type),
			Orientation: t.Orientation,
			BiasX:       float64(t.BiasX),
			BiasZ:       float64(t.BiasZ),
			Position:    offset(t.BiasX, t.BiasZ),
		})
	}
	for i, p := range raw.TaxiPaths {
		// Only runway paths carry a runway; MSFS leaves the fields
		// uninitialised on the others.
		if types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE(p.Type) != types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE_RUNWAY {
			p.RunwayNumber, p.RunwayDesignator = 0, 0
		}
		l.TaxiPaths = append(l.TaxiPaths, TaxiPath{
			Index:            i,
			Type:             types.SIMCONNECT_FACILITY_TAXI_PATH_TYPE(p.Type),
			Width:            float64(p.Width),
			RunwayNumber:     p.RunwayNumber,
			RunwayDesignator: types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR(p.RunwayDesignator),
			Start:            p.Start,
			End:              p.End,
			NameIndex:        p.NameIndex,
		})
	}
	return l, nil
}

// buildRunway computes both runway ends. HEADING is the primary direction, so
// the primary threshold lies half a length behind the centre and the secondary
// threshold half a length ahead of it.
func buildRunway(i int, r RawRunway) Runway {
	hdg := float64(r.Heading)
	half := float64(r.Length) / 2
	pLat, pLon := calc.DisplaceByHeading(r.Latitude, r.Longitude, math.Mod(hdg+180, 360), half)
	sLat, sLon := calc.DisplaceByHeading(r.Latitude, r.Longitude, hdg, half)
	pDes := types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR(r.PrimaryDesignator)
	sDes := types.SIMCONNECT_FACILITY_RUNWAY_DESIGNATOR(r.SecondaryDesignator)
	rw := Runway{
		Index:    i,
		Center:   LatLon{Lat: r.Latitude, Lon: r.Longitude},
		Altitude: r.Altitude,
		Heading:  hdg,
		Length:   float64(r.Length),
		Width:    float64(r.Width),
		Surface:  surfaceName(r.Surface),
		Hard:     hardSurface(r.Surface),
		Primary: RunwayEnd{
			Number: r.PrimaryNumber, Designator: pDes, Name: runwayEndName(r.PrimaryNumber, pDes),
			Heading: hdg, Threshold: LatLon{Lat: pLat, Lon: pLon}, DisplacedM: displacedM(r.PrimaryDisplacedM, r.Length),
			ILS: r.PrimaryILS, ILSRegion: r.PrimaryILSRegion,
		},
		Secondary: RunwayEnd{
			Number: r.SecondaryNumber, Designator: sDes, Name: runwayEndName(r.SecondaryNumber, sDes),
			Heading: math.Mod(hdg+180, 360), Threshold: LatLon{Lat: sLat, Lon: sLon}, DisplacedM: displacedM(r.SecondaryDisplacedM, r.Length),
			ILS: r.SecondaryILS, ILSRegion: r.SecondaryILSRegion,
		},
	}
	// Declared distances and use (#1660, #1661): each one refused left out.
	p, s := rawDeclared(r)
	applyDeclared(&rw.Primary, p, r.Length)
	applyDeclared(&rw.Secondary, s, r.Length)
	rw.Primary.Preferred, rw.Secondary.Preferred = r.PrimaryPreferred, r.SecondaryPreferred
	rw.Primary.TurnPad, _ = turnPad(r.PrimaryTurnPad, rw.Primary, r.Width, r.Length)
	rw.Secondary.TurnPad, _ = turnPad(r.SecondaryTurnPad, rw.Secondary, r.Width, r.Length)
	return rw
}

// displacedM is a runway end's threshold displacement in meters: m when it
// lies on the runway, 0 otherwise (none, negative or the whole length).
func displacedM(m, length float32) float64 {
	if m <= 0 || m >= length {
		return 0
	}
	return float64(m)
}
