package xr

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hypebeast/go-osc/osc"

	"github.com/mrechtien/mixgo/internal/mixer"
)

type fakeSender struct {
	messages []*osc.Message
	err      error
}

func (f *fakeSender) Send(_ context.Context, msg *osc.Message) error {
	if f.err != nil {
		return f.err
	}
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeSender) Close() error { return nil }

func TestSetMuted(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)

	if err := m.SetMuted(context.Background(), mixer.Target{Kind: mixer.KindMuteGroup, Number: 2}, true); err != nil {
		t.Fatalf("SetMuted() error = %v", err)
	}
	if len(sender.messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(sender.messages))
	}
	msg := sender.messages[0]
	if msg.Address != "/config/mute/2" {
		t.Errorf("address = %q, want /config/mute/2", msg.Address)
	}
	if len(msg.Arguments) != 1 || msg.Arguments[0] != int32(1) {
		t.Errorf("arguments = %#v, want [int32(1)]", msg.Arguments)
	}
}

func TestSetMutedChannel(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)
	ctx := context.Background()

	for _, tc := range []struct {
		target  uint8
		muted   bool
		address string
		on      int32
	}{
		{1, true, "/ch/01/mix/on", 0},
		{16, false, "/ch/16/mix/on", 1},
		{17, true, "/rtn/aux/mix/on", 0},
		{22, true, "/rtn/2/mix/on", 0},
		{34, true, "/fxsend/4/mix/on", 0},
		{46, true, "/bus/6/mix/on", 0},
		{50, true, "/lr/mix/on", 0},
		{61, true, "/dca/1/on", 0},
	} {
		sender.messages = nil
		if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteChannel, Number: tc.target}, tc.muted); err != nil {
			t.Fatalf("SetMuted(%d) error = %v", tc.target, err)
		}
		if len(sender.messages) != 1 {
			t.Fatalf("SetMuted(%d) sent %d messages, want 1", tc.target, len(sender.messages))
		}
		msg := sender.messages[0]
		if msg.Address != tc.address || len(msg.Arguments) != 1 || msg.Arguments[0] != tc.on {
			t.Errorf("SetMuted(%d) = %s %v, want %s [%d]", tc.target, msg.Address, msg.Arguments, tc.address, tc.on)
		}
	}

	for _, target := range []uint8{0, 18, 25, 47, 51, 65} {
		if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteChannel, Number: target}, true); err == nil {
			t.Errorf("SetMuted(%d) succeeded, want no such channel", target)
		}
	}
	if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindTapDelay, Number: 1}, true); !errors.Is(err, mixer.ErrUnsupported) {
		t.Errorf("SetMuted(tap delay) error = %v, want ErrUnsupported", err)
	}
}

func TestSetTapTempo(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)

	if err := m.SetTapTempo(context.Background(), 2, 0); err != nil {
		t.Fatalf("SetTapTempo(0) error = %v", err)
	}
	if len(sender.messages) != 0 {
		t.Fatalf("zero tempo must not send a message, got %v", sender.messages)
	}

	if err := m.SetTapTempo(context.Background(), 2, 1500*time.Millisecond); err != nil {
		t.Fatalf("SetTapTempo() error = %v", err)
	}
	msg := sender.messages[0]
	if msg.Address != "/fx/2/par/01" {
		t.Errorf("address = %q, want /fx/2/par/01", msg.Address)
	}
	if got := msg.Arguments[0].(float32); got != 0.5 {
		t.Errorf("tempo = %v, want 0.5", got)
	}
}

func TestNormalizeTempo(t *testing.T) {
	tests := []struct {
		tempo time.Duration
		want  float32
	}{
		{10 * time.Millisecond, float32(minDelayMillis) / float32(maxDelayMillis)},
		{1500 * time.Millisecond, 0.5},
		{5 * time.Second, 1},
	}
	for _, tt := range tests {
		if got := normalizeTempo(tt.tempo); got != tt.want {
			t.Errorf("normalizeTempo(%s) = %v, want %v", tt.tempo, got, tt.want)
		}
	}
}

// lockedSender is safe for the concurrent /xremote subscription.
type lockedSender struct {
	mu       sync.Mutex
	messages []*osc.Message
}

func (s *lockedSender) Send(_ context.Context, msg *osc.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, msg)
	return nil
}

func (s *lockedSender) Close() error { return nil }

func (s *lockedSender) count(address string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, msg := range s.messages {
		if msg.Address == address {
			n++
		}
	}
	return n
}

func TestQueryState(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)
	err := m.QueryState(context.Background(), []mixer.Target{
		{Kind: mixer.KindMuteGroup, Number: 2},
		{Kind: mixer.KindMuteChannel, Number: 1},
		{Kind: mixer.KindMuteChannel, Number: 99}, // no such channel: skipped
		{Kind: mixer.KindTapDelay, Number: 3},
	})
	if err != nil {
		t.Fatalf("QueryState() error = %v", err)
	}
	if len(sender.messages) != 3 {
		t.Fatalf("messages = %d, want 3", len(sender.messages))
	}
	for i, want := range []string{"/config/mute/2", "/ch/01/mix/on", "/fx/3/par/01"} {
		msg := sender.messages[i]
		if msg.Address != want || len(msg.Arguments) != 0 {
			t.Errorf("message %d = %s %v, want query %s without arguments", i, msg.Address, msg.Arguments, want)
		}
	}
}

func TestDecodeUpdate(t *testing.T) {
	tests := []struct {
		msg  *osc.Message
		want mixer.Update
		ok   bool
	}{
		{osc.NewMessage("/config/mute/2", int32(1)), mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: 2}, Muted: true}, true},
		{osc.NewMessage("/config/mute/4", int32(0)), mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: 4}}, true},
		{osc.NewMessage("/fx/2/par/01", float32(0.5)), mixer.Update{Target: mixer.Target{Kind: mixer.KindTapDelay, Number: 2}, Tempo: 1500 * time.Millisecond}, true},
		{osc.NewMessage("/fx/1/par/01", float32(1.2)), mixer.Update{Target: mixer.Target{Kind: mixer.KindTapDelay, Number: 1}, Tempo: 3 * time.Second}, true},
		{osc.NewMessage("/fx/2/par/02", float32(0.5)), mixer.Update{}, false},
		{osc.NewMessage("/config/mute/2"), mixer.Update{}, false},
		{osc.NewMessage("/config/mute/x", int32(1)), mixer.Update{}, false},
		{osc.NewMessage("/config/mute/2", "on"), mixer.Update{}, false},
		// Channel "on" switches: 0 = muted.
		{osc.NewMessage("/ch/01/mix/on", int32(1)), mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 1}}, true},
		{osc.NewMessage("/ch/12/mix/on", int32(0)), mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 12}, Muted: true}, true},
		{osc.NewMessage("/lr/mix/on", int32(0)), mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 50}, Muted: true}, true},
		{osc.NewMessage("/dca/3/on", int32(0)), mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 63}, Muted: true}, true},
		{osc.NewMessage("/ch/01/mix/fader", float32(0.5)), mixer.Update{}, false},
	}
	for _, tt := range tests {
		got, ok := decodeUpdate(tt.msg)
		if ok != tt.ok || got != tt.want {
			t.Errorf("decodeUpdate(%s %v) = %+v, %v; want %+v, %v", tt.msg.Address, tt.msg.Arguments, got, ok, tt.want, tt.ok)
		}
	}
}

func TestTempoRoundTrip(t *testing.T) {
	for _, tempo := range []time.Duration{50 * time.Millisecond, 375 * time.Millisecond, 1500 * time.Millisecond, 3 * time.Second} {
		if got := denormalizeTempo(float64(normalizeTempo(tempo))); got != tempo {
			t.Errorf("round trip %s = %s", tempo, got)
		}
	}
}

func TestOnUpdateKeepsSubscriptionAlive(t *testing.T) {
	sender := &lockedSender{}
	m := newWithSender(sender, nil)
	m.xremoteInterval = 10 * time.Millisecond

	var mu sync.Mutex
	var updates []mixer.Update
	m.OnUpdate(func(u mixer.Update) {
		mu.Lock()
		updates = append(updates, u)
		mu.Unlock()
	})

	deadline := time.Now().Add(2 * time.Second)
	for sender.count("/xremote") < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("/xremote sent %d times, want renewals", sender.count("/xremote"))
		}
		time.Sleep(5 * time.Millisecond)
	}

	m.receive(osc.NewMessage("/config/mute/1", int32(1)))
	mu.Lock()
	if len(updates) != 1 || !updates[0].Muted {
		t.Fatalf("updates = %+v", updates)
	}
	mu.Unlock()

	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	n := sender.count("/xremote")
	time.Sleep(50 * time.Millisecond)
	if sender.count("/xremote") != n {
		t.Fatal("subscription still renewed after Close")
	}
}

func TestStateRoundTripOverUDP(t *testing.T) {
	// A fake X Air answering mute group queries with "muted".
	server, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	go func() {
		buf := make([]byte, 1024)
		for {
			n, from, err := server.ReadFromUDP(buf)
			if err != nil {
				return
			}
			packet, err := osc.ParsePacket(string(buf[:n]))
			msg, ok := packet.(*osc.Message)
			if err != nil || !ok || len(msg.Arguments) != 0 || msg.Address == "/xremote" {
				continue
			}
			reply, _ := osc.NewMessage(msg.Address, int32(1)).MarshalBinary()
			_, _ = server.WriteToUDP(reply, from)
		}
	}()

	m, err := New(server.LocalAddr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	got := make(chan mixer.Update, 4)
	m.OnUpdate(func(u mixer.Update) { got <- u })

	target := mixer.Target{Kind: mixer.KindMuteGroup, Number: 3}
	if err := m.QueryState(context.Background(), []mixer.Target{target}); err != nil {
		t.Fatalf("QueryState() error = %v", err)
	}
	select {
	case u := <-got:
		if u.Target != target || !u.Muted {
			t.Fatalf("update = %+v, want %+v muted", u, target)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no state update received")
	}
}

func TestProbe(t *testing.T) {
	server, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	go func() {
		buf := make([]byte, 1024)
		for {
			n, from, err := server.ReadFromUDP(buf)
			if err != nil {
				return
			}
			packet, _ := osc.ParsePacket(string(buf[:n]))
			if msg, ok := packet.(*osc.Message); ok && msg.Address == "/info" {
				reply, _ := osc.NewMessage("/info", "V0.04", "XR18-00-00-00", "XR18", "1.17").MarshalBinary()
				_, _ = server.WriteToUDP(reply, from)
			}
		}
	}()

	m, err := New(server.LocalAddr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := m.Probe(ctx); err != nil {
		t.Fatalf("Probe() error = %v", err)
	}
}

func TestProbeTimeout(t *testing.T) {
	m := newWithSender(&fakeSender{}, nil) // nobody answers
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := m.Probe(ctx); err == nil || !strings.Contains(err.Error(), "/info") {
		t.Fatalf("Probe() error = %v, want no answer", err)
	}
}

func TestInfoReplyIsNoStateUpdate(t *testing.T) {
	m := newWithSender(&fakeSender{}, nil)
	called := false
	m.handler = func(mixer.Update) { called = true }
	m.receive(osc.NewMessage("/info", "V0.04"))
	if called {
		t.Fatal("/info must not be reported as state")
	}
}
