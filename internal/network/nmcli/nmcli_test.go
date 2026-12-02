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
	list      string
	listErr   error
	upErr     error
	addErr    error
	deleteErr error
	calls     [][]string
}

func (f *fakeRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := append([]string{name}, args...)
	f.calls = append(f.calls, call)
	joined := strings.Join(call, " ")
	switch {
	case strings.Contains(joined, "wifi list"):
		return []byte(f.list), f.listErr
	case strings.Contains(joined, "connection delete"):
		if f.deleteErr != nil {
			return []byte("Error: unknown connection 'mixgo-DOTQ'."), f.deleteErr
		}
		return []byte("Connection 'mixgo-DOTQ' successfully deleted."), nil
	case strings.Contains(joined, "connection add"):
		if f.addErr != nil {
			return []byte("Error: invalid property"), f.addErr
		}
		return []byte("Connection 'mixgo-DOTQ' successfully added."), nil
	case strings.Contains(joined, "connection up"):
		if f.upErr != nil {
			return []byte("Error: Connection activation failed: The Wi-Fi network could not be found."), f.upErr
		}
		return []byte("Connection successfully activated."), nil
	}
	return nil, errors.New("unexpected command")
}

// commands returns the recorded calls joined by "|" per argument.
func (f *fakeRunner) commands() []string {
	out := make([]string, len(f.calls))
	for i, call := range f.calls {
		out[i] = strings.Join(call, "|")
	}
	return out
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

func TestConnectCreatesExplicitProfile(t *testing.T) {
	runner := &fakeRunner{list: "yes:Home\nno:DOTQ\n", deleteErr: errors.New("exit status 10")}
	c := newWithRunner(true, runner.run, nil)

	wifi := network.Wifi{SSID: "DOTQ", Password: "it's: secret", Hidden: true, Interface: "wlan0"}
	if err := c.Connect(context.Background(), wifi); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	// Arguments are passed as they are (no shell), through sudo -n; the
	// security settings are explicit, nothing is derived from scans.
	want := []string{
		"sudo|-n|nmcli|-t|-f|ACTIVE,SSID|device|wifi|list|--rescan|no|ifname|wlan0",
		"sudo|-n|nmcli|connection|delete|id|mixgo-DOTQ",
		"sudo|-n|nmcli|connection|add|type|wifi|con-name|mixgo-DOTQ|ifname|wlan0|ssid|DOTQ|connection.autoconnect|yes|" +
			"802-11-wireless.hidden|yes|wifi-sec.key-mgmt|wpa-psk|wifi-sec.psk|it's: secret",
		"sudo|-n|nmcli|--wait|30|connection|up|id|mixgo-DOTQ|ifname|wlan0",
	}
	if got := runner.commands(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commands =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestConnectOpenNetwork(t *testing.T) {
	runner := &fakeRunner{listErr: errors.New("exit status 8")}
	c := newWithRunner(false, runner.run, nil)

	if err := c.Connect(context.Background(), network.Wifi{SSID: "Stage"}); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	add := runner.commands()[2]
	if add != "nmcli|connection|add|type|wifi|con-name|mixgo-Stage|ifname|*|ssid|Stage|connection.autoconnect|yes" {
		t.Fatalf("add command = %q, want open network without security settings", add)
	}
}

func TestConnectRetryOnlyActivates(t *testing.T) {
	runner := &fakeRunner{upErr: errors.New("exit status 4")}
	c := newWithRunner(false, runner.run, nil)
	wifi := network.Wifi{SSID: "DOTQ", Password: "secret123"}

	err := c.Connect(context.Background(), wifi)
	if err == nil || !strings.Contains(err.Error(), "could not be found") {
		t.Fatalf("error = %v, want nmcli output", err)
	}
	if strings.Contains(err.Error(), "secret123") {
		t.Fatal("error must not contain the password")
	}

	runner.calls = nil
	runner.upErr = nil
	if err := c.Connect(context.Background(), wifi); err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	for _, cmd := range runner.commands() {
		if strings.Contains(cmd, "connection|add") || strings.Contains(cmd, "connection|delete") {
			t.Fatalf("retry recreated the profile: %v", runner.commands())
		}
	}
}

func TestConnectProfileError(t *testing.T) {
	runner := &fakeRunner{addErr: errors.New("exit status 2")}
	c := newWithRunner(false, runner.run, nil)
	wifi := network.Wifi{SSID: "DOTQ", Password: "secret123"}

	err := c.Connect(context.Background(), wifi)
	if err == nil || !strings.Contains(err.Error(), "create wifi connection") || strings.Contains(err.Error(), "secret123") {
		t.Fatalf("error = %v, want create error without password", err)
	}
	// Not marked as configured: the next attempt tries again.
	runner.addErr = nil
	if err := c.Connect(context.Background(), wifi); err != nil {
		t.Fatalf("Connect() error = %v", err)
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
