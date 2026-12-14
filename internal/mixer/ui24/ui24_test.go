package ui24

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrechtien/mixgo/internal/mixer"
)

// fakeConn records sent messages. The connection counts as open.
type fakeConn struct {
	mu       sync.Mutex
	messages []string
	err      error
}

func (f *fakeConn) SendText(_ context.Context, msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, msg)
	return f.err
}

func (f *fakeConn) Connect(context.Context) error { return nil }
func (f *fakeConn) Close() error                  { return nil }

func (f *fakeConn) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.messages...)
}

// dump is a shortened state dump as the console sends it after connecting.
const dump = "3:::SETD^i.0.mute^1\nSETD^i.0.mix^0.7\nSETS^i.0.name^Vox\n" +
	"SETD^f.2.bpm^120\nSETD^mgmask^4\nSETD^a.9.mute^0\nSETD^m.mix^0.8"

func collect(m *Mixer) func() []mixer.Update {
	var mu sync.Mutex
	var updates []mixer.Update
	m.OnUpdate(func(u mixer.Update) {
		mu.Lock()
		updates = append(updates, u)
		mu.Unlock()
	})
	return func() []mixer.Update {
		mu.Lock()
		defer mu.Unlock()
		out := updates
		updates = nil
		return out
	}
}

func group(n uint8, muted bool) mixer.Update {
	return mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: n}, Muted: muted}
}

func channel(n uint8, muted bool) mixer.Update {
	return mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: n}, Muted: muted}
}

func TestSetMutedChannel(t *testing.T) {
	conn := &fakeConn{}
	m := newWithConn(conn, nil)
	ctx := context.Background()

	for _, tc := range []struct {
		target uint8
		muted  bool
		want   string
	}{
		{0, true, "3:::SETD^i.0.mute^1"},
		{23, false, "3:::SETD^i.23.mute^0"},
		{25, true, "3:::SETD^l.1.mute^1"},
		{28, true, "3:::SETD^f.0.mute^1"},
		{37, true, "3:::SETD^s.5.mute^1"},
		{47, true, "3:::SETD^a.9.mute^1"},
		{53, true, "3:::SETD^v.5.mute^1"},
	} {
		conn.messages = nil
		if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteChannel, Number: tc.target}, tc.muted); err != nil {
			t.Fatalf("SetMuted(%d) error = %v", tc.target, err)
		}
		if got := conn.sent(); len(got) != 1 || got[0] != tc.want {
			t.Errorf("SetMuted(%d) sent %q, want %q", tc.target, got, tc.want)
		}
	}
	if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteChannel, Number: 54}, true); err == nil {
		t.Error("SetMuted(54) succeeded, want out of range")
	}
}

func TestSetMutedGroupKeepsOtherGroups(t *testing.T) {
	conn := &fakeConn{}
	m := newWithConn(conn, nil)
	m.receive(dump) // mask 4: mute group 3 is on
	ctx := context.Background()

	steps := []struct {
		group uint8
		muted bool
		want  string
	}{
		{0, true, "3:::SETD^mgmask^5"},
		{2, false, "3:::SETD^mgmask^1"},
		{23, true, "3:::SETD^mgmask^8388609"},
		{0, false, "3:::SETD^mgmask^8388608"},
	}
	for _, step := range steps {
		if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteGroup, Number: step.group}, step.muted); err != nil {
			t.Fatalf("SetMuted(group %d) error = %v", step.group, err)
		}
	}
	got := conn.sent()
	want := make([]string, len(steps))
	for i, step := range steps {
		want[i] = step.want
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sent %q, want %q", got, want)
	}

	if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteGroup, Number: 6}, true); err == nil {
		t.Error("SetMuted(group 6) succeeded, want out of range")
	}
}

func TestSetMutedGroupNeedsState(t *testing.T) {
	conn := &fakeConn{}
	m := newWithConn(conn, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteGroup, Number: 0}, true)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}
	if len(conn.sent()) != 0 {
		t.Fatalf("sent %q without knowing the mute group mask", conn.sent())
	}
}

func TestSetTapTempo(t *testing.T) {
	conn := &fakeConn{}
	m := newWithConn(conn, nil)
	ctx := context.Background()

	if err := m.SetTapTempo(ctx, 2, 0); err != nil || len(conn.sent()) != 0 {
		t.Fatalf("zero tempo: error = %v, sent %q; want nothing", err, conn.sent())
	}
	for _, tc := range []struct {
		tempo time.Duration
		want  string
	}{
		{500 * time.Millisecond, "3:::SETD^f.2.bpm^120"},
		{470 * time.Millisecond, "3:::SETD^f.2.bpm^128"},
		{5 * time.Second, "3:::SETD^f.2.bpm^20"},
		{100 * time.Millisecond, "3:::SETD^f.2.bpm^400"},
	} {
		conn.messages = nil
		if err := m.SetTapTempo(ctx, 2, tc.tempo); err != nil {
			t.Fatalf("SetTapTempo(%v) error = %v", tc.tempo, err)
		}
		if got := conn.sent(); len(got) != 1 || got[0] != tc.want {
			t.Errorf("SetTapTempo(%v) sent %q, want %q", tc.tempo, got, tc.want)
		}
	}
	if err := m.SetTapTempo(ctx, 4, time.Second); err == nil {
		t.Error("SetTapTempo(fx 4) succeeded, want out of range")
	}
}

func TestReceiveReportsState(t *testing.T) {
	m := newWithConn(&fakeConn{}, nil)
	updates := collect(m)

	m.receive(dump)
	want := []mixer.Update{
		channel(0, true),
		{Target: mixer.Target{Kind: mixer.KindTapDelay, Number: 2}, Tempo: 500 * time.Millisecond},
		group(0, false), group(1, false), group(2, true), group(3, false),
		group(4, false), group(5, false), group(22, false), group(23, false),
		channel(47, false),
	}
	if got := updates(); !reflect.DeepEqual(got, want) {
		t.Fatalf("updates =\n%+v\nwant\n%+v", got, want)
	}

	// Change messages of other clients; meters and frames without the
	// message prefix are ignored.
	m.receive("3:::SETD^f.0.mute^1")
	m.receive("3:::VU2^AAECAwQ=")
	m.receive("SETD^i.1.mute^1")
	if got := updates(); !reflect.DeepEqual(got, []mixer.Update{channel(28, true)}) {
		t.Fatalf("updates = %+v, want FX 1 return muted", got)
	}
}

func TestQueryStateReportsKnownState(t *testing.T) {
	m := newWithConn(&fakeConn{}, nil)
	m.receive(dump)
	updates := collect(m)

	err := m.QueryState(context.Background(), []mixer.Target{
		{Kind: mixer.KindMuteChannel, Number: 0},
		{Kind: mixer.KindMuteChannel, Number: 5}, // not in the dump: unknown
		{Kind: mixer.KindMuteGroup, Number: 2},
		{Kind: mixer.KindTapDelay, Number: 2},
	})
	if err != nil {
		t.Fatalf("QueryState() error = %v", err)
	}
	want := []mixer.Update{
		channel(0, true),
		group(2, true),
		{Target: mixer.Target{Kind: mixer.KindTapDelay, Number: 2}, Tempo: 500 * time.Millisecond},
	}
	if got := updates(); !reflect.DeepEqual(got, want) {
		t.Fatalf("updates = %+v, want %+v", got, want)
	}

	// Local commands are reported back: the console does not echo them.
	_ = m.SetMuted(context.Background(), mixer.Target{Kind: mixer.KindMuteGroup, Number: 2}, false)
	_ = m.QueryState(context.Background(), []mixer.Target{{Kind: mixer.KindMuteGroup, Number: 2}})
	if got := updates(); !reflect.DeepEqual(got, []mixer.Update{group(2, false)}) {
		t.Fatalf("updates = %+v, want group 3 unmuted", got)
	}
}

func TestReconnectForgetsState(t *testing.T) {
	m := newWithConn(&fakeConn{}, nil)
	m.receive(dump)
	m.reset() // the transport's connect handler

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := m.QueryState(ctx, []mixer.Target{{Kind: mixer.KindMuteGroup, Number: 2}}); err == nil {
		t.Fatal("QueryState() succeeded before the new state dump")
	}
}

func TestHeartbeatIsAnswered(t *testing.T) {
	conn := &fakeConn{}
	m := newWithConn(conn, nil)
	m.receive("2::")
	if got := conn.sent(); len(got) != 1 || got[0] != "2::" {
		t.Fatalf("sent %q, want heartbeat answer", got)
	}
}

func TestChannelPathRoundTrip(t *testing.T) {
	for target := uint8(0); target < 54; target++ {
		path, err := channelPath(target)
		if err != nil {
			t.Fatalf("channelPath(%d) error = %v", target, err)
		}
		prefix, n, _ := strings.Cut(path, ".")
		var num uint8
		for _, c := range n {
			num = num*10 + uint8(c-'0')
		}
		if back, ok := channelTarget(prefix, num); !ok || back != target {
			t.Fatalf("channelTarget(%q) = %d, %v; want %d", path, back, ok, target)
		}
	}
	if _, ok := channelTarget("i", 24); ok {
		t.Error("channelTarget(i.24) accepted")
	}
	if _, ok := channelTarget("x", 0); ok {
		t.Error("channelTarget(x.0) accepted")
	}
}

// Stereo linked channels are muted together, as in the console's web app.
func TestSetMutedMirrorsStereoLink(t *testing.T) {
	conn := &fakeConn{}
	m := newWithConn(conn, nil)
	// Inputs 3/4 and AUX 1/2 linked, input 6 unlinked; FX returns cannot
	// be linked.
	m.receive("3:::SETD^i.2.stereoIndex^0\nSETD^i.3.stereoIndex^1\nSETD^i.5.stereoIndex^-1\n" +
		"SETD^a.0.stereoIndex^0\nSETD^a.1.stereoIndex^1\nSETD^f.0.stereoIndex^0\nSETD^mgmask^0")
	ctx := context.Background()

	for _, tc := range []struct {
		target uint8
		want   []string
	}{
		{2, []string{"3:::SETD^i.2.mute^1", "3:::SETD^i.3.mute^1"}},
		{3, []string{"3:::SETD^i.3.mute^1", "3:::SETD^i.2.mute^1"}},
		{5, []string{"3:::SETD^i.5.mute^1"}},
		{39, []string{"3:::SETD^a.1.mute^1", "3:::SETD^a.0.mute^1"}},
		{28, []string{"3:::SETD^f.0.mute^1"}},
	} {
		conn.messages = nil
		if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteChannel, Number: tc.target}, true); err != nil {
			t.Fatalf("SetMuted(%d) error = %v", tc.target, err)
		}
		if got := conn.sent(); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("SetMuted(%d) sent %q, want %q", tc.target, got, tc.want)
		}
	}

	// Unlinking on the console stops the mirroring.
	m.receive("3:::SETD^i.2.stereoIndex^-1")
	conn.messages = nil
	_ = m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteChannel, Number: 2}, false)
	if got := conn.sent(); !reflect.DeepEqual(got, []string{"3:::SETD^i.2.mute^0"}) {
		t.Errorf("after unlink sent %q, want input 3 only", got)
	}
}

// Without mgmask in the state dump, mute groups still work, starting from
// "no group active".
func TestStateWithoutMuteGroupMask(t *testing.T) {
	conn := &fakeConn{}
	m := newWithConn(conn, nil)
	m.stateSettle = 10 * time.Millisecond
	m.receive("3:::SETD^i.0.mute^1.0")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := m.SetMuted(ctx, mixer.Target{Kind: mixer.KindMuteGroup, Number: 1}, true); err != nil {
		t.Fatalf("SetMuted(group 2) error = %v", err)
	}
	if got := conn.sent(); !reflect.DeepEqual(got, []string{"3:::SETD^mgmask^2"}) {
		t.Fatalf("sent %q, want mask 2", got)
	}

	updates := collect(m)
	_ = m.QueryState(ctx, []mixer.Target{{Kind: mixer.KindMuteChannel, Number: 0}})
	if got := updates(); !reflect.DeepEqual(got, []mixer.Update{channel(0, true)}) {
		t.Fatalf("updates = %+v, want input 1 muted (value 1.0)", got)
	}
}
