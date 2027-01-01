//go:build windows
// +build windows

// Package insim is the in-sim add-on API (MSFS 2024): one Community
// package whose script runs in the sim's own JavaScript, and a Go client
// that asks it over SimConnect's CommBus. The script is a small core
// (listener, answers, queue) and a registry of handlers, one file each;
// an ask names its handler. It reaches what SimConnect cannot: variables
// it reads wrong (handler "simvar": BUS LOOKUP INDEX before BUS CONNECTION
// ON:n, measured live on the stock C172 G1000, 2027-01-01), the weather
// presets (handler "weather", package insim/weather).
//
// Client.Call is the generic ask; typed wrappers go on top (SimVars
// here). Without the package every ask ends in ErrNotInstalled after its
// timeout, and later asks fail at once for a while (Options.Backoff); a
// package without a handler, or with an older one, gives ErrUpdatePackage
// at once: nothing hangs.
//
// Client needs the message loop to hand it the CommBus answers (Handle):
// call Call and the wrappers from another goroutine.
package insim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrlm-net/simconnect/pkg/engine"
	"github.com/mrlm-net/simconnect/pkg/types"
)

// The CommBus events of the protocol: asks go to the script on AskEvent,
// its answers and its hello come back on AnswerEvent.
const (
	AskEvent    = "mrlm.insim.ask"
	AnswerEvent = "mrlm.insim.answer"
)

// ProtocolVersion is the core's message format: the script's hello and
// every answer carry its own ("version"); an older one gives
// ErrUpdatePackage.
const ProtocolVersion = 1

// Ping is the core's handler answering its version and its handlers.
const Ping = "ping"

// Ask is the message sent on AskEvent.
type Ask struct {
	ID      string          `json:"id"`
	Handler string          `json:"handler"`
	Req     json.RawMessage `json:"req,omitempty"`
}

// Answer is the message on AnswerEvent: Kind "hello" when the script has
// loaded its handlers (no ID; Handlers and the names that Failed to load),
// else the answer to ask ID: OK with Res, or Error (Code
// "unknown_handler": the package has no such handler).
type Answer struct {
	Kind     string          `json:"kind,omitempty"`
	ID       string          `json:"id,omitempty"`
	Handler  string          `json:"handler,omitempty"`
	Version  int             `json:"version,omitempty"`
	Handlers map[string]int  `json:"handlers,omitempty"`
	Failed   []string        `json:"failed,omitempty"`
	OK       bool            `json:"ok"`
	Res      json.RawMessage `json:"res,omitempty"`
	Error    string          `json:"error,omitempty"`
	Code     string          `json:"code,omitempty"`
	// A part (Kind KindPart) of the answer to ask PartOf: the Part-th
	// (from 0) of Parts slices of that answer's JSON, Data. A part has no
	// ID, so a client that does not know parts leaves it alone.
	PartOf string `json:"partOf,omitempty"`
	Part   int    `json:"part,omitempty"`
	Parts  int    `json:"parts,omitempty"`
	Data   string `json:"data,omitempty"`
}

// CodeUnknownHandler is Answer.Code for a handler the package lacks.
const CodeUnknownHandler = "unknown_handler"

// KindPart is Answer.Kind of one part of an answer sent in parts.
const KindPart = "part"

// PartSize is the core's limit (PART_SIZE in the script): an answer whose
// JSON is longer goes out in parts of this many characters, each one
// Coherent.call. An estimate, not measured: one call of 3.9 MB was lost
// live, small ones arrive; nothing in between was tried.
const PartSize = 16000

// The limits of joining parts: an answer over MaxAnswerBytes or
// maxParts parts is dropped (the ask ends in ErrTimeout), and at most
// maxJoins answers are joined at once. Only parts of an ask still waiting
// are kept; an ask's parts are forgotten when it ends.
const (
	MaxAnswerBytes = 32 << 20
	maxParts       = 8192
	maxJoins       = 16
)

// join collects the parts of one answer.
type join struct {
	data []string
	got  []bool
	have int
	size int
	at   time.Time // the last part heard
	over bool      // too large: its parts are dropped
}

// Bus is what Client needs of a connection (engine.Engine has it).
type Bus interface {
	SubscribeToCommBusEvent(eventID uint32, eventName string) error
	CallCommBusEvent(eventName string, broadcastTo types.SIMCONNECT_COMM_BUS_BROADCAST_TO, data string) error
}

var (
	// ErrNotInstalled: no answer, and the script was never heard since
	// Start: the package is not installed, or the sim has not loaded it
	// (it loads with a flight).
	ErrNotInstalled = errors.New("insim: bridge not installed (no answer from the in-sim package)")
	// ErrUpdatePackage: the installed package lacks the handler asked, or
	// has an older version of it, or an older core: update the package
	// (Install).
	ErrUpdatePackage = errors.New("insim: update the in-sim package")
	// ErrTimeout: the script was heard before, but this ask got no answer
	// in time.
	ErrTimeout = errors.New("insim: no answer in time")
	// ErrFailed: the handler answered that it failed.
	ErrFailed = errors.New("insim: the sim refused")
)

// Options tune a Client; zero fields take the defaults.
type Options struct {
	// Timeout: how long an ask waits for its answer (3 s), beyond the
	// extra a wrapper adds (the simvar wait steps).
	Timeout time.Duration
	// Resend: the ask is sent again, same ID, this often while no answer
	// comes (1 s): an answer lost on the way, or an ask that reached a
	// deaf listener. The script runs an ID once and repeats its answer.
	Resend time.Duration
	// Backoff: after ErrNotInstalled, asks fail at once for this long
	// (30 s), each still sent, so a script loading later is found.
	Backoff time.Duration
}

func (o Options) withDefaults() Options {
	if o.Timeout <= 0 {
		o.Timeout = 3 * time.Second
	}
	if o.Resend <= 0 {
		o.Resend = time.Second
	}
	if o.Backoff <= 0 {
		o.Backoff = 30 * time.Second
	}
	return o
}

// Client is the Go side of the in-sim add-on API.
type Client struct {
	eventID uint32
	opt     Options
	asm     engine.CommBusAssembler

	mu       sync.Mutex
	bus      Bus
	seq      int
	wait     map[string]chan Answer
	joins    map[string]*join // answers arriving in parts, by ask ID
	heard    bool
	version  int
	handlers map[string]int // nil: not known yet (no hello, no ping)
	absent   time.Time      // asks fail at once until then (ErrNotInstalled)
}

// New returns a Client on bus; eventID is the client event ID its answer
// subscription takes (any ID of the host's not used for another CommBus
// event).
func New(bus Bus, eventID uint32, opt Options) *Client {
	return &Client{bus: bus, eventID: eventID, opt: opt.withDefaults(), wait: map[string]chan Answer{}, joins: map[string]*join{}}
}

// Start subscribes to the script's answers. Call it once per connection
// (after Reset on a new one).
func (c *Client) Start() error {
	c.mu.Lock()
	bus := c.bus
	c.mu.Unlock()
	if bus == nil {
		return errors.New("insim: no connection")
	}
	return bus.SubscribeToCommBusEvent(c.eventID, AnswerEvent)
}

// Reset forgets what was heard (a new connection, on bus; nil keeps the
// bus): the script counts as not heard until it answers or says hello.
// Call Start again.
func (c *Client) Reset(bus Bus) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if bus != nil {
		c.bus = bus
	}
	c.heard, c.version, c.handlers, c.absent = false, 0, nil, time.Time{}
}

// Present reports whether the script was heard since Start (a hello or an
// answer).
func (c *Client) Present() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.heard
}

// Version is the script core's protocol version (0 not heard).
func (c *Client) Version() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.version
}

// Handlers are the script's handlers and their versions, from its hello
// or a ping; nil when not known yet (Need pings).
func (c *Client) Handlers() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.handlers)
}

// Has reports whether the script has handler name (as far as known).
func (c *Client) Has(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.handlers[name]
	return ok
}

// Need makes sure the script has handler name at version min or newer,
// pinging it when its handlers are not known yet: ErrUpdatePackage when
// not, ErrNotInstalled without the package. Wrappers call it first.
func (c *Client) Need(ctx context.Context, name string, min int) error {
	c.mu.Lock()
	known := c.handlers != nil
	c.mu.Unlock()
	if !known {
		if err := c.Refresh(ctx); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.version < ProtocolVersion {
		return fmt.Errorf("%w: its core is version %d, %d needed", ErrUpdatePackage, c.version, ProtocolVersion)
	}
	v, ok := c.handlers[name]
	if !ok {
		return fmt.Errorf("%w: it has no handler %q", ErrUpdatePackage, name)
	}
	if v < min {
		return fmt.Errorf("%w: handler %q is version %d, %d needed", ErrUpdatePackage, name, v, min)
	}
	return nil
}

// Refresh pings the script for its version and handlers.
func (c *Client) Refresh(ctx context.Context) error {
	var res struct {
		Version  int            `json:"version"`
		Handlers map[string]int `json:"handlers"`
	}
	if err := c.CallExtra(ctx, Ping, struct{}{}, &res, 0); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if res.Handlers == nil {
		res.Handlers = map[string]int{}
	}
	c.handlers = res.Handlers
	if res.Version != 0 {
		c.version = res.Version
	}
	return nil
}

// Call asks handler with req (JSON-encoded) and decodes its res into res
// (nil: dropped).
func (c *Client) Call(ctx context.Context, handler string, req, res any) error {
	return c.CallExtra(ctx, handler, req, res, 0)
}

// CallExtra is Call waiting extra beyond the timeout (a handler that
// waits in the sim).
func (c *Client) CallExtra(ctx context.Context, handler string, req, res any, extra time.Duration) error {
	if handler == "" {
		return errors.New("insim: no handler")
	}
	c.mu.Lock()
	_, has := c.handlers[handler]
	lacks := c.handlers != nil && !has && handler != Ping
	c.mu.Unlock()
	if lacks {
		return fmt.Errorf("%w: it has no handler %q", ErrUpdatePackage, handler)
	}
	var raw json.RawMessage
	if req != nil {
		b, err := json.Marshal(req)
		if err != nil {
			return fmt.Errorf("insim: %s request: %w", handler, err)
		}
		raw = b
	}
	a, err := c.ask(ctx, Ask{Handler: handler, Req: raw}, extra)
	if err != nil {
		return err
	}
	if !a.OK {
		if a.Code == CodeUnknownHandler {
			return fmt.Errorf("%w: it has no handler %q", ErrUpdatePackage, handler)
		}
		return fmt.Errorf("%w: %s: %s", ErrFailed, handler, a.Error)
	}
	if res != nil && len(a.Res) > 0 {
		if err := json.Unmarshal(a.Res, res); err != nil {
			return fmt.Errorf("insim: %s answer: %w", handler, err)
		}
	}
	return nil
}

// ask sends q with a fresh ID, again every Resend, until its answer, the
// timeout (plus extra) or ctx ends.
func (c *Client) ask(ctx context.Context, q Ask, extra time.Duration) (Answer, error) {
	c.mu.Lock()
	bus := c.bus
	c.seq++
	q.ID = strconv.Itoa(c.seq)
	ch := make(chan Answer, 1)
	c.wait[q.ID] = ch
	absent := !c.heard && time.Now().Before(c.absent)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.wait, q.ID)
		delete(c.joins, q.ID)
		c.mu.Unlock()
	}()
	if bus == nil {
		return Answer{}, errors.New("insim: no connection")
	}
	data, err := json.Marshal(q)
	if err != nil {
		return Answer{}, err
	}
	send := func() error {
		return bus.CallCommBusEvent(AskEvent, types.SIMCONNECT_COMM_BUS_BROADCAST_TO_JS, string(data))
	}
	if err := send(); err != nil {
		return Answer{}, fmt.Errorf("insim: sending: %w", err)
	}
	if absent {
		return Answer{}, ErrNotInstalled // sent all the same: a late script answers, and is heard
	}
	deadline := time.NewTimer(c.opt.Timeout + extra)
	defer deadline.Stop()
	resend := time.NewTicker(c.opt.Resend)
	defer resend.Stop()
	for {
		select {
		case a := <-ch:
			return a, nil
		case <-resend.C:
			// Parts still coming in: no resend, which would have the core
			// send every part again.
			c.mu.Lock()
			j := c.joins[q.ID]
			coming := j != nil && !j.over && time.Since(j.at) < c.opt.Resend
			c.mu.Unlock()
			if coming {
				continue
			}
			if err := send(); err != nil {
				return Answer{}, fmt.Errorf("insim: sending: %w", err)
			}
		case <-deadline.C:
			c.mu.Lock()
			defer c.mu.Unlock()
			if !c.heard {
				c.absent = time.Now().Add(c.opt.Backoff)
				return Answer{}, ErrNotInstalled
			}
			return Answer{}, ErrTimeout
		case <-ctx.Done():
			return Answer{}, ctx.Err()
		}
	}
}

// HandleData takes one whole CommBus call on eventID (Handle joins the
// SimConnect parts of it): false when it is not the client's. An answer
// the core sent in parts (KindPart, one call each) is joined here and
// handed on once whole.
func (c *Client) HandleData(eventID uint32, data string) bool {
	if eventID != c.eventID {
		return false
	}
	var a Answer
	if json.Unmarshal([]byte(data), &a) != nil {
		return true // the client's event, unreadable
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// Every message of the core carries its version: none is an older one.
	c.heard, c.absent, c.version = true, time.Time{}, a.Version
	if a.Kind == "hello" {
		c.handlers = maps.Clone(a.Handlers)
		if c.handlers == nil {
			c.handlers = map[string]int{}
		}
		return true
	}
	if a.Kind == KindPart {
		c.partLocked(a)
		return true
	}
	c.deliverLocked(a)
	return true
}

// deliverLocked hands answer a to its waiting ask.
func (c *Client) deliverLocked(a Answer) {
	if a.ID == "" {
		return
	}
	if ch := c.wait[a.ID]; ch != nil {
		select {
		case ch <- a:
		default: // a repeated answer: the first is taken
		}
	}
}

// partLocked adds part p to its answer's join, and hands the answer on
// once every part is there. Parts of an ask not waiting, duplicates, and
// parts out of range are dropped; a part that says another count of parts
// starts the join again (another split of the answer).
func (c *Client) partLocked(p Answer) {
	id := p.PartOf
	if id == "" || c.wait[id] == nil || p.Parts < 1 || p.Parts > maxParts || p.Part < 0 || p.Part >= p.Parts {
		return
	}
	j := c.joins[id]
	if j != nil && !j.over && len(j.data) != p.Parts {
		delete(c.joins, id)
		j = nil
	}
	if j == nil {
		if len(c.joins) >= maxJoins {
			return
		}
		j = &join{data: make([]string, p.Parts), got: make([]bool, p.Parts)}
		c.joins[id] = j
	}
	j.at = time.Now()
	if j.over || j.got[p.Part] {
		return
	}
	if j.size+len(p.Data) > MaxAnswerBytes {
		j.over, j.data, j.got = true, nil, nil
		return
	}
	j.data[p.Part], j.got[p.Part] = p.Data, true
	j.have++
	j.size += len(p.Data)
	if j.have < len(j.data) {
		return
	}
	delete(c.joins, id)
	var b strings.Builder
	b.Grow(j.size)
	for _, d := range j.data {
		b.WriteString(d)
	}
	var a Answer
	if json.Unmarshal([]byte(b.String()), &a) != nil || a.ID != id || a.Kind != "" {
		return
	}
	c.deliverLocked(a)
}

// Handle takes msg when it is the client's answer (a CommBus message on
// its event ID, joined when sent in parts): true when it was.
func (c *Client) Handle(msg engine.Message) bool {
	cb := msg.AsCommBus()
	if cb == nil || uint32(cb.UEventID) != c.eventID {
		return false
	}
	if id, data, ok := c.asm.Add(&msg); ok {
		c.HandleData(id, data)
	}
	return true
}
