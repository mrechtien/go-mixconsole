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
	// Mute messages: Note On with velocity 40-7F (on) or 01-3F (off),
	// followed by velocity 00 (Qu MIDI Protocol V1.9).
	muteOn  = 0x7F
	muteOff = 0x3F
)

// channelRanges are the Qu channel numbers (CH) that have a mute, i.e. the
// valid mute_channel targets. Mute groups (50-53) are a target of their own.
var channelRanges = []struct{ first, last uint8 }{
	{0x00, 0x03}, // FX sends 1-4
	{0x08, 0x0B}, // FX returns 1-4
	{0x10, 0x13}, // DCA groups 1-4
	{0x20, 0x3F}, // inputs 1-32
	{0x40, 0x42}, // stereo inputs 1-3
	{0x60, 0x66}, // mixes 1-4, 5-6, 7-8, 9-10
	{0x67, 0x67}, // main LR
	{0x68, 0x6B}, // groups 1-2 to 7-8
	{0x6C, 0x6D}, // matrix 1-2, 3-4
}

func isChannel(ch uint8) bool {
	for _, r := range channelRanges {
		if ch >= r.first && ch <= r.last {
			return true
		}
	}
	return false
}

// getSystemState is the "Get System State" request with the All Call SysEx
// header (Qu MIDI Protocol V1.9+). The Qu answers with its model and version
// and then pushes its current parameter state.
var getSystemState = []byte{0xF0, 0x00, 0x00, 0x1A, 0x50, 0x11, 0x01, 0x00, 0x7F, 0x10, 0x00, 0xF7}

// Mixer controls an Allen & Heath QU console over MIDI/TCP. It reads the
// mute messages the Qu transmits when a mute changes, and requests a state
// dump once per connection.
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
	return mixer.Capabilities{MuteGroup: true, MuteChannel: true, TapDelay: true}
}

// TapDelayLimits returns the supported tap tempo range.
func (m *Mixer) TapDelayLimits() mixer.TapDelayLimits {
	return mixer.TapDelayLimits{
		Min:     minDelayMillis * time.Millisecond,
		Max:     maxDelayMillis * time.Millisecond,
		MaxTaps: 3,
	}
}

// SetMuted sets a mute group (0-3) or the mute of a channel; channel
// targets are the Qu channel numbers (CH), see channelRanges.
func (m *Mixer) SetMuted(ctx context.Context, target mixer.Target, muted bool) error {
	switch target.Kind {
	case mixer.KindMuteGroup:
		if target.Number >= muteGroupCount {
			return fmt.Errorf("mute group %d out of range for QU (0-%d)", target.Number, muteGroupCount-1)
		}
		m.log.Debug("set mute group", "group", target.Number, "muted", muted)
		return m.sender.Send(ctx, muteMessage(muteGroupsStart+target.Number, muted))
	case mixer.KindMuteChannel:
		if !isChannel(target.Number) {
			return fmt.Errorf("channel 0x%02X has no mute on QU", target.Number)
		}
		m.log.Debug("set mute", "channel", fmt.Sprintf("0x%02X", target.Number), "muted", muted)
		return m.sender.Send(ctx, muteMessage(target.Number, muted))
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

// OnUpdate registers the receiver of mute state updates.
func (m *Mixer) OnUpdate(fn mixer.UpdateFunc) {
	m.handlerMu.Lock()
	m.handler = fn
	m.handlerMu.Unlock()
}

// QueryState requests the Qu's state once per connection if mutes are among
// targets. The Qu has no request for a single parameter; afterwards the
// state is kept current from the messages the Qu transmits on every change.
// The delay time is not read (see readme), so tap delay targets are skipped.
func (m *Mixer) QueryState(ctx context.Context, targets []mixer.Target) error {
	if !m.needSync.Load() || !hasMute(targets) {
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

// handleMessage decodes mute messages: Note On on a mute group or channel
// number with velocity 01-3F (off) or 40-7F (on). Velocity 00 and Note Off
// are the "release" half of a mute message and carry no state.
func (m *Mixer) handleMessage(msg midi.Message) {
	if msg.Channel() != midiChannel || msg.Type() != midi.TypeNoteOn || msg.Data2 == 0 {
		return
	}
	var target mixer.Target
	switch ch := msg.Data1; {
	case ch >= muteGroupsStart && ch < muteGroupsStart+muteGroupCount:
		target = mixer.Target{Kind: mixer.KindMuteGroup, Number: ch - muteGroupsStart}
	case isChannel(ch):
		target = mixer.Target{Kind: mixer.KindMuteChannel, Number: ch}
	default:
		return
	}
	update := mixer.Update{Target: target, Muted: msg.Data2 >= 0x40}
	m.log.Debug("received mute state", "kind", target.Kind, "target", target.Number, "muted", update.Muted)

	m.handlerMu.RLock()
	handler := m.handler
	m.handlerMu.RUnlock()
	if handler != nil {
		handler(update)
	}
}

func hasMute(targets []mixer.Target) bool {
	for _, target := range targets {
		if target.Kind == mixer.KindMuteGroup || target.Kind == mixer.KindMuteChannel {
			return true
		}
	}
	return false
}

// muteMessage returns the mute message for channel number ch: Note On with
// the mute velocity, then velocity 00.
func muteMessage(ch uint8, muted bool) []byte {
	velocity := byte(muteOff)
	if muted {
		velocity = muteOn
	}
	return []byte{0x90, ch, velocity, 0x90, ch, 0x00}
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
