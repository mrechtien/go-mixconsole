package app

import (
	"errors"
	"testing"
	"time"

	"github.com/mrechtien/mixgo/internal/display"
)

// closingPanel is a recordingPanel that counts Close calls.
type closingPanel struct {
	recordingPanel
	closed int
}

func (p *closingPanel) Close() error {
	p.mu.Lock()
	p.closed++
	p.mu.Unlock()
	return nil
}

func (p *closingPanel) closes() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// togglesOf returns how often pin changed its state.
func (p *recordingPanel) togglesOf(pin uint8) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n, last, seen := 0, false, false
	for _, c := range p.changes {
		if c.pin != pin {
			continue
		}
		if seen && c.on != last {
			n++
		}
		last, seen = c.on, true
	}
	return n
}

func TestStatusLoadingBlinksSelectedLED(t *testing.T) {
	panel := &closingPanel{}
	s := newStatusDisplay(panel, nil, testLogger())
	led := uint8(26)

	s.Loading(&led)
	time.Sleep(loadingPhase*2 + loadingPhase/2) // on, off, on
	s.Off()

	if n := panel.togglesOf(led); n < 2 || n > 4 {
		t.Errorf("LED toggled %d times in 2.5 phases, want a moderate blink", n)
	}
	if panel.anyOn() {
		t.Error("LED must be off after Off")
	}
	if panel.closes() != 1 {
		t.Errorf("closes = %d, want 1", panel.closes())
	}
	s.Off() // idempotent
	if panel.closes() != 1 {
		t.Errorf("closes = %d after second Off, want 1", panel.closes())
	}
}

func TestStatusLoadingWithoutLED(t *testing.T) {
	panel := &closingPanel{}
	s := newStatusDisplay(panel, nil, testLogger())
	s.Loading(nil)
	s.Off()
	if len(panel.changes) != 0 {
		t.Fatalf("changes = %v, want none", panel.changes)
	}
}

func TestStatusFailedBlinksAllLEDsFast(t *testing.T) {
	opened := &closingPanel{}
	opens := 0
	s := newStatusDisplay(nil, func() (display.Panel, error) {
		opens++
		return opened, nil
	}, testLogger())
	led := uint8(26)

	// Loading opens the panel, Off (profile ready) closes it, and a later
	// failure opens it again.
	s.Loading(&led)
	s.Off()
	opened.mu.Lock()
	opened.changes, opened.state = nil, nil
	opened.mu.Unlock()
	s.Failed([]uint8{13, 26, 2})
	time.Sleep(failedPhase*4 + failedPhase/2)
	s.Off()

	if opens != 2 {
		t.Fatalf("opens = %d, want 2", opens)
	}
	for _, pin := range []uint8{2, 13, 26} {
		if n := opened.togglesOf(pin); n < 4 {
			t.Errorf("LED %d toggled %d times in 4.5 fast phases, want >= 4", pin, n)
		}
	}
	// Synchronous: all LEDs are switched together, in the same order.
	opened.mu.Lock()
	for i := 0; i+2 < len(opened.changes); i += 3 {
		group := opened.changes[i : i+3]
		if group[0].on != group[1].on || group[1].on != group[2].on {
			t.Fatalf("LEDs out of step: %v", group)
		}
	}
	opened.mu.Unlock()
	if opened.anyOn() {
		t.Error("LEDs must be off after Off")
	}
}

func TestStatusOpenFailure(t *testing.T) {
	s := newStatusDisplay(nil, func() (display.Panel, error) {
		return nil, errors.New("gpio not available")
	}, testLogger())
	s.Failed([]uint8{26}) // logs, does not panic
	s.Off()
}

func TestKnownLEDs(t *testing.T) {
	a, b, c := uint8(26), uint8(13), uint8(26)
	got := knownLEDs([]*uint8{&a, nil}, []*uint8{&b, &c})
	if len(got) != 2 || got[0] != 13 || got[1] != 26 {
		t.Fatalf("knownLEDs = %v, want [13 26]", got)
	}
}
