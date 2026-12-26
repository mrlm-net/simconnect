package world

import (
	"math"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/jetway"
)

// jetBackend is what the World asks of a jetway backend: the helpers
// (jetway.Helpers) or our own bridges (jetway.Own, through ownBackend).
type jetBackend interface {
	jetway.Service
	Dockable(icao string) []int
	DockAs(icao string, stand int, model, title string) error
	Filling(icao string) bool
	GateRecord(icao string, stand int, docks, aways int)
	HasJetway(icao string, stand int) bool
	HelperFor(model string) string
	Jetways(icao string) []int
	Learn(icao string, stand int, helper string, docked bool)
	SetCrowded(icao string, near map[int][]int)
	Since(icao string, stand int) time.Time
	TitleFor(icao string, stand int, model, title string) string
	Types() []string
}

var _ jetBackend = (*jetway.Helpers)(nil)

// ownBackend is our own bridges (#572) as a jetBackend: every bridge
// docks (no gate reservations, no every-other-gate limit), and what only
// the helpers have (helper models, lessons, crowded gates) is none.
type ownBackend struct{ *jetway.Own }

func (b ownBackend) Dockable(icao string) []int { return b.Jetways(icao) }
func (b ownBackend) DockAs(icao string, stand int, model, _ string) error {
	return b.Dock(icao, stand, model)
}
func (ownBackend) Filling(string) bool                         { return false }
func (ownBackend) GateRecord(string, int, int, int)            {}
func (ownBackend) HelperFor(string) string                     { return "" }
func (ownBackend) Learn(string, int, string, bool)             {}
func (ownBackend) SetCrowded(string, map[int][]int)            {}
func (ownBackend) TitleFor(string, int, string, string) string { return "" }
func (ownBackend) Types() []string                             { return nil }

// ownJetways: the bridges of our own by airport, when the host gives them
// (SetOwnJetways); nil, the helpers.
var ownJetways struct {
	mu    sync.Mutex
	gates func(icao string) []jetway.OwnGate
	title string
	table OwnJetwayTable
}

// SetOwnJetways has our traffic board through bridges of our own (#572)
// instead of the simulator's docked by helpers: gates gives each
// airport's bridges (where their rotundas stand, their rest heading and
// rig; a gate with a Label is put on the stand of that label), title the
// bridge SimObject's container title ("" "MyCrew Jetway"). The scenery's
// own bridges are the host's to remove (a scenery package excluding
// them). Jetways are still switched on with SetJetways. nil gates: the
// helpers again. Set while connected, the bridges in use (ours or the
// helpers) are taken away and the new ones made at the next tick.
func (w *World) SetOwnJetways(gates func(icao string) []jetway.OwnGate, title string) {
	ownJetways.mu.Lock()
	ownJetways.gates, ownJetways.title = gates, title
	ownJetways.mu.Unlock()
	w.st.mu.Lock()
	cc := w.st.control
	w.st.mu.Unlock()
	if cc == nil {
		return
	}
	cc.releaseJetways()
	cc.jw.mu.Lock()
	cc.jw.svc = nil
	cc.jw.mu.Unlock()
}

// OwnJetwayTable is a table of our own bridges by airport, as POST
// /api/jetways/own takes it: each gate's stand by Label.
type OwnJetwayTable struct {
	Title    string                      `json:"title,omitempty"`
	Airports map[string][]jetway.OwnGate `json:"airports"`
}

// SetOwnJetwayTable is SetOwnJetways from a table; no airports, the
// helpers again.
func (w *World) SetOwnJetwayTable(t OwnJetwayTable) {
	ownJetways.mu.Lock()
	ownJetways.table = t
	ownJetways.mu.Unlock()
	if len(t.Airports) == 0 {
		w.SetOwnJetways(nil, "")
		return
	}
	w.SetOwnJetways(func(icao string) []jetway.OwnGate { return t.Airports[icao] }, t.Title)
}

// OwnJetwayTable is the table last set (SetOwnJetwayTable).
func (w *World) OwnJetwayTable() OwnJetwayTable {
	ownJetways.mu.Lock()
	defer ownJetways.mu.Unlock()
	return ownJetways.table
}

// ownGatesOn is icao's gates with each Label put on its stand; a label
// the layout has not, the gate left out.
func (cc *controlCenter) ownGatesOn(icao string, gates []jetway.OwnGate) []jetway.OwnGate {
	var l *airport.Layout
	if cc.layout != nil {
		l, _ = cc.layout(icao)
	}
	out := make([]jetway.OwnGate, 0, len(gates))
	for _, g := range gates {
		if g.Label != "" {
			if l == nil {
				cc.core.log.printf("jetway %s %s: no layout for the stand label", icao, g.Label)
				continue
			}
			s, err := l.ParkingIndex(g.Label)
			if err != nil {
				cc.core.log.printf("jetway %s %s: %v", icao, g.Label, err)
				continue
			}
			g.Stand = s
		}
		out = append(out, g)
	}
	return out
}

// ownBridges is our own bridges' backend, when the host gave them.
func (cc *controlCenter) ownBridges() jetBackend {
	ownJetways.mu.Lock()
	gates, title := ownJetways.gates, ownJetways.title
	ownJetways.mu.Unlock()
	if gates == nil {
		return nil
	}
	return ownBackend{jetway.NewOwn(cc.client, jetway.OwnOptions{Title: title, Gates: func(icao string) []jetway.OwnGate { return cc.ownGatesOn(icao, gates(icao)) }, DoorAt: cc.ownDoorAt,
		RequestBase: cc.core.libIDs().puppetReq + 1000, DefineID: cc.core.libIDs().puppetReq + 1000, Log: cc.core.log.printf})}
}

// ownDoorAt is the jetway door of our aircraft parked on icao's stand:
// its model's interactive_point.0 from where the aircraft stands, and its
// height at rest; false when the model's door, or its height, is not
// known.
func (cc *controlCenter) ownDoorAt(icao string, stand int, _ string) (jetway.OwnDoor, bool) {
	cc.mu.Lock()
	items := make([]*controlled, 0, len(cc.items))
	for _, it := range cc.items {
		items = append(items, it)
	}
	cc.mu.Unlock()
	for _, it := range items {
		it.mu.Lock()
		at := it.ICAO == icao && it.stand == stand && !it.left
		pos, hdg, model := it.view.Position, it.view.Heading, it.view.Model
		it.mu.Unlock()
		if !at {
			continue
		}
		ahead, right, up, ok := jetwayDoorAt(model)
		if !ok {
			return jetway.OwnDoor{}, false
		}
		p := doorOnGround(pos, hdg, ahead, right)
		return jetway.OwnDoor{Lat: p.Lat, Lon: p.Lon, HeightM: up, HeadingDeg: hdg, Right: right > 0}, true
	}
	return jetway.OwnDoor{}, false
}

// doorOnGround is the point ahead and right (metres) of pos on heading
// hdg.
func doorOnGround(pos airport.LatLon, hdg, ahead, right float64) airport.LatLon {
	// Flat, metres a degree as jetway.Own counts them from the rotunda.
	const m = 6371008.8 * math.Pi / 180
	h := hdg * math.Pi / 180
	e := ahead*math.Sin(h) + right*math.Cos(h)
	n := ahead*math.Cos(h) - right*math.Sin(h)
	return airport.LatLon{Lat: pos.Lat + n/m, Lon: pos.Lon + e/(m*math.Cos(pos.Lat*math.Pi/180))}
}

// jetwayDoorAt is model's (a title's) jetway door, interactive_point.0:
// metres ahead of and right of its position, and above the ground at rest;
// false unless all are known.
func jetwayDoorAt(model string) (ahead, right, up float64, ok bool) {
	modelDoors.mu.Lock()
	defer modelDoors.mu.Unlock()
	d, ok1 := titled(modelDoors.jetway, model)
	u, ok2 := titled(modelDoors.jetUp, model)
	if !ok1 || !ok2 {
		return 0, 0, 0, false
	}
	datum, _ := titled(modelDoors.datum, model)
	return (d.Long + datum) * 0.3048, d.Lat * 0.3048, u * 0.3048, true
}

// isOwn reports whether b is our own bridges.
func isOwn(b jetBackend) bool {
	_, ok := b.(ownBackend)
	return ok
}
