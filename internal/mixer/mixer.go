// Package mixer defines the mixer port used by the application.
package mixer

import (
	"context"
	"errors"
	"time"
)

// Kind identifies a controllable mixer feature.
type Kind uint8

const (
	KindMuteGroup Kind = iota
	KindMuteChannel
	KindTapDelay
)

// String implements fmt.Stringer.
func (k Kind) String() string {
	switch k {
	case KindMuteGroup:
		return "mute_group"
	case KindMuteChannel:
		return "mute_channel"
	case KindTapDelay:
		return "tap_delay"
	default:
		return "unknown"
	}
}

// Target selects a concrete mixer element.
type Target struct {
	Kind   Kind
	Number uint8
}

// Capabilities describes which features a mixer implementation supports.
type Capabilities struct {
	MuteGroup   bool
	MuteChannel bool
	TapDelay    bool
}

// Supports reports whether the capability set contains k.
func (c Capabilities) Supports(k Kind) bool {
	switch k {
	case KindMuteGroup:
		return c.MuteGroup
	case KindMuteChannel:
		return c.MuteChannel
	case KindTapDelay:
		return c.TapDelay
	default:
		return false
	}
}

// TapDelayLimits describes the tap tempo range of a mixer.
type TapDelayLimits struct {
	Min     time.Duration
	Max     time.Duration
	MaxTaps int
}

// ErrUnsupported is returned when an operation is not supported by a mixer.
var ErrUnsupported = errors.New("operation not supported by mixer")

// Mixer is the mixer port. Implementations encode protocol messages and send
// them through a transport.
type Mixer interface {
	Name() string
	Capabilities() Capabilities
	TapDelayLimits() TapDelayLimits
	// SetMuted sets the mute state of a mute group or a mute channel.
	SetMuted(ctx context.Context, target Target, muted bool) error
	// SetTapTempo sends a tap event. A zero tempo means that the tap detector
	// does not have enough data yet; mixers that need a concrete tempo ignore it.
	SetTapTempo(ctx context.Context, fx uint8, tempo time.Duration) error
	Close() error
}

// Prober is an optional port implemented by mixers that can check that the
// console is reachable, e.g. to wait for the network at start-up.
type Prober interface {
	// Probe returns nil when the console answered. The caller bounds the
	// wait with ctx.
	Probe(ctx context.Context) error
}

// Update reports the state of a target as seen by the mixer. Which field is
// set depends on Target.Kind.
type Update struct {
	Target Target
	// Muted is the state of a KindMuteGroup or KindMuteChannel target.
	Muted bool
	// Tempo is the delay time of a KindTapDelay target. Zero means unknown.
	Tempo time.Duration
}

// UpdateFunc receives state updates from a mixer.
type UpdateFunc func(Update)

// StateReader is an optional port implemented by mixers that can report their
// internal state. Updates are delivered both in response to QueryState and
// when the state changes on the console itself (or through another client).
type StateReader interface {
	// OnUpdate registers fn as the receiver of state updates, replacing any
	// previous one; nil unregisters it. fn is called from a transport
	// goroutine and must not block.
	OnUpdate(fn UpdateFunc)
	// QueryState asks the mixer for the current state of targets. Answers
	// arrive asynchronously through the OnUpdate handler. Targets of kinds
	// without readable state are skipped.
	QueryState(ctx context.Context, targets []Target) error
}
