//go:build windows

package simconnect

import (
	"math"
	"testing"
)

// A double goes to the DLL as its IEEE-754 bits, not as a pointer (64-bit).
func TestFloat64Arg(t *testing.T) {
	if wordSize != 8 {
		t.Skip("float64Arg is the 64-bit call's; 32-bit uses float64Words")
	}
	for _, v := range []float64{0, 0.5, 1, -3.25, math.MaxFloat64} {
		if got := float64Arg(v); math.Float64frombits(uint64(got)) != v {
			t.Errorf("float64Arg(%v) = %#x", v, got)
		}
	}
}
