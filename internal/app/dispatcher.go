package app

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/mrechtien/mixgo/internal/config"
	"github.com/mrechtien/mixgo/internal/display"
	"github.com/mrechtien/mixgo/internal/input"
	"github.com/mrechtien/mixgo/internal/mixer"
	"github.com/mrechtien/mixgo/internal/tempo"
)

// tempoTolerance absorbs rounding differences between the tempo MixGo sent
// and the tempo the mixer reports back, so the LED blinker is not restarted
// (which resets its phase) for the same tempo.
const tempoTolerance = 2 * time.Millisecond

const (
	// settleTime is how long state reports for a target are ignored after a
	// local command. Answers to queries sent before the command (a poll) or
	// right after it may still carry the previous state, because the mixer
	// can answer before it has applied the command. Without the window such
	// a stale answer would override the new state, and the next toggle press
	// would re-send the state the mixer already has.
	settleTime = time.Second
	// readBackTimeout bounds the query at the end of the settle window.
	readBackTimeout = 2 * time.Second
)

// Dispatcher maps input events to mixer commands and LED updates. It also
// keeps the state of all bound targets (mutes and delay tempo), which is
// updated both by local commands and by state reported from the mixer (see
// Apply).
type Dispatcher struct {
	log      *slog.Logger
	mixer    mixer.Mixer
	reader   mixer.StateReader // nil if the mixer cannot report its state
	panel    display.Panel
	bindings map[input.Key]config.Binding
	// byTarget lists the bound controls per target; several controls may
	// act on the same target.
	byTarget map[mixer.Target][]input.Key

	detectors map[input.Key]*tempo.Detector
	blinkers  map[input.Key]*blinker
	muted     map[mixer.Target]bool
	tempos    map[mixer.Target]time.Duration
	// settling holds, per target, the end of the settle window after a
	// local command; see settleTime.
	settling   map[mixer.Target]time.Time
	settleTime time.Duration

	mu sync.Mutex
}

// NewDispatcher creates a dispatcher for the given bindings.
func NewDispatcher(cfg config.Config, m mixer.Mixer, panel display.Panel, log *slog.Logger) (*Dispatcher, error) {
	if log == nil {
		log = slog.Default()
	}
	d := &Dispatcher{
		log:       log.With("component", "dispatcher"),
		mixer:     m,
		panel:     panel,
		bindings:  make(map[input.Key]config.Binding, len(cfg.Bindings)),
		byTarget:  make(map[mixer.Target][]input.Key),
		detectors: make(map[input.Key]*tempo.Detector),
		blinkers:  make(map[input.Key]*blinker),
		muted:     make(map[mixer.Target]bool),
		tempos:    make(map[mixer.Target]time.Duration),
		settling:  make(map[mixer.Target]time.Time),

		settleTime: settleTime,
	}
	if reader, ok := m.(mixer.StateReader); ok {
		d.reader = reader
	}

	limits := m.TapDelayLimits()
	for _, binding := range cfg.Bindings {
		key := input.Key{Channel: cfg.Input.Channel, Control: binding.Control}
		if _, exists := d.bindings[key]; exists {
			return nil, fmt.Errorf("duplicate binding for control %d", binding.Control)
		}
		d.bindings[key] = binding

		if target, ok := stateTarget(binding); ok {
			d.byTarget[target] = append(d.byTarget[target], key)
		}
		if binding.Action != config.ActionTapDelay {
			continue
		}
		d.detectors[key] = tempo.New(limits.Max, limits.MaxTaps)
		if binding.LED != nil {
			d.blinkers[key] = newBlinker(panel, *binding.LED, d.log)
		}
	}
	return d, nil
}

// Handle processes a single input event. Events are processed serially to keep
// mute state and tap tempo consistent.
func (d *Dispatcher) Handle(ctx context.Context, ev input.Event) {
	d.mu.Lock()
	defer d.mu.Unlock()

	key := input.Key{Channel: ev.Channel, Control: ev.Control}
	binding, ok := d.bindings[key]
	if !ok {
		d.log.Debug("unmapped input", "channel", ev.Channel, "control", ev.Control, "value", ev.Value)
		return
	}

	switch binding.Action {
	case config.ActionMuteGroup, config.ActionMuteChannel:
		d.handleMute(ctx, binding, ev)
	case config.ActionTapDelay:
		d.handleTap(ctx, binding, key, ev)
	default:
		d.log.Warn("unsupported action", "action", binding.Action)
	}
}

func (d *Dispatcher) handleMute(ctx context.Context, binding config.Binding, ev input.Event) {
	target, _ := stateTarget(binding)

	pressed := ev.Value == binding.OnValue
	var desired bool
	switch binding.Mode {
	case config.ModeToggle:
		if !pressed {
			return
		}
		desired = !d.muted[target]
	case config.ModeMomentary:
		desired = pressed
	default:
		desired = pressed
	}

	if err := d.mixer.SetMuted(ctx, target, desired); err != nil {
		d.log.Warn("failed to set mute", "target", target.Number, "kind", target.Kind, "muted", desired, "error", err)
		return
	}
	d.muted[target] = desired
	d.setLEDs(target, desired)
	d.settle(ctx, target)
}

func (d *Dispatcher) handleTap(ctx context.Context, binding config.Binding, key input.Key, ev input.Event) {
	if ev.Value != binding.OnValue {
		return
	}

	if binding.LED != nil {
		if err := d.panel.Pulse(*binding.LED, 100*time.Millisecond); err != nil {
			d.log.Warn("failed to pulse led", "pin", *binding.LED, "error", err)
		}
	}

	detector := d.detectors[key]
	if detector == nil {
		return
	}
	interval, ready := detector.Tap(ev.At)

	// Always forward the tap: CQ derives the tempo from repeated soft key
	// events and ignores the tempo argument.
	if err := d.mixer.SetTapTempo(ctx, binding.Target, interval); err != nil {
		d.log.Warn("failed to set tap tempo", "fx", binding.Target, "error", err)
		return
	}

	if ready && interval > 0 {
		target, _ := stateTarget(binding)
		d.tempos[target] = interval
		d.startBlinkers(target, interval)
		d.settle(ctx, target)
	}
}

// settle starts the settle window for target after a local command and
// reads the state back when it ends, so the final mixer state - including a
// command the mixer did not accept - is reported. d.mu must be held.
func (d *Dispatcher) settle(ctx context.Context, target mixer.Target) {
	if d.reader == nil {
		return
	}
	d.settling[target] = time.Now().Add(d.settleTime)
	time.AfterFunc(d.settleTime, func() {
		if ctx.Err() != nil {
			return
		}
		queryCtx, cancel := context.WithTimeout(ctx, readBackTimeout)
		defer cancel()
		if err := d.reader.QueryState(queryCtx, []mixer.Target{target}); err != nil {
			d.log.Debug("failed to read back state", "target", target.Number, "kind", target.Kind, "error", err)
		}
	})
}

// Apply updates the local state from a state report of the mixer and updates
// the LEDs of all bindings for the target. Reports for unbound targets are
// ignored.
func (d *Dispatcher) Apply(update mixer.Update) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if _, bound := d.byTarget[update.Target]; !bound {
		return
	}
	target := update.Target
	if until, ok := d.settling[target]; ok {
		if time.Now().Before(until) {
			d.log.Debug("ignoring state report while a command settles", "kind", target.Kind, "target", target.Number, "muted", update.Muted, "tempo", update.Tempo)
			return
		}
		delete(d.settling, target)
	}
	switch target.Kind {
	case mixer.KindMuteGroup, mixer.KindMuteChannel:
		prev, known := d.muted[target]
		d.muted[target] = update.Muted
		if known && prev == update.Muted {
			return
		}
		d.logChange(known, target, "muted", update.Muted)
		d.setLEDs(target, update.Muted)
	case mixer.KindTapDelay:
		if update.Tempo <= 0 {
			return
		}
		prev, known := d.tempos[target]
		if known && absDuration(prev-update.Tempo) <= tempoTolerance {
			return
		}
		d.tempos[target] = update.Tempo
		d.logChange(known, target, "tempo", update.Tempo)
		d.startBlinkers(target, update.Tempo)
	}
}

func (d *Dispatcher) logChange(known bool, target mixer.Target, key string, value any) {
	if known {
		d.log.Info("state changed on mixer", "kind", target.Kind, "target", target.Number, key, value)
	} else {
		d.log.Debug("initial state", "kind", target.Kind, "target", target.Number, key, value)
	}
}

// StateTargets returns the targets of all bindings, i.e. the mixer state the
// dispatcher depends on, in a stable order.
func (d *Dispatcher) StateTargets() []mixer.Target {
	d.mu.Lock()
	defer d.mu.Unlock()
	targets := make([]mixer.Target, 0, len(d.byTarget))
	for target := range d.byTarget {
		targets = append(targets, target)
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].Kind != targets[j].Kind {
			return targets[i].Kind < targets[j].Kind
		}
		return targets[i].Number < targets[j].Number
	})
	return targets
}

// setLEDs switches the LEDs of all bindings for target. d.mu must be held.
func (d *Dispatcher) setLEDs(target mixer.Target, on bool) {
	for _, key := range d.byTarget[target] {
		led := d.bindings[key].LED
		if led == nil {
			continue
		}
		if err := d.panel.Set(*led, on); err != nil {
			d.log.Warn("failed to set led", "pin", *led, "error", err)
		}
	}
}

// startBlinkers (re)starts the LED blinkers of all tap delay bindings for
// target. d.mu must be held.
func (d *Dispatcher) startBlinkers(target mixer.Target, interval time.Duration) {
	for _, key := range d.byTarget[target] {
		if blinker := d.blinkers[key]; blinker != nil {
			blinker.Start(interval)
		}
	}
}

// Close stops all LED blinkers.
func (d *Dispatcher) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, blinker := range d.blinkers {
		blinker.Stop()
	}
}

// stateTarget returns the mixer target of a binding.
func stateTarget(binding config.Binding) (mixer.Target, bool) {
	switch binding.Action {
	case config.ActionMuteGroup:
		return mixer.Target{Kind: mixer.KindMuteGroup, Number: binding.Target}, true
	case config.ActionMuteChannel:
		return mixer.Target{Kind: mixer.KindMuteChannel, Number: binding.Target}, true
	case config.ActionTapDelay:
		return mixer.Target{Kind: mixer.KindTapDelay, Number: binding.Target}, true
	default:
		return mixer.Target{}, false
	}
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
