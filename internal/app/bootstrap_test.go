package app

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrechtien/mixgo/internal/config"
	"github.com/mrechtien/mixgo/internal/input"
)

type fakeSource struct {
	run func(ctx context.Context, emit func(input.Event)) error
}

func (f *fakeSource) Run(ctx context.Context, emit func(input.Event)) error {
	return f.run(ctx, emit)
}
func (f *fakeSource) Close() error { return nil }

// ledChange is one recorded Panel.Set call.
type ledChange struct {
	pin uint8
	on  bool
}

// recordingPanel records LED changes; it is safe for concurrent use.
type recordingPanel struct {
	mu      sync.Mutex
	changes []ledChange
	state   map[uint8]bool
}

func (p *recordingPanel) Set(pin uint8, on bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == nil {
		p.state = map[uint8]bool{}
	}
	p.state[pin] = on
	p.changes = append(p.changes, ledChange{pin, on})
	return nil
}
func (p *recordingPanel) Pulse(uint8, time.Duration) error { return nil }
func (p *recordingPanel) Close() error                     { return nil }

func (p *recordingPanel) on(pin uint8) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state[pin]
}

// switchedOn counts how often pin was switched on.
func (p *recordingPanel) switchedOn(pin uint8) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, c := range p.changes {
		if c.pin == pin && c.on {
			n++
		}
	}
	return n
}

func (p *recordingPanel) anyOn() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, on := range p.state {
		if on {
			return true
		}
	}
	return false
}

const (
	ledA, ledB         = uint8(26), uint8(22)
	controlA, controlB = uint8(17), uint8(27)
)

func testBootstrap(timeout time.Duration, def string) config.Bootstrap {
	a, b := ledA, ledB
	return config.Bootstrap{
		Input:   config.Input{Type: "gpio", Channel: 0},
		Display: config.Display{Type: "gpio"},
		Timeout: config.Duration(timeout),
		Default: def,
		Profiles: []config.Profile{
			{Control: controlA, OnValue: 1, LED: &a, Config: "a.yml"},
			{Control: controlB, OnValue: 1, LED: &b, Config: "b.yml"},
		},
	}
}

func testSelector(boot config.Bootstrap, src input.Source, panel *recordingPanel) *profileSelector {
	s := newProfileSelector(boot, src, panel, testLogger())
	s.releaseTimeout = time.Second
	return s
}

// configOf returns the configuration path of a selection.
func configOf(sel selection, err error) (string, error) { return sel.config, err }

// onlyOn reports whether exactly the given LED is on.
func (p *recordingPanel) onlyOn(pin uint8) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for led, on := range p.state {
		if on != (led == pin) {
			return false
		}
	}
	return p.state[pin]
}

func press(control, value uint8) input.Event {
	return input.Event{Key: input.Key{Control: control}, Value: value, At: time.Now()}
}

func TestSelectProfileShowsProfilesAndConfirmsSelection(t *testing.T) {
	panel := &recordingPanel{}
	src := &fakeSource{run: func(ctx context.Context, emit func(input.Event)) error {
		// All profile LEDs are lit while waiting. (No t.Fatal here: this
		// runs on the selector's input goroutine.)
		deadline := time.Now().Add(2 * time.Second)
		for !panel.on(ledA) || !panel.on(ledB) {
			if time.Now().After(deadline) {
				return errors.New("profile LEDs were not switched on")
			}
			time.Sleep(time.Millisecond)
		}
		emit(press(99, 1))       // unknown control
		emit(press(controlA, 0)) // release, not a selection
		emit(press(controlB, 1))
		emit(press(controlB, 0))
		<-ctx.Done()
		return nil
	}}

	got, err := configOf(testSelector(testBootstrap(time.Second, "a.yml"), src, panel).Run(context.Background()))
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got != "b.yml" {
		t.Fatalf("config = %q, want b.yml", got)
	}
	// LED A: on while waiting, then off. LED B (selected) stays on for the
	// loading state shown by the caller.
	if n := panel.switchedOn(ledA); n != 1 {
		t.Errorf("LED A switched on %d times, want 1", n)
	}
	if !panel.onlyOn(ledB) {
		t.Errorf("LEDs = %v, want only the selected LED B on", panel.state)
	}
}

func TestSelectProfileWaitsForRelease(t *testing.T) {
	panel := &recordingPanel{}
	var released time.Time
	var mu sync.Mutex
	src := &fakeSource{run: func(ctx context.Context, emit func(input.Event)) error {
		emit(press(controlA, 1))
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		released = time.Now()
		mu.Unlock()
		emit(press(controlA, 0))
		<-ctx.Done()
		return nil
	}}

	s := testSelector(testBootstrap(time.Second, ""), src, panel)
	got, err := configOf(s.Run(context.Background()))
	if err != nil || got != "a.yml" {
		t.Fatalf("Run() = %q, %v; want a.yml", got, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if released.IsZero() || time.Now().Before(released) {
		t.Fatal("Run returned before the selection control was released")
	}
}

func TestSelectProfileReleaseTimeout(t *testing.T) {
	src := &fakeSource{run: func(ctx context.Context, emit func(input.Event)) error {
		emit(press(controlA, 1)) // held down
		<-ctx.Done()
		return nil
	}}
	s := testSelector(testBootstrap(time.Second, ""), src, &recordingPanel{})
	s.releaseTimeout = 20 * time.Millisecond

	start := time.Now()
	got, err := configOf(s.Run(context.Background()))
	if err != nil || got != "a.yml" {
		t.Fatalf("Run() = %q, %v; want a.yml", got, err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Run took %s, want release timeout", elapsed)
	}
}

func TestSelectProfileDefaultOnTimeout(t *testing.T) {
	panel := &recordingPanel{}
	src := &fakeSource{run: func(ctx context.Context, _ func(input.Event)) error {
		<-ctx.Done()
		return nil
	}}

	got, err := configOf(testSelector(testBootstrap(10*time.Millisecond, "b.yml"), src, panel).Run(context.Background()))
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got != "b.yml" {
		t.Fatalf("config = %q, want default b.yml", got)
	}
	// The default is profile B, so its LED stays on for the loading state.
	if !panel.onlyOn(ledB) {
		t.Errorf("LEDs = %v, want only LED B on", panel.state)
	}
}

func TestSelectProfileDefaultOutsideProfiles(t *testing.T) {
	panel := &recordingPanel{}
	src := &fakeSource{run: func(ctx context.Context, _ func(input.Event)) error {
		<-ctx.Done()
		return nil
	}}
	got, err := configOf(testSelector(testBootstrap(10*time.Millisecond, "other.yml"), src, panel).Run(context.Background()))
	if err != nil || got != "other.yml" {
		t.Fatalf("Run() = %q, %v; want other.yml", got, err)
	}
	if n := panel.switchedOn(ledA) + panel.switchedOn(ledB); n != 2 {
		t.Errorf("LEDs switched on %d times, want only while waiting", n)
	}
}

func TestSelectProfileTimeoutWithoutDefault(t *testing.T) {
	panel := &recordingPanel{}
	src := &fakeSource{run: func(ctx context.Context, _ func(input.Event)) error {
		<-ctx.Done()
		return nil
	}}

	_, err := testSelector(testBootstrap(10*time.Millisecond, ""), src, panel).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no profile selected") {
		t.Fatalf("error = %v, want no profile selected", err)
	}
	if panel.anyOn() {
		t.Error("LEDs must be switched off on error")
	}
}

func TestSelectProfileSourceEndsEarly(t *testing.T) {
	// A source that stops without error leaves the timeout as the only way
	// to select a profile.
	src := &fakeSource{run: func(context.Context, func(input.Event)) error { return nil }}
	got, err := configOf(testSelector(testBootstrap(10*time.Millisecond, "a.yml"), src, &recordingPanel{}).Run(context.Background()))
	if err != nil || got != "a.yml" {
		t.Fatalf("Run() = %q, %v; want default a.yml", got, err)
	}
}

func TestSelectProfileSourceFails(t *testing.T) {
	src := &fakeSource{run: func(context.Context, func(input.Event)) error {
		return errors.New("device unplugged")
	}}
	_, err := testSelector(testBootstrap(time.Second, "a.yml"), src, &recordingPanel{}).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "device unplugged") {
		t.Fatalf("error = %v, want input error", err)
	}
}

func TestSelectProfileParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	src := &fakeSource{run: func(ctx context.Context, _ func(input.Event)) error {
		<-ctx.Done()
		return nil
	}}

	_, err := testSelector(testBootstrap(time.Second, "a.yml"), src, &recordingPanel{}).Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestCheckProfiles(t *testing.T) {
	dir := t.TempDir()
	valid := dir + "/valid.yml"
	writeFile(t, valid, `
input:
  type: gpio
output:
  type: cq
  address: 192.168.1.10:51325
bindings:
  - action: mute_group
    control: 5
    target: 0
    on_value: 1
`)
	broken := dir + "/broken.yml"
	writeFile(t, broken, "input: {type: nope}\n")
	missing := dir + "/missing.yml"

	boot := config.Bootstrap{Profiles: []config.Profile{
		{Control: 1, Config: valid},
		{Control: 2, Config: broken},
		{Control: 3, Config: missing},
	}}

	got, err := checkProfiles(boot, testLogger())
	if err != nil {
		t.Fatalf("checkProfiles() error = %v", err)
	}
	if len(got.Profiles) != 1 || got.Profiles[0].Control != 1 {
		t.Fatalf("profiles = %+v, want only the valid one", got.Profiles)
	}

	boot.Default = broken
	if _, err := checkProfiles(boot, testLogger()); err == nil || !strings.Contains(err.Error(), "default profile") {
		t.Fatalf("error = %v, want broken default", err)
	}

	onlyBroken := config.Bootstrap{Profiles: []config.Profile{{Control: 2, Config: broken}}}
	if _, err := checkProfiles(onlyBroken, testLogger()); err == nil {
		t.Fatal("checkProfiles() without usable profile and default succeeded")
	}
	onlyBroken.Default = valid
	got, err = checkProfiles(onlyBroken, testLogger())
	if err != nil || len(got.Profiles) != 0 {
		t.Fatalf("checkProfiles() = %+v, %v; want default only", got.Profiles, err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
