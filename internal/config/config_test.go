package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeAction(t *testing.T) {
	tests := map[string]Action{
		"mute_group":   ActionMuteGroup,
		"MuteGroup":    ActionMuteGroup,
		"mute-channel": ActionMuteChannel,
		"MUTE_CHANNEL": ActionMuteChannel,
		"TapDelay":     ActionTapDelay,
		"tap_delay":    ActionTapDelay,
	}
	for input, want := range tests {
		if got := NormalizeAction(input); got != want {
			t.Errorf("NormalizeAction(%q) = %q, want %q", input, got, want)
		}
	}
	if NormalizeAction("nope").Valid() {
		t.Error("unknown action must not be valid")
	}
}

func TestLoadValidConfig(t *testing.T) {
	path := writeConfig(t, `
input:
  type: gpio
  channel: 0
display:
  type: gpio
output:
  type: cq
  address: 192.168.1.10:51325
bindings:
  - action: mute_group
    control: 5
    target: 0
    on_value: 1
    mode: toggle
    led: 26
  - action: tap_delay
    control: 17
    target: 2
    on_value: 1
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.Bindings) != 2 {
		t.Fatalf("bindings = %d, want 2", len(cfg.Bindings))
	}
	if cfg.Bindings[0].Mode != ModeToggle {
		t.Fatalf("mode = %q, want toggle", cfg.Bindings[0].Mode)
	}
	if cfg.Bindings[0].LED == nil || *cfg.Bindings[0].LED != 26 {
		t.Fatalf("led = %v, want 26", cfg.Bindings[0].LED)
	}
}

func TestLoadDefaultsModeToAbsolute(t *testing.T) {
	path := writeConfig(t, `
input: {type: gpio}
output: {type: cq, address: 127.0.0.1:51325}
bindings:
  - {action: mute_group, control: 1, target: 1, on_value: 1}
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Bindings[0].Mode != ModeAbsolute {
		t.Fatalf("mode = %q, want absolute", cfg.Bindings[0].Mode)
	}
}

func TestLoadValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name: "duplicate control",
			yaml: `
input: {type: gpio}
output: {type: cq, address: 127.0.0.1:51325}
bindings:
  - {action: mute_group, control: 1, target: 1, on_value: 1}
  - {action: mute_channel, control: 1, target: 2, on_value: 1}
`,
			wantErr: "already used",
		},
		{
			name: "invalid address",
			yaml: `
input: {type: gpio}
output: {type: cq, address: 127.0.0.1}
bindings:
  - {action: mute_group, control: 1, target: 1, on_value: 1}
`,
			wantErr: "output.address",
		},
		{
			name: "tap delay without on value",
			yaml: `
input: {type: gpio}
output: {type: cq, address: 127.0.0.1:51325}
bindings:
  - {action: tap_delay, control: 1, target: 1}
`,
			wantErr: "tap_delay",
		},
		{
			name: "led without display",
			yaml: `
input: {type: gpio}
output: {type: cq, address: 127.0.0.1:51325}
bindings:
  - {action: mute_group, control: 1, target: 1, on_value: 1, led: 26}
`,
			wantErr: "display.type",
		},
		{
			name: "portmidi without device",
			yaml: `
input: {type: portmidi}
output: {type: cq, address: 127.0.0.1:51325}
bindings:
  - {action: mute_group, control: 1, target: 1, on_value: 1}
`,
			wantErr: "input.device",
		},
		{
			name: "invalid action",
			yaml: `
input: {type: gpio}
output: {type: cq, address: 127.0.0.1:51325}
bindings:
  - {action: nope, control: 1, target: 1, on_value: 1}
`,
			wantErr: "unknown action",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tt.yaml))
			if err == nil {
				t.Fatal("Load() succeeded, want error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	path := writeConfig(t, `
Input:
  Type: gpio
Output:
  Name: cq
  Ip: 127.0.0.1
  Port: 51325
Mappings: []
`)
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "field Input not found") {
		t.Fatalf("error = %v, want unknown field error for legacy schema", err)
	}
}

func TestLoadBootstrapResolvesRelativePaths(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bootstrap.yml")
	data := `
input: {type: gpio}
display: {type: gpio}
timeout: 5s
default: runtime.yml
profiles:
  - control: 17
    led: 26
    config: runtime.yml
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	boot, err := LoadBootstrap(path)
	if err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}
	want := filepath.Join(dir, "runtime.yml")
	if boot.Default != want {
		t.Errorf("default = %q, want %q", boot.Default, want)
	}
	if boot.Profiles[0].Config != want {
		t.Errorf("profile config = %q, want %q", boot.Profiles[0].Config, want)
	}
	if boot.Profiles[0].OnValue != 1 {
		t.Errorf("profile on_value = %d, want 1", boot.Profiles[0].OnValue)
	}
	if got := boot.Timeout.Or(time.Second); got != 5*time.Second {
		t.Errorf("timeout = %s, want 5s", got)
	}
}

func TestRepositoryConfigsLoad(t *testing.T) {
	dir := filepath.Join("..", "..", "config")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".yml" || entry.Name() == "bootstrap.yml" {
			continue
		}
		t.Run(entry.Name(), func(t *testing.T) {
			if _, err := Load(filepath.Join(dir, entry.Name())); err != nil {
				t.Fatalf("Load() error = %v", err)
			}
		})
	}
	if _, err := LoadBootstrap(filepath.Join(dir, "bootstrap.yml")); err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadPollInterval(t *testing.T) {
	base := `
input:
  type: gpio
output:
  type: cq
  address: 192.168.1.10:51325
%s
bindings:
  - action: mute_group
    control: 5
    target: 0
    on_value: 1
`
	tests := []struct {
		line    string
		want    time.Duration
		wantErr string
	}{
		{"", DefaultPollInterval, ""},
		{"  poll_interval: 2s", 2 * time.Second, ""},
		{"  poll_interval: off", 0, ""},
		{"  poll_interval: false", 0, ""},
		{"  poll_interval: 0s", 0, ""},
		{"  poll_interval: 10ms", 0, "poll_interval"},
		{"  poll_interval: -1s", 0, "poll_interval"},
		{"  poll_interval: soon", 0, "invalid duration"},
	}
	for _, tt := range tests {
		cfg, err := Load(writeConfig(t, strings.Replace(base, "%s", tt.line, 1)))
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%q: error = %v, want %q", tt.line, err, tt.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: Load() error = %v", tt.line, err)
			continue
		}
		if got := cfg.Output.StatePollInterval(); got != tt.want {
			t.Errorf("%q: poll interval = %s, want %s", tt.line, got, tt.want)
		}
	}
}

func TestLoadNetwork(t *testing.T) {
	base := `
input:
  type: gpio
output:
  type: cq
  address: 192.168.1.10:51325
network:
%s
bindings:
  - action: mute_group
    control: 5
    target: 0
    on_value: 1
`
	cfg, err := Load(writeConfig(t, strings.Replace(base, "%s", `  ssid: "Band: Stage"
  password: secret123
  hidden: true
  interface: wlan0
  sudo: true
  timeout: 2m`, 1)))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	want := Network{SSID: "Band: Stage", Password: "secret123", Hidden: true, Interface: "wlan0", Sudo: true, Timeout: Duration(2 * time.Minute)}
	if cfg.Network == nil || *cfg.Network != want {
		t.Fatalf("network = %+v, want %+v", cfg.Network, want)
	}

	for line, wantErr := range map[string]string{
		"  password: secret123":              "network.ssid",
		"  ssid: home\n  password: short":    "network.password",
		"  ssid: home\n  timeout: -1s":       "network.timeout",
		"  ssid: home\n  pasword: typo1234":  "pasword",
		"  ssid: " + strings.Repeat("x", 33): "network.ssid",
	} {
		_, err := Load(writeConfig(t, strings.Replace(base, "%s", line, 1)))
		if err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("%q: error = %v, want %q", line, err, wantErr)
		}
	}
}

func TestIsBootstrap(t *testing.T) {
	boot := writeConfig(t, "input:\n  type: gpio\nprofiles:\n  - control: 17\n    config: a.yml\n")
	runtime := writeConfig(t, "input:\n  type: gpio\nbindings: []\n")
	if ok, err := IsBootstrap(boot); err != nil || !ok {
		t.Fatalf("IsBootstrap(bootstrap) = %v, %v; want true", ok, err)
	}
	if ok, err := IsBootstrap(runtime); err != nil || ok {
		t.Fatalf("IsBootstrap(runtime) = %v, %v; want false", ok, err)
	}
	if _, err := IsBootstrap(filepath.Join(t.TempDir(), "missing.yml")); err == nil {
		t.Fatal("IsBootstrap(missing) succeeded")
	}
	if ok, err := IsBootstrap(filepath.Join("..", "..", "config", "bootstrap.yml")); err != nil || !ok {
		t.Fatalf("IsBootstrap(config/bootstrap.yml) = %v, %v; want true", ok, err)
	}
}

func TestLoadLongPressAndCommand(t *testing.T) {
	base := `
input:
  type: gpio
display:
  type: gpio
output:
  type: cq
  address: 192.168.1.10:51325
bindings:
%s
`
	cfg, err := Load(writeConfig(t, strings.Replace(base, "%s", `  - action: mute_channel
    control: 17
    target: 82
    on_value: 1
    mode: toggle
    led: 26
    long_press:
      action: command
      command: shutdown
  - action: tap_delay
    control: 27
    target: 2
    on_value: 1
    long_press:
      action: mute_group
      target: 1
      led: 19
      time: 1s
  - action: Command
    command: shutdown
    control: 5
    on_value: 1`, 1)))
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	lp := cfg.Bindings[0].LongPress
	if lp == nil || lp.Action != ActionCommand || lp.Command != CommandShutdown || lp.HoldTime() != DefaultLongPressTime {
		t.Fatalf("long_press = %+v, want shutdown with the default hold time", lp)
	}
	if got := cfg.Bindings[1].LongPress.HoldTime(); got != time.Second {
		t.Fatalf("hold time = %s, want 1s", got)
	}
	if cfg.Bindings[2].Action != ActionCommand {
		t.Fatalf("action = %q, want command", cfg.Bindings[2].Action)
	}

	for bindings, wantErr := range map[string]string{
		"  - action: command\n    control: 5\n    on_value: 1":                                                                                    "command must be \"shutdown\"",
		"  - action: command\n    command: reboot\n    control: 5\n    on_value: 1":                                                               "command must be \"shutdown\"",
		"  - action: mute_group\n    command: shutdown\n    control: 5\n    on_value: 1":                                                          "only allowed for action command",
		"  - action: command\n    command: shutdown\n    control: 5\n    on_value: 1\n    mode: toggle":                                           "mode is not applicable to command",
		"  - action: mute_group\n    control: 5\n    on_value: 1\n    long_press:\n      action: mute_group\n      target: 1":                     "needs mode toggle",
		"  - action: mute_group\n    control: 5\n    on_value: 1\n    mode: toggle\n    long_press:\n      action: tap_delay":                     "long_press.action must be",
		"  - action: mute_group\n    control: 5\n    on_value: 1\n    mode: toggle\n    long_press:\n      action: mute_group\n      time: 100ms": "time must be at least",
	} {
		_, err := Load(writeConfig(t, strings.Replace(base, "%s", bindings, 1)))
		if err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Errorf("%q: error = %v, want %q", bindings, err, wantErr)
		}
	}
}
