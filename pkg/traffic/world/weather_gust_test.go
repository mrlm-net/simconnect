package world

import (
	"testing"

	"github.com/mrlm-net/simconnect/pkg/traffic"
)

// TestWxGustFor: the spacing's gust additive (FinalKts) is the one each
// arrival flies with, now's for one not yet appeared, none without weather
// operations; a 0 at a new appearance drops an old one.
func TestWxGustFor(t *testing.T) {
	w := New(Options{DataDir: t.TempDir()})
	cc := newControlCenter(nil, w.st.core)
	cc.wxGustSet("A1", 8)
	if got := cc.wxGustFor("A1", 4); got != 0 {
		t.Errorf("weather operations off: +%.0f", got)
	}
	if err := w.SetWeatherOps(&WeatherOps{Mode: traffic.WxScripted}); err != nil {
		t.Fatal(err)
	}
	cc.wxGustSet("A1", 8)
	for _, c := range []struct {
		cs        string
		now, want float64
	}{{"A1", 4, 8}, {"B2", 4, 4}, {"B2", 0, 0}} {
		if got := cc.wxGustFor(c.cs, c.now); got != c.want {
			t.Errorf("%s (now +%.0f): +%.0f, want +%.0f", c.cs, c.now, got, c.want)
		}
	}
	cc.wxGustSet("A1", 0)
	if got := cc.wxGustFor("A1", 3); got != 3 {
		t.Errorf("dropped: +%.0f, want now's +3", got)
	}
}
