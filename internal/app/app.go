// Package app wires the input, mixer and display adapters together and runs
// the MixGo event loop.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/mrechtien/mixgo/internal/config"
	"github.com/mrechtien/mixgo/internal/input"
	"github.com/mrechtien/mixgo/internal/mixer"
)

// Options configures the application.
type Options struct {
	// ConfigPath is a runtime configuration file. When set, bootstrap
	// selection is skipped.
	ConfigPath string
	// BootstrapPath is the profile selection configuration.
	BootstrapPath string
	// Logger is the root logger. slog.Default is used when nil.
	Logger *slog.Logger
}

// Run loads the configuration and runs the event loop until ctx is cancelled.
func Run(ctx context.Context, opts Options) error {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}

	cfg, err := loadConfig(ctx, opts, log)
	if err != nil {
		return err
	}

	mix, err := newMixer(cfg.Output, log)
	if err != nil {
		return fmt.Errorf("create mixer: %w", err)
	}
	defer func() {
		if err := mix.Close(); err != nil {
			log.Warn("failed to close mixer", "error", err)
		}
	}()

	if err := validateCapabilities(cfg.Bindings, mix); err != nil {
		return err
	}

	// Join the mixer's network and wait until the mixer answers before the
	// controls go live.
	if cfg.Network != nil {
		if err := awaitNetwork(ctx, *cfg.Network, newConnector(*cfg.Network, log), mix, networkRetryDelay, log); err != nil {
			return err
		}
	}

	panel, err := newPanel(cfg.Display, log)
	if err != nil {
		return fmt.Errorf("create display: %w", err)
	}
	defer func() {
		if err := panel.Close(); err != nil {
			log.Warn("failed to close display", "error", err)
		}
	}()

	src, err := newInput(cfg.Input, controlsFor(cfg.Bindings), log)
	if err != nil {
		return fmt.Errorf("create input: %w", err)
	}
	defer func() {
		if err := src.Close(); err != nil {
			log.Warn("failed to close input", "error", err)
		}
	}()

	dispatcher, err := NewDispatcher(cfg, mix, panel, log)
	if err != nil {
		return fmt.Errorf("create dispatcher: %w", err)
	}
	defer dispatcher.Close()

	// Keep the mute state and LEDs in line with the mixer, if it can report
	// its state. The syncer is stopped before the mixer is closed.
	syncCtx, stopSync := context.WithCancel(ctx)
	var syncWG sync.WaitGroup
	defer func() {
		stopSync()
		syncWG.Wait()
	}()
	stateSync := "unsupported"
	if reader, ok := mix.(mixer.StateReader); ok {
		poll := cfg.Output.StatePollInterval()
		stateSync = "push only"
		if poll > 0 {
			stateSync = "poll every " + poll.String()
		}
		s := newSyncer(reader, dispatcher.StateTargets(), poll, dispatcher.Apply, log)
		syncWG.Add(1)
		go func() {
			defer syncWG.Done()
			s.Run(syncCtx)
		}()
	}

	log.Info("mixgo started",
		"mixer", mix.Name(),
		"address", cfg.Output.Address,
		"input", cfg.Input.Type,
		"bindings", len(cfg.Bindings),
		"state_sync", stateSync,
	)

	err = src.Run(ctx, func(ev input.Event) {
		dispatcher.Handle(ctx, ev)
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("input: %w", err)
	}

	log.Info("mixgo stopped")
	return nil
}

// loadConfig returns the runtime configuration: the one given with
// --config, or the one selected in the bootstrap phase:
//
//  1. load the bootstrap configuration and check the profiles it offers
//  2. open the bootstrap input and display
//  3. light the LED of every profile and wait for a profile control; after
//     the bootstrap timeout the default profile is used
//
// The bootstrap hardware is closed again, and Run initialises input, display
// and mixer from the selected configuration.
func loadConfig(ctx context.Context, opts Options, log *slog.Logger) (config.Config, error) {
	bootstrapPath := opts.BootstrapPath
	if opts.ConfigPath != "" {
		// A bootstrap file given as configuration (e.g. "mixgo
		// config/bootstrap.yml") starts the profile selection.
		isBootstrap, err := config.IsBootstrap(opts.ConfigPath)
		if err != nil {
			return config.Config{}, err
		}
		if !isBootstrap {
			return config.Load(opts.ConfigPath)
		}
		log.Info("configuration is a bootstrap configuration, starting profile selection", "config", opts.ConfigPath)
		bootstrapPath = opts.ConfigPath
	}

	if bootstrapPath == "" {
		bootstrapPath = "config/bootstrap.yml"
	}
	boot, err := config.LoadBootstrap(bootstrapPath)
	if err != nil {
		return config.Config{}, fmt.Errorf("load bootstrap configuration (use --config to bypass bootstrap): %w", err)
	}
	boot, err = checkProfiles(boot, log)
	if err != nil {
		return config.Config{}, err
	}

	path := boot.Default
	if len(boot.Profiles) > 0 {
		if path, err = selectProfile(ctx, boot, log); err != nil {
			return config.Config{}, err
		}
	}
	log.Info("loading configuration", "config", path)
	return config.Load(path)
}

// checkProfiles validates the configuration of every profile up front, so a
// broken profile is reported at start-up instead of after it was selected.
// Broken profiles are not offered (their LED stays off); a broken default is
// an error. Without any usable profile the default is used directly.
func checkProfiles(boot config.Bootstrap, log *slog.Logger) (config.Bootstrap, error) {
	usable := make([]config.Profile, 0, len(boot.Profiles))
	for _, profile := range boot.Profiles {
		if _, err := config.Load(profile.Config); err != nil {
			log.Error("profile not available", "control", profile.Control, "error", err)
			continue
		}
		usable = append(usable, profile)
	}
	if boot.Default != "" {
		if _, err := config.Load(boot.Default); err != nil {
			return config.Bootstrap{}, fmt.Errorf("default profile: %w", err)
		}
	}
	if len(usable) == 0 {
		if boot.Default == "" {
			return config.Bootstrap{}, errors.New("no usable profile and no default configured")
		}
		log.Warn("no usable profile, using default", "config", boot.Default)
	}
	boot.Profiles = usable
	return boot, nil
}
