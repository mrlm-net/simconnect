//go:build windows

package facility

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airspace"
	"github.com/mrlm-net/simconnect/pkg/insim"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// The real core and facility.js run in node (testdata/core.js), when node
// is there: CI does not need it, the text checks in facility_test.go and
// pkg/insim stand in.
const appDir = "../package/html_ui/efb_ui/efb_apps/mrlm_insim"

func nodeOrSkip(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node: the script runs only in the text checks")
	}
	return p
}

// runCore runs the core on asks (ask JSON strings), its nearest search
// answering raw, and gives every message it sent.
func runCore(t *testing.T, node string, asks []string, raw any) []string {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, node, "testdata/core.js", appDir, write("asks.json", asks), write("raw.json", raw)).Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var sent []string
	if err := json.Unmarshal(out, &sent); err != nil {
		t.Fatalf("node output: %v: %.200s", err, out)
	}
	return sent
}

// rawBoundaries are n boundary records as the sim gives them: full
// doubles, "__Type", zero originId and radius, null frequency; polygons of
// m points round a centre near LOWI, every fourth a circle.
func rawBoundaries(n, m int) []map[string]any {
	var out []map[string]any
	for i := range n {
		lat, lon := centre(i)
		r := 0.02 + float64(i%7)*0.001234567890123
		var vs []map[string]any
		if i%4 == 3 {
			vs = []map[string]any{
				{"type": 3, "originId": 0, "lat": lat, "lon": lon, "radius": 0},
				{"type": 6, "originId": 0, "lat": 0, "lon": 0, "radius": 5000.000244140625},
			}
		} else {
			for k := range m {
				a := 2 * math.Pi * float64(k) / float64(m)
				ty := 2
				if k == 0 {
					ty = 1
				}
				vs = append(vs, map[string]any{"type": ty, "originId": 0, "lat": lat + r*math.Cos(a), "lon": lon + r*math.Sin(a), "radius": 0})
			}
		}
		out = append(out, map[string]any{
			"id": 26980986648976 + i, "name": fmt.Sprintf("INNSBRUCK Ř %d", i), "type": 4 + i%2, "designation": "",
			"minAlt": 0, "maxAlt": 3048.000244140625, "minAltType": 2, "maxAltType": 1,
			"topLeft":     map[string]any{"__Type": "LatLong", "lat": lat + r, "long": lon - r},
			"bottomRight": map[string]any{"__Type": "LatLong", "lat": lat - r, "long": lon + r},
			"frequency":   nil, "vectors": vs,
		})
	}
	return out
}

// centre is boundary i's centre.
func centre(i int) (lat, lon float64) {
	return 47.26 + float64(i%15)*0.0137777777777771, 11.34 + float64(i/15)*0.0191919191919191
}

// askBus hands the first ask sent to the test; resends are dropped.
type askBus chan string

func (askBus) SubscribeToCommBusEvent(uint32, string) error { return nil }
func (b askBus) CallCommBusEvent(_ string, _ types.SIMCONNECT_COMM_BUS_BROADCAST_TO, data string) error {
	select {
	case b <- data:
	default:
	}
	return nil
}

func r5(x float64) float64 { return math.Round(x*1e5) / 1e5 }

// TestCoreBoundariesInParts: 231 boundaries of 150 points (the LOWI
// search's count) through the real facility.js and core: the answer goes
// in parts, each sent twice (the resend), and the Go client joins them
// into the boundaries, positions to 5 decimals, empty fields left out.
func TestCoreBoundariesInParts(t *testing.T) {
	node := nodeOrSkip(t)
	raw := rawBoundaries(231, 150)
	bus := make(askBus, 1)
	c := insim.New(bus, 0x7C30, insim.Options{Timeout: 20 * time.Second, Resend: time.Hour, Backoff: time.Hour})
	c.HandleData(0x7C30, `{"kind":"hello","version":1,"ok":true,"handlers":{"boundaries":1}}`)
	type result struct {
		bs  []airspace.Airspace
		err error
	}
	done := make(chan result, 1)
	go func() {
		bs, err := New(c).Boundaries(context.Background(), 47.26, 11.34, 20000)
		done <- result{bs, err}
	}()
	ask := <-bus
	sent := runCore(t, node, []string{ask}, raw)
	var parts []insim.Answer
	others := 0
	for _, m := range sent {
		var a insim.Answer
		if err := json.Unmarshal([]byte(m), &a); err != nil {
			t.Fatalf("message %.100s: %v", m, err)
		}
		switch a.Kind {
		case insim.KindPart:
			parts = append(parts, a)
		case "hello":
		default:
			others++
		}
		if len(m) > insim.PartSize*2 {
			t.Errorf("a message of %d bytes", len(m))
		}
	}
	if len(parts) < 4 || others != 0 || len(parts)%2 != 0 {
		t.Fatalf("%d parts, %d other messages", len(parts), others)
	}
	for _, m := range sent {
		c.HandleData(0x7C30, m)
	}
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if len(r.bs) != 231 {
		t.Fatalf("%d boundaries", len(r.bs))
	}
	for i, b := range r.bs {
		w := raw[i]
		v0 := w["vectors"].([]map[string]any)[0]
		tl := w["topLeft"].(map[string]any)
		if b.ID != uint64(w["id"].(int)) || b.Name != w["name"] || b.MaxAlt != 3048.000244140625 || b.MinAlt != 0 ||
			b.Vectors[0].Lat != r5(v0["lat"].(float64)) || b.Vectors[0].Lon != r5(v0["lon"].(float64)) || b.TopLeft.Lat != r5(tl["lat"].(float64)) {
			t.Fatalf("boundary %d: %+v", i, b)
		}
		sh, err := b.Shape()
		if lat, lon := centre(i); err != nil || !sh.Inside(lat, lon) {
			t.Fatalf("boundary %d: shape %v", i, err)
		}
	}
	// The joined answer: no empty fields, no "__Type", 5 decimals.
	n := parts[0].Parts
	sort.SliceStable(parts, func(i, j int) bool { return parts[i].Part < parts[j].Part })
	var js strings.Builder
	for i := 0; i < len(parts); i += 2 {
		js.WriteString(parts[i].Data)
	}
	for _, bad := range []string{`"originId"`, `"radius":0`, `"__Type"`, `"designation"`, `"minAlt"`, `"frequency"`} {
		if strings.Contains(js.String(), bad) {
			t.Errorf("answer has %s", bad)
		}
	}
	rawJS, _ := json.Marshal(map[string]any{"boundaries": raw})
	t.Logf("answer %d bytes in %d parts (raw records %d bytes); one polygon of 150 points %d bytes", js.Len(), n, len(rawJS), len(polygonOut(t, js.String())))
}

// polygonOut is the first boundary of answer js, as sent.
func polygonOut(t *testing.T, js string) []byte {
	var a struct {
		Res struct {
			Boundaries []json.RawMessage `json:"boundaries"`
		} `json:"res"`
	}
	if err := json.Unmarshal([]byte(js), &a); err != nil || len(a.Res.Boundaries) == 0 {
		t.Fatalf("answer: %v", err)
	}
	return a.Res.Boundaries[0]
}

// TestCoreSplitsBetweenSurrogates: an answer of astral characters (two
// UTF-16 units each) is cut into parts that still join to the same text,
// whichever parity the cuts fall on (ids of one and two characters).
func TestCoreSplitsBetweenSurrogates(t *testing.T) {
	node := nodeOrSkip(t)
	want := strings.Repeat("\U0001F6E9", 20000)
	sent := runCore(t, node, []string{
		`{"id":"1","handler":"echo","req":{"s":"` + "\U0001F6E9" + `","n":20000}}`,
		`{"id":"22","handler":"echo","req":{"s":"` + "\U0001F6E9" + `","n":20000}}`,
		`{"id":"3","handler":"echo","req":{"s":"x","n":10}}`,
	}, []any{})
	parts := map[string]map[int]string{}
	whole := map[string]bool{}
	for _, m := range sent {
		var a insim.Answer
		if err := json.Unmarshal([]byte(m), &a); err != nil {
			t.Fatal(err)
		}
		switch {
		case a.Kind == insim.KindPart:
			if parts[a.PartOf] == nil {
				parts[a.PartOf] = map[int]string{}
			}
			parts[a.PartOf][a.Part] = a.Data
			if strings.ContainsRune(a.Data, '\uFFFD') {
				t.Errorf("ask %s part %d: a broken character", a.PartOf, a.Part)
			}
		case a.ID != "":
			whole[a.ID] = true
		}
	}
	if !whole["3"] || parts["3"] != nil {
		t.Fatalf("the small answer went in parts: %v", whole)
	}
	for _, id := range []string{"1", "22"} {
		var js strings.Builder
		for i := range len(parts[id]) {
			js.WriteString(parts[id][i])
		}
		var a insim.Answer
		var res struct{ S string }
		if err := json.Unmarshal([]byte(js.String()), &a); err != nil || a.ID != id || json.Unmarshal(a.Res, &res) != nil || res.S != want {
			t.Fatalf("ask %s: %d parts, %v, %d chars", id, len(parts[id]), err, len(res.S))
		}
	}
}
