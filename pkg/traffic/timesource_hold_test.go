package traffic

import (
	"testing"
	"time"
)

// TestManualClockHold: work held on a manual clock (a pushback planned in
// the background) keeps WorkDone open until it is done, each hold its own;
// a done called twice counts once.
func TestManualClockHold(t *testing.T) {
	c := NewManualClock(time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC))
	isDone := func() bool {
		select {
		case <-c.WorkDone():
			return true
		default:
			return false
		}
	}
	if !isDone() {
		t.Fatal("WorkDone open with nothing under way")
	}
	a, b := c.hold(), c.hold()
	wait := c.WorkDone()
	if isDone() {
		t.Fatal("WorkDone closed with two holds under way")
	}
	a()
	a()
	if isDone() {
		t.Fatal("WorkDone closed with one hold still under way (the other's done called twice)")
	}
	b()
	select {
	case <-wait:
	case <-time.After(time.Second):
		t.Fatal("WorkDone taken while held not closed once the holds were done")
	}
	if !isDone() {
		t.Fatal("WorkDone open once the holds were done")
	}
}
