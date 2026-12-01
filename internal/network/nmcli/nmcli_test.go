package nmcli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mrechtien/mixgo/internal/network"
)

// fakeRunner answers "device wifi list" with list and records all calls.
type fakeRunner struct {
	list       string
	listErr    error
	connectErr error
	calls      [][]string
}

func (f *fakeRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := append([]string{name}, args...)
	f.calls = append(f.calls, call)
	joined := strings.Join(call, " ")
	switch {
	case strings.Contains(joined, "wifi list"):
		return []byte(f.list), f.listErr
	case strings.Contains(joined, "wifi connect"):
		if f.connectErr != nil {
			return []byte("Error: No network with SSID 'DOTQ' found."), f.connectErr
		}
		return []byte("Device 'wlan0' successfully activated."), nil
	}
	return nil, errors.New("unexpected command")
}

func TestConnectSkipsActiveNetwork(t *testing.T) {
	runner := &fakeRunner{list: "no:Home\nyes:DOTQ\nno:Other\n"}
	c := newWithRunner(false, runner.run, nil)

	if err := c.Connect(context.Background(), network.Wifi{SSID: "DOTQ", Password: "secret123"}); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls = %v, want only the list command", runner.calls)
	}
	want := "nmcli -t -f ACTIVE,SSID device wifi list --rescan no"
	if got := strings.Join(runner.calls[0], " "); got != want {
		t.Fatalf("command = %q, want %q", got, want)
	}
}

func TestConnect(t *testing.T) {
	runner := &fakeRunner{list: "yes:Home\nno:DOTQ\n"}
	c := newWithRunner(true, runner.run, nil)

	wifi := network.Wifi{SSID: "DOTQ", Password: "it's: secret", Hidden: true, Interface: "wlan0"}
	if err := c.Connect(context.Background(), wifi); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("calls = %v, want list and connect", runner.calls)
	}
	// Arguments are passed as they are (no shell), through sudo -n.
	want := []string{"sudo", "-n", "nmcli", "--wait", "30", "device", "wifi", "connect", "DOTQ",
		"password", "it's: secret", "ifname", "wlan0", "hidden", "yes"}
	if got := runner.calls[1]; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("command = %q, want %q", got, want)
	}
	if got := strings.Join(runner.calls[0], " "); !strings.HasSuffix(got, "ifname wlan0") {
		t.Fatalf("list command = %q, want ifname", got)
	}
}

func TestConnectOpenNetworkAndListFailure(t *testing.T) {
	runner := &fakeRunner{listErr: errors.New("exit status 8")}
	c := newWithRunner(false, runner.run, nil)

	if err := c.Connect(context.Background(), network.Wifi{SSID: "Stage"}); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	got := strings.Join(runner.calls[len(runner.calls)-1], " ")
	if got != "nmcli --wait 30 device wifi connect Stage" {
		t.Fatalf("command = %q", got)
	}
}

func TestConnectError(t *testing.T) {
	runner := &fakeRunner{connectErr: errors.New("exit status 10")}
	c := newWithRunner(false, runner.run, nil)

	err := c.Connect(context.Background(), network.Wifi{SSID: "DOTQ", Password: "secret123"})
	if err == nil || !strings.Contains(err.Error(), "No network with SSID") {
		t.Fatalf("error = %v, want nmcli output", err)
	}
	if strings.Contains(err.Error(), "secret123") {
		t.Fatal("error must not contain the password")
	}
}

func TestUnescape(t *testing.T) {
	tests := map[string]string{
		`Plain`:        "Plain",
		`Band\: Stage`: "Band: Stage",
		`back\\slash`:  `back\slash`,
	}
	for in, want := range tests {
		if got := unescape(in); got != want {
			t.Errorf("unescape(%q) = %q, want %q", in, got, want)
		}
	}
}
