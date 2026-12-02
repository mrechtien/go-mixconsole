package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/mrechtien/mixgo/internal/display"
)

// tapFlash is how long the tap delay LED lights up, both on a tap and on
// every beat while blinking at the tempo.
const tapFlash = 40 * time.Millisecond

// tapBeatPhase shifts the blink beats against the last tap, as a fraction of
// the interval. The CQ's own tap LED was observed to flash half an interval
// after the taps, so MixGo's LED does the same to stay aligned with it.
const tapBeatPhase = 0.5

// flashFor returns the LED on-time for a blink interval: tapFlash, but at
// most a quarter of the interval, so the LED is visibly off between beats.
func flashFor(interval time.Duration) time.Duration {
	if quarter := interval / 4; quarter < tapFlash {
		return quarter
	}
	return tapFlash
}

// blinker repeatedly pulses an LED at a given interval. A new Start replaces
// the previously running blink interval.
type blinker struct {
	panel display.Panel
	pin   uint8
	log   *slog.Logger

	mu       sync.Mutex
	cancel   context.CancelFunc
	interval time.Duration // current blink interval, 0 when stopped
}

func newBlinker(panel display.Panel, pin uint8, log *slog.Logger) *blinker {
	return &blinker{panel: panel, pin: pin, log: log}
}

// Start blinks at interval, with beats at anchor + (n + tapBeatPhase) *
// interval. anchor is the time of the last tap; a zero or stale anchor
// starts the beats from now.
func (b *blinker) Start(interval time.Duration, anchor time.Time) {
	if interval <= 0 {
		return
	}
	first := firstBeat(time.Now(), anchor, interval)

	b.mu.Lock()
	if b.cancel != nil {
		b.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.interval = interval
	b.mu.Unlock()

	pulse := flashFor(interval)

	go func() {
		wait := time.NewTimer(time.Until(first))
		defer wait.Stop()
		select {
		case <-ctx.Done():
			return
		case <-wait.C:
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if err := b.panel.Pulse(b.pin, pulse); err != nil {
				b.log.Warn("failed to pulse led", "pin", b.pin, "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// firstBeat returns the first beat after now: anchor + (n + tapBeatPhase) *
// interval for the smallest suitable n. An anchor that is unset, in the
// future or more than a few intervals old is replaced by now.
func firstBeat(now, anchor time.Time, interval time.Duration) time.Time {
	if anchor.IsZero() || anchor.After(now) || now.Sub(anchor) > 4*interval {
		anchor = now
	}
	beat := anchor.Add(time.Duration(float64(interval) * tapBeatPhase))
	for !beat.After(now) {
		beat = beat.Add(interval)
	}
	return beat
}

func (b *blinker) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
	b.interval = 0
}

// Interval returns the current blink interval, or zero when stopped.
func (b *blinker) Interval() time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.interval
}
