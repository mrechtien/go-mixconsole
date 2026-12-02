package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mrechtien/mixgo/internal/config"
	"github.com/mrechtien/mixgo/internal/input"
	"github.com/mrechtien/mixgo/internal/mixer"
)

const testHold = 50 * time.Millisecond

// fakeCommands records commands instead of running them.
type fakeCommands struct {
	mu   sync.Mutex
	runs []string
}

func (f *fakeCommands) Run(_ context.Context, name string) error {
	f.mu.Lock()
	f.runs = append(f.runs, name)
	f.mu.Unlock()
	return nil
}

func (f *fakeCommands) ran() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.runs...)
}

// mutes returns the mute calls; reading under d.mu orders it after timer
// callbacks, which run with d.mu held.
func (d *Dispatcher) testMutes(mix *fakeMixer) []muteCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]muteCall(nil), mix.mutes...)
}

func longPressConfig(long config.LongPress) config.Config {
	led, longLED := uint8(26), uint8(19)
	if long.LED == nil && long.Action != config.ActionCommand {
		long.LED = &longLED
	}
	long.Time = config.Duration(testHold)
	return config.Config{
		Input: config.Input{Type: "gpio"},
		Bindings: []config.Binding{{
			Action: config.ActionMuteChannel, Control: 17, Target: 0x52, OnValue: 1,
			Mode: config.ModeToggle, LED: &led, LongPress: &long,
		}},
	}
}

func at(base time.Time, value uint8, offset time.Duration) input.Event {
	return input.Event{Key: input.Key{Control: 17}, Value: value, At: base.Add(offset)}
}

func TestShortPressRunsActionOnRelease(t *testing.T) {
	mix := &fakeMixer{caps: mixer.Capabilities{MuteChannel: true, MuteGroup: true}}
	panel := &fakePanel{}
	d, err := NewDispatcher(longPressConfig(config.LongPress{Action: config.ActionMuteGroup, Target: 1}), mix, panel, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	now := time.Now()
	d.Handle(context.Background(), at(now, 1, 0))
	if got := d.testMutes(mix); len(got) != 0 {
		t.Fatalf("mutes = %+v, want nothing before release", got)
	}
	d.Handle(context.Background(), at(now, 0, 20*time.Millisecond))

	got := d.testMutes(mix)
	if len(got) != 1 || got[0].target != (mixer.Target{Kind: mixer.KindMuteChannel, Number: 0x52}) || !got[0].muted {
		t.Fatalf("mutes = %+v, want the short action (mute FX 2)", got)
	}
	time.Sleep(2 * testHold)
	if got := d.testMutes(mix); len(got) != 1 {
		t.Fatalf("mutes = %+v, the long press must not fire after release", got)
	}
}

func TestLongPressRunsWhileHeld(t *testing.T) {
	mix := &fakeMixer{caps: mixer.Capabilities{MuteChannel: true, MuteGroup: true}}
	panel := &fakePanel{}
	d, err := NewDispatcher(longPressConfig(config.LongPress{Action: config.ActionMuteGroup, Target: 1}), mix, panel, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	now := time.Now()
	d.Handle(context.Background(), at(now, 1, 0))
	time.Sleep(2 * testHold) // still held

	got := d.testMutes(mix)
	group := mixer.Target{Kind: mixer.KindMuteGroup, Number: 1}
	if len(got) != 1 || got[0].target != group || !got[0].muted {
		t.Fatalf("mutes = %+v, want the long press action (mute group 1)", got)
	}
	d.mu.Lock()
	ledOn := panel.sets[19]
	d.mu.Unlock()
	if !ledOn {
		t.Error("long press LED must show the mute")
	}

	// The release after a long press does nothing.
	d.Handle(context.Background(), at(now, 0, 3*testHold))
	if got := d.testMutes(mix); len(got) != 1 {
		t.Fatalf("mutes = %+v, release after a long press must be ignored", got)
	}

	// A second long press toggles back.
	d.Handle(context.Background(), at(time.Now(), 1, 0))
	time.Sleep(2 * testHold)
	if got := d.testMutes(mix); len(got) != 2 || got[1].muted {
		t.Fatalf("mutes = %+v, want the group unmuted again", got)
	}
}

func TestLongPressTargetIsTracked(t *testing.T) {
	mix := &fakeMixer{caps: mixer.Capabilities{MuteChannel: true, MuteGroup: true}}
	panel := &fakePanel{}
	d, err := NewDispatcher(longPressConfig(config.LongPress{Action: config.ActionMuteGroup, Target: 1}), mix, panel, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	targets := d.StateTargets()
	if len(targets) != 2 || targets[0] != (mixer.Target{Kind: mixer.KindMuteGroup, Number: 1}) {
		t.Fatalf("targets = %+v, want the long press target too", targets)
	}
	// A change on the mixer shows on the long press LED.
	d.Apply(mixer.Update{Target: targets[0], Muted: true})
	if !panel.sets[19] {
		t.Fatal("long press LED must follow the mixer state")
	}
}

func TestLongPressCommand(t *testing.T) {
	mix := &fakeMixer{caps: mixer.Capabilities{MuteChannel: true}}
	commands := &fakeCommands{}
	cfg := longPressConfig(config.LongPress{Action: config.ActionCommand, Command: config.CommandShutdown})
	d, err := NewDispatcher(cfg, mix, &fakePanel{}, testLogger(), WithCommands(commands))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	d.Handle(context.Background(), at(time.Now(), 1, 0))
	deadline := time.Now().Add(2 * time.Second)
	for len(commands.ran()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := commands.ran(); len(got) != 1 || got[0] != "shutdown" {
		t.Fatalf("commands = %v, want [shutdown]", got)
	}
	if got := d.testMutes(mix); len(got) != 0 {
		t.Fatalf("mutes = %+v, the short action must not run", got)
	}
}

func TestCommandWithoutRunnerIsIgnored(t *testing.T) {
	led := uint8(5)
	cfg := config.Config{
		Input: config.Input{Type: "gpio"},
		Bindings: []config.Binding{{
			Action: config.ActionCommand, Command: config.CommandShutdown, Control: 6, OnValue: 1, LED: &led,
		}},
	}
	panel := &fakePanel{}
	d, err := NewDispatcher(cfg, &fakeMixer{}, panel, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	d.Handle(context.Background(), input.Event{Key: input.Key{Control: 6}, Value: 1})
	if panel.pulses != 1 {
		t.Fatalf("pulses = %d, want the command acknowledged on its LED", panel.pulses)
	}
}

func TestCommandBindingRunsOnPress(t *testing.T) {
	commands := &fakeCommands{}
	cfg := config.Config{
		Input: config.Input{Type: "gpio"},
		Bindings: []config.Binding{{
			Action: config.ActionCommand, Command: config.CommandShutdown, Control: 6, OnValue: 1,
		}},
	}
	d, err := NewDispatcher(cfg, &fakeMixer{}, &fakePanel{}, testLogger(), WithCommands(commands))
	if err != nil {
		t.Fatal(err)
	}
	d.Handle(context.Background(), input.Event{Key: input.Key{Control: 6}, Value: 0}) // release: nothing
	d.Handle(context.Background(), input.Event{Key: input.Key{Control: 6}, Value: 1})
	deadline := time.Now().Add(2 * time.Second)
	for len(commands.ran()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := commands.ran(); len(got) != 1 {
		t.Fatalf("commands = %v, want one run", got)
	}
}

func TestShortTapKeepsPressTime(t *testing.T) {
	led := uint8(26)
	long := config.LongPress{Action: config.ActionCommand, Command: config.CommandShutdown, Time: config.Duration(time.Second)}
	cfg := config.Config{
		Input: config.Input{Type: "gpio"},
		Bindings: []config.Binding{{
			Action: config.ActionTapDelay, Control: 17, Target: 2, OnValue: 1, LED: &led, LongPress: &long,
		}},
	}
	mix := &fakeMixer{caps: mixer.Capabilities{TapDelay: true}, limits: mixer.TapDelayLimits{Max: 3 * time.Second, MaxTaps: 3}}
	d, err := NewDispatcher(cfg, mix, &fakePanel{}, testLogger(), WithCommands(&fakeCommands{}))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	// Two taps 500 ms apart, each released 100 ms after the press: the
	// tempo is measured between the presses, not the releases.
	base := time.Now().Add(-time.Second)
	for _, offset := range []time.Duration{0, 500 * time.Millisecond} {
		d.Handle(context.Background(), at(base, 1, offset))
		d.Handle(context.Background(), at(base, 0, offset+100*time.Millisecond))
	}
	if len(mix.taps) != 2 || mix.taps[1].interval != 500*time.Millisecond {
		t.Fatalf("taps = %+v, want an interval of 500ms", mix.taps)
	}
}

func TestCloseCancelsPendingLongPress(t *testing.T) {
	mix := &fakeMixer{caps: mixer.Capabilities{MuteChannel: true, MuteGroup: true}}
	d, err := NewDispatcher(longPressConfig(config.LongPress{Action: config.ActionMuteGroup, Target: 1}), mix, &fakePanel{}, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	d.Handle(context.Background(), at(time.Now(), 1, 0))
	d.Close()
	time.Sleep(2 * testHold)
	if got := d.testMutes(mix); len(got) != 0 {
		t.Fatalf("mutes = %+v, want no long press after Close", got)
	}
}
