//go:build windows
// +build windows

package simconnect

import (
	"math"
	"unsafe"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// Arguments wider than a stack slot, for 32-bit builds.
//
// SimConnect's exports are __stdcall. In a 64-bit process (MSFS 2020 and
// 2024, Prepar3D v4 and later) every argument takes one 8-byte slot: a UINT64
// or a double goes as its 64 bits in one uintptr, and a struct larger than 8
// bytes goes as a pointer to a copy. Those calls are unchanged.
//
// In a 32-bit process (FSX, FSX:SE, Prepar3D v3 and earlier) the slots are 4
// bytes: a UINT64 or a double takes two slots, low word first, and a struct
// passed by value is pushed whole, one slot per 4 bytes. One uintptr is half
// a UINT64 there, so the calls that take one build their arguments with the
// helpers below when wordSize is 4.

// wordSize is the size of one argument slot: 8 on amd64 and arm64, 4 on 386.
const wordSize = unsafe.Sizeof(uintptr(0))

// u64Words splits a 64-bit value into argument slots of the given size.
func u64Words(v uint64, word uintptr) []uintptr {
	if word >= 8 {
		return []uintptr{uintptr(v)}
	}
	return []uintptr{uintptr(uint32(v)), uintptr(uint32(v >> 32))}
}

// uint64Words is a UINT64 argument as this build's slots.
func uint64Words(v uint64) []uintptr { return u64Words(v, wordSize) }

// float64Words is a double argument as this build's slots.
func float64Words(v float64) []uintptr { return u64Words(math.Float64bits(v), wordSize) }

// initPosWords is a SIMCONNECT_DATA_INITPOSITION passed by value on a 32-bit
// stack: its 56 bytes as 14 slots of 4 bytes, in memory order. The words are
// copies of the struct's bits, not a pointer, so nothing has to stay alive.
func initPosWords(p *types.SIMCONNECT_DATA_INITPOSITION) []uintptr {
	w := (*[unsafe.Sizeof(types.SIMCONNECT_DATA_INITPOSITION{}) / 4]uint32)(unsafe.Pointer(p))
	out := make([]uintptr, len(w))
	for i, x := range w {
		out[i] = uintptr(x)
	}
	return out
}

// joinArgs joins argument lists into one, for a call with a wide argument in
// the middle.
func joinArgs(parts ...[]uintptr) []uintptr {
	var out []uintptr
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
