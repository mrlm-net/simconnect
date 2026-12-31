// The types here build on every system, for packages
// that use them off Windows too (pkg/flight in the Linux traffic director);
// the rest of the package is Windows only.

package systems

// The aircraft's class (State.Class): an airliner (business jets
// included), a light aircraft, a helicopter; "" not known.
const (
	ClassAirliner   = "airliner"
	ClassGA         = "ga"
	ClassHelicopter = "helicopter"
)

// VSpeeds are a type's operating speeds (knots indicated) from its
// handbook, for a pilot flying it (pkg/pilot's light aircraft flying);
// 0 not given. Source says the document, its revision and sections.
type VSpeeds struct {
	Source string `json:"source,omitempty"`
	// VR: the rotation (the nose wheel lifted); VX, VY: the best angle and
	// best rate of climb at sea level; CruiseClimbMin/Max: the normal
	// en-route climb, flaps up, at sea level.
	VR             float64 `json:"vr,omitempty"`
	VX             float64 `json:"vx,omitempty"`
	VY             float64 `json:"vy,omitempty"`
	CruiseClimbMin float64 `json:"cruiseClimbMin,omitempty"`
	CruiseClimbMax float64 `json:"cruiseClimbMax,omitempty"`
	// The normal approach, flaps up and landing flaps (Min to Max).
	ApproachFlapsUpMin   float64 `json:"approachFlapsUpMin,omitempty"`
	ApproachFlapsUpMax   float64 `json:"approachFlapsUpMax,omitempty"`
	ApproachFlapsFullMin float64 `json:"approachFlapsFullMin,omitempty"`
	ApproachFlapsFullMax float64 `json:"approachFlapsFullMax,omitempty"`
	// BestGlide: the maximum glide, flaps up; VNO the maximum structural
	// cruising speed; VNE never exceed.
	BestGlide float64 `json:"bestGlide,omitempty"`
	VNO       float64 `json:"vno,omitempty"`
	VNE       float64 `json:"vne,omitempty"`
	// VFE: the maximum flap extended speed by flap detent as said
	// (Profile.FlapDetents: "10", "20", "30").
	VFE map[string]float64 `json:"vfe,omitempty"`
}
