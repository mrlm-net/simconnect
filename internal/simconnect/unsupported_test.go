//go:build windows

package simconnect

import (
	"errors"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/types"
)

// TestMissingProcedure: a call the loaded SimConnect.dll does not have (an
// older simulator's DLL lacks the newer calls) returns E_NOTIMPL and
// ErrUnsupported instead of panicking, and the public method turns that
// into its error. kernel32.dll stands in for a DLL without the call.
func TestMissingProcedure(t *testing.T) {
	sc := New("test", &Config{DLLPath: "kernel32.dll"})

	r1, _, err := sc.proc("SimConnect_EnumerateInputEvents").Call(0, 1)
	if uint32(r1) != types.E_NOTIMPL {
		t.Errorf("HRESULT = 0x%08X, want E_NOTIMPL", uint32(r1))
	}
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("err = %v, want ErrUnsupported", err)
	}
	if err := sc.EnumerateInputEvents(1); err == nil {
		t.Error("EnumerateInputEvents on a DLL without it: no error")
	}

	// A procedure the DLL has still goes through.
	if _, _, err := sc.proc("GetTickCount").Call(); errors.Is(err, ErrUnsupported) {
		t.Errorf("GetTickCount reported missing: %v", err)
	}
}
