//go:build windows
// +build windows

// Package insimtest plays the in-sim add-on API's script in Go, for tests
// of hosts and wrappers without the simulator: a Bus that hears asks (a
// listener that can go deaf until Listen), runs them one at a time, runs
// an ID once and repeats its answer, answers "unknown_handler" for a
// handler it lacks, sends an answer over a size in parts, and answers
// through the Client.
package insimtest

import (
	"encoding/json"
	"fmt"
	"maps"
	"sync"
	"unicode/utf8"

	"github.com/mrlm-net/simconnect/pkg/insim"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// HandlerFunc is a handler: the ask's req in, its res (JSON-encoded) or an
// error out.
type HandlerFunc func(req json.RawMessage) (any, error)

type handler struct {
	version int
	fn      HandlerFunc
}

// Script is the fake script. Set its fields before Attach, or through
// its methods after.
type Script struct {
	mu          sync.Mutex
	client      *insim.Client
	eventID     uint32
	installed   bool
	deaf        bool
	dropAnswers int
	version     int
	handlers    map[string]handler
	seen        map[string]*insim.Answer
	heard       []string
	subscribed  []string
	partSize    int
	partFilter  func([]insim.Answer) []insim.Answer
	partsSent   int
	work        chan insim.Ask
	out         chan func()
	done        chan struct{}
}

// New returns an installed script of the current core version with the
// "ping" handler.
func New() *Script {
	s := &Script{installed: true, version: insim.ProtocolVersion, handlers: map[string]handler{},
		seen: map[string]*insim.Answer{}, work: make(chan insim.Ask, 256), out: make(chan func(), 1024), done: make(chan struct{})}
	s.Register(insim.Ping, 1, func(json.RawMessage) (any, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return map[string]any{"version": s.version, "handlers": s.versionsLocked()}, nil
	})
	go s.loop()
	go s.deliver()
	return s
}

// deliver hands the messages to the client one at a time, in the order
// they were sent, as the bus does.
func (s *Script) deliver() {
	for {
		select {
		case f := <-s.out:
			f()
		case <-s.done:
			return
		}
	}
}

// send queues f behind the messages sent before it.
func (s *Script) send(f func()) {
	select {
	case s.out <- f:
	case <-s.done:
	}
}

// Attach makes c the client the script answers, on eventID.
func (s *Script) Attach(c *insim.Client, eventID uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.client, s.eventID = c, eventID
}

// Close stops the script.
func (s *Script) Close() { close(s.done) }

// Register adds handler name at version.
func (s *Script) Register(name string, version int, fn HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[name] = handler{version, fn}
}

// Unregister drops handler name (an older package without it).
func (s *Script) Unregister(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.handlers, name)
}

// SetVersion sets the core's protocol version (an older package).
func (s *Script) SetVersion(v int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.version = v
}

// SetInstalled: without the package nothing is heard or answered.
func (s *Script) SetInstalled(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.installed = on
}

// SetDeaf: the listener hears nothing until Listen.
func (s *Script) SetDeaf(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deaf = on
}

// Listen makes a fresh listener (the script's 20 s re-listen).
func (s *Script) Listen() { s.SetDeaf(false) }

// DropAnswers loses the next n answers on the way.
func (s *Script) DropAnswers(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropAnswers = n
}

// SetPartSize: an answer whose JSON is over n bytes goes in parts of at
// most n bytes (cut between characters), as the core does above
// insim.PartSize (the default, n 0).
func (s *Script) SetPartSize(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partSize = n
}

// SetPartFilter: fn gets the parts of each answer sent in parts and gives
// the parts that go out, in that order (reordered, repeated, some lost);
// nil sends them all in order.
func (s *Script) SetPartFilter(fn func([]insim.Answer) []insim.Answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partFilter = fn
}

// PartsSent is the number of parts sent, repeats too.
func (s *Script) PartsSent() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.partsSent
}

// Heard are the ask IDs heard, repeats too.
func (s *Script) Heard() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.heard...)
}

// Subscribed are the subscriptions made, as "<id> <event>".
func (s *Script) Subscribed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.subscribed...)
}

// Hello sends the hello with the handlers.
func (s *Script) Hello() {
	s.mu.Lock()
	a := insim.Answer{Kind: "hello", OK: true, Handlers: s.versionsLocked()}
	s.mu.Unlock()
	s.answer(a)
}

func (s *Script) versionsLocked() map[string]int {
	out := map[string]int{}
	for k, h := range s.handlers {
		out[k] = h.version
	}
	return maps.Clone(out)
}

// SubscribeToCommBusEvent records the subscription.
func (s *Script) SubscribeToCommBusEvent(id uint32, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subscribed = append(s.subscribed, fmt.Sprintf("%d %s", id, name))
	return nil
}

// CallCommBusEvent hears an ask.
func (s *Script) CallCommBusEvent(name string, to types.SIMCONNECT_COMM_BUS_BROADCAST_TO, data string) error {
	if name != insim.AskEvent || to&types.SIMCONNECT_COMM_BUS_BROADCAST_TO_JS == 0 {
		return fmt.Errorf("insimtest: asked %s to %d", name, to)
	}
	var q insim.Ask
	if err := json.Unmarshal([]byte(data), &q); err != nil {
		return err
	}
	s.mu.Lock()
	if !s.installed || s.deaf || q.ID == "" {
		s.mu.Unlock()
		return nil
	}
	s.heard = append(s.heard, q.ID)
	if a, ok := s.seen[q.ID]; ok {
		s.mu.Unlock()
		if a != nil {
			s.answer(*a)
		}
		return nil
	}
	s.seen[q.ID] = nil
	s.mu.Unlock()
	select {
	case s.work <- q:
	case <-s.done:
	}
	return nil
}

func (s *Script) loop() {
	for {
		select {
		case q := <-s.work:
			a := s.run(q)
			s.mu.Lock()
			s.seen[q.ID] = &a
			s.mu.Unlock()
			s.answer(a)
		case <-s.done:
			return
		}
	}
}

func (s *Script) run(q insim.Ask) insim.Answer {
	s.mu.Lock()
	h, ok := s.handlers[q.Handler]
	s.mu.Unlock()
	a := insim.Answer{ID: q.ID, Handler: q.Handler}
	if !ok {
		a.Code, a.Error = insim.CodeUnknownHandler, "no handler "+q.Handler
		return a
	}
	res, err := h.fn(q.Req)
	if err == nil {
		var b []byte
		if b, err = json.Marshal(res); err == nil {
			a.OK, a.Res = true, b
			return a
		}
	}
	a.Error = err.Error()
	return a
}

func (s *Script) answer(a insim.Answer) {
	s.mu.Lock()
	a.Version = s.version
	if s.dropAnswers > 0 {
		s.dropAnswers--
		s.mu.Unlock()
		return
	}
	c, id, size, filter := s.client, s.eventID, s.partSize, s.partFilter
	s.mu.Unlock()
	if c == nil {
		return
	}
	if size <= 0 {
		size = insim.PartSize
	}
	b, _ := json.Marshal(a)
	if a.ID == "" || len(b) <= size {
		s.send(func() { c.HandleData(id, string(b)) })
		return
	}
	parts := Split(a, string(b), size)
	if filter != nil {
		parts = filter(parts)
	}
	s.mu.Lock()
	s.partsSent += len(parts)
	s.mu.Unlock()
	msgs := make([]string, len(parts))
	for i, p := range parts {
		pb, _ := json.Marshal(p)
		msgs[i] = string(pb)
	}
	s.send(func() {
		for _, m := range msgs {
			c.HandleData(id, m)
		}
	})
}

// Split cuts answer a, whose JSON is js, into parts of at most n bytes of
// js each (never inside a character), as the core sends them.
func Split(a insim.Answer, js string, n int) []insim.Answer {
	var cuts []string
	for at := 0; at < len(js); {
		end := min(at+n, len(js))
		for end < len(js) && end > at+1 && !utf8.RuneStart(js[end]) {
			end--
		}
		cuts = append(cuts, js[at:end])
		at = end
	}
	parts := make([]insim.Answer, len(cuts))
	for i, d := range cuts {
		parts[i] = insim.Answer{Kind: insim.KindPart, PartOf: a.ID, Handler: a.Handler, Version: a.Version, Part: i, Parts: len(cuts), Data: d}
	}
	return parts
}
