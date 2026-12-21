//go:build windows

package manager

import (
	"context"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/engine"
)

// TestEngineOptionsKeepManagerContext: an engine.WithContext in
// EngineOptions does not replace the manager's context, as New warns; before,
// it did, and cancelling the manager's context left the engine running.
func TestEngineOptionsKeepManagerContext(t *testing.T) {
	other, stop := context.WithCancel(context.Background())
	defer stop()
	m := New("test", WithEngineOptions(engine.WithContext(other))).(*Instance)
	defer m.cancel()
	var c engine.Config
	for _, o := range m.engineOptions() {
		o(&c)
	}
	if c.Context != m.ctx {
		t.Fatal("the engine got the context from EngineOptions, not the manager's")
	}
	if c.Logger != m.config.Logger {
		t.Error("the engine got the logger from EngineOptions, not the manager's")
	}
}
