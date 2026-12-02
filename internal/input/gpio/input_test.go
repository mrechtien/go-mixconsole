package gpio

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"periph.io/x/conn/v3/gpio"

	"github.com/mrechtien/mixgo/internal/input"
)

// step switches the simulated contact to level at the given offset.
type step struct {
	at    time.Duration
	level gpio.Level
}

// fakePin plays back a schedule of level changes in real time.
type fakePin struct {
	start    time.Time
	schedule []step

	mu   sync.Mutex
	seen gpio.Level // level at the last reported edge
}

func newFakePin(schedule ...step) *fakePin {
	return &fakePin{start: time.Now(), schedule: schedule}
}

func (p *fakePin) Read() gpio.Level {
	elapsed := time.Since(p.start)
	level := gpio.Low
	for _, s := range p.schedule {
		if s.at <= elapsed {
			level = s.level
		}
	}
	return level
}

// WaitForEdge reports an edge when the level differs from the last one seen.
func (p *fakePin) WaitForEdge(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		level := p.Read()
		p.mu.Lock()
		changed := level != p.seen
		p.seen = level
		p.mu.Unlock()
		if changed {
			return true
		}
		time.Sleep(500 * time.Microsecond)
	}
	return false
}

func listenFor(t *testing.T, pin *fakePin, d time.Duration) []input.Event {
	t.Helper()
	s := &Source{log: testLogger()}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var events []input.Event
	s.listen(ctx, pin, 17, func(ev input.Event) { events = append(events, ev) })
	return events
}

func values(events []input.Event) []uint8 {
	out := make([]uint8, len(events))
	for i, ev := range events {
		out[i] = ev.Value
	}
	return out
}

func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }

func TestListenDebouncesPressAndRelease(t *testing.T) {
	// A press with bounce, held for ~200 ms, and a release whose bounce
	// closes the contact again for 10 ms - the case that the old 5 ms
	// debounce reported as a second press.
	pin := newFakePin(
		step{ms(20), gpio.High}, step{ms(22), gpio.Low}, step{ms(24), gpio.High}, step{ms(27), gpio.Low}, step{ms(29), gpio.High},
		step{ms(230), gpio.Low}, step{ms(233), gpio.High}, step{ms(243), gpio.Low}, step{ms(246), gpio.High}, step{ms(248), gpio.Low},
	)
	events := listenFor(t, pin, ms(450))

	if got := values(events); len(got) != 2 || got[0] != 1 || got[1] != 0 {
		t.Fatalf("values = %v, want one press and one release [1 0]", got)
	}
	// The event time is when the level settled (bounce ends at 29 ms; under
	// load a short dip may be missed), not when debouncing ended (~60 ms).
	if offset := events[0].At.Sub(pin.start); offset < ms(15) || offset > ms(45) {
		t.Errorf("press time offset = %s, want about 20-30ms", offset)
	}
	if events[0].Key.Control != 17 {
		t.Errorf("control = %d, want 17", events[0].Key.Control)
	}
}

func TestListenIgnoresShortGlitch(t *testing.T) {
	// A 10 ms spike (e.g. interference) is no press.
	pin := newFakePin(step{ms(20), gpio.High}, step{ms(30), gpio.Low})
	if events := listenFor(t, pin, ms(200)); len(events) != 0 {
		t.Fatalf("events = %v, want none", values(events))
	}
}

func TestListenFastTaps(t *testing.T) {
	// Clean taps 150 ms apart (tap tempo) are all reported.
	var schedule []step
	for i := 0; i < 3; i++ {
		base := 20 + i*150
		schedule = append(schedule, step{ms(base), gpio.High}, step{ms(base + 60), gpio.Low})
	}
	events := listenFor(t, newFakePin(schedule...), ms(600))
	if got := values(events); len(got) != 6 {
		t.Fatalf("values = %v, want three press/release pairs", got)
	}
	if interval := events[2].At.Sub(events[0].At); interval < ms(140) || interval > ms(160) {
		t.Errorf("tap interval = %s, want about 150ms", interval)
	}
}

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
