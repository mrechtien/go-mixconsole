// Package nmcli connects to Wi-Fi networks with the NetworkManager command
// line client, as available on Raspberry Pi OS.
package nmcli

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"

	"github.com/mrechtien/mixgo/internal/network"
)

// connectWaitSeconds is how long nmcli waits for the connection to activate.
const connectWaitSeconds = "30"

// Runner executes a command and returns its combined output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Client implements network.Connector with nmcli.
type Client struct {
	sudo bool
	run  Runner
	log  *slog.Logger
}

var _ network.Connector = (*Client)(nil)

// New creates an nmcli client. With sudo, nmcli is run through "sudo -n",
// which fails instead of prompting when no password-less sudo is set up.
func New(sudo bool, log *slog.Logger) *Client {
	return newWithRunner(sudo, execRunner, log)
}

func newWithRunner(sudo bool, run Runner, log *slog.Logger) *Client {
	if log == nil {
		log = slog.Default()
	}
	return &Client{sudo: sudo, run: run, log: log.With("component", "network/nmcli")}
}

// Connect activates the Wi-Fi network unless it is already the active one.
// "nmcli device wifi connect" reuses a saved connection for the SSID or
// creates one.
func (c *Client) Connect(ctx context.Context, wifi network.Wifi) error {
	active, err := c.activeSSID(ctx, wifi.Interface)
	if err != nil {
		c.log.Debug("could not read active wifi", "error", err)
	} else if active == wifi.SSID {
		c.log.Debug("wifi already active", "ssid", wifi.SSID)
		return nil
	}

	args := []string{"--wait", connectWaitSeconds, "device", "wifi", "connect", wifi.SSID}
	if wifi.Password != "" {
		args = append(args, "password", wifi.Password)
	}
	if wifi.Interface != "" {
		args = append(args, "ifname", wifi.Interface)
	}
	if wifi.Hidden {
		args = append(args, "hidden", "yes")
	}
	c.log.Info("connecting to wifi", "ssid", wifi.SSID, "previous", active)
	// The arguments contain the password: never log them.
	if out, err := c.nmcli(ctx, args...); err != nil {
		return fmt.Errorf("connect to wifi %q: %w: %s", wifi.SSID, err, strings.TrimSpace(string(out)))
	}
	c.log.Info("connected to wifi", "ssid", wifi.SSID)
	return nil
}

// activeSSID returns the SSID of the active Wi-Fi connection, or "" when
// none is active. It uses the cached scan results and does not rescan.
func (c *Client) activeSSID(ctx context.Context, iface string) (string, error) {
	args := []string{"-t", "-f", "ACTIVE,SSID", "device", "wifi", "list", "--rescan", "no"}
	if iface != "" {
		args = append(args, "ifname", iface)
	}
	out, err := c.nmcli(ctx, args...)
	if err != nil {
		return "", fmt.Errorf("list wifi networks: %w: %s", err, strings.TrimSpace(string(out)))
	}
	for _, line := range strings.Split(string(out), "\n") {
		if ssid, ok := strings.CutPrefix(line, "yes:"); ok {
			return unescape(ssid), nil
		}
	}
	return "", nil
}

func (c *Client) nmcli(ctx context.Context, args ...string) ([]byte, error) {
	if c.sudo {
		return c.run(ctx, "sudo", append([]string{"-n", "nmcli"}, args...)...)
	}
	return c.run(ctx, "nmcli", args...)
}

// unescape reverts the escaping of ':' and '\' in nmcli terse output.
func unescape(s string) string {
	var b strings.Builder
	escaped := false
	for _, r := range s {
		if r == '\\' && !escaped {
			escaped = true
			continue
		}
		escaped = false
		b.WriteRune(r)
	}
	return b.String()
}

func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// Untranslated output ("yes"/"no") regardless of the system locale.
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd.CombinedOutput()
}
