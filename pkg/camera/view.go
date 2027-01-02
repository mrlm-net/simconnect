package camera

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// Saved views: the simulator's own camera (not the add-on camera) read,
// kept as JSON and set back later, e.g. a key held to save and pressed to go
// back. What is read: CAMERA STATE, CAMERA SUBSTATE and CAMERA VIEW TYPE
// AND INDEX:0 and :1 of the user aircraft, and for the drone and the
// environment camera their place in the world (CameraGet, which answers
// without the camera taken). What is set back: CAMERA STATE, then CAMERA
// VIEW TYPE AND INDEX:1, written as INT32 with no unit, as measured live.
// The drone's place cannot be set on the simulator's own drone; View.Pose
// gives it for the add-on camera (a Director) instead.

// ViewVersion is the version of View written by Save.
const ViewVersion = 1

// ErrViewState: the view is in a camera state that cannot be set back
// (only 2 cockpit, 3 chase and 5 fixed on plane can; 4 drone and 6
// environment are ErrViewPose).
var ErrViewState = errors.New("camera view: state cannot be set back")

// ErrViewPose: the view is the drone (4) or the environment camera (6),
// whose place in the world is read but cannot be set on the simulator's
// camera; View.Pose holds it with the add-on camera.
var ErrViewPose = errors.New("camera view: a drone or environment camera's place cannot be set back on the simulator's camera")

// ErrViewVersion: the view was written by a newer or unknown version.
var ErrViewVersion = errors.New("camera view: unknown version")

// View is the simulator's camera as saved: plain data, kept as JSON
// (e.g. in a Stream Deck key's settings) and valid after a restart of the
// simulator.
type View struct {
	Version int `json:"version"`
	// State is CAMERA STATE: 2 cockpit, 3 chase, 4 drone, 5 fixed on plane,
	// 6 environment (the numbering the simulator takes, measured live).
	State int `json:"state"`
	// Substate is CAMERA SUBSTATE, kept for information; not set back.
	Substate int `json:"substate"`
	// ViewType is CAMERA VIEW TYPE AND INDEX:0, kept for information; not
	// set back.
	ViewType int `json:"viewType"`
	// ViewIndex is CAMERA VIEW TYPE AND INDEX:1, the view within the state
	// (the cockpit starts on 1, chase has only 0).
	ViewIndex int `json:"viewIndex"`
	// Free is the drone or environment camera's place, when read.
	Free *FreeView `json:"free,omitempty"`
}

// FreeView is a free camera's place in the world: where it is (meters
// above sea level), its heading (degrees true), pitch (degrees, positive
// looking down) and field of view (degrees).
type FreeView struct {
	Lat        float64 `json:"lat"`
	Lon        float64 `json:"lon"`
	AltM       float64 `json:"altM"`
	HeadingDeg float64 `json:"headingDeg"`
	PitchDeg   float64 `json:"pitchDeg"`
	FovDeg     float64 `json:"fovDeg"`
}

// Restorable reports whether Restore can set v back: nil for cockpit,
// chase and fixed on plane; ErrViewPose for the drone and the environment
// camera; ErrViewState or ErrViewVersion otherwise.
func (v View) Restorable() error {
	if v.Version < 1 || v.Version > ViewVersion {
		return fmt.Errorf("%w %d", ErrViewVersion, v.Version)
	}
	switch v.State {
	case 2, 3, 5:
		if v.ViewIndex < 0 {
			return fmt.Errorf("%w: view index %d", ErrViewState, v.ViewIndex)
		}
		return nil
	case 4, 6:
		return ErrViewPose
	}
	return fmt.Errorf("%w: state %d (2 cockpit, 3 chase, 5 fixed on plane)", ErrViewState, v.State)
}

// viewLookM is how far ahead Pose puts the point looked at.
const viewLookM = 100.0

// Pose is a free view's place as an add-on camera pose, for a Director to
// hold (Hold); false when the view has none.
func (v View) Pose() (Pose, bool) {
	f := v.Free
	if f == nil {
		return Pose{}, false
	}
	h, p := f.HeadingDeg*math.Pi/180, f.PitchDeg*math.Pi/180
	flat := viewLookM * math.Cos(p)
	const mPerDeg = 111320.0
	lat := f.Lat + flat*math.Cos(h)/mPerDeg
	lon := f.Lon + flat*math.Sin(h)/(mPerDeg*math.Cos(f.Lat*math.Pi/180))
	return Pose{Eye: At(f.Lat, f.Lon, f.AltM), Target: At(lat, lon, f.AltM-viewLookM*math.Sin(p)), FovDeg: f.FovDeg}, true
}

// ViewClient is what Views needs of a SimConnect client (*engine.Engine).
// When it can also CameraGet, a drone or environment view keeps its place.
type ViewClient interface {
	AddToDataDefinition(definitionID uint32, datumName string, unitsName string, datumType types.SIMCONNECT_DATATYPE, epsilon float32, datumID uint32) error
	RequestDataOnSimObject(requestID uint32, definitionID uint32, objectID uint32, period types.SIMCONNECT_PERIOD, flags types.SIMCONNECT_DATA_REQUEST_FLAG, origin uint32, interval uint32, limit uint32) error
	SetDataOnSimObject(definitionID uint32, objectID uint32, flags types.SIMCONNECT_DATA_SET_FLAG, arrayCount uint32, cbUnitSize uint32, data unsafe.Pointer) error
}

// viewGetter reads the camera's place (*engine.Engine).
type viewGetter interface {
	CameraGet(referential types.SIMCONNECT_POSITION_REFERENTIAL) error
}

// ViewPoseWait is how long Save waits for a free camera's place before it
// gives the view without it (Tick).
const ViewPoseWait = 2 * time.Second

// viewVars is the read definition, in its order.
type viewVars struct {
	State, Substate, ViewType, ViewIndex float64
}

// Views saves and sets back the simulator's camera. It uses the data
// definition IDs idBase (read), idBase+1 and idBase+2 (set) and the
// request ID idBase. Safe for concurrent use, but Save and Restore send to
// SimConnect: call them on the connection's goroutine, as Handle and Tick.
type Views struct {
	base uint32

	mu      sync.Mutex
	client  ViewClient
	defined bool
	// pending: a Save waiting for its answers; vars read, wantPose
	// waiting for CameraGet until poseBy.
	done     func(View, error)
	view     View
	haveVars bool
	wantPose bool
	poseBy   time.Time
	now      func() time.Time
}

// NewViews saves and sets back the camera through client.
func NewViews(client ViewClient, idBase uint32) *Views {
	return &Views{client: client, base: idBase, now: time.Now}
}

// Reset is a new connection: the definitions are made again on client
// (nil: the same), and a Save under way is dropped.
func (s *Views) Reset(client ViewClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if client != nil {
		s.client = client
	}
	s.defined, s.done, s.haveVars, s.wantPose = false, nil, false, false
}

// define makes the definitions, once per connection. s.mu held.
func (s *Views) define() error {
	if s.defined {
		return nil
	}
	c := s.client
	for i, name := range []string{"CAMERA STATE", "CAMERA SUBSTATE", "CAMERA VIEW TYPE AND INDEX:0", "CAMERA VIEW TYPE AND INDEX:1"} {
		if err := c.AddToDataDefinition(s.base, name, "number", types.SIMCONNECT_DATATYPE_FLOAT64, 0, uint32(i)); err != nil {
			return err
		}
	}
	if err := c.AddToDataDefinition(s.base+1, "CAMERA STATE", "", types.SIMCONNECT_DATATYPE_INT32, 0, 0); err != nil {
		return err
	}
	if err := c.AddToDataDefinition(s.base+2, "CAMERA VIEW TYPE AND INDEX:1", "", types.SIMCONNECT_DATATYPE_INT32, 0, 0); err != nil {
		return err
	}
	s.defined = true
	return nil
}

// Save reads the camera; done hears the view (from Handle or Tick), with
// ErrViewState when its state cannot be set back (the view is given all
// the same). A Save under way is replaced.
func (s *Views) Save(done func(View, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.define(); err != nil {
		return err
	}
	s.done, s.haveVars, s.wantPose, s.view = nil, false, false, View{}
	if err := s.client.RequestDataOnSimObject(s.base, s.base, types.SIMCONNECT_OBJECT_ID_USER, types.SIMCONNECT_PERIOD_ONCE, 0, 0, 0, 0); err != nil {
		return err
	}
	s.done = done
	return nil
}

// Handle takes the answers to Save: the camera's SimVars and, for a free
// camera, its place.
func (s *Views) Handle(msg engine.Message) bool {
	if msg.SIMCONNECT_RECV == nil {
		return false
	}
	switch types.SIMCONNECT_RECV_ID(msg.DwID) {
	case types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA:
		d := msg.AsSimObjectData()
		if uint32(d.DwRequestID) != s.base || uint32(d.DwDefineID) != s.base {
			return false
		}
		vars := *engine.CastDataAs[viewVars](&d.DwData)
		s.mu.Lock()
		if s.done == nil || s.haveVars {
			s.mu.Unlock()
			return true
		}
		s.haveVars = true
		s.view = View{Version: ViewVersion, State: int(vars.State), Substate: int(vars.Substate), ViewType: int(vars.ViewType), ViewIndex: int(vars.ViewIndex)}
		if g, ok := s.client.(viewGetter); ok && (s.view.State == 4 || s.view.State == 6) {
			if g.CameraGet(types.SIMCONNECT_POSITION_REFERENTIAL_WORLD) == nil {
				s.wantPose, s.poseBy = true, s.now().Add(ViewPoseWait)
				s.mu.Unlock()
				return true
			}
		}
		s.finish()
		return true
	case types.SIMCONNECT_RECV_ID_CAMERA_DATA:
		c, ok := msg.AsCameraData()
		s.mu.Lock()
		if !ok || !s.wantPose || s.done == nil {
			s.mu.Unlock()
			return false
		}
		// The members are not in their names' order (live, 2026-10-03):
		// Bank is the heading, Pitch the pitch (down positive).
		s.view.Free = &FreeView{Lat: c.Position.X, Lon: c.Position.Y, AltM: c.Position.Z,
			HeadingDeg: math.Mod(float64(c.Pbh.Bank)+360, 360), PitchDeg: float64(c.Pbh.Pitch), FovDeg: c.Fov * 180 / math.Pi}
		s.finish()
		return true
	}
	return false
}

// Tick gives a view whose free camera's place did not come within
// ViewPoseWait without it.
func (s *Views) Tick(now time.Time) {
	s.mu.Lock()
	if s.done == nil || !s.wantPose || now.Before(s.poseBy) {
		s.mu.Unlock()
		return
	}
	s.finish()
}

// finish hands the view to done and unlocks s.mu.
func (s *Views) finish() {
	done, v := s.done, s.view
	s.done, s.haveVars, s.wantPose = nil, false, false
	s.mu.Unlock()
	var err error
	if e := v.Restorable(); e != nil && !errors.Is(e, ErrViewPose) {
		err = e
	}
	done(v, err)
}

// Restore sets the simulator's camera back to v: its state, then its view
// index. Nothing is written when v cannot be set back (Restorable). Give
// the add-on camera back first (Director.Release).
func (s *Views) Restore(v View) error {
	if err := v.Restorable(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.define(); err != nil {
		return err
	}
	state, index := int32(v.State), int32(v.ViewIndex)
	if err := s.client.SetDataOnSimObject(s.base+1, types.SIMCONNECT_OBJECT_ID_USER, 0, 1, uint32(unsafe.Sizeof(state)), unsafe.Pointer(&state)); err != nil {
		return err
	}
	return s.client.SetDataOnSimObject(s.base+2, types.SIMCONNECT_OBJECT_ID_USER, 0, 1, uint32(unsafe.Sizeof(index)), unsafe.Pointer(&index))
}
