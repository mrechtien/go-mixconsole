// Package ui24 implements the Soundcraft Ui24R protocol: text messages over a
// WebSocket, as used by the console's own web app.
//
// Messages are socket.io 0.9 frames with the prefix "3:::". Parameters are
// set with "SETD^<path>^<number>"; the console sends its complete state as
// such messages right after a client connects, and afterwards every change
// made by other clients. It does not echo a client's own changes, and it has
// no request for a single value.
package ui24

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrechtien/mixgo/internal/mixer"
	"github.com/mrechtien/mixgo/internal/transport"
)

const Name = "ui24"

const (
	framePrefix = "3:::"
	// keepAliveMsg must be sent about every second, or the console drops
	// the connection.
	keepAliveMsg      = framePrefix + "ALIVE"
	keepAliveInterval = time.Second
	// heartbeat is the socket.io heartbeat of the console, answered with
	// the same frame.
	heartbeat = "2::"

	muteGroupMaskPath = "mgmask"
	// defaultStateSettle is how long after the first value of the state
	// dump MixGo waits for mgmask before it assumes no mute group is active.
	defaultStateSettle = time.Second

	// The FX tempo range of the console.
	minBPM  = 20
	maxBPM  = 400
	fxUnits = 4
)

// Mute group bits in mgmask. Bits 0-5 are mute groups 1-6.
const (
	muteGroups   = 6
	muteAllFXBit = 22
	muteAllBit   = 23
)

// channelRanges maps MixGo's mute_channel targets to the console's channel
// paths, in the order of the console's mixer view.
var channelRanges = []struct {
	prefix string
	count  uint8
}{
	{"i", 24}, // inputs 1-24: targets 0-23
	{"l", 2},  // line in L/R: 24-25
	{"p", 2},  // media player L/R: 26-27
	{"f", 4},  // FX returns 1-4: 28-31
	{"s", 6},  // subgroups 1-6: 32-37
	{"a", 10}, // AUX sends 1-10: 38-47
	{"v", 6},  // VCAs 1-6: 48-53
}

// ws is the transport port used by the mixer.
type ws interface {
	SendText(ctx context.Context, msg string) error
	Connect(ctx context.Context) error
	Close() error
}

// Mixer controls a Soundcraft Ui24R over its WebSocket interface. It keeps
// the console's mute and FX tempo state from the state dump and change
// messages the console sends.
type Mixer struct {
	conn ws
	log  *slog.Logger

	mu sync.Mutex
	// mutes holds channel mute states by path prefix (e.g. "i.3"), tempos
	// the FX BPM by unit; both only for values seen since the connect.
	mutes  map[string]bool
	tempos map[uint8]float64
	// links maps a stereo linked channel to its partner (e.g. "i.2" to
	// "i.3"). Like the console's web app, MixGo mutes both.
	links map[string]string
	mask  uint32
	// ready is closed once mgmask arrived on the current connection, which
	// is part of the console's state dump; see defaultStateSettle for the
	// fallback.
	ready     chan struct{}
	hasMask   bool
	stateSeen bool
	handler   mixer.UpdateFunc

	stateSettle time.Duration
}

var (
	_ mixer.Mixer       = (*Mixer)(nil)
	_ mixer.StateReader = (*Mixer)(nil)
	_ mixer.Prober      = (*Mixer)(nil)
)

// New creates a Ui24R mixer for addr (host:port, usually port 80).
func New(addr string, log *slog.Logger) (*Mixer, error) {
	m := newMixer(log)
	conn, err := transport.NewWebSocket(addr,
		transport.WithWebSocketReceiver(m.receive),
		transport.WithWebSocketConnectHandler(m.reset),
		transport.WithWebSocketKeepAlive(keepAliveInterval, keepAliveMsg),
	)
	if err != nil {
		return nil, err
	}
	m.conn = conn
	return m, nil
}

func newWithConn(conn ws, log *slog.Logger) *Mixer {
	m := newMixer(log)
	m.conn = conn
	return m
}

func newMixer(log *slog.Logger) *Mixer {
	if log == nil {
		log = slog.Default()
	}
	m := &Mixer{log: log.With("component", "mixer/ui24"), stateSettle: defaultStateSettle}
	m.reset()
	return m
}

// reset forgets the state of the previous connection; the console sends it
// again after connecting.
func (m *Mixer) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mutes = map[string]bool{}
	m.tempos = map[uint8]float64{}
	m.links = map[string]string{}
	m.mask, m.hasMask, m.stateSeen = 0, false, false
	m.ready = make(chan struct{})
}

// assumeNoMuteGroups ends the wait for the state if the console's state dump
// came without mgmask: no mute group is then taken as active.
func (m *Mixer) assumeNoMuteGroups(ready chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ready != ready || m.hasMask {
		return // reconnected, or mgmask arrived
	}
	m.log.Warn("Ui24R sent no mute group state, assuming no mute group is active")
	m.hasMask = true
	close(ready)
}

// Name returns the mixer type.
func (m *Mixer) Name() string { return Name }

// Capabilities reports supported features.
func (m *Mixer) Capabilities() mixer.Capabilities {
	return mixer.Capabilities{MuteGroup: true, MuteChannel: true, TapDelay: true}
}

// TapDelayLimits returns the tap tempo range: 20 to 400 BPM.
func (m *Mixer) TapDelayLimits() mixer.TapDelayLimits {
	return mixer.TapDelayLimits{
		Min:     time.Minute / maxBPM,
		Max:     time.Minute / minBPM,
		MaxTaps: 3,
	}
}

// SetMuted mutes a channel or a mute group. Mute groups share one bit mask on
// the console, so the current mask is needed to change one group; SetMuted
// waits for it after a (re)connect.
func (m *Mixer) SetMuted(ctx context.Context, target mixer.Target, muted bool) error {
	switch target.Kind {
	case mixer.KindMuteChannel:
		channel, err := channelPath(target.Number)
		if err != nil {
			return err
		}
		channels := []string{channel}
		m.mu.Lock()
		if partner, ok := m.links[channel]; ok {
			channels = append(channels, partner)
		}
		for _, c := range channels {
			m.mutes[c] = muted
		}
		m.mu.Unlock()
		for _, c := range channels {
			m.log.Debug("set mute", "channel", c, "muted", muted)
			if err := m.set(ctx, c+".mute", boolValue(muted)); err != nil {
				return err
			}
		}
		return nil

	case mixer.KindMuteGroup:
		bit, err := muteGroupBit(target.Number)
		if err != nil {
			return err
		}
		if err := m.awaitState(ctx); err != nil {
			return err
		}
		m.mu.Lock()
		mask := m.mask
		if muted {
			mask |= 1 << bit
		} else {
			mask &^= 1 << bit
		}
		m.mask = mask
		m.mu.Unlock()
		m.log.Debug("set mute group", "group", target.Number, "muted", muted, "mask", mask)
		return m.set(ctx, muteGroupMaskPath, strconv.FormatUint(uint64(mask), 10))

	default:
		return mixer.ErrUnsupported
	}
}

// SetTapTempo sets the BPM of an FX unit (0-3) from the tapped interval.
func (m *Mixer) SetTapTempo(ctx context.Context, fx uint8, tempo time.Duration) error {
	if tempo <= 0 {
		return nil
	}
	if fx >= fxUnits {
		return fmt.Errorf("fx %d out of range for Ui24R (0-%d)", fx, fxUnits-1)
	}
	bpm := math.Round(float64(time.Minute) / float64(tempo))
	bpm = math.Max(minBPM, math.Min(maxBPM, bpm))
	m.mu.Lock()
	m.tempos[fx] = bpm
	m.mu.Unlock()
	m.log.Debug("set tap tempo", "fx", fx, "tempo", tempo, "bpm", bpm)
	return m.set(ctx, fmt.Sprintf("f.%d.bpm", fx), strconv.FormatFloat(bpm, 'f', -1, 64))
}

// OnUpdate registers the receiver of state updates.
func (m *Mixer) OnUpdate(fn mixer.UpdateFunc) {
	m.mu.Lock()
	m.handler = fn
	m.mu.Unlock()
}

// QueryState reports the known state of targets. The console has no request
// for single values: the state is what it sent after connecting plus its
// change messages. QueryState connects if needed and waits for that state;
// a new connection makes the console send its complete state again.
func (m *Mixer) QueryState(ctx context.Context, targets []mixer.Target) error {
	if err := m.awaitState(ctx); err != nil {
		return err
	}
	var updates []mixer.Update
	m.mu.Lock()
	for _, target := range targets {
		switch target.Kind {
		case mixer.KindMuteChannel:
			channel, err := channelPath(target.Number)
			if err != nil {
				m.mu.Unlock()
				return err
			}
			if muted, ok := m.mutes[channel]; ok {
				updates = append(updates, mixer.Update{Target: target, Muted: muted})
			}
		case mixer.KindMuteGroup:
			bit, err := muteGroupBit(target.Number)
			if err != nil {
				m.mu.Unlock()
				return err
			}
			updates = append(updates, mixer.Update{Target: target, Muted: m.mask&(1<<bit) != 0})
		case mixer.KindTapDelay:
			if bpm, ok := m.tempos[target.Number]; ok {
				updates = append(updates, mixer.Update{Target: target, Tempo: bpmTempo(bpm)})
			}
		}
	}
	handler := m.handler
	m.mu.Unlock()

	if handler != nil {
		for _, update := range updates {
			handler(update)
		}
	}
	return nil
}

// Probe connects and waits for the console's state.
func (m *Mixer) Probe(ctx context.Context) error {
	return m.awaitState(ctx)
}

// Close closes the connection.
func (m *Mixer) Close() error { return m.conn.Close() }

// awaitState connects if needed and waits until the console sent its state.
func (m *Mixer) awaitState(ctx context.Context) error {
	if err := m.conn.Connect(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	ready := m.ready
	m.mu.Unlock()
	select {
	case <-ready:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("no state from Ui24R: %w", ctx.Err())
	}
}

func (m *Mixer) set(ctx context.Context, path, value string) error {
	msg := framePrefix + "SETD^" + path + "^" + value
	m.log.Debug("ws out", "msg", msg)
	return m.conn.SendText(ctx, msg)
}

// receive handles a message from the console: heartbeats, and SETD lines of
// the state dump and change messages. Everything else (meters, SETS names,
// player state) is ignored.
func (m *Mixer) receive(msg string) {
	if msg == heartbeat {
		if err := m.conn.SendText(context.Background(), heartbeat); err != nil {
			m.log.Debug("failed to answer heartbeat", "error", err)
		}
		return
	}
	body, ok := strings.CutPrefix(msg, framePrefix)
	if !ok {
		return
	}
	var updates []mixer.Update
	m.mu.Lock()
	for _, line := range strings.Split(body, "\n") {
		updates = append(updates, m.applyLocked(line)...)
	}
	handler := m.handler
	m.mu.Unlock()

	if handler == nil {
		return
	}
	for _, update := range updates {
		handler(update)
	}
}

// applyLocked stores one SETD line and returns the updates it causes.
func (m *Mixer) applyLocked(line string) []mixer.Update {
	rest, ok := strings.CutPrefix(line, "SETD^")
	if !ok {
		return nil
	}
	path, raw, ok := strings.Cut(rest, "^")
	if !ok {
		return nil
	}
	// SETD values are numbers (the console may send "1" or "1.0").
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil
	}
	if !m.stateSeen {
		// The first value of the state dump.
		m.stateSeen = true
		ready := m.ready
		time.AfterFunc(m.stateSettle, func() { m.assumeNoMuteGroups(ready) })
	}

	if path == muteGroupMaskPath {
		m.mask = uint32(value)
		if !m.hasMask {
			m.hasMask = true
			close(m.ready)
		}
		m.log.Debug("received mute groups", "mask", m.mask)
		return muteGroupUpdates(m.mask)
	}

	parts := strings.Split(path, ".")
	if len(parts) != 3 {
		return nil
	}
	n, err := strconv.ParseUint(parts[1], 10, 8)
	if err != nil {
		return nil
	}
	channel := parts[0] + "." + parts[1]
	switch {
	case parts[2] == "mute":
		target, ok := channelTarget(parts[0], uint8(n))
		if !ok {
			return nil
		}
		muted := value != 0
		m.mutes[channel] = muted
		return []mixer.Update{{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: target}, Muted: muted}}

	case parts[2] == "stereoIndex":
		m.linkLocked(parts[0], uint8(n), int(value))

	case parts[0] == "f" && parts[2] == "bpm" && n < fxUnits:
		bpm := value
		if bpm <= 0 {
			return nil
		}
		m.tempos[uint8(n)] = bpm
		return []mixer.Update{{Target: mixer.Target{Kind: mixer.KindTapDelay, Number: uint8(n)}, Tempo: bpmTempo(bpm)}}
	}
	return nil
}

// linkLocked records the stereo link of a channel. index 0 is the first
// channel of a pair, 1 the second, -1 an unlinked channel. Inputs, line in,
// player and AUX can be linked.
func (m *Mixer) linkLocked(prefix string, n uint8, index int) {
	channel := fmt.Sprintf("%s.%d", prefix, n)
	delete(m.links, channel)
	if prefix != "i" && prefix != "l" && prefix != "p" && prefix != "a" {
		return
	}
	var partner uint8
	switch {
	case index == 0:
		partner = n + 1
	case index == 1 && n > 0:
		partner = n - 1
	default:
		return
	}
	if _, ok := channelTarget(prefix, partner); ok {
		m.links[channel] = fmt.Sprintf("%s.%d", prefix, partner)
	}
}

// muteGroupUpdates reports every mute group of mask; the dispatcher ignores
// groups that are not bound.
func muteGroupUpdates(mask uint32) []mixer.Update {
	updates := make([]mixer.Update, 0, muteGroups+2)
	for _, bit := range []uint8{0, 1, 2, 3, 4, 5, muteAllFXBit, muteAllBit} {
		updates = append(updates, mixer.Update{
			Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: bit},
			Muted:  mask&(1<<bit) != 0,
		})
	}
	return updates
}

// channelPath returns the console path (e.g. "i.3") of a mute_channel target.
func channelPath(target uint8) (string, error) {
	first := uint8(0)
	for _, r := range channelRanges {
		if target < first+r.count {
			return fmt.Sprintf("%s.%d", r.prefix, target-first), nil
		}
		first += r.count
	}
	return "", fmt.Errorf("channel %d out of range for Ui24R (0-%d)", target, first-1)
}

// channelTarget is the inverse of channelPath.
func channelTarget(prefix string, n uint8) (uint8, bool) {
	first := uint8(0)
	for _, r := range channelRanges {
		if r.prefix == prefix {
			return first + n, n < r.count
		}
		first += r.count
	}
	return 0, false
}

// muteGroupBit returns the mgmask bit of a mute_group target: 0-5 for mute
// groups 1-6, 22 for "mute all FX" and 23 for "mute all".
func muteGroupBit(target uint8) (uint8, error) {
	if target < muteGroups || target == muteAllFXBit || target == muteAllBit {
		return target, nil
	}
	return 0, errors.New("mute group must be 0-5 (groups 1-6), 22 (all FX) or 23 (all) on Ui24R")
}

func bpmTempo(bpm float64) time.Duration {
	return time.Duration(float64(time.Minute) / bpm)
}

func boolValue(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
