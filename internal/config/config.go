// Package config loads and validates MixGo configuration files.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Action describes the mixer feature a binding controls.
type Action string

const (
	ActionMuteGroup   Action = "mute_group"
	ActionMuteChannel Action = "mute_channel"
	ActionTapDelay    Action = "tap_delay"
	// ActionCommand runs a host command (see Command) on press.
	ActionCommand Action = "command"
)

// Command is a host command a binding can run.
type Command string

const (
	// CommandShutdown shuts the host (Raspberry Pi) down cleanly and powers
	// it off.
	CommandShutdown Command = "shutdown"
)

// Valid reports whether c is a known command.
func (c Command) Valid() bool {
	return c == CommandShutdown
}

// DefaultLongPressTime is the hold time of a long press when
// long_press.time is not set.
const DefaultLongPressTime = 800 * time.Millisecond

// minLongPressTime keeps long presses distinguishable from normal presses.
const minLongPressTime = 300 * time.Millisecond

// NormalizeAction converts both the current snake_case names and the legacy
// CamelCase names to an Action.
func NormalizeAction(s string) Action {
	normalized := strings.ToLower(strings.TrimSpace(s))
	normalized = strings.NewReplacer("_", "", "-", "", " ", "").Replace(normalized)
	switch normalized {
	case "mutegroup":
		return ActionMuteGroup
	case "mutechannel":
		return ActionMuteChannel
	case "tapdelay":
		return ActionTapDelay
	case "command":
		return ActionCommand
	default:
		return Action(strings.TrimSpace(s))
	}
}

// Valid reports whether a is a known action.
func (a Action) Valid() bool {
	switch a {
	case ActionMuteGroup, ActionMuteChannel, ActionTapDelay, ActionCommand:
		return true
	default:
		return false
	}
}

// String implements fmt.Stringer.
func (a Action) String() string { return string(a) }

// UnmarshalYAML accepts "mute_group", "MuteGroup" and similar spellings.
func (a *Action) UnmarshalYAML(node *yaml.Node) error {
	var raw string
	if err := node.Decode(&raw); err != nil {
		return err
	}
	*a = NormalizeAction(raw)
	if !a.Valid() {
		return fmt.Errorf("unknown action %q", raw)
	}
	return nil
}

// Mode describes how a value change is interpreted.
type Mode string

const (
	// ModeAbsolute sets the mixer state from the on_value comparison. This is
	// appropriate for latching controllers.
	ModeAbsolute Mode = "absolute"
	// ModeToggle flips the state on every press. The matching release event is
	// ignored.
	ModeToggle Mode = "toggle"
	// ModeMomentary keeps the state active while the control is pressed.
	ModeMomentary Mode = "momentary"
)

// Valid reports whether m is a known mode.
func (m Mode) Valid() bool {
	switch m {
	case ModeAbsolute, ModeToggle, ModeMomentary:
		return true
	default:
		return false
	}
}

// Input configures the control input source.
type Input struct {
	Type    string `yaml:"type"`    // gpio or portmidi
	Device  string `yaml:"device"`  // MIDI device name (portmidi only)
	Channel uint8  `yaml:"channel"` // zero based MIDI channel, 0-15
}

// DefaultPollInterval is the state polling interval used when
// output.poll_interval is not set.
const DefaultPollInterval = 5 * time.Second

// minPollInterval protects the mixer from being flooded with requests.
const minPollInterval = 100 * time.Millisecond

// Output configures the mixer connection.
type Output struct {
	Type    string `yaml:"type"`    // qu, cq, xr or ui24
	Address string `yaml:"address"` // host:port
	// PollInterval is the interval for re-reading the mixer state of all
	// bound targets, for mixers that support it. nil selects
	// DefaultPollInterval, zero ("off") disables periodic polling; the state
	// is then read once at start-up and updated from changes the mixer sends.
	PollInterval *Duration `yaml:"poll_interval,omitempty"`
}

// StatePollInterval returns the effective polling interval. Zero means that
// periodic polling is disabled.
func (o Output) StatePollInterval() time.Duration {
	if o.PollInterval == nil {
		return DefaultPollInterval
	}
	return time.Duration(*o.PollInterval)
}

// Network configures the Wi-Fi network the mixer is reached through. When
// set, MixGo connects to it (using NetworkManager) and waits until the mixer
// answers before it starts.
type Network struct {
	SSID     string `yaml:"ssid"`
	Password string `yaml:"password,omitempty"` // empty for open networks
	Hidden   bool   `yaml:"hidden,omitempty"`
	// Interface is the Wi-Fi device, e.g. wlan0. Empty lets NetworkManager
	// choose.
	Interface string `yaml:"interface,omitempty"`
	// Sudo runs nmcli through "sudo -n" for users without NetworkManager
	// permissions.
	Sudo bool `yaml:"sudo,omitempty"`
	// Timeout limits the wait for network and mixer; default 60s.
	Timeout Duration `yaml:"timeout,omitempty"`
}

// Display configures the LED display. An empty type disables it.
type Display struct {
	Type string `yaml:"type"` // gpio or empty
}

// Binding maps an input control to a mixer target.
type Binding struct {
	Action  Action  `yaml:"action"`
	Control uint8   `yaml:"control"`
	Target  uint8   `yaml:"target"`
	Command Command `yaml:"command,omitempty"` // for action command
	OnValue uint8   `yaml:"on_value"`
	LED     *uint8  `yaml:"led,omitempty"`
	Mode    Mode    `yaml:"mode,omitempty"`
	// LongPress is a second action, run when the control is held for
	// LongPress.Time. The binding's own action then runs on release.
	LongPress *LongPress `yaml:"long_press,omitempty"`
}

// LongPress is the action of a binding when its control is held.
type LongPress struct {
	Action  Action   `yaml:"action"` // mute_group, mute_channel or command
	Target  uint8    `yaml:"target"`
	Command Command  `yaml:"command,omitempty"`
	LED     *uint8   `yaml:"led,omitempty"`
	Time    Duration `yaml:"time,omitempty"` // default DefaultLongPressTime
}

// HoldTime returns the hold time of the long press.
func (l LongPress) HoldTime() time.Duration { return l.Time.Or(DefaultLongPressTime) }

// Config is a runtime configuration.
type Config struct {
	Input    Input     `yaml:"input"`
	Output   Output    `yaml:"output"`
	Display  Display   `yaml:"display,omitempty"`
	Network  *Network  `yaml:"network,omitempty"`
	Bindings []Binding `yaml:"bindings"`
}

// Bootstrap is the configuration used before the runtime profile is known.
type Bootstrap struct {
	Input    Input     `yaml:"input"`
	Display  Display   `yaml:"display,omitempty"`
	Profiles []Profile `yaml:"profiles"`
	Default  string    `yaml:"default,omitempty"`
	Timeout  Duration  `yaml:"timeout,omitempty"`
}

// Profile selects a runtime configuration when a control is pressed.
type Profile struct {
	Control uint8  `yaml:"control"`
	OnValue uint8  `yaml:"on_value,omitempty"`
	LED     *uint8 `yaml:"led,omitempty"`
	Config  string `yaml:"config"`
}

// Duration is a time.Duration that accepts strings such as "30s" in YAML.
type Duration time.Duration

// UnmarshalYAML implements yaml.Unmarshaler. Besides Go durations it accepts
// "off" (and "false", "disabled") as zero.
func (d *Duration) UnmarshalYAML(node *yaml.Node) error {
	var raw string
	if err := node.Decode(&raw); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "off", "false", "disabled":
		*d = 0
		return nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	*d = Duration(parsed)
	return nil
}

// Or returns the duration, or def when it is not positive.
func (d Duration) Or(def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return time.Duration(d)
}

func decode(data []byte, out any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	return decoder.Decode(out)
}

// IsBootstrap reports whether the file at path is a bootstrap configuration,
// recognised by its "profiles" key.
func IsBootstrap(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read config %s: %w", path, err)
	}
	var keys map[string]any
	if err := yaml.Unmarshal(data, &keys); err != nil {
		return false, fmt.Errorf("parse config %s: %w", path, err)
	}
	_, ok := keys["profiles"]
	return ok, nil
}

// Load reads and validates a runtime configuration.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := decode(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return cfg, nil
}

// LoadBootstrap reads and validates a bootstrap configuration. Profile config
// paths are resolved relative to the bootstrap file.
func LoadBootstrap(path string) (Bootstrap, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Bootstrap{}, fmt.Errorf("read bootstrap config %s: %w", path, err)
	}
	var b Bootstrap
	if err := decode(data, &b); err != nil {
		return Bootstrap{}, fmt.Errorf("parse bootstrap config %s: %w", path, err)
	}
	base := filepath.Dir(path)
	for i := range b.Profiles {
		b.Profiles[i].Config = resolvePath(base, b.Profiles[i].Config)
	}
	if b.Default != "" {
		b.Default = resolvePath(base, b.Default)
	}
	b.normalize()
	if err := b.Validate(); err != nil {
		return Bootstrap{}, fmt.Errorf("invalid bootstrap config %s: %w", path, err)
	}
	return b, nil
}

func resolvePath(base, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}

func (c *Config) normalize() {
	c.Input.Type = normalizeName(c.Input.Type)
	c.Output.Type = normalizeName(c.Output.Type)
	c.Display.Type = normalizeName(c.Display.Type)
	for i := range c.Bindings {
		b := &c.Bindings[i]
		b.Action = NormalizeAction(string(b.Action))
		if b.Mode == "" {
			b.Mode = ModeAbsolute
		}
		b.Mode = Mode(normalizeName(string(b.Mode)))
	}
}

func (b *Bootstrap) normalize() {
	b.Input.Type = normalizeName(b.Input.Type)
	b.Display.Type = normalizeName(b.Display.Type)
	for i := range b.Profiles {
		if b.Profiles[i].OnValue == 0 {
			b.Profiles[i].OnValue = 1
		}
	}
}

func normalizeName(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// Validate checks the runtime configuration for consistency.
func (c Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	switch c.Input.Type {
	case "gpio", "portmidi":
	default:
		add("input.type must be \"gpio\" or \"portmidi\", got %q", c.Input.Type)
	}
	if c.Input.Channel > 15 {
		add("input.channel must be between 0 and 15, got %d", c.Input.Channel)
	}
	if c.Input.Type == "portmidi" && c.Input.Device == "" {
		add("input.device is required for portmidi input")
	}

	switch c.Output.Type {
	case "qu", "cq", "xr", "ui24":
	default:
		add("output.type must be \"qu\", \"cq\", \"xr\" or \"ui24\", got %q", c.Output.Type)
	}
	if err := validateAddress(c.Output.Address); err != nil {
		add("output.address: %v", err)
	}
	if poll := c.Output.StatePollInterval(); poll < 0 || (poll > 0 && poll < minPollInterval) {
		add("output.poll_interval must be \"off\" or at least %s, got %s", minPollInterval, poll)
	}

	switch c.Display.Type {
	case "", "gpio":
	default:
		add("display.type must be \"gpio\" or empty, got %q", c.Display.Type)
	}

	if n := c.Network; n != nil {
		if n.SSID == "" || len(n.SSID) > 32 {
			add("network.ssid must be 1 to 32 bytes long")
		}
		if n.Password != "" && (len(n.Password) < 8 || len(n.Password) > 64) {
			add("network.password must be 8 to 64 characters long (or empty for open networks)")
		}
		if n.Timeout < 0 {
			add("network.timeout must not be negative")
		}
	}

	if len(c.Bindings) == 0 {
		add("at least one binding is required")
	}

	seen := map[uint8]int{}
	ledsUsed := false
	for i, b := range c.Bindings {
		prefix := fmt.Sprintf("bindings[%d]", i)
		if !b.Action.Valid() {
			add("%s.action: unknown action %q", prefix, b.Action)
		}
		if b.Control > 127 {
			add("%s.control must be between 0 and 127, got %d", prefix, b.Control)
		}
		if b.Target > 127 {
			add("%s.target must be between 0 and 127, got %d", prefix, b.Target)
		}
		if b.OnValue > 127 {
			add("%s.on_value must be between 0 and 127, got %d", prefix, b.OnValue)
		}
		if !b.Mode.Valid() {
			add("%s.mode must be \"absolute\", \"toggle\" or \"momentary\", got %q", prefix, b.Mode)
		}
		if b.Mode == ModeToggle && b.Action == ActionTapDelay {
			add("%s.mode: toggle mode is not applicable to tap_delay", prefix)
		}
		if b.Mode == ModeToggle && b.OnValue == 0 {
			add("%s.on_value must be greater than zero in toggle mode", prefix)
		}
		if b.Mode == ModeMomentary && b.OnValue == 0 {
			add("%s.on_value must be greater than zero in momentary mode", prefix)
		}
		if b.Action == ActionTapDelay && b.OnValue == 0 {
			add("%s.on_value must be greater than zero for tap_delay", prefix)
		}
		validateCommand(add, prefix, b.Action, b.Command)
		if b.Action == ActionCommand {
			if b.Mode != ModeAbsolute {
				add("%s.mode is not applicable to command", prefix)
			}
			if b.OnValue == 0 {
				add("%s.on_value must be greater than zero for command", prefix)
			}
		}
		if b.LED != nil {
			ledsUsed = true
			if *b.LED > 127 {
				add("%s.led must be between 0 and 127, got %d", prefix, *b.LED)
			}
		}
		if lp := b.LongPress; lp != nil {
			lpPrefix := prefix + ".long_press"
			switch lp.Action {
			case ActionMuteGroup, ActionMuteChannel, ActionCommand:
			default:
				add("%s.action must be \"mute_group\", \"mute_channel\" or \"command\", got %q", lpPrefix, lp.Action)
			}
			if lp.Target > 127 {
				add("%s.target must be between 0 and 127, got %d", lpPrefix, lp.Target)
			}
			validateCommand(add, lpPrefix, lp.Action, lp.Command)
			if lp.Time != 0 && time.Duration(lp.Time) < minLongPressTime {
				add("%s.time must be at least %s, got %s", lpPrefix, minLongPressTime, time.Duration(lp.Time))
			}
			if lp.LED != nil {
				ledsUsed = true
				if *lp.LED > 127 {
					add("%s.led must be between 0 and 127, got %d", lpPrefix, *lp.LED)
				}
			}
			// The short action runs on release, so it must react to the
			// press alone.
			pressOnly := b.Action == ActionTapDelay || b.Action == ActionCommand || b.Mode == ModeToggle
			if !pressOnly {
				add("%s: a binding with long_press needs mode toggle (or action tap_delay/command)", prefix)
			}
			if b.OnValue == 0 {
				add("%s.on_value must be greater than zero with long_press", prefix)
			}
		}
		if prev, ok := seen[b.Control]; ok {
			add("%s.control %d is already used by bindings[%d]", prefix, b.Control, prev)
		} else {
			seen[b.Control] = i
		}
	}
	if ledsUsed && c.Display.Type == "" {
		add("display.type is required when a binding uses an led")
	}

	return errors.Join(errs...)
}

// Validate checks the bootstrap configuration for consistency.
func (b Bootstrap) Validate() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	switch b.Input.Type {
	case "gpio", "portmidi":
	default:
		add("input.type must be \"gpio\" or \"portmidi\", got %q", b.Input.Type)
	}
	if b.Input.Channel > 15 {
		add("input.channel must be between 0 and 15, got %d", b.Input.Channel)
	}
	if b.Input.Type == "portmidi" && b.Input.Device == "" {
		add("input.device is required for portmidi input")
	}
	switch b.Display.Type {
	case "", "gpio":
	default:
		add("display.type must be \"gpio\" or empty, got %q", b.Display.Type)
	}
	if len(b.Profiles) == 0 {
		add("at least one profile is required")
	}

	seen := map[uint8]int{}
	ledsUsed := false
	for i, p := range b.Profiles {
		prefix := fmt.Sprintf("profiles[%d]", i)
		if p.Control > 127 {
			add("%s.control must be between 0 and 127, got %d", prefix, p.Control)
		}
		if p.OnValue > 127 {
			add("%s.on_value must be between 0 and 127, got %d", prefix, p.OnValue)
		}
		if p.Config == "" {
			add("%s.config is required", prefix)
		}
		if p.LED != nil {
			ledsUsed = true
			if *p.LED > 127 {
				add("%s.led must be between 0 and 127, got %d", prefix, *p.LED)
			}
		}
		if prev, ok := seen[p.Control]; ok {
			add("%s.control %d is already used by profiles[%d]", prefix, p.Control, prev)
		} else {
			seen[p.Control] = i
		}
	}
	if ledsUsed && b.Display.Type == "" {
		add("display.type is required when a profile uses an led")
	}

	return errors.Join(errs...)
}

// validateCommand checks the command option of an action.
func validateCommand(add func(string, ...any), prefix string, action Action, command Command) {
	switch {
	case action == ActionCommand && !command.Valid():
		add("%s.command must be \"shutdown\", got %q", prefix, command)
	case action != ActionCommand && command != "":
		add("%s.command is only allowed for action command", prefix)
	}
}

func validateAddress(address string) error {
	host, portRaw, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("must be host:port: %w", err)
	}
	if host == "" {
		return errors.New("host must not be empty")
	}
	port, err := strconv.Atoi(portRaw)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid port %q", portRaw)
	}
	return nil
}
