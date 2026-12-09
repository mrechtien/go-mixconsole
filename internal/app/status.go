package app

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/mrechtien/mixgo/internal/display"
)

const (
	// loadingPhase is the on and off time of the selected profile's LED
	// while the profile is being initialised.
	loadingPhase = 500 * time.Millisecond
	// failedPhase is the on and off time of all LEDs after a failure.
	failedPhase = 125 * time.Millisecond
	// failedDuration is how long the failure is shown before MixGo exits.
	failedDuration = 10 * time.Second
)

// statusDisplay shows the start-up state on LEDs: the selected profile's LED
// blinks while the profile is loading, and all known LEDs blink fast after a
// failure. It owns its panel, opening it on demand and closing it on Off, so
// the runtime display can take over the same pins.
type statusDisplay struct {
	open func() (display.Panel, error)
	log  *slog.Logger

	mu    sync.Mutex
	panel display.Panel
	stop  context.CancelFunc
	done  chan struct{}
}

// newStatusDisplay creates a status display. panel may be an already open
// panel (the bootstrap display) or nil; open (re)opens one when needed.
func newStatusDisplay(panel display.Panel, open func() (display.Panel, error), log *slog.Logger) *statusDisplay {
	if log == nil {
		log = slog.Default()
	}
	return &statusDisplay{panel: panel, open: open, log: log.With("component", "status")}
}

// Loading blinks led at a moderate tempo. A nil led shows nothing.
func (s *statusDisplay) Loading(led *uint8) {
	if led == nil {
		return
	}
	s.blink([]uint8{*led}, loadingPhase)
}

// Failed blinks all leds synchronously at a high tempo.
func (s *statusDisplay) Failed(leds []uint8) {
	s.blink(leds, failedPhase)
}

// Off stops blinking, switches the LEDs off and closes the panel. It is safe
// to call repeatedly; a later Loading or Failed opens the panel again.
func (s *statusDisplay) Off() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
	if s.panel != nil {
		if err := s.panel.Close(); err != nil {
			s.log.Warn("failed to close status display", "error", err)
		}
		s.panel = nil
	}
}

func (s *statusDisplay) blink(leds []uint8, phase time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
	if len(leds) == 0 {
		return
	}
	if s.panel == nil {
		if s.open == nil {
			return
		}
		panel, err := s.open()
		if err != nil {
			s.log.Warn("failed to open status display", "error", err)
			return
		}
		s.panel = panel
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.stop, s.done = cancel, done
	go func(panel display.Panel) {
		defer close(done)
		ticker := time.NewTicker(phase)
		defer ticker.Stop()
		on := true
		for {
			s.setAll(panel, leds, on)
			select {
			case <-ctx.Done():
				s.setAll(panel, leds, false)
				return
			case <-ticker.C:
				on = !on
			}
		}
	}(s.panel)
}

// stopLocked stops a running pattern and waits until its LEDs are off.
func (s *statusDisplay) stopLocked() {
	if s.stop == nil {
		return
	}
	s.stop()
	<-s.done
	s.stop, s.done = nil, nil
}

func (s *statusDisplay) setAll(panel display.Panel, leds []uint8, on bool) {
	for _, led := range leds {
		if err := panel.Set(led, on); err != nil {
			s.log.Debug("failed to set status led", "pin", led, "error", err)
		}
	}
}

// knownLEDs returns the distinct LEDs of profiles and bindings, sorted.
func knownLEDs(groups ...[]*uint8) []uint8 {
	set := map[uint8]struct{}{}
	for _, group := range groups {
		for _, led := range group {
			if led != nil {
				set[*led] = struct{}{}
			}
		}
	}
	leds := make([]uint8, 0, len(set))
	for led := range set {
		leds = append(leds, led)
	}
	sort.Slice(leds, func(i, j int) bool { return leds[i] < leds[j] })
	return leds
}
