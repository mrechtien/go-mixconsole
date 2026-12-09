// Package qu implements the Allen & Heath QU mixer protocol.
package qu

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mrechtien/mixgo/internal/midi"
	"github.com/mrechtien/mixgo/internal/midi/nrpn"
	"github.com/mrechtien/mixgo/internal/mixer"
	"github.com/mrechtien/mixgo/internal/transport"
)

const (
	Name = "qu"

	minDelayMillis = 5
	maxDelayMillis = 1360

	midiChannel = 0

	muteGroupsStart = 0x50
	muteGroupCount  = 4
	muteOn          = 0x40
	muteOff         = 0x10
)

// getSystemState is the "Get System State" request with the All Call SysEx
// header (Qu MIDI Protocol V1.9+). The Qu answers with its model and version
// and then pushes its current parameter state.
var getSystemState = []byte{0xF0, 0x00, 0x00, 0x1A, 0x50, 0x11, 0x01, 0x00, 0x7F, 0x10, 0x00, 0xF7}

// Mixer controls an Allen & Heath QU console over MIDI/TCP. It reads the
// mute group messages the Qu transmits when a mute changes, and requests a
// state dump once per connection.
type Mixer struct {
	sender transport.Sender
	log    *slog.Logger

	// needSync is set until a state request was sent on the current
	// connection; the request makes the Qu push its full state, so it is not
	// repeated on every poll.
	needSync atomic.Bool

	rx     sync.Mutex
	parser midi.Parser

	handlerMu sync.RWMutex
	handler   mixer.UpdateFunc
}

var (
	_ mixer.Mixer       = (*Mixer)(nil)
	_ mixer.StateReader = (*Mixer)(nil)
	_ mixer.Prober      = (*Mixer)(nil)
)

// New creates a QU mixer for addr (host:port).
func New(addr string, log *slog.Logger) (*Mixer, error) {
	m := newMixer(log)
	sender, err := transport.NewTCP(addr,
		transport.WithReceiver(m.receive),
		transport.WithConnectHandler(func() { m.needSync.Store(true) }),
	)
	if err != nil {
		return nil, err
	}
	m.sender = sender
	return m, nil
}

func newWithSender(sender transport.Sender, log *slog.Logger) *Mixer {
	m := newMixer(log)
	m.sender = sender
	return m
}

func newMixer(log *slog.Logger) *Mixer {
	if log == nil {
		log = slog.Default()
	}
	m := &Mixer{log: log.With("component", "mixer/qu")}
	m.needSync.Store(true)
	return m
}

// Name returns the mixer type.
func (m *Mixer) Name() string { return Name }

// Capabilities reports supported features.
func (m *Mixer) Capabilities() mixer.Capabilities {
	return mixer.Capabilities{MuteGroup: true, TapDelay: true}
}

// TapDelayLimits returns the supported tap tempo range.
func (m *Mixer) TapDelayLimits() mixer.TapDelayLimits {
	return mixer.TapDelayLimits{
		Min:     minDelayMillis * time.Millisecond,
		Max:     maxDelayMillis * time.Millisecond,
		MaxTaps: 3,
	}
}

// SetMuted sets a mute group. Mute channels are not supported by QU.
func (m *Mixer) SetMuted(ctx context.Context, target mixer.Target, muted bool) error {
	switch target.Kind {
	case mixer.KindMuteGroup:
		if target.Number > 0x2F {
			return fmt.Errorf("mute group %d out of range for QU", target.Number)
		}
		m.log.Debug("set mute group", "group", target.Number, "muted", muted)
		return m.sender.Send(ctx, muteGroupMessage(target.Number, muted))
	case mixer.KindMuteChannel:
		return mixer.ErrUnsupported
	default:
		return mixer.ErrUnsupported
	}
}

// SetTapTempo converts tempo to the QU delay parameters and sends them. A zero
// tempo means that no average is available yet and is ignored.
func (m *Mixer) SetTapTempo(ctx context.Context, _ uint8, tempo time.Duration) error {
	if tempo <= 0 {
		return nil
	}
	coarse, fine := delayValues(tempo)
	m.log.Debug("set tap tempo", "tempo", tempo, "coarse", coarse, "fine", fine)
	message := append(
		nrpn.Message(0, 0x49, 0x05, fine, 0x05),
		nrpn.Message(0, 0x48, 0x05, coarse, 0x05)...,
	)
	return m.sender.Send(ctx, message)
}

// OnUpdate registers the receiver of mute group state updates.
func (m *Mixer) OnUpdate(fn mixer.UpdateFunc) {
	m.handlerMu.Lock()
	m.handler = fn
	m.handlerMu.Unlock()
}

// QueryState requests the Qu's state once per connection if mute groups are
// among targets. The Qu has no request for a single parameter; afterwards the
// state is kept current from the messages the Qu transmits on every change.
// The delay time is not read (see readme), so tap delay targets are skipped.
func (m *Mixer) QueryState(ctx context.Context, targets []mixer.Target) error {
	if !m.needSync.Load() || !hasMuteGroup(targets) {
		return nil
	}
	m.log.Debug("request system state")
	if err := m.sender.Send(ctx, getSystemState); err != nil {
		return err
	}
	// Cleared after sending: a reconnect during Send sets the flag again.
	m.needSync.Store(false)
	return nil
}

// Probe opens the MIDI/TCP connection, which the mixer then keeps using.
func (m *Mixer) Probe(ctx context.Context) error {
	if c, ok := m.sender.(transport.Connector); ok {
		return c.Connect(ctx)
	}
	return nil
}

// Close closes the transport.
func (m *Mixer) Close() error { return m.sender.Close() }

// receive parses MIDI data sent by the Qu.
func (m *Mixer) receive(data []byte) {
	m.rx.Lock()
	defer m.rx.Unlock()
	m.parser.Feed(data, m.handleMessage)
}

// handleMessage decodes mute group messages: Note On on the mute group
// channel with velocity 01-3F (off) or 40-7F (on). Velocity 00 and Note Off
// are the "release" half of a mute message and carry no state.
func (m *Mixer) handleMessage(msg midi.Message) {
	if msg.Channel() != midiChannel || msg.Type() != midi.TypeNoteOn || msg.Data2 == 0 {
		return
	}
	if msg.Data1 < muteGroupsStart || msg.Data1 >= muteGroupsStart+muteGroupCount {
		return
	}
	update := mixer.Update{
		Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: msg.Data1 - muteGroupsStart},
		Muted:  msg.Data2 >= 0x40,
	}
	m.log.Debug("received mute group state", "group", update.Target.Number, "muted", update.Muted)

	m.handlerMu.RLock()
	handler := m.handler
	m.handlerMu.RUnlock()
	if handler != nil {
		handler(update)
	}
}

func hasMuteGroup(targets []mixer.Target) bool {
	for _, target := range targets {
		if target.Kind == mixer.KindMuteGroup {
			return true
		}
	}
	return false
}

func muteGroupMessage(group uint8, muted bool) []byte {
	value := byte(muteOff)
	if muted {
		value = muteOn
	}
	channel := byte(muteGroupsStart) + group
	return []byte{0x90, channel, 0x7F, 0x90, channel, value}
}

func delayValues(tempo time.Duration) (coarse, fine uint8) {
	millis := int(tempo.Milliseconds())
	if millis <= minDelayMillis {
		// Limit to the default minimum of about 69 ms.
		return 0x3C, 0x00
	}
	if millis >= maxDelayMillis {
		return 0x7F, 0x7F
	}

	// According to the Allen & Heath MIDI specification (30 June 2014).
	value := math.Round(16383 * (math.Log10(float64(millis)) - math.Log10(5)) / 2.4346)
	coarse = uint8(math.Round(math.Floor(value / 128)))
	fine = uint8(math.Round(math.Mod(value, 128)))
	return coarse, fine
}
