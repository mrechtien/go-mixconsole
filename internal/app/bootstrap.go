package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/mrechtien/mixgo/internal/config"
	"github.com/mrechtien/mixgo/internal/display"
	"github.com/mrechtien/mixgo/internal/input"
)

const (
	defaultSelectTimeout = 30 * time.Second
	// releaseTimeout caps how long MixGo waits for the selection control to
	// be released before handing over to the runtime configuration.
	releaseTimeout = 3 * time.Second
	eventQueueSize = 16
)

// selectProfile runs the bootstrap phase: it opens the bootstrap input and
// display and lets the user pick a profile. The input is closed before it
// returns; the display stays open (returned in the selection) so it can show
// the loading state of the profile. On error everything is closed.
func selectProfile(ctx context.Context, boot config.Bootstrap, log *slog.Logger) (selection, display.Panel, error) {
	// Step 2: configure input and display from the bootstrap configuration.
	src, err := newInput(boot.Input, controlsForProfiles(boot.Profiles), log)
	if err != nil {
		return selection{}, nil, fmt.Errorf("bootstrap input: %w", err)
	}
	defer src.Close()

	panel, err := newPanel(boot.Display, log)
	if err != nil {
		return selection{}, nil, fmt.Errorf("bootstrap display: %w", err)
	}

	// Step 3: offer the profiles and wait for a selection.
	sel, err := newProfileSelector(boot, src, panel, log).Run(ctx)
	if err != nil {
		_ = panel.Close()
		return selection{}, nil, err
	}
	return sel, panel, nil
}

// profileSelector implements the profile selection on already opened
// hardware.
type profileSelector struct {
	boot    config.Bootstrap
	src     input.Source
	panel   display.Panel
	log     *slog.Logger
	keys    map[input.Key]config.Profile
	timeout time.Duration

	// releaseTimeout is overridable in tests.
	releaseTimeout time.Duration
}

func newProfileSelector(boot config.Bootstrap, src input.Source, panel display.Panel, log *slog.Logger) *profileSelector {
	if log == nil {
		log = slog.Default()
	}
	keys := make(map[input.Key]config.Profile, len(boot.Profiles))
	for _, profile := range boot.Profiles {
		keys[input.Key{Channel: boot.Input.Channel, Control: profile.Control}] = profile
	}
	return &profileSelector{
		boot:           boot,
		src:            src,
		panel:          panel,
		log:            log.With("component", "bootstrap"),
		keys:           keys,
		timeout:        boot.Timeout.Or(defaultSelectTimeout),
		releaseTimeout: releaseTimeout,
	}
}

// selection is the outcome of the waiting phase.
type selection struct {
	config string
	// profile is the selected profile, or the profile matching the default
	// configuration; nil when the default is not one of the profiles.
	profile *config.Profile
	// byPress is true when a control was pressed, false on timeout.
	byPress bool
}

// Run lights the LED of every profile, waits for a profile control to be
// pressed or for the timeout (selecting the default profile), switches the
// LEDs of the other profiles off and returns the selection. The selected
// profile's LED is left on; the caller shows the loading state with it.
func (s *profileSelector) Run(ctx context.Context) (selection, error) {
	// The input runs for the whole selection, including the confirmation,
	// so the release of the selection control is consumed here and does
	// not reach the runtime configuration.
	inputCtx, stopInput := context.WithCancel(ctx)
	events := make(chan input.Event, eventQueueSize)
	inputDone := make(chan error, 1)
	go func() {
		inputDone <- s.src.Run(inputCtx, func(ev input.Event) {
			select {
			case events <- ev:
			case <-inputCtx.Done():
			}
		})
	}()
	defer func() {
		stopInput()
		if inputDone != nil {
			<-inputDone
		}
	}()

	s.showProfiles()
	sel, err := s.wait(ctx, events, &inputDone)
	if err != nil {
		s.setAll(false)
		return selection{}, err
	}
	if err := s.confirm(ctx, sel, events, &inputDone); err != nil {
		s.setAll(false)
		return selection{}, err
	}
	return sel, nil
}

// showProfiles switches the LEDs of all profiles on to show which controls
// select a profile.
func (s *profileSelector) showProfiles() {
	s.log.Info("waiting for profile selection", "profiles", len(s.boot.Profiles), "timeout", s.timeout, "default", s.boot.Default)
	s.setAll(true)
}

// wait returns the profile whose control is pressed first, or the default
// profile when the timeout expires.
func (s *profileSelector) wait(ctx context.Context, events <-chan input.Event, inputDone *chan error) (selection, error) {
	timer := time.NewTimer(s.timeout)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return selection{}, ctx.Err()

		case err := <-*inputDone:
			// The source stopped by itself; only the timeout can select now.
			*inputDone = nil
			if err != nil && !errors.Is(err, context.Canceled) {
				return selection{}, fmt.Errorf("bootstrap input: %w", err)
			}

		case ev := <-events:
			profile, ok := s.keys[ev.Key]
			if !ok || ev.Value != profile.OnValue {
				continue
			}
			s.log.Info("profile selected", "control", profile.Control, "config", profile.Config)
			return selection{config: profile.Config, profile: &profile, byPress: true}, nil

		case <-timer.C:
			if s.boot.Default == "" {
				return selection{}, fmt.Errorf("no profile selected within %s and no default configured", s.timeout)
			}
			s.log.Info("no profile selected, using default", "config", s.boot.Default, "timeout", s.timeout)
			return selection{config: s.boot.Default, profile: s.profileFor(s.boot.Default)}, nil
		}
	}
}

// confirm leaves only the LED of the selected profile on and - if the
// profile was selected by a press - waits for the control to be released,
// at most releaseTimeout.
func (s *profileSelector) confirm(ctx context.Context, sel selection, events <-chan input.Event, inputDone *chan error) error {
	s.setAll(false)
	if sel.profile != nil {
		s.setLED(sel.profile.LED, true)
	}
	if !sel.byPress {
		return nil
	}
	releaseKey := input.Key{Channel: s.boot.Input.Channel, Control: sel.profile.Control}
	deadline := time.NewTimer(s.releaseTimeout)
	defer deadline.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev := <-events:
			if ev.Key == releaseKey && ev.Value != sel.profile.OnValue {
				return nil
			}
		case <-*inputDone:
			// The source stopped; no release can arrive any more.
			*inputDone = nil
			return nil
		case <-deadline.C:
			s.log.Warn("profile control still pressed, continuing", "control", sel.profile.Control)
			return nil
		}
	}
}

// profileFor returns the profile using path, or nil.
func (s *profileSelector) profileFor(path string) *config.Profile {
	for i := range s.boot.Profiles {
		if s.boot.Profiles[i].Config == path {
			profile := s.boot.Profiles[i]
			return &profile
		}
	}
	return nil
}

func (s *profileSelector) setAll(on bool) {
	for i := range s.boot.Profiles {
		s.setLED(s.boot.Profiles[i].LED, on)
	}
}

func (s *profileSelector) setLED(led *uint8, on bool) {
	if led == nil {
		return
	}
	if err := s.panel.Set(*led, on); err != nil {
		s.log.Warn("failed to set led", "pin", *led, "error", err)
	}
}
