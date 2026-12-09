// Package cq implements the Allen & Heath CQ mixer protocol.
package cq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/mrechtien/mixgo/internal/midi"
	"github.com/mrechtien/mixgo/internal/midi/nrpn"
	"github.com/mrechtien/mixgo/internal/mixer"
	"github.com/mrechtien/mixgo/internal/transport"
)

const Name = "cq"

const (
	// midiChannel is fixed on the CQ: MIDI channel 1.
	midiChannel = 0

	muteGroupMSB   = 0x04
	muteChannelMSB = 0x00

	maxDelayMillis = 2400
)

// Mixer controls an Allen & Heath CQ console over MIDI/TCP. It reads the
// console's NRPN output to report mute state changes.
type Mixer struct {
	sender transport.Sender
	log    *slog.Logger

	// rx guards the stream decoders; data may arrive from the reader of an
	// old and a new connection around a reconnect.
	rx      sync.Mutex
	parser  midi.Parser
	decoder nrpn.Decoder

	handlerMu sync.RWMutex
	handler   mixer.UpdateFunc
}

var (
	_ mixer.Mixer       = (*Mixer)(nil)
	_ mixer.StateReader = (*Mixer)(nil)
	_ mixer.Prober      = (*Mixer)(nil)
)

// New creates a CQ mixer for addr (host:port).
func New(addr string, log *slog.Logger) (*Mixer, error) {
	m := newMixer(log)
	sender, err := transport.NewTCP(addr, transport.WithReceiver(m.receive))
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
	return &Mixer{log: log.With("component", "mixer/cq")}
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
		Min:     0,
		Max:     maxDelayMillis * time.Millisecond,
		MaxTaps: 1,
	}
}

// SetMuted sets a mute group or mute channel.
func (m *Mixer) SetMuted(ctx context.Context, target mixer.Target, muted bool) error {
	msb, err := muteParam(target)
	if err != nil {
		return err
	}
	value := uint8(0)
	if muted {
		value = 1
	}
	m.log.Debug("set mute", "kind", target.Kind, "target", target.Number, "muted", muted)
	return m.send(ctx, nrpn.Message(midiChannel, msb, target.Number, 0, value))
}

// SetTapTempo sends the soft key event that drives the CQ tap tempo. The CQ
// calculates the tempo itself, so tempo is not used here.
func (m *Mixer) SetTapTempo(ctx context.Context, _ uint8, _ time.Duration) error {
	m.log.Debug("send tap tempo soft key")
	return m.send(ctx, softKeyDownMessage())
}

// OnUpdate registers the receiver of mute state updates.
func (m *Mixer) OnUpdate(fn mixer.UpdateFunc) {
	m.handlerMu.Lock()
	m.handler = fn
	m.handlerMu.Unlock()
}

// QueryState sends one NRPN "get" request per mute channel target in a single
// write. The CQ answers each with a regular mute message, which is reported
// through the OnUpdate handler. Targets without readable state are skipped:
// tap delay, and mute groups (see readableKind).
func (m *Mixer) QueryState(ctx context.Context, targets []mixer.Target) error {
	payload := make([]byte, 0, len(targets)*9)
	for _, target := range targets {
		if !readableKind(target.Kind) {
			continue
		}
		msb, err := muteParam(target)
		if errors.Is(err, mixer.ErrUnsupported) {
			continue
		}
		if err != nil {
			return err
		}
		payload = append(payload, nrpn.Get(midiChannel, msb, target.Number)...)
	}
	if len(payload) == 0 {
		return nil
	}
	m.log.Debug("query state", "targets", len(payload)/9)
	return m.send(ctx, payload)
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

// receive parses MIDI data sent by the CQ.
// send writes payload and traces it at debug level.
func (m *Mixer) send(ctx context.Context, payload []byte) error {
	m.log.Debug("midi out", "bytes", fmt.Sprintf("% X", payload))
	return m.sender.Send(ctx, payload)
}

func (m *Mixer) receive(data []byte) {
	m.log.Debug("midi in", "bytes", fmt.Sprintf("% X", data))
	m.rx.Lock()
	defer m.rx.Unlock()
	m.parser.Feed(data, func(msg midi.Message) {
		if msg.Channel() != midiChannel {
			return
		}
		m.decoder.Feed(msg, m.handleNRPN)
	})
}

func (m *Mixer) handleNRPN(ev nrpn.Event) {
	if ev.Kind != nrpn.EventValue {
		return
	}
	if ev.MSB != muteChannelMSB {
		// Mute groups (unreliable, see readableKind), levels, pan, DCA
		// mutes: not tracked.
		return
	}
	kind := mixer.KindMuteChannel
	update := mixer.Update{
		Target: mixer.Target{Kind: kind, Number: ev.LSB},
		Muted:  ev.Value() != 0,
	}
	m.log.Debug("received mute state", "kind", kind, "target", ev.LSB, "muted", update.Muted)

	m.handlerMu.RLock()
	handler := m.handler
	m.handlerMu.RUnlock()
	if handler != nil {
		handler(update)
	}
}

// readableKind reports whether the CQ reports the state of targets of kind.
//
// Mute groups are write only: the CQ answers a "get" for a mute group with
// "off" even while the group is muted, and it does not send the group's state
// when it changes, only the mutes of the member channels. Using these reports
// reset the toggle state right after a mute group was switched on, so the next
// press muted again instead of unmuting.
func readableKind(kind mixer.Kind) bool {
	return kind == mixer.KindMuteChannel
}

// muteParam returns the NRPN parameter MSB for a mute target.
func muteParam(target mixer.Target) (uint8, error) {
	var msb uint8
	switch target.Kind {
	case mixer.KindMuteGroup:
		msb = muteGroupMSB
	case mixer.KindMuteChannel:
		msb = muteChannelMSB
	default:
		return 0, mixer.ErrUnsupported
	}
	if target.Number > 127 {
		return 0, fmt.Errorf("target %d out of range for CQ", target.Number)
	}
	return msb, nil
}

func softKeyDownMessage() []byte {
	// A soft key release is not required.
	return []byte{0x90, 0x32, 0x7F}
}
