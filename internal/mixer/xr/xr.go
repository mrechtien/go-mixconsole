// Package xr implements the Behringer X Air mixer protocol over OSC.
package xr

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hypebeast/go-osc/osc"

	"github.com/mrechtien/mixgo/internal/mixer"
	"github.com/mrechtien/mixgo/internal/transport"
)

const (
	Name = "xr"

	minDelayMillis = 50
	maxDelayMillis = 3000

	// delayParam is the FX parameter that holds the delay time.
	delayParam = "01"

	// The X Air sends parameter changes made by other clients (console app,
	// scene recall) to every client that sent /xremote within the last 10
	// seconds.
	xremoteAddress  = "/xremote"
	infoAddress     = "/info"
	xremoteInterval = 8 * time.Second
)

// Mixer controls a Behringer X Air console over OSC. It reads mute group
// states and the delay time of FX slots, both on request and through an
// /xremote subscription.
type Mixer struct {
	sender oscSender
	log    *slog.Logger

	mu              sync.Mutex
	handler         mixer.UpdateFunc
	probeReply      chan struct{} // signalled on /info replies
	stopSubscribe   context.CancelFunc
	subscribeDone   chan struct{}
	xremoteInterval time.Duration
}

var (
	_ mixer.Mixer       = (*Mixer)(nil)
	_ mixer.StateReader = (*Mixer)(nil)
	_ mixer.Prober      = (*Mixer)(nil)
)

type oscSender interface {
	Send(ctx context.Context, msg *osc.Message) error
	Close() error
}

// New creates an XR mixer for addr (host:port).
func New(addr string, log *slog.Logger) (*Mixer, error) {
	m := newMixer(log)
	sender, err := transport.NewOSC(addr, transport.WithOSCReceiver(m.receive))
	if err != nil {
		return nil, err
	}
	m.sender = sender
	return m, nil
}

func newWithSender(sender oscSender, log *slog.Logger) *Mixer {
	m := newMixer(log)
	m.sender = sender
	return m
}

func newMixer(log *slog.Logger) *Mixer {
	if log == nil {
		log = slog.Default()
	}
	return &Mixer{
		log:             log.With("component", "mixer/xr"),
		xremoteInterval: xremoteInterval,
		probeReply:      make(chan struct{}, 1),
	}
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

// SetMuted sets a mute group. Mute channels are not supported by XR.
func (m *Mixer) SetMuted(ctx context.Context, target mixer.Target, muted bool) error {
	if target.Kind != mixer.KindMuteGroup {
		return mixer.ErrUnsupported
	}
	value := int32(0)
	if muted {
		value = 1
	}
	m.log.Debug("set mute group", "group", target.Number, "muted", muted)
	return m.sender.Send(ctx, osc.NewMessage(muteGroupAddress(target.Number), value))
}

// SetTapTempo sends the normalized delay time to an FX slot.
func (m *Mixer) SetTapTempo(ctx context.Context, fx uint8, tempo time.Duration) error {
	if tempo <= 0 {
		return nil
	}
	normalized := normalizeTempo(tempo)
	m.log.Debug("set tap tempo", "fx", fx, "tempo", tempo, "normalized", normalized)
	return m.sender.Send(ctx, osc.NewMessage(delayAddress(fx), normalized))
}

// OnUpdate registers the receiver of state updates. While a handler is
// registered, the mixer keeps an /xremote subscription alive so changes made
// on the console are reported as well.
func (m *Mixer) OnUpdate(fn mixer.UpdateFunc) {
	m.mu.Lock()
	m.handler = fn
	stop, done := m.stopSubscribe, m.subscribeDone
	m.stopSubscribe, m.subscribeDone = nil, nil
	if fn != nil {
		ctx, cancel := context.WithCancel(context.Background())
		m.stopSubscribe, m.subscribeDone = cancel, make(chan struct{})
		go m.subscribe(ctx, m.subscribeDone)
	}
	m.mu.Unlock()

	if stop != nil {
		stop()
		<-done
	}
}

// QueryState requests mute group states and FX delay times. An OSC message
// without arguments makes the X Air reply with the current value. Mute
// channels are not supported and skipped.
func (m *Mixer) QueryState(ctx context.Context, targets []mixer.Target) error {
	for _, target := range targets {
		var address string
		switch target.Kind {
		case mixer.KindMuteGroup:
			address = muteGroupAddress(target.Number)
		case mixer.KindTapDelay:
			address = delayAddress(target.Number)
		default:
			continue
		}
		if err := m.sender.Send(ctx, osc.NewMessage(address)); err != nil {
			return err
		}
	}
	return nil
}

// Probe sends /info and waits for the X Air to answer. UDP has no
// connection, so only an answer proves that the mixer is reachable.
func (m *Mixer) Probe(ctx context.Context) error {
	select { // drop a stale answer
	case <-m.probeReply:
	default:
	}
	if err := m.sender.Send(ctx, osc.NewMessage(infoAddress)); err != nil {
		return err
	}
	select {
	case <-m.probeReply:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("no answer to %s: %w", infoAddress, ctx.Err())
	}
}

// Close stops the subscription and closes the transport.
func (m *Mixer) Close() error {
	m.OnUpdate(nil)
	return m.sender.Close()
}

// subscribe renews the /xremote subscription until ctx is cancelled.
func (m *Mixer) subscribe(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(m.xremoteInterval)
	defer ticker.Stop()
	for {
		sendCtx, cancel := context.WithTimeout(ctx, m.xremoteInterval)
		err := m.sender.Send(sendCtx, osc.NewMessage(xremoteAddress))
		cancel()
		if err != nil && ctx.Err() == nil {
			m.log.Debug("failed to renew /xremote subscription", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// receive handles an OSC message sent by the X Air.
func (m *Mixer) receive(msg *osc.Message) {
	if msg.Address == infoAddress {
		select {
		case m.probeReply <- struct{}{}:
		default:
		}
		return
	}
	update, ok := decodeUpdate(msg)
	if !ok {
		return
	}
	m.log.Debug("received state", "kind", update.Target.Kind, "target", update.Target.Number, "muted", update.Muted, "tempo", update.Tempo)

	m.mu.Lock()
	handler := m.handler
	m.mu.Unlock()
	if handler != nil {
		handler(update)
	}
}

// decodeUpdate converts /config/mute/N and /fx/N/par/01 messages.
func decodeUpdate(msg *osc.Message) (mixer.Update, bool) {
	if len(msg.Arguments) != 1 {
		return mixer.Update{}, false
	}
	parts := strings.Split(strings.TrimPrefix(msg.Address, "/"), "/")
	switch {
	case len(parts) == 3 && parts[0] == "config" && parts[1] == "mute":
		number, ok := parseNumber(parts[2])
		value, isNumber := numericArg(msg.Arguments[0])
		if !ok || !isNumber {
			return mixer.Update{}, false
		}
		return mixer.Update{
			Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: number},
			Muted:  value != 0,
		}, true
	case len(parts) == 4 && parts[0] == "fx" && parts[2] == "par" && parts[3] == delayParam:
		number, ok := parseNumber(parts[1])
		value, isNumber := numericArg(msg.Arguments[0])
		if !ok || !isNumber {
			return mixer.Update{}, false
		}
		return mixer.Update{
			Target: mixer.Target{Kind: mixer.KindTapDelay, Number: number},
			Tempo:  denormalizeTempo(value),
		}, true
	default:
		return mixer.Update{}, false
	}
}

func parseNumber(s string) (uint8, bool) {
	n, err := strconv.ParseUint(s, 10, 8)
	return uint8(n), err == nil
}

func numericArg(arg any) (float64, bool) {
	switch v := arg.(type) {
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		return v, true
	default:
		return 0, false
	}
}

func muteGroupAddress(group uint8) string { return fmt.Sprintf("/config/mute/%d", group) }

func delayAddress(fx uint8) string { return fmt.Sprintf("/fx/%d/par/%s", fx, delayParam) }

func normalizeTempo(tempo time.Duration) float32 {
	millis := tempo.Milliseconds()
	switch {
	case millis > maxDelayMillis:
		return 1
	case millis < minDelayMillis:
		return float32(minDelayMillis) / float32(maxDelayMillis)
	default:
		return float32(millis) / float32(maxDelayMillis)
	}
}

// denormalizeTempo is the inverse of normalizeTempo, rounded to milliseconds.
func denormalizeTempo(value float64) time.Duration {
	if value <= 0 {
		return 0
	}
	if value > 1 {
		value = 1
	}
	return time.Duration(math.Round(value*maxDelayMillis)) * time.Millisecond
}
