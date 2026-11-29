package worldtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mrlm-net/simconnect/pkg/airport"
	"github.com/mrlm-net/simconnect/pkg/traffic"
	"github.com/mrlm-net/simconnect/pkg/traffic/world"
)

// Options start a Harness.
type Options struct {
	// DataDir is the offline data's root (a simconnect-data checkout):
	// <DataDir>/<ICAO>/layout.json, procedures.json, ...
	DataDir string
	// ICAO is the airport loaded, and where the user aircraft starts.
	ICAO string
	// World is passed on to world.New, with SimlessAI on, the airport cache
	// the harness's, and Output io.Discard unless set; OnTransmission is
	// still called, after the harness has heard it.
	World world.Options
	// FrameRate is how many simulator frames a second the loopback sends;
	// 0: 30. With Manual, fewer frames make a step of time cheaper (each
	// frame moves our aircraft up to traffic.MaxFrameStepSeconds).
	FrameRate int
	// Manual runs the traffic and the World on a traffic.ManualClock (set
	// process-wide until Close) standing at Start: time moves only in
	// Advance and Until, frame by frame, each frame taken by the World
	// before the next, as fast as the machine runs them and the same every
	// run. Without it the wall clock runs and Advance waits.
	Manual bool
	// Start is the manual clock's time at the start; zero: 2026-10-20
	// 10:00 UTC (midday at LKPR).
	Start time.Time
	// Seed seeds the traffic's random choices (traffic.SetRandomSeed); 0:
	// WORLDTEST_SEED, else a new one each run. It is printed, for a failure
	// to be run again.
	Seed uint64
	// AircraftTitles are the aircraft models the loopback lists (nil:
	// DefaultAircraftTitles), set before the World asks.
	AircraftTitles []string
	// GroundTitles are the ground vehicle models it lists (nil:
	// DefaultGroundTitles), set before the World asks.
	GroundTitles []string
}

// Harness is a World running on a Loopback: no simulator.
type Harness struct {
	// ownData: the settings folder made for it, removed at Close.
	ownData   string
	closeOnce sync.Once
	World     *world.World
	Sim       *Loopback
	ICAO      string
	// Layout is the airport loaded.
	Layout *airport.Layout

	// Clock is the manual clock (Options.Manual), nil on the wall clock.
	Clock *traffic.ManualClock
	// Seed is the traffic's random seed (Options.Seed, WORLDTEST_SEED):
	// a scenario seeds its own choices from it, for a run to replay.
	Seed uint64

	frame  time.Duration
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	heard  []traffic.Transmission

	// stallAfter (stepTimeout) and stacksTo (stderr): a frame not taken
	// within stallAfter is a hung World, whose stacks go to stacksTo (hung).
	stallAfter time.Duration
	stacksTo   io.Writer
	// fed counts the loopback's messages fed to the World: with the
	// loopback's sent count it covers one taken off its queue and not yet
	// fed (step).
	fed atomic.Int64
}

// Start runs a World on a new Loopback at o.ICAO and waits until its
// traffic is running (at most 15 s).
func Start(o Options) (*Harness, error) {
	if o.DataDir == "" || o.ICAO == "" {
		return nil, errors.New("worldtest: DataDir and ICAO are required")
	}
	if o.FrameRate <= 0 {
		o.FrameRate = 30
	}
	h := &Harness{done: make(chan struct{}), frame: time.Second / time.Duration(o.FrameRate), stallAfter: stepTimeout, stacksTo: os.Stderr}
	cache := airport.NewCache()
	wo := o.World
	wo.SimlessAI, wo.Cache = true, cache
	// Its settings in a folder of its own: not a stray file in the package's.
	if wo.DataDir == "" {
		dir, err := os.MkdirTemp("", "worldtest")
		if err != nil {
			return nil, err
		}
		wo.DataDir, h.ownData = dir, dir
	}
	seed := o.Seed
	if s, err := strconv.ParseUint(os.Getenv("WORLDTEST_SEED"), 10, 64); seed == 0 && err == nil {
		seed = s
	}
	for seed == 0 {
		seed = rand.Uint64()
	}
	traffic.SetRandomSeed(seed)
	h.Seed = seed
	fmt.Println("worldtest: WORLDTEST_SEED=" + strconv.FormatUint(seed, 10))
	if wo.ModelProviders == nil {
		wo.ModelProviders = map[string]bool{"FSLTL": true} // the live tests' models (DefaultAircraftTitles)
	}
	if wo.Output == nil {
		wo.Output = io.Discard
	}
	user := wo.OnTransmission
	wo.OnTransmission = func(t traffic.Transmission) {
		h.mu.Lock()
		h.heard = append(h.heard, t)
		h.mu.Unlock()
		if user != nil {
			user(t)
		}
	}
	h.World = world.New(wo)
	dir := filepath.Join(o.DataDir, strings.ToUpper(o.ICAO))
	if !fileExists(filepath.Join(dir, "layout.json")) {
		// An airport of another kind (#1618: TFFJ, an airfield):
		// <DataDir>/fields/<kind>/<ident> (world.AirportDataDir).
		if m, _ := filepath.Glob(filepath.Join(o.DataDir, "fields", "*", strings.ToUpper(o.ICAO), "layout.json")); len(m) > 0 {
			dir = filepath.Dir(m[0])
		}
	}
	icao, err := h.World.LoadAirportDir(dir)
	if err != nil {
		return nil, err
	}
	// The airports around (the simulator's facility list): the picture
	// gives each aircraft its airport from it (an emergency's rescue, the
	// player's sequence).
	if p := filepath.Join(o.DataDir, "airports.json"); fileExists(p) {
		if _, err := h.World.LoadAirportsFile(p); err != nil {
			return nil, err
		}
	}
	l, ok := cache.Layout(icao)
	if !ok {
		return nil, fmt.Errorf("worldtest: %s: no layout in %s", icao, o.DataDir)
	}
	h.ICAO, h.Layout = icao, l
	if o.Manual {
		if o.Start.IsZero() {
			o.Start = time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
		}
		h.Clock = traffic.NewManualClock(o.Start)
		traffic.SetTimeSource(h.Clock)
	}
	h.Sim = NewLoopback(l.Latitude, l.Longitude, l.Altitude/0.3048, 16384)
	h.Sim.SetTitles(o.AircraftTitles, o.GroundTitles)
	// The user aircraft parked on the smallest stand, not on the airport's
	// reference point: at LKPR that lies on runway 06/24, and the tower
	// held every departure and sent every arrival around for it.
	if len(l.Parking) > 0 {
		p := l.Parking[0]
		for _, s := range l.Parking[1:] {
			if s.Radius < p.Radius {
				p = s
			}
		}
		h.Sim.User(func(o *Object) { o.Lat, o.Lon, o.Heading = p.Position.Lat, p.Position.Lon, p.Heading })
	}

	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // the World on the loopback
		defer wg.Done()
		_ = h.World.RunOn(ctx, h.Sim)
	}()
	go func() { // the loopback's messages to the World, as a host feeds them
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-h.Sim.Stream():
				h.World.Feed(m)
				h.fed.Add(1)
			}
		}
	}()
	if !o.Manual {
		wg.Add(1)
		go func() { // the simulator's frames, on the wall clock
			defer wg.Done()
			t := time.NewTicker(h.frame)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					h.Sim.Step()
				}
			}
		}()
	}
	go func() { wg.Wait(); close(h.done) }()
	if !h.Until(15*time.Second, func() bool { return h.World.Snapshot().Connected }) {
		h.Close()
		return nil, errors.New("worldtest: the World did not start")
	}
	return h, nil
}

// stepTimeout: a frame not taken in this long is a hung World, not a slow one.
const stepTimeout = 30 * time.Second

// stacksHead and stacksTail mark a hung World's stacks in a test's output.
const (
	stacksHead = "worldtest: hung: "
	stacksTail = "worldtest: end of the hung World's stacks"
)

// hung writes every goroutine's stack to w, then panics with msg: the
// panic itself names only the test's goroutine, not the one that holds
// the lock (#1652: TestWeatherAskedAfterCheckInAnswer on Linux took no
// frame, and the log showed nothing of the World).
func hung(w io.Writer, msg string) {
	buf := make([]byte, 1<<20)
	for {
		if n := runtime.Stack(buf, true); n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	fmt.Fprintf(w, "%s%s\n%s\n%s\n", stacksHead, msg, buf, stacksTail)
	panic(msg)
}

// Close stops the World and the loopback, and puts the wall clock back.
func (h *Harness) Close() {
	h.cancel()
	if h.Clock != nil {
		// Timers waiting on the manual clock (Sleep) run out.
		go func() {
			for i := 0; i < 100; i++ {
				select {
				case <-h.done:
					return
				default:
				}
				h.Clock.Advance(time.Second)
				time.Sleep(time.Millisecond)
			}
		}()
	}
	select {
	case <-h.done:
	case <-time.After(30 * time.Second):
		// Running on, it would disturb every later test.
		hung(h.stacksTo, "worldtest: the World did not stop within 30 s of Close")
	}
	h.closeOnce.Do(func() {
		if h.ownData != "" {
			os.RemoveAll(h.ownData)
		}
		traffic.SetRandomSeed(0)
		if h.Clock != nil {
			traffic.SetTimeSource(nil)
		}
	})
}

// Advance lets d go by: on the manual clock frame by frame (step), on the
// wall clock it waits.
func (h *Harness) Advance(d time.Duration) {
	if h.Clock == nil {
		time.Sleep(d)
		return
	}
	for left := d; left > 0; left -= h.frame {
		h.step(min(h.frame, left))
	}
}

// Until lets time go by until cond holds (true) or max has gone (false):
// on the manual clock frame by frame, cond checked after each; on the wall
// clock as WaitFor.
func (h *Harness) Until(max time.Duration, cond func() bool) bool {
	if h.Clock == nil {
		return h.WaitFor(max, cond)
	}
	for gone := time.Duration(0); ; gone += h.frame {
		if cond() {
			return true
		}
		if gone >= max {
			return false
		}
		h.step(h.frame)
	}
}

// step moves the manual clock d on and sends the frame, then waits until
// the World has taken every message of it and every tick of its tickers.
// Not waiting for the ticks, a slow run (the race detector) stepped on
// past the once-a-second control tick, whose missed ticks were dropped:
// clearances, the controllers' calls and the schedule then ran seconds
// apart in traffic time, and a test ran out of its traffic time.
// A tick's work still running after the moment for what was taken is
// waited for too (#1645). The moment comes first: the work runs in it, and
// only work longer than it costs the step any time. Every message sent is
// fed and handled before the step ends, the one being handled too
// (World.InFlight; the race detector's slow run moved the clock on during
// an arrival's frame, "its frame took 50ms", and the exit turn read twice
// its heading rate).
func (h *Harness) step(d time.Duration) {
	h.Clock.Advance(d)
	h.Sim.Step()
	deadline := time.Now().Add(h.stallAfter)
	for len(h.Sim.out) != 0 || h.Sim.sentCount() != h.fed.Load() || h.World.InFlight() != 0 || h.Clock.TicksWaiting() != 0 {
		if time.Now().After(deadline) {
			hung(h.stacksTo, "worldtest: the World did not take a frame within "+h.stallAfter.String())
		}
		time.Sleep(50 * time.Microsecond)
	}
	// What the last message started (a controller's events) runs on: a
	// moment for it.
	time.Sleep(300 * time.Microsecond)
	// Woken by the last of the work, no poll: a 50 µs sleep takes about
	// half a millisecond on Windows.
	done := h.Clock.WorkDone()
	select {
	case <-done:
		return
	default:
	}
	late := time.NewTimer(time.Until(deadline))
	defer late.Stop()
	select {
	case <-done:
	case <-late.C:
		hung(h.stacksTo, "worldtest: the World did not finish a tick's work within "+h.stallAfter.String())
	}
}

// WaitFor checks cond every 100 ms until it holds (true) or timeout passes
// (false).
func (h *Harness) WaitFor(timeout time.Duration, cond func() bool) bool {
	end := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Heard is every transmission so far, in order.
func (h *Harness) Heard() []traffic.Transmission {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]traffic.Transmission(nil), h.heard...)
}

// Said reports whether a transmission by or to callsign ("" any) had text
// containing sub (case ignored).
func (h *Harness) Said(callsign, sub string) bool {
	sub = strings.ToLower(sub)
	for _, t := range h.Heard() {
		if callsign != "" && !strings.EqualFold(t.Callsign, callsign) {
			continue
		}
		if strings.Contains(strings.ToLower(t.Text), sub) {
			return true
		}
	}
	return false
}

// Aircraft is our aircraft callsign's view now, false none.
func (h *Harness) Aircraft(callsign string) (world.ControlView, bool) {
	for _, v := range h.World.Snapshot().Aircraft {
		if strings.EqualFold(v.Tail, callsign) {
			return v, true
		}
	}
	return world.ControlView{}, false
}

// SetUser scripts the user aircraft: f sets it (position, heading,
// altitude, speed, on the ground, COM1), read by the World from the next
// second on.
func (h *Harness) SetUser(f func(o *Object)) { h.Sim.User(f) }

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
