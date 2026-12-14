package qu

import (
	"bytes"
	"context"
	"errors"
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

func TestSetMutedGroup(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)

	if err := m.SetMuted(context.Background(), mixer.Target{Kind: mixer.KindMuteGroup, Number: 2}, true); err != nil {
		t.Fatalf("SetMuted() error = %v", err)
	}
	// Qu MIDI Protocol V1.9: Note On velocity 7F (on) or 3F (off), then 00.
	want := []byte{0x90, 0x52, 0x7F, 0x90, 0x52, 0x00}
	if len(sender.messages) != 1 || !bytes.Equal(sender.messages[0], want) {
		t.Fatalf("message = % X, want % X", sender.messages, want)
	}

	if err := m.SetMuted(context.Background(), mixer.Target{Kind: mixer.KindMuteGroup, Number: 2}, false); err != nil {
		t.Fatalf("SetMuted() error = %v", err)
	}
	// Unmuting must not pass through "mute on" (velocity >= 40) first.
	want = []byte{0x90, 0x52, 0x3F, 0x90, 0x52, 0x00}
	if !bytes.Equal(sender.messages[1], want) {
		t.Fatalf("message = % X, want % X", sender.messages[1], want)
	}

	if err := m.SetMuted(context.Background(), mixer.Target{Kind: mixer.KindMuteGroup, Number: 4}, true); err == nil {
		t.Fatal("SetMuted(group 4) succeeded, want out of range")
	}
}

func TestSetMutedChannel(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)
	ctx := context.Background()

	for _, tc := range []struct {
		ch    uint8
		muted bool
		want  []byte
	}{
		{0x20, true, []byte{0x90, 0x20, 0x7F, 0x90, 0x20, 0x00}},  // input 1
		{0x3F, false, []byte{0x90, 0x3F, 0x3F, 0x90, 0x3F, 0x00}}, // input 32
		{0x08, true, []byte{0x90, 0x08, 0x7F, 0x90, 0x08, 0x00}},  // FX return 1
		{0x42, true, []byte{0x90, 0x42, 0x7F, 0x90, 0x42, 0x00}},  // ST3
		{0x67, true, []byte{0x90, 0x67, 0x7F, 0x90, 0x67, 0x00}},  // main LR
		{0x13, true, []byte{0x90, 0x13, 0x7F, 0x90, 0x13, 0x00}},  // DCA 4
	} {
		sender.messages = nil
		if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteChannel, Number: tc.ch}, tc.muted); err != nil {
			t.Fatalf("SetMuted(0x%02X) error = %v", tc.ch, err)
		}
		if len(sender.messages) != 1 || !bytes.Equal(sender.messages[0], tc.want) {
			t.Errorf("SetMuted(0x%02X) = % X, want % X", tc.ch, sender.messages, tc.want)
		}
	}

	// Gaps in the channel numbers and the mute groups are rejected.
	for _, ch := range []uint8{0x04, 0x1F, 0x43, 0x50, 0x6E} {
		if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteChannel, Number: ch}, true); err == nil {
			t.Errorf("SetMuted(0x%02X) succeeded, want no such channel", ch)
		}
	}
}

func TestSetTapTempo(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)

	if err := m.SetTapTempo(context.Background(), 2, 0); err != nil {
		t.Fatalf("SetTapTempo(0) error = %v", err)
	}
	if len(sender.messages) != 0 {
		t.Fatalf("zero tempo must not send a message, got % X", sender.messages)
	}

	if err := m.SetTapTempo(context.Background(), 2, 500*time.Millisecond); err != nil {
		t.Fatalf("SetTapTempo() error = %v", err)
	}
	want := append(
		nrpn.Message(0, 0x49, 0x05, 0x12, 0x05),
		nrpn.Message(0, 0x48, 0x05, 0x69, 0x05)...,
	)
	if len(sender.messages) != 1 || !bytes.Equal(sender.messages[0], want) {
		t.Fatalf("message = % X, want % X", sender.messages, want)
	}
}

func TestDelayValues(t *testing.T) {
	tests := []struct {
		tempo        time.Duration
		coarse, fine uint8
	}{
		{1 * time.Millisecond, 0x3C, 0x00},
		{500 * time.Millisecond, 0x69, 0x12},
		{5 * time.Second, 0x7F, 0x7F},
	}
	for _, tt := range tests {
		coarse, fine := delayValues(tt.tempo)
		if coarse != tt.coarse || fine != tt.fine {
			t.Errorf("delayValues(%s) = (%#x, %#x), want (%#x, %#x)", tt.tempo, coarse, fine, tt.coarse, tt.fine)
		}
	}
}

func TestReceiveMuteUpdates(t *testing.T) {
	m := newWithSender(&fakeSender{}, nil)
	var updates []mixer.Update
	m.OnUpdate(func(u mixer.Update) { updates = append(updates, u) })

	m.receive([]byte{0xFE})                               // active sensing
	m.receive([]byte{0x90, 0x52, 0x7F, 0x90, 0x52, 0x00}) // group 3 on (spec format)
	m.receive([]byte{0x90, 0x50, 0x3F, 0x80, 0x50, 0x00}) // group 1 off, note off ignored
	m.receive([]byte{0x90, 0x53})                         // fragmented, running status
	m.receive([]byte{0x40, 0x53, 0x01})
	m.receive([]byte{0x90, 0x20, 0x7F}) // input 1 mute on
	m.receive([]byte{0x90, 0x67, 0x10}) // main LR mute off
	m.receive([]byte{0x90, 0x04, 0x7F}) // no such channel
	m.receive([]byte{0x91, 0x51, 0x7F}) // other MIDI channel
	m.receive(getSystemState)           // sysex skipped

	want := []mixer.Update{
		{Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: 2}, Muted: true},
		{Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: 0}, Muted: false},
		{Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: 3}, Muted: true},
		{Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: 3}, Muted: false},
		{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x20}, Muted: true},
		{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x67}, Muted: false},
	}
	if len(updates) != len(want) {
		t.Fatalf("updates = %+v, want %+v", updates, want)
	}
	for i := range want {
		if updates[i] != want[i] {
			t.Fatalf("updates = %+v, want %+v", updates, want)
		}
	}
}

func TestQueryStateOncePerConnection(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)
	groups := []mixer.Target{{Kind: mixer.KindMuteGroup, Number: 2}}

	if err := m.QueryState(context.Background(), []mixer.Target{{Kind: mixer.KindTapDelay, Number: 2}}); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages) != 0 {
		t.Fatalf("tap delay only must not request state, got % X", sender.messages)
	}

	for i := 0; i < 3; i++ {
		if err := m.QueryState(context.Background(), groups); err != nil {
			t.Fatal(err)
		}
	}
	if len(sender.messages) != 1 || !bytes.Equal(sender.messages[0], getSystemState) {
		t.Fatalf("messages = % X, want one system state request", sender.messages)
	}

	m.needSync.Store(true) // as set by the transport on reconnect
	if err := m.QueryState(context.Background(), groups); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages) != 2 {
		t.Fatalf("messages = %d, want a new request after reconnect", len(sender.messages))
	}

	sender.err = errors.New("dial: refused")
	m.needSync.Store(true)
	_ = m.QueryState(context.Background(), groups)
	if !m.needSync.Load() {
		t.Fatal("a failed request must be retried")
	}
}

func TestQueryStateForChannels(t *testing.T) {
	sender := &fakeSender{}
	m := newWithSender(sender, nil)
	if err := m.QueryState(context.Background(), []mixer.Target{{Kind: mixer.KindMuteChannel, Number: 0x20}}); err != nil {
		t.Fatal(err)
	}
	if len(sender.messages) != 1 || !bytes.Equal(sender.messages[0], getSystemState) {
		t.Fatalf("messages = % X, want a system state request for channel mutes", sender.messages)
	}
}
