//go:build windows
// +build windows

package simconnect

import (
	"math"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// A 64-bit build passes a wide value in one slot, exactly as before.
func TestU64Words64(t *testing.T) {
	if wordSize != 8 {
		t.Skip("a uintptr holds 32 bits in this build")
	}
	for _, v := range []uint64{0, 1, 0xDEADBEEF, 0x0123456789ABCDEF, math.MaxUint64} {
		got := u64Words(v, 8)
		if len(got) != 1 || uint64(got[0]) != v {
			t.Errorf("u64Words(%#x, 8) = %#x", v, got)
		}
	}
}

// A 32-bit build passes it in two slots, low word first.
func TestU64Words32(t *testing.T) {
	got := u64Words(0x0123456789ABCDEF, 4)
	if len(got) != 2 || got[0] != 0x89ABCDEF || got[1] != 0x01234567 {
		t.Errorf("u64Words(0x0123456789ABCDEF, 4) = %#x", got)
	}
}

// On this build, a double is the same slot(s) the 64-bit call used.
func TestFloat64Words(t *testing.T) {
	for _, v := range []float64{0, 0.5, -3.25, math.MaxFloat64} {
		got := float64Words(v)
		var bits uint64
		for i, w := range got {
			bits |= uint64(uint32(w)) << (32 * i)
			if wordSize == 8 {
				bits = uint64(w)
			}
		}
		if math.Float64frombits(bits) != v {
			t.Errorf("float64Words(%v) = %#x", v, got)
		}
		if wordSize == 8 && (len(got) != 1 || got[0] != float64Arg(v)) {
			t.Errorf("float64Words(%v) = %#x, the 64-bit call passes %#x", v, got, float64Arg(v))
		}
	}
}

// The struct by value: 14 slots that put its bytes back together.
func TestInitPosWords(t *testing.T) {
	p := types.SIMCONNECT_DATA_INITPOSITION{
		Latitude: 50.1, Longitude: 14.26, Altitude: 1234, Pitch: -2.5, Bank: 3, Heading: 243,
		OnGround: 1, Airspeed: 140,
	}
	w := initPosWords(&p)
	if len(w) != 14 {
		t.Fatalf("initPosWords: %d slots, want 14", len(w))
	}
	f := func(i int) float64 { return math.Float64frombits(uint64(uint32(w[i])) | uint64(uint32(w[i+1]))<<32) }
	if f(0) != p.Latitude || f(2) != p.Longitude || f(4) != p.Altitude || f(6) != p.Pitch || f(8) != p.Bank || f(10) != p.Heading {
		t.Errorf("initPosWords: doubles %v %v %v %v %v %v", f(0), f(2), f(4), f(6), f(8), f(10))
	}
	if uint32(w[12]) != 1 || uint32(w[13]) != 140 {
		t.Errorf("initPosWords: OnGround %d, Airspeed %d", w[12], w[13])
	}
}

func TestJoinArgs(t *testing.T) {
	got := joinArgs([]uintptr{1, 2}, []uintptr{3}, nil, []uintptr{4})
	if len(got) != 4 || got[0] != 1 || got[3] != 4 {
		t.Errorf("joinArgs = %v", got)
	}
}
