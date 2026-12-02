package app

import (
	"sync"
	"testing"
	"time"
)

func TestFirstBeat(t *testing.T) {
	now := time.Date(2026, 12, 2, 20, 0, 0, 0, time.UTC)
	interval := 500 * time.Millisecond
	ms := func(n int) time.Duration { return time.Duration(n) * time.Millisecond }

	tests := []struct {
		name   string
		anchor time.Time
		want   time.Time
	}{
		{"tap just processed", now.Add(-ms(30)), now.Add(ms(220))},        // tap + 250ms
		{"half beat already passed", now.Add(-ms(300)), now.Add(ms(450))}, // tap + 750ms
		{"no anchor", time.Time{}, now.Add(ms(250))},
		{"stale anchor", now.Add(-time.Minute), now.Add(ms(250))},
		{"anchor in the future", now.Add(time.Second), now.Add(ms(250))},
	}
	for _, tt := range tests {
		if got := firstBeat(now, tt.anchor, interval); !got.Equal(tt.want) {
			t.Errorf("%s: firstBeat = %s, want %s", tt.name, got.Sub(now), tt.want.Sub(now))
		}
	}
}

// pulseTimes records when Pulse was called; safe for concurrent use.
type pulseTimes struct {
	fakePanel
	mu    sync.Mutex
	times []time.Time
}

func (p *pulseTimes) Pulse(uint8, time.Duration) error {
	p.mu.Lock()
	p.times = append(p.times, time.Now())
	p.mu.Unlock()
	return nil
}

func (p *pulseTimes) snapshot() []time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]time.Time(nil), p.times...)
}

func TestBlinkerBeatsBetweenTaps(t *testing.T) {
	panel := &pulseTimes{}
	b := newBlinker(panel, 26, testLogger())
	interval := 200 * time.Millisecond
	tap := time.Now()

	b.Start(interval, tap)
	time.Sleep(interval*2 + interval/4) // beats at +100ms and +300ms
	b.Stop()

	times := panel.snapshot()
	if len(times) != 2 {
		t.Fatalf("pulses = %d, want 2", len(times))
	}
	for i, at := range times {
		want := time.Duration(float64(interval)*tapBeatPhase) + time.Duration(i)*interval
		if offset := at.Sub(tap); offset < want-15*time.Millisecond || offset > want+30*time.Millisecond {
			t.Errorf("pulse %d at +%s, want about +%s", i, offset, want)
		}
	}
}
