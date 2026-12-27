package vfr

import (
	"math"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/convert"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Spawn is where to place the user aircraft: degrees, feet above sea level,
// heading true, attitude in degrees (pitch nose up positive, bank right
// positive), the airspeed in knots (0 the aircraft's cruise speed).
type Spawn struct {
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	AltFt       float64 `json:"altFt"`
	HeadingTrue float64 `json:"headingTrue"`
	PitchDeg    float64 `json:"pitchDeg,omitempty"`
	BankDeg     float64 `json:"bankDeg,omitempty"`
	AirspeedKt  float64 `json:"airspeedKt"`
	OnGround    bool    `json:"onGround,omitempty"`
}

// OnFinal is a spawn distNM out on rwy's extended centreline, on the glide
// path (GlidePathDeg through ThresholdCrossingFt over the threshold),
// heading down the runway at speedKt.
func OnFinal(rwy Runway, distNM, speedKt float64) Spawn {
	lat, lon := rwy.Along(-convert.NMToMeters(distNM), 0)
	return Spawn{Lat: lat, Lon: lon, AltFt: rwy.ElevFt + glideFt(distNM), HeadingTrue: norm360(rwy.HeadingTrue), AirspeedKt: speedKt}
}

// OnDownwind is a spawn midfield on the downwind leg of circuit p to rwy
// (abeam the runway's middle, p's width out, at circuit height), heading
// opposite to the landing direction at speedKt.
func OnDownwind(rwy Runway, p Pattern, speedKt float64) Spawn {
	p = p.withDefaults()
	lat, lon := rwy.Along(rwy.LengthM/2, p.sign()*convert.NMToMeters(p.WidthNM))
	return Spawn{Lat: lat, Lon: lon, AltFt: rwy.ElevFt + p.HeightFt, HeadingTrue: norm360(rwy.HeadingTrue + 180), AirspeedKt: speedKt}
}

// InitPosition is s as SimConnect's Initial Position: airborne (OnGround
// 0) unless s.OnGround, the airspeed rounded to knots, 0 the aircraft's
// cruise airspeed. Pitch and bank are negated, as pkg/flight's replay
// writes its pitch-up, bank-right positive samples.
func (s Spawn) InitPosition() types.SIMCONNECT_DATA_INITPOSITION {
	p := types.SIMCONNECT_DATA_INITPOSITION{
		Latitude: s.Lat, Longitude: s.Lon, Altitude: s.AltFt, Heading: s.HeadingTrue,
		Pitch: -s.PitchDeg, Bank: -s.BankDeg,
		Airspeed: types.SIMCONNECT_DATA_INITPOSITION_AIRSPEED_CRUISE,
	}
	if s.OnGround {
		p.OnGround = 1
	}
	if s.AirspeedKt > 0 {
		p.Airspeed = types.SIMCONNECT_DATA_INITPOSITION_AIRSPEED(math.Round(s.AirspeedKt))
	}
	return p
}

// PlaceClient is what Place needs of a connection (pkg/engine's Engine has
// these).
type PlaceClient interface {
	AddToDataDefinition(definitionID uint32, datumName string, unitsName string, datumType types.SIMCONNECT_DATATYPE, epsilon float32, datumID uint32) error
	ClearDataDefinition(definitionID uint32) error
	SetDataOnSimObject(definitionID uint32, objectID uint32, flags types.SIMCONNECT_DATA_SET_FLAG, arrayCount uint32, cbUnitSize uint32, data unsafe.Pointer) error
}

// DefaultPlaceDefinition is the data definition ID Place uses when given 0.
const DefaultPlaceDefinition uint32 = 0x7B80

// Place writes s as the user aircraft's Initial Position (the way
// pkg/traffic/world's PlaceUser does on the ground; airborne with OnGround
// 0 and the airspeed), on data definition defID (0:
// DefaultPlaceDefinition), cleared again after. Call it where the host
// makes its other client calls.
func Place(c PlaceClient, s Spawn, defID uint32) error {
	if defID == 0 {
		defID = DefaultPlaceDefinition
	}
	pos := s.InitPosition()
	if err := c.AddToDataDefinition(defID, "Initial Position", "", types.SIMCONNECT_DATATYPE_INITPOSITION, 0, 0); err != nil {
		return err
	}
	defer c.ClearDataDefinition(defID)
	return c.SetDataOnSimObject(defID, types.SIMCONNECT_OBJECT_ID_USER, 0, 0, uint32(unsafe.Sizeof(pos)), unsafe.Pointer(&pos))
}
