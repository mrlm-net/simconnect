package traffic

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

var flowT0 = time.Date(2026, 12, 30, 14, 0, 0, 0, time.UTC)

func TestSlotWindow(t *testing.T) {
	ctot := flowT0.Add(35 * time.Minute)
	for _, c := range []struct {
		at   time.Duration
		want string
	}{{29 * time.Minute, "early"}, {30 * time.Minute, "in"}, {35 * time.Minute, "in"}, {45 * time.Minute, "in"}, {45*time.Minute + time.Second, "late"}} {
		if got := SlotCompliance(ctot, flowT0.Add(c.at)); got != c.want {
			t.Errorf("take-off at +%v against CTOT 1435: %s, want %s", c.at, got, c.want)
		}
	}
}

func TestCOBT(t *testing.T) {
	ctot := flowT0.Add(35 * time.Minute)
	if got := COBT(ctot, 12*time.Minute); !got.Equal(flowT0.Add(23 * time.Minute)) {
		t.Errorf("COBT %v", got)
	}
	// Rounded up to the minute said: never sooner than the slot allows.
	if got := COBT(ctot, 12*time.Minute+20*time.Second); !got.Equal(flowT0.Add(23 * time.Minute)) {
		t.Errorf("COBT %v", got)
	}
	if SlotMissed(ctot, 12*time.Minute, flowT0.Add(33*time.Minute)) {
		t.Error("missed at COBT + 10")
	}
	if !SlotMissed(ctot, 12*time.Minute, flowT0.Add(33*time.Minute+time.Second)) {
		t.Error("not missed past COBT + 10")
	}
}

func TestNextSlot(t *testing.T) {
	if SlotInterval(28) != time.Hour/28 || SlotInterval(0) != 0 {
		t.Fatal("interval")
	}
	// 10 an hour: every 6 minutes from 1400.
	if got := NextSlot(flowT0, 10, flowT0.Add(7*time.Minute), nil); !got.Equal(flowT0.Add(12 * time.Minute)) {
		t.Errorf("first free %v", got)
	}
	taken := []time.Time{flowT0.Add(12 * time.Minute), flowT0.Add(18 * time.Minute)}
	if got := NextSlot(flowT0, 10, flowT0.Add(7*time.Minute), taken); !got.Equal(flowT0.Add(24 * time.Minute)) {
		t.Errorf("past the taken %v", got)
	}
	if got := NextSlot(flowT0, 10, flowT0.Add(-time.Hour), nil); !got.Equal(flowT0) {
		t.Errorf("before the list %v", got)
	}
	if !NextSlot(flowT0, 0, flowT0, nil).IsZero() {
		t.Error("rate 0")
	}
}

func TestFlowRoll(t *testing.T) {
	for _, l := range []WxLevel{WxFun, WxStandard, WxSimulation} {
		n := 0
		lo, hi := FlowDelayRange(l)
		const total = 4000
		for i := range total {
			cs := fmt.Sprintf("TST%d", i)
			reg, d, why := FlowRoll(7, cs, l)
			if r2, d2, w2 := FlowRoll(7, cs, l); r2 != reg || d2 != d || w2 != why {
				t.Fatalf("%s: not the same twice", cs)
			}
			if !reg {
				continue
			}
			n++
			if d < lo || d > hi || d%time.Minute != 0 {
				t.Errorf("%s: delay %v outside %v–%v", cs, d, lo, hi)
			}
			if why == "" {
				t.Errorf("%s: no reason", cs)
			}
		}
		if share := float64(n) / total; math.Abs(share-FlowRegulatedShare(l)) > 0.03 {
			t.Errorf("%s: %.3f regulated, want %.2f", l, share, FlowRegulatedShare(l))
		}
	}
	cancels := 0
	for i := range 4000 {
		if FlowCancels(7, fmt.Sprintf("TST%d", i), 1) {
			cancels++
		}
	}
	if share := float64(cancels) / 4000; math.Abs(share-FlowCancelShare) > 0.03 {
		t.Errorf("%.3f cancelled, want %.2f", share, FlowCancelShare)
	}
}

func TestFlowPhrases(t *testing.T) {
	at := flowT0.Add(35 * time.Minute)
	for _, c := range []struct {
		tx   Transmission
		want string
	}{
		{ExpectStartUp("CSA1", at), "CSA1, expect start up at time 35"},
		{ExpectStartUp("CSA1", flowT0.Add(5*time.Minute)), "CSA1, expect start up at time 05"},
		{SlotRevised("CSA1", flowT0.Add(72*time.Minute), flowT0.Add(58*time.Minute)), "CSA1, slot revised, new slot time 1512, expect start up at time 58"},
		{SlotCancelled("CSA1"), "CSA1, slot cancelled"},
		{PushbackHeldFor("CSA1", 1, "B747"), "CSA1, negative. Expect one minute delay due B747 taxiing behind"},
		{PushbackHeldFor("CSA1", 3, ""), "CSA1, negative. Expect 3 minutes delay due traffic taxiing behind"},
	} {
		if c.tx.Text != c.want {
			t.Errorf("%q, want %q", c.tx.Text, c.want)
		}
		if c.tx.Position != PosGround {
			t.Errorf("%q from %s", c.tx.Text, c.tx.Position)
		}
		if _, ok := Readback(c.tx); ok {
			t.Errorf("%q read back", c.tx.Text)
		}
	}
}

func TestClearanceSlot(t *testing.T) {
	dc := DepartureClearance{Destination: "Frankfurt", SID: "BALTU 7D", Runway: "24", Level: "5000 feet", Squawk: "4521"}
	plain := ClearedDeparture("CSA1", dc)
	if _, ok := plain.Params[ParamSlot]; ok || strings.Contains(plain.Text, "slot") {
		t.Errorf("no slot: %q %v", plain.Text, plain.Params)
	}
	dc.Slot = "1435"
	tx := ClearedDeparture("CSA1", dc)
	if want := plain.Text + ", slot time 1435"; tx.Text != want {
		t.Errorf("%q, want %q", tx.Text, want)
	}
	rb, ok := Readback(tx)
	if !ok || !strings.Contains(rb.Text, "slot time 1435") {
		t.Errorf("readback %q", rb.Text)
	}
}
