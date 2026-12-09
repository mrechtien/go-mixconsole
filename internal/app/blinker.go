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

func (b *blinker) Start(interval time.Duration) {
	if interval <= 0 {
		return
	}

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
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := b.panel.Pulse(b.pin, pulse); err != nil {
					b.log.Warn("failed to pulse led", "pin", b.pin, "error", err)
				}
			}
		}
	}()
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
