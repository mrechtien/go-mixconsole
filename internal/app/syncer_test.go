package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/mrechtien/mixgo/internal/config"
	"github.com/mrechtien/mixgo/internal/input"
	"github.com/mrechtien/mixgo/internal/mixer"
)

// fakeStateMixer is a fakeMixer that can report state.
type fakeStateMixer struct {
	fakeMixer

	mu        sync.Mutex
	handler   mixer.UpdateFunc
	queries   [][]mixer.Target
	queryErr  error
	queryCall chan struct{}
}

func newFakeStateMixer() *fakeStateMixer {
	return &fakeStateMixer{
		fakeMixer: fakeMixer{caps: mixer.Capabilities{MuteGroup: true, MuteChannel: true}},
		queryCall: make(chan struct{}, 64),
	}
}

func (f *fakeStateMixer) OnUpdate(fn mixer.UpdateFunc) {
	f.mu.Lock()
	f.handler = fn
	f.mu.Unlock()
}

func (f *fakeStateMixer) QueryState(_ context.Context, targets []mixer.Target) error {
	f.mu.Lock()
	f.queries = append(f.queries, append([]mixer.Target(nil), targets...))
	err := f.queryErr
	f.mu.Unlock()
	f.queryCall <- struct{}{}
	return err
}

// push simulates the console reporting state.
func (f *fakeStateMixer) push(u mixer.Update) bool {
	f.mu.Lock()
	handler := f.handler
	f.mu.Unlock()
	if handler == nil {
		return false
	}
	handler(u)
	return true
}

func (f *fakeStateMixer) queryCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queries)
}

func waitQuery(t *testing.T, f *fakeStateMixer) {
	t.Helper()
	select {
	case <-f.queryCall:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for state query")
	}
}

func TestDispatcherApplySetsLEDs(t *testing.T) {
	ledA, ledB, ledC := uint8(26), uint8(22), uint8(19)
	cfg := config.Config{
		Input: config.Input{Type: "gpio"},
		Bindings: []config.Binding{
			{Action: config.ActionMuteChannel, Control: 17, Target: 0x51, OnValue: 1, Mode: config.ModeToggle, LED: &ledA},
			// A second control on the same target shares the state.
			{Action: config.ActionMuteChannel, Control: 27, Target: 0x51, OnValue: 1, Mode: config.ModeMomentary, LED: &ledB},
			{Action: config.ActionMuteGroup, Control: 23, Target: 0x51, OnValue: 1, Mode: config.ModeToggle, LED: &ledC},
		},
	}
	panel := &fakePanel{}
	d, err := NewDispatcher(cfg, newFakeStateMixer(), panel, testLogger())
	if err != nil {
		t.Fatal(err)
	}

	d.Apply(mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x51}, Muted: true})
	if !panel.sets[ledA] || !panel.sets[ledB] {
		t.Fatalf("leds = %v, want %d and %d on", panel.sets, ledA, ledB)
	}
	if _, touched := panel.sets[ledC]; touched {
		t.Fatalf("mute group led must not follow a mute channel update: %v", panel.sets)
	}

	// Initial state for an unknown target is applied even when unmuted.
	d.Apply(mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteGroup, Number: 0x51}, Muted: false})
	if on, touched := panel.sets[ledC]; !touched || on {
		t.Fatalf("led %d = %v (set %v), want explicitly off", ledC, on, touched)
	}

	// Unbound targets are ignored.
	d.Apply(mixer.Update{Target: mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x00}, Muted: true})
	if len(panel.sets) != 3 {
		t.Fatalf("leds = %v, want 3 entries", panel.sets)
	}
}

func TestDispatcherToggleFollowsMixerState(t *testing.T) {
	led := uint8(26)
	cfg := config.Config{
		Input: config.Input{Type: "gpio"},
		Bindings: []config.Binding{{
			Action: config.ActionMuteGroup, Control: 5, Target: 1, OnValue: 1, Mode: config.ModeToggle, LED: &led,
		}},
	}
	mix := newFakeStateMixer()
	panel := &fakePanel{}
	d, err := NewDispatcher(cfg, mix, panel, testLogger())
	if err != nil {
		t.Fatal(err)
	}

	// The group was muted on the console; the next press must unmute.
	target := mixer.Target{Kind: mixer.KindMuteGroup, Number: 1}
	d.Apply(mixer.Update{Target: target, Muted: true})
	d.Handle(context.Background(), input.Event{Key: input.Key{Control: 5}, Value: 1})

	if len(mix.mutes) != 1 || mix.mutes[0].muted {
		t.Fatalf("mutes = %+v, want one unmute", mix.mutes)
	}
	if panel.sets[led] {
		t.Fatal("led must be off after unmute")
	}
}

// lastQuery returns the most recent query.
func (f *fakeStateMixer) lastQuery() []mixer.Target {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queries[len(f.queries)-1]
}

func TestDispatcherIgnoresStaleStateAfterCommand(t *testing.T) {
	led := uint8(26)
	cfg := config.Config{
		Input: config.Input{Type: "gpio"},
		Bindings: []config.Binding{{
			Action: config.ActionMuteChannel, Control: 17, Target: 0x51, OnValue: 1, Mode: config.ModeToggle, LED: &led,
		}},
	}
	mix := newFakeStateMixer()
	panel := &fakePanel{}
	d, err := NewDispatcher(cfg, mix, panel, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	d.settleTime = 50 * time.Millisecond
	target := mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x51}
	press := input.Event{Key: input.Key{Control: 17}, Value: 1}

	d.Apply(mixer.Update{Target: target, Muted: false})
	d.Handle(context.Background(), press) // mute

	// The mixer answers a query with the state from before the command.
	d.Apply(mixer.Update{Target: target, Muted: false})
	if !panel.sets[led] {
		t.Fatal("stale state report switched the LED off")
	}

	// The next press unmutes instead of re-sending "mute".
	d.Handle(context.Background(), press)
	if len(mix.mutes) != 2 || !mix.mutes[0].muted || mix.mutes[1].muted {
		t.Fatalf("mutes = %+v, want [mute, unmute]", mix.mutes)
	}

	// At the end of the window the target is read back, and reports are
	// accepted again.
	waitQuery(t, mix)
	if got := mix.lastQuery(); len(got) != 1 || got[0] != target {
		t.Fatalf("query = %+v, want read-back of %+v", got, target)
	}
	time.Sleep(60 * time.Millisecond) // past the second press' window
	d.Apply(mixer.Update{Target: target, Muted: true})
	if !panel.sets[led] {
		t.Fatal("state report after the settle window was ignored")
	}
}

func TestDispatcherStateTargets(t *testing.T) {
	cfg := config.Config{
		Input: config.Input{Type: "gpio"},
		Bindings: []config.Binding{
			{Action: config.ActionTapDelay, Control: 1, Target: 2, OnValue: 1},
			{Action: config.ActionMuteChannel, Control: 2, Target: 0x52, OnValue: 1},
			{Action: config.ActionMuteGroup, Control: 3, Target: 0, OnValue: 1},
			{Action: config.ActionMuteChannel, Control: 4, Target: 0x51, OnValue: 1},
			{Action: config.ActionMuteChannel, Control: 5, Target: 0x51, OnValue: 1},
		},
	}
	mix := newFakeStateMixer()
	mix.caps.TapDelay = true
	d, err := NewDispatcher(cfg, mix, &fakePanel{}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	got := d.StateTargets()
	want := []mixer.Target{
		{Kind: mixer.KindMuteGroup, Number: 0},
		{Kind: mixer.KindMuteChannel, Number: 0x51},
		{Kind: mixer.KindMuteChannel, Number: 0x52},
		{Kind: mixer.KindTapDelay, Number: 2},
	}
	if len(got) != len(want) {
		t.Fatalf("targets = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("targets = %+v, want %+v", got, want)
		}
	}
}

func TestSyncerQueriesAndAppliesUpdates(t *testing.T) {
	mix := newFakeStateMixer()
	targets := []mixer.Target{{Kind: mixer.KindMuteChannel, Number: 0x51}}
	applied := make(chan mixer.Update, 4)
	s := newSyncer(mix, targets, 20*time.Millisecond, func(u mixer.Update) { applied <- u }, testLogger())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	// Initial query, then periodic polling.
	waitQuery(t, mix)
	waitQuery(t, mix)

	update := mixer.Update{Target: targets[0], Muted: true}
	if !mix.push(update) {
		t.Fatal("syncer did not register an update handler")
	}
	select {
	case got := <-applied:
		if got != update {
			t.Fatalf("applied = %+v, want %+v", got, update)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("update was not applied")
	}

	cancel()
	<-done
	if mix.push(update) {
		t.Fatal("handler must be unregistered after Run returns")
	}
}

func TestSyncerWithoutPollingQueriesOnce(t *testing.T) {
	mix := newFakeStateMixer()
	targets := []mixer.Target{{Kind: mixer.KindMuteGroup, Number: 0}}
	s := newSyncer(mix, targets, 0, func(mixer.Update) {}, testLogger())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	waitQuery(t, mix)
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	if n := mix.queryCount(); n != 1 {
		t.Fatalf("queries = %d, want 1", n)
	}
}

func TestSyncerRetriesFailedQuery(t *testing.T) {
	mix := newFakeStateMixer()
	mix.queryErr = errors.New("dial: connection refused")
	targets := []mixer.Target{{Kind: mixer.KindMuteGroup, Number: 0}}
	s := newSyncer(mix, targets, 10*time.Millisecond, func(mixer.Update) {}, testLogger())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	waitQuery(t, mix)
	waitQuery(t, mix) // retried after the failure
}

func TestSyncerWithoutTargetsDoesNothing(t *testing.T) {
	mix := newFakeStateMixer()
	s := newSyncer(mix, nil, 10*time.Millisecond, func(mixer.Update) {}, testLogger())
	s.Run(context.Background()) // returns immediately
	if mix.queryCount() != 0 {
		t.Fatal("syncer without targets must not query")
	}
}

func tapConfig(led uint8) config.Config {
	return config.Config{
		Input: config.Input{Type: "gpio"},
		Bindings: []config.Binding{{
			Action: config.ActionTapDelay, Control: 17, Target: 2, OnValue: 1, LED: &led,
		}},
	}
}

func TestDispatcherApplyTempoStartsBlinker(t *testing.T) {
	mix := newFakeStateMixer()
	mix.caps.TapDelay = true
	mix.limits = mixer.TapDelayLimits{Max: 3 * time.Second, MaxTaps: 3}
	d, err := NewDispatcher(tapConfig(26), mix, &fakePanel{}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	blinker := d.blinkers[input.Key{Control: 17}]
	target := mixer.Target{Kind: mixer.KindTapDelay, Number: 2}

	// Unknown tempo does not start the blinker.
	d.Apply(mixer.Update{Target: target})
	if got := blinker.Interval(); got != 0 {
		t.Fatalf("blinker interval = %s, want stopped", got)
	}

	d.Apply(mixer.Update{Target: target, Tempo: 1500 * time.Millisecond})
	if got := blinker.Interval(); got != 1500*time.Millisecond {
		t.Fatalf("blinker interval = %s, want 1.5s", got)
	}
	// Rounding differences do not restart the blinker.
	d.Apply(mixer.Update{Target: target, Tempo: 1501 * time.Millisecond})
	if got := blinker.Interval(); got != 1500*time.Millisecond {
		t.Fatalf("blinker interval = %s, want unchanged 1.5s", got)
	}
	// A tempo changed on the mixer does.
	d.Apply(mixer.Update{Target: target, Tempo: 2 * time.Second})
	if got := blinker.Interval(); got != 2*time.Second {
		t.Fatalf("blinker interval = %s, want 2s", got)
	}
	// Other FX slots are ignored.
	d.Apply(mixer.Update{Target: mixer.Target{Kind: mixer.KindTapDelay, Number: 1}, Tempo: time.Second})
	if got := blinker.Interval(); got != 2*time.Second {
		t.Fatalf("blinker interval = %s, want unchanged 2s", got)
	}
}

func TestDispatcherTapReadsBackTempo(t *testing.T) {
	mix := newFakeStateMixer()
	mix.caps.TapDelay = true
	mix.limits = mixer.TapDelayLimits{Max: 3 * time.Second, MaxTaps: 3}
	d, err := NewDispatcher(tapConfig(26), mix, &fakePanel{}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	d.Handle(context.Background(), input.Event{Key: input.Key{Control: 17}, Value: 1, At: base})
	if mix.queryCount() != 0 {
		t.Fatalf("first tap has no tempo yet, queries = %+v", mix.queries)
	}
	d.settleTime = 10 * time.Millisecond
	d.Handle(context.Background(), input.Event{Key: input.Key{Control: 17}, Value: 1, At: base.Add(2 * time.Second)})
	want := mixer.Target{Kind: mixer.KindTapDelay, Number: 2}
	if got := d.blinkers[input.Key{Control: 17}].Interval(); got != 2*time.Second {
		t.Fatalf("blinker interval = %s, want 2s", got)
	}
	// The old tempo reported right after the tap is ignored.
	d.Apply(mixer.Update{Target: want, Tempo: 500 * time.Millisecond})
	if got := d.blinkers[input.Key{Control: 17}].Interval(); got != 2*time.Second {
		t.Fatalf("blinker interval = %s after stale report, want 2s", got)
	}
	// The tempo is read back after the settle window.
	waitQuery(t, mix)
	if got := mix.lastQuery(); len(got) != 1 || got[0] != want {
		t.Fatalf("query = %+v, want read-back of %+v", got, want)
	}
	// The mixer confirms the tempo: no restart, state known.
	d.Apply(mixer.Update{Target: want, Tempo: 2 * time.Second})
	if got := d.tempos[want]; got != 2*time.Second {
		t.Fatalf("tempo = %s, want 2s", got)
	}
}

func TestFlashFor(t *testing.T) {
	tests := map[time.Duration]time.Duration{
		2 * time.Second:        tapFlash,
		500 * time.Millisecond: tapFlash,
		160 * time.Millisecond: tapFlash,
		100 * time.Millisecond: 25 * time.Millisecond,
	}
	for interval, want := range tests {
		if got := flashFor(interval); got != want {
			t.Errorf("flashFor(%s) = %s, want %s", interval, got, want)
		}
	}
}
