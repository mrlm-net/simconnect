package world

import (
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// departureCtl is what the World asks of a departure's controller
// (traffic.TaxiController): the line between the decisions and the
// simulator side, where a remote actuator's proxy can stand in (#710).
type departureCtl interface {
	Occupies() (airport.Occupied, bool)
	PushArea() (airport.Occupied, bool)
	AvoidOccupied(occ []airport.Occupied) bool
	ClimbTo(pos airport.LatLon, altFt, ft float64) error
	ClimbExpedited(pos airport.LatLon, altFt, ft, throughFt float64) error
	RunwayNext() bool
	SetPushbackAt(at time.Time) bool
	DelayPushback(d time.Duration) bool
	ClearPushback()
	FacesOut() bool
	ClearToTaxi()
	ClearUpTo(node airport.NodeID) error
	TaxiInForce(node airport.NodeID) bool
	Cancel() error
	HoldPosition() error
	AbortTakeoff() error
	CancelTakeoffClearance() error
	ChangeEntry(entry string) error
	TaxiVia(via []airport.NodeID) error
	ChangeRunway(runway, entry string, departure []airport.NavPoint) error
	ClearForTakeoff() error
	ClearPushbackFacing(dir string) error
	ClearStartUp()
	Cleared(action string) bool
	ClearToCross()
	ClearToLineUp()
	LineUpClearedAt() time.Time
	HoldLineUp(who string)
	HoldAtStopBar(node airport.NodeID) error
	ClearStopBar()
	HoldBoarding(on bool)
	ClimbPlan(pos airport.LatLon) []traffic.RoutePoint
	ClimbRoute(pos airport.LatLon) []airport.LatLon
	DepartureRoute() []airport.NavPoint
	LineUpLeft() time.Duration
	LineUpAtHold() time.Duration
	RollToEnd() time.Duration
	Backtracks() bool
	LimitClimb(ft float64) bool
	TurnAfterDeparture(t traffic.DepartureTurn) bool
	DirectTo(pos airport.LatLon, altFt, kts float64, fix airport.LatLon) error
	FlyHeading(pos airport.LatLon, altFt, kts, heading, trueDeg float64) (traffic.Vector, error)
	FlyHeadingTurn(pos airport.LatLon, altFt, kts, heading, trueDeg float64, turn string) (traffic.Vector, error)
	AssignSpeed(pos airport.LatLon, altFt, kts float64) error
	Expedite(on bool)
	Handle(msg engine.Message) bool
	HoldPushback(on bool)
	PushFacingSaid() string
	Reroute(route []traffic.RoutePoint) error
	Route() *airport.Route
	Sequence() []traffic.SequenceStep
	State() traffic.TaxiState
}

// arrivalCtl is what the World asks of an arrival's controller
// (traffic.ArrivalController), as departureCtl.
type arrivalCtl interface {
	Sequence() []traffic.SequenceStep
	AvoidOccupied(occ []airport.Occupied) bool
	AbsorbDelay(delay time.Duration) (traffic.Absorption, error)
	AbsorbWithin(delay time.Duration, withinNM float64) (traffic.Absorption, error)
	CanLoseTime() bool
	AnotherCircuit() (time.Duration, error)
	Cancel() error
	ChangeRunway(runway string, procedure, missed []airport.NavPoint) error
	ChangeStand(parking int) error
	CircuitFixes() []airport.NavPoint
	ClearToCross()
	ClearToTaxi()
	SetHoldForClearance(hold bool)
	HoldAtStopBar(node airport.NodeID) error
	ClearStopBar()
	ClearUpTo(node airport.NodeID) error
	VacateAt(x airport.RunwayExit) error
	ExitsAhead() []airport.RunwayExit
	TaxiInForce(node airport.NodeID) bool
	DirectToJoin() error
	DescendTo(altFt float64) error
	DescendExpedited(fromFt, altFt, throughFt, kts float64) error
	ClimbExpedited(fromFt, altFt, throughFt, kts float64) error
	DirectTo(p airport.LatLon) (string, traffic.Vector, error)
	DirectToFix(name string) (string, error)
	DeviateVia(via []airport.LatLon, rejoin string) error
	FlyHeading(trueDeg float64) (traffic.Vector, error)
	FlyHeadingTurn(trueDeg float64, turn string) (traffic.Vector, error)
	FixesAhead() []string
	JoinFinal(p airport.LatLon) (float64, traffic.Vector, error)
	AssignSpeed(kts float64) (float64, error)
	BaseDue() bool
	CircuitFinalNM() float64
	HoldDownwind() bool
	EnterHold(h traffic.Hold, altFt float64) (traffic.HoldEntry, error)
	Expedite(on bool)
	GoAround() error
	SetGoAroundStreams(routes [][]airport.LatLon)
	SetGoAroundOvershootFt(ft float64)
	Handle(msg engine.Message) bool
	HoldAltitude(altFt float64) error
	HoldFix(minFromThresholdNM float64) (traffic.Hold, bool)
	Holding() (traffic.Hold, float64, bool)
	HoldPosition() error
	InterceptHeading() (float64, bool)
	InterceptOnHeading(hdg float64) bool
	LeaveHold() error
	Orbit() (time.Duration, error)
	Plan() *traffic.ArrivalPlan
	TaxiInWay() []airport.LatLon
	ProcedurePlan() []traffic.RoutePoint
	ProcedureRoute() []airport.LatLon
	CircuitFinal() bool
	OnDownwind() bool
	OnBase() bool
	OnCrosswind() bool
	SetCircuitExtendMax(nm float64)
	ProcedureCorners() []airport.LatLon
	ReduceToFinalSpeed() (time.Duration, error)
	Shortcut(maxSaveNM float64, keep []string) (string, float64, error)
	State() traffic.ArrivalState
	StopDescent(altFt, forNM float64) error
	TouchAndGosLeft() int
	TurningFinal() bool
	VectorDue() (traffic.Vector, bool)
	DogLegOnFinal(delay time.Duration) (traffic.Absorption, traffic.Vector, error)
	FinalVectorDue() (traffic.Vector, bool)
	DogLegOnFinalBack(delay time.Duration, backNM float64) (traffic.Absorption, traffic.Vector, error)
	CancelDogLeg() bool
}

// wayOffCalls is an actuator arrival's way-off planning as a director calls
// it (#1655, remote_wayoff.go): a step put in place can't cross the wire,
// so the director numbers it and names what it was searched with. An error
// is a call lost, never "none clear".
type wayOffCalls interface {
	CheckWayOff(occ []airport.Occupied) (bool, error)
	SearchWayOff(step uint64, parking int, occ []airport.Occupied) (bool, error)
	TakeWayOff(step uint64, parking int, occ []airport.Occupied) (bool, error)
}

var (
	_ departureCtl = (*traffic.TaxiController)(nil)
	_ arrivalCtl   = (*traffic.ArrivalController)(nil)
	_              = time.Second
	_ engine.Message
)
