//go:build windows
// +build windows

// Package weather is the typed wrapper of the in-sim add-on API's handler
// "weather" (pkg/insim): the sim's weather presets, which SimConnect in
// MSFS 2024 cannot set. The script asks the sim's own weather panel
// (JS_LISTENER_WEATHER) for its presets and applies one.
package weather

import (
	"context"
	"fmt"
	"time"

	"github.com/mrlm-net/simconnect/pkg/insim"
)

// Handler is the handler's name; Version the version this wrapper needs.
const (
	Handler = "weather"
	Version = 1
)

// Live asks for live weather (Set).
const Live = "LIVE"

// Preset is one of the sim's weather presets: Index as the sim numbers
// them (0 live weather, as seen 2026-12-30), Name as listed, Live for live
// weather.
type Preset struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Live  bool   `json:"live"`
}

// extra: the script waits up to 3 s for the sim's weather listener and
// 3 s for its list.
const extra = 6 * time.Second

// Weather is the wrapper on a Client.
type Weather struct{ c *insim.Client }

// New returns the weather wrapper on c.
func New(c *insim.Client) Weather { return Weather{c} }

// List is the sim's presets now.
func (w Weather) List(ctx context.Context) ([]Preset, error) {
	if err := w.c.Need(ctx, Handler, Version); err != nil {
		return nil, err
	}
	var res struct {
		Presets []Preset `json:"presets"`
	}
	if err := w.c.CallExtra(ctx, Handler, map[string]bool{"list": true}, &res, extra); err != nil {
		return nil, err
	}
	return res.Presets, nil
}

// Set applies the first preset whose name holds preset, any case
// ("CLEAR_SKY"), or live weather (Live), and returns it.
func (w Weather) Set(ctx context.Context, preset string) (Preset, error) {
	if preset == "" {
		return Preset{}, fmt.Errorf("weather: no preset")
	}
	if err := w.c.Need(ctx, Handler, Version); err != nil {
		return Preset{}, err
	}
	var res Preset
	if err := w.c.CallExtra(ctx, Handler, map[string]string{"preset": preset}, &res, extra); err != nil {
		return Preset{}, err
	}
	res.Live = preset == Live
	return res, nil
}
