//go:build windows

package insim_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mrlm-net/simconnect/pkg/insim"
	"github.com/mrlm-net/simconnect/pkg/insim/insimtest"
)

// bigHandler answers {"s": "<n characters, some of two bytes>"}.
func bigHandler(n int) insimtest.HandlerFunc {
	return func(json.RawMessage) (any, error) {
		return map[string]string{"s": bigText(n)}, nil
	}
}

func bigText(n int) string { return string([]rune(strings.Repeat("Innsbruck Ř ", n/12+1))[:n]) }

func callBig(t *testing.T, c *insim.Client) (string, error) {
	t.Helper()
	var res struct{ S string }
	err := c.Call(context.Background(), "big", struct{}{}, &res)
	return res.S, err
}

// TestLargeAnswerInParts: an answer over the part size arrives in parts
// and is joined whole; cuts never break a two-byte character.
func TestLargeAnswerInParts(t *testing.T) {
	c, s, _ := newTest(t)
	s.Register("big", 1, bigHandler(200_000))
	got, err := callBig(t, c)
	if err != nil {
		t.Fatal(err)
	}
	if got != bigText(200_000) || s.PartsSent() < 200_000/insim.PartSize {
		t.Fatalf("%d chars, %d parts", len(got), s.PartsSent())
	}
}

// TestSmallAnswerWhole: an answer within the part size goes as before, in
// one message.
func TestSmallAnswerWhole(t *testing.T) {
	c, s, _ := newTest(t)
	s.Register("big", 1, bigHandler(insim.PartSize/2))
	if got, err := callBig(t, c); err != nil || got != bigText(insim.PartSize/2) || s.PartsSent() != 0 {
		t.Fatalf("%v %d chars, %d parts", err, len(got), s.PartsSent())
	}
}

// TestPartsOutOfOrderAndRepeated: parts reversed, each twice, still join.
func TestPartsOutOfOrderAndRepeated(t *testing.T) {
	c, s, _ := newTest(t)
	s.SetPartSize(1000)
	s.Register("big", 1, bigHandler(50_000))
	s.SetPartFilter(func(p []insim.Answer) []insim.Answer {
		var out []insim.Answer
		for i := len(p) - 1; i >= 0; i-- {
			out = append(out, p[i], p[i])
		}
		return out
	})
	if got, err := callBig(t, c); err != nil || got != bigText(50_000) {
		t.Fatalf("%v %d chars", err, len(got))
	}
}

// TestIncompleteAnswerTimesOut: a part lost every time: ErrTimeout (the
// core was heard: its parts came), and the parts are forgotten.
func TestIncompleteAnswerTimesOut(t *testing.T) {
	c, s, _ := newTest(t)
	s.SetPartSize(1000)
	s.Register("big", 1, bigHandler(50_000))
	s.SetPartFilter(func(p []insim.Answer) []insim.Answer { return p[1:] })
	if _, err := callBig(t, c); !errors.Is(err, insim.ErrTimeout) {
		t.Fatalf("incomplete: %v", err)
	}
	// The next ask joins from scratch.
	s.SetPartFilter(nil)
	if got, err := callBig(t, c); err != nil || got != bigText(50_000) {
		t.Fatalf("after: %v %d chars", err, len(got))
	}
}

// TestResendCompletesParts: the first sending loses a part; the ask's
// resend has the core send every part again, and the join keeps what it
// had and takes the missing one.
func TestResendCompletesParts(t *testing.T) {
	c, s, _ := newTest(t)
	s.SetPartSize(1000)
	s.Register("big", 1, bigHandler(50_000))
	var mu sync.Mutex
	sends := 0
	s.SetPartFilter(func(p []insim.Answer) []insim.Answer {
		mu.Lock()
		defer mu.Unlock()
		sends++
		if sends == 1 {
			return slices.Delete(slices.Clone(p), 3, 4)
		}
		return p
	})
	if got, err := callBig(t, c); err != nil || got != bigText(50_000) {
		t.Fatalf("%v %d chars", err, len(got))
	}
	mu.Lock()
	defer mu.Unlock()
	if sends < 2 {
		t.Fatalf("%d sendings", sends)
	}
}

// TestPartsOfOtherSplit: a part saying another count of parts starts the
// join again (the answer split anew), and parts out of range or of an ask
// not waiting are dropped without harm.
func TestPartsOfOtherSplit(t *testing.T) {
	c, s, _ := newTest(t)
	s.SetPartSize(1000)
	s.Register("big", 1, bigHandler(50_000))
	s.SetPartFilter(func(p []insim.Answer) []insim.Answer {
		stray := p[0]
		stray.Parts, stray.Data = len(p)+5, "junk"
		far := p[1]
		far.Part = len(p) + 9
		other := p[2]
		other.PartOf = "999"
		return append([]insim.Answer{stray, far, other}, p...)
	})
	if got, err := callBig(t, c); err != nil || got != bigText(50_000) {
		t.Fatalf("%v %d chars", err, len(got))
	}
}

// TestOldClientIgnoresParts: a part has no "id", so a client that does not
// know parts (reading only the answer's id) leaves it alone, while it
// still reads the core's version.
func TestOldClientIgnoresParts(t *testing.T) {
	p := insimtest.Split(insim.Answer{ID: "7", Handler: "big", Version: insim.ProtocolVersion, OK: true, Res: json.RawMessage(`{"s":"abcdef"}`)}, `{"id":"7","ok":true,"res":{"s":"abcdef"}}`, 10)
	if len(p) < 2 {
		t.Fatalf("%d parts", len(p))
	}
	b, _ := json.Marshal(p[0])
	var old struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(b, &old); err != nil || old.ID != "" || old.Version != insim.ProtocolVersion {
		t.Fatalf("%s: %v %+v", b, err, old)
	}
}
