package camera

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

type viewWrite struct {
	def uint32
	val int32
}

type fakeViewClient struct {
	defs     map[uint32][]string
	requests int
	writes   []viewWrite
	gets     int
}

func (f *fakeViewClient) AddToDataDefinition(def uint32, name, _ string, _ types.SIMCONNECT_DATATYPE, _ float32, _ uint32) error {
	if f.defs == nil {
		f.defs = map[uint32][]string{}
	}
	f.defs[def] = append(f.defs[def], name)
	return nil
}

func (f *fakeViewClient) RequestDataOnSimObject(uint32, uint32, uint32, types.SIMCONNECT_PERIOD, types.SIMCONNECT_DATA_REQUEST_FLAG, uint32, uint32, uint32) error {
	f.requests++
	return nil
}

func (f *fakeViewClient) SetDataOnSimObject(def, _ uint32, _ types.SIMCONNECT_DATA_SET_FLAG, _, _ uint32, data unsafe.Pointer) error {
	f.writes = append(f.writes, viewWrite{def, *(*int32)(data)})
	return nil
}

// fakeViewGetter can also read the camera's place.
type fakeViewGetter struct{ fakeViewClient }

func (f *fakeViewGetter) CameraGet(types.SIMCONNECT_POSITION_REFERENTIAL) error { f.gets++; return nil }

// viewVarsMessage is the answer to Save's request.
func viewVarsMessage(id uint32, vals ...float64) (engine.Message, []byte) {
	var d types.SIMCONNECT_RECV_SIMOBJECT_DATA
	off := int(unsafe.Offsetof(d.DwData))
	buf := make([]byte, off+len(vals)*8)
	h := (*types.SIMCONNECT_RECV_SIMOBJECT_DATA)(unsafe.Pointer(&buf[0]))
	h.DwID = types.DWORD(types.SIMCONNECT_RECV_ID_SIMOBJECT_DATA)
	h.DwRequestID, h.DwDefineID = types.DWORD(id), types.DWORD(id)
	copy(unsafe.Slice((*float64)(unsafe.Pointer(&buf[off])), len(vals)), vals)
	return engine.Message{SIMCONNECT_RECV: &h.SIMCONNECT_RECV, Size: uint32(len(buf))}, buf
}

// cameraDataMessage is a CameraGet answer.
func cameraDataMessage(c types.SIMCONNECT_DATA_CAMERA) (engine.Message, []byte) {
	buf := make([]byte, 12+types.SimConnectCameraDataSize)
	b := c.Bytes()
	copy(buf[12:], b[:])
	h := (*types.SIMCONNECT_RECV)(unsafe.Pointer(&buf[0]))
	h.DwSize, h.DwID = types.DWORD(len(buf)), types.DWORD(types.SIMCONNECT_RECV_ID_CAMERA_DATA)
	return engine.Message{SIMCONNECT_RECV: h, Size: uint32(len(buf))}, buf
}

// A cockpit view saved, kept as JSON, and set back: the state, then the
// view index, as INT32 writes on their own definitions.
func TestViewSaveRestore(t *testing.T) {
	f := &fakeViewClient{}
	s := NewViews(f, 900)
	var got View
	var gotErr error
	heard := 0
	if err := s.Save(func(v View, err error) { got, gotErr = v, err; heard++ }); err != nil {
		t.Fatal(err)
	}
	if f.requests != 1 || len(f.defs[900]) != 4 || f.defs[901][0] != "CAMERA STATE" || f.defs[902][0] != "CAMERA VIEW TYPE AND INDEX:1" {
		t.Fatalf("definitions %v, requests %d", f.defs, f.requests)
	}
	msg, buf := viewVarsMessage(900, 2, 1, 1, 3)
	if !s.Handle(msg) || heard != 1 || gotErr != nil {
		t.Fatalf("heard %d err %v", heard, gotErr)
	}
	_ = buf
	if got != (View{Version: ViewVersion, State: 2, Substate: 1, ViewType: 1, ViewIndex: 3}) {
		t.Fatalf("view %+v", got)
	}
	js, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	// After a restart: a new connection, the view from its JSON.
	var back View
	if err := json.Unmarshal(js, &back); err != nil {
		t.Fatal(err)
	}
	g := &fakeViewClient{}
	s2 := NewViews(g, 900)
	if err := s2.Restore(back); err != nil {
		t.Fatal(err)
	}
	if len(g.writes) != 2 || g.writes[0] != (viewWrite{901, 2}) || g.writes[1] != (viewWrite{902, 3}) {
		t.Fatalf("writes %+v", g.writes)
	}
	// Defined once per connection.
	if err := s2.Restore(back); err != nil || len(g.defs[901]) != 1 {
		t.Errorf("defined again: %v %v", g.defs, err)
	}
}

// A state that cannot be set back is said at Save and refused at Restore,
// with nothing written; a newer version is refused too.
func TestViewUnsupported(t *testing.T) {
	f := &fakeViewClient{}
	s := NewViews(f, 900)
	var gotErr error
	var got View
	s.Save(func(v View, err error) { got, gotErr = v, err })
	msg, buf := viewVarsMessage(900, 12, 0, 0, 0)
	s.Handle(msg)
	_ = buf
	if !errors.Is(gotErr, ErrViewState) || got.State != 12 {
		t.Fatalf("save: %+v %v", got, gotErr)
	}
	if err := s.Restore(got); !errors.Is(err, ErrViewState) || len(f.writes) != 0 {
		t.Errorf("restore: %v, writes %v", err, f.writes)
	}
	if err := s.Restore(View{Version: ViewVersion + 1, State: 2}); !errors.Is(err, ErrViewVersion) {
		t.Errorf("version: %v", err)
	}
	if err := s.Restore(View{State: 2}); !errors.Is(err, ErrViewVersion) {
		t.Errorf("no version: %v", err)
	}
}

// The drone keeps its place (CameraGet, heading in Bank, pitch down
// positive) and survives JSON, but is not set back on the simulator's
// camera: Pose holds it with the add-on camera.
func TestViewDrone(t *testing.T) {
	f := &fakeViewGetter{}
	s := NewViews(f, 900)
	var got View
	var gotErr error
	heard := 0
	s.Save(func(v View, err error) { got, gotErr = v, err; heard++ })
	msg, buf := viewVarsMessage(900, 4, 0, 0, 0)
	s.Handle(msg)
	_ = buf
	if heard != 0 || f.gets != 1 {
		t.Fatalf("heard %d before the place, gets %d", heard, f.gets)
	}
	cm, cbuf := cameraDataMessage(types.SIMCONNECT_DATA_CAMERA{
		Position: types.SIMCONNECT_DATA_XYZ{X: 50.1, Y: 14.26, Z: 450},
		Pbh:      types.CameraPBH{Pitch: 10, Bank: -90, Heading: 0},
		Fov:      60 * math.Pi / 180,
	})
	if !s.Handle(cm) || heard != 1 || gotErr != nil {
		t.Fatalf("heard %d err %v", heard, gotErr)
	}
	_ = cbuf
	fr := got.Free
	if fr == nil || fr.Lat != 50.1 || fr.Lon != 14.26 || fr.AltM != 450 || fr.HeadingDeg != 270 || fr.PitchDeg != 10 || math.Abs(fr.FovDeg-60) > 1e-6 {
		t.Fatalf("free %+v", fr)
	}
	js, _ := json.Marshal(got)
	var back View
	json.Unmarshal(js, &back)
	if err := s.Restore(back); !errors.Is(err, ErrViewPose) || len(f.writes) != 0 {
		t.Fatalf("restore: %v, writes %v", err, f.writes)
	}
	p, ok := back.Pose()
	if !ok || p.Eye.Lat != 50.1 || p.Target.Lon >= 14.26 || math.Abs(p.Target.Lat-50.1) > 1e-6 || p.Target.AltM >= 450 || p.FovDeg != fr.FovDeg {
		t.Errorf("pose %+v", p)
	}
	if _, ok := (View{Version: 1, State: 2}).Pose(); ok {
		t.Error("a cockpit view has no pose")
	}
}

// A place that does not come is waited for ViewPoseWait, then the view is
// given without it.
func TestViewPoseTimeout(t *testing.T) {
	f := &fakeViewGetter{}
	s := NewViews(f, 900)
	now := time.Now()
	s.now = func() time.Time { return now }
	heard := 0
	var got View
	s.Save(func(v View, err error) { got = v; heard++ })
	msg, buf := viewVarsMessage(900, 6, 0, 0, 0)
	s.Handle(msg)
	_ = buf
	s.Tick(now.Add(ViewPoseWait / 2))
	if heard != 0 {
		t.Fatal("given too soon")
	}
	s.Tick(now.Add(ViewPoseWait))
	if heard != 1 || got.State != 6 || got.Free != nil {
		t.Errorf("heard %d %+v", heard, got)
	}
}
