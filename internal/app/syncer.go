package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/mrechtien/mixgo/internal/mixer"
)

const (
	// updateQueueSize buffers state updates between the transport reader and
	// the syncer. A full queue drops updates; the next poll recovers them.
	updateQueueSize = 256
	// defaultRetryDelay is used to retry a failed query when periodic
	// polling is disabled.
	defaultRetryDelay = 5 * time.Second
)

// syncer keeps the application state in line with the mixer state. It
// queries the mixer at start-up and then periodically, and applies all state
// updates the mixer reports - answers to queries as well as changes made on
// the console - on its own goroutine, so the transport reader never blocks on
// application locks.
type syncer struct {
	reader   mixer.StateReader
	targets  []mixer.Target
	interval time.Duration // 0 disables periodic polling
	apply    mixer.UpdateFunc
	log      *slog.Logger

	updates chan mixer.Update
	failing bool
}

func newSyncer(reader mixer.StateReader, targets []mixer.Target, interval time.Duration, apply mixer.UpdateFunc, log *slog.Logger) *syncer {
	if log == nil {
		log = slog.Default()
	}
	return &syncer{
		reader:   reader,
		targets:  targets,
		interval: interval,
		apply:    apply,
		log:      log.With("component", "syncer"),
		updates:  make(chan mixer.Update, updateQueueSize),
	}
}

// Run synchronises until ctx is cancelled.
func (s *syncer) Run(ctx context.Context) {
	if len(s.targets) == 0 {
		return
	}
	s.reader.OnUpdate(s.enqueue)
	defer s.reader.OnUpdate(nil)

	timer := time.NewTimer(0) // query immediately
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case update := <-s.updates:
			s.apply(update)
		case <-timer.C:
			if next := s.query(ctx); next > 0 {
				timer.Reset(next)
			}
		}
	}
}

// enqueue is the mixer update handler. It must not block.
func (s *syncer) enqueue(update mixer.Update) {
	select {
	case s.updates <- update:
	default:
		s.log.Warn("state update queue full, dropping update", "kind", update.Target.Kind, "target", update.Target.Number)
	}
}

// query requests the state of all targets and returns the delay until the
// next query, or zero if no further query is scheduled.
func (s *syncer) query(ctx context.Context) time.Duration {
	err := s.reader.QueryState(ctx, s.targets)
	switch {
	case err != nil && ctx.Err() != nil:
		return 0
	case err != nil:
		if !s.failing {
			s.log.Warn("failed to query mixer state, retrying", "error", err)
		} else {
			s.log.Debug("failed to query mixer state", "error", err)
		}
		s.failing = true
		if s.interval > 0 {
			return s.interval
		}
		return defaultRetryDelay
	case s.failing:
		s.log.Info("mixer state query recovered")
		s.failing = false
	}
	return s.interval
}
