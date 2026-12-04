package cq

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/mrechtien/mixgo/internal/midi/nrpn"
	"github.com/mrechtien/mixgo/internal/mixer"
)

type fakeSender struct {
	messages [][]byte
	err      error
}

func (f *fakeSender) Send(_ context.Context, payload []byte) error {
	if f.err != nil {
		return f.err
	}
	f.messages = append(f.messages, append([]byte(nil), payload...))
	return nil
}

func (f *fakeSender) Close() error { return nil }

func TestSetMuted(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)

	tests := []struct {
		target mixer.Target
		muted  bool
		want   []byte
	}{
		{mixer.Target{Kind: mixer.KindMuteGroup, Number: 2}, true, nrpn.Message(0, 0x04, 2, 0, 1)},
		{mixer.Target{Kind: mixer.KindMuteChannel, Number: 81}, false, nrpn.Message(0, 0x00, 81, 0, 0)},
	}
	for _, tt := range tests {
		if err := m.SetMuted(context.Background(), tt.target, tt.muted); err != nil {
			t.Fatalf("SetMuted() error = %v", err)
		}
		if got := sender.messages[len(sender.messages)-1]; !bytes.Equal(got, tt.want) {
			t.Errorf("message = % X, want % X", got, tt.want)
		}
	}
}

func TestSetMutedUnsupportedKind(t *testing.T) {
	m := newWithSender(&fakeSender{}, nil)
	err := m.SetMuted(context.Background(), mixer.Target{Kind: mixer.KindTapDelay}, true)
	if !errors.Is(err, mixer.ErrUnsupported) {
		t.Fatalf("error = %v, want ErrUnsupported", err)
	}
}

func TestSetTapTempoAlwaysSendsSoftKey(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)

	if err := m.SetTapTempo(context.Background(), 2, 0); err != nil {
		t.Fatalf("SetTapTempo() error = %v", err)
	}
	want := []byte{0x90, 0x32, 0x7F}
	if len(sender.messages) != 1 || !bytes.Equal(sender.messages[0], want) {
		t.Fatalf("message = % X, want % X", sender.messages, want)
	}

	_ = m.SetTapTempo(context.Background(), 2, time.Second)
	if len(sender.messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(sender.messages))
	}
}

func collectUpdates(m *Mixer) *[]mixer.Update {
	var updates []mixer.Update
	m.OnUpdate(func(u mixer.Update) { updates = append(updates, u) })
	return &updates
}

func TestReceiveMuteUpdates(t *testing.T) {
	m := newWithSender(&fakeSender{}, nil)
	updates := collectUpdates(m)

	// Spec examples: Ip1 mute on, Main LR mute off; then FX2 mute on in
	// running status form, split across reads.
	m.receive([]byte{0xB0, 0x63, 0x00, 0xB0, 0x62, 0x00, 0xB0, 0x06, 0x00, 0xB0, 0x26, 0x01})
	m.receive([]byte{0xB0, 0x63, 0x00, 0xB0, 0x62, 0x44, 0xB0, 0x06, 0x00, 0xB0, 0x26, 0x00})
	m.receive([]byte{0xB0, 0x63, 0x00, 0x62})
	m.receive([]byte{0x52, 0x06, 0x00, 0x26, 0x01})

	want := []mixer.Update{
		{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x00}, Muted: true},
		{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x44}, Muted: false},
		{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x52}, Muted: true},
	}
	if !reflect.DeepEqual(*updates, want) {
		t.Fatalf("updates = %+v, want %+v", *updates, want)
	}
}

func TestReceiveIgnoresOtherParameters(t *testing.T) {
	m := newWithSender(&fakeSender{}, nil)
	updates := collectUpdates(m)

	m.receive(nrpn.Message(0, 0x40, 0x00, 0x62, 0x00)) // Ip1 to LR level
	m.receive(nrpn.Message(0, 0x02, 0x00, 0x00, 0x01)) // DCA1 mute
	// Mute group 3 answering a get with "off" while it is muted (seen on a
	// CQ-18T): mute group reports are not trusted.
	m.receive([]byte{0xB0, 0x63, 0x04, 0xB0, 0x62, 0x02, 0xB0, 0x06, 0x00, 0xB0, 0x26, 0x00})
	m.receive(nrpn.Message(1, 0x00, 0x00, 0x00, 0x01))    // wrong MIDI channel
	m.receive(nrpn.Increment(0, 0x00, 0x02, 0x00))        // toggle request
	m.receive([]byte{0xF0, 0x00, 0x00, 0x1A, 0x50, 0xF7}) // sysex
	if len(*updates) != 0 {
		t.Fatalf("updates = %+v, want none", *updates)
	}

	m.OnUpdate(nil)
	m.receive(nrpn.Message(0, 0x00, 0x00, 0x00, 0x01)) // must not panic
}

func TestQueryState(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)

	err := m.QueryState(context.Background(), []mixer.Target{
		{Kind: mixer.KindMuteChannel, Number: 0x51},
		{Kind: mixer.KindTapDelay, Number: 2},  // skipped
		{Kind: mixer.KindMuteGroup, Number: 0}, // skipped: not readable
		{Kind: mixer.KindMuteChannel, Number: 0x44},
	})
	if err != nil {
		t.Fatalf("QueryState() error = %v", err)
	}
	want := append(nrpn.Get(0, 0x00, 0x51), nrpn.Get(0, 0x00, 0x44)...)
	if len(sender.messages) != 1 || !bytes.Equal(sender.messages[0], want) {
		t.Fatalf("messages = % X, want one write % X", sender.messages, want)
	}

	sender.messages = nil
	if err := m.QueryState(context.Background(), []mixer.Target{{Kind: mixer.KindTapDelay}, {Kind: mixer.KindMuteGroup}}); err != nil {
		t.Fatalf("QueryState() error = %v", err)
	}
	if len(sender.messages) != 0 {
		t.Fatalf("messages = % X, want none", sender.messages)
	}

	if err := m.QueryState(context.Background(), []mixer.Target{{Kind: mixer.KindMuteChannel, Number: 200}}); err == nil {
		t.Fatal("QueryState() with out of range target succeeded")
	}
}

func TestStateRoundTripOverTCP(t *testing.T) {
	// A fake console that answers every get request with "muted".
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 9)
		if _, err := io.ReadFull(conn, buf); err != nil {
			return
		}
		_, _ = conn.Write(nrpn.Message(0, buf[2], buf[5], 0, 1))
		_, _ = io.Copy(io.Discard, conn)
	}()

	m, err := New(listener.Addr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	got := make(chan mixer.Update, 1)
	m.OnUpdate(func(u mixer.Update) { got <- u })

	target := mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x52}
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

func TestProbeOpensConnection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{}, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		accepted <- struct{}{}
		_, _ = io.Copy(io.Discard, conn)
	}()
	addr := listener.Addr().String()

	m, err := New(addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.Probe(context.Background()); err != nil {
		t.Fatalf("Probe() error = %v", err)
	}
	select {
	case <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not connect")
	}

	_ = listener.Close()
	down, err := New(addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer down.Close()
	if err := down.Probe(context.Background()); err == nil {
		t.Fatal("Probe() succeeded without a console")
	}
}
