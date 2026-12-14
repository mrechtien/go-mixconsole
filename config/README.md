# MixGo configuration

This directory holds the configuration files MixGo reads at startup. This page
explains the concepts and the file format. Hardware and mixer specific guides:

| Guide | Covers |
|-------|--------|
| [readme-rpi-zero2w.md](readme-rpi-zero2w.md) | Raspberry Pi Zero 2 W: GPIO pin tables, wiring foot switches and LEDs, testing |
| [readme-cq18t.md](readme-cq18t.md) | Allen & Heath CQ-18T: network setup, mute parameter numbers, tap delay via soft key |
| [readme-ui24r.md](readme-ui24r.md) | Soundcraft Ui24R: network setup, channel and mute group numbers, FX tempo |

## Concept

MixGo listens to **controls** (foot switches or MIDI controller buttons), looks
up a **binding** for each control and sends the matching command to the
**mixer**. Optionally it shows the result on **LEDs**.

```
 foot switch / MIDI button          MixGo                         mixer
 ─────────────────────────   ─────────────────────────   ──────────────────────
   control 17 pressed  ───►  binding: control 17      ───►  mute FX 1 (CQ)
                             action: mute_channel
                             target: 0x51
                                     │
                                     ▼
                              LED on GPIO 26 on
```

| Term | Meaning |
|------|---------|
| **input** | Where controls come from: `gpio` (switches wired to the Raspberry Pi) or `portmidi` (USB MIDI controller). |
| **control** | Number that identifies one switch or button. For GPIO it is the BCM GPIO number, for MIDI the CC number. |
| **binding** | One rule: "when *control* changes, do *action* on *target*". |
| **action** | What to do: `mute_channel`, `mute_group` or `tap_delay`. |
| **target** | Which mixer element to act on (channel, mute group, FX). Its meaning depends on the mixer. |
| **output** | The mixer type and network address. |
| **display** | Optional LEDs driven from GPIO pins. |
| **profile** | A runtime configuration file. Several profiles can exist (one per mixer or venue). |
| **bootstrap** | A small start-up configuration that lets you pick a profile by pressing a switch. |

### Two kinds of files

| File | Purpose | Example |
|------|---------|---------|
| Runtime configuration | Connects controls to one mixer. MixGo runs with exactly one of these. | `config-cq-gpio.yml`, `config-qu.yml` |
| Bootstrap configuration | Chooses the runtime configuration at start-up. | `bootstrap.yml` |

### Start-up sequence

```
mixgo --config <file>          mixgo  (no --config)
        │                              │
        │                     1. load bootstrap.yml, check every profile
        │                     2. open bootstrap input + display
        │                     3. LEDs of all profiles on, wait (timeout, e.g. 30s)
        │                       ├─ switch pressed ──► other LEDs off, wait for
        │                       │                     the switch to be released
        │                       └─ timeout ─────────► "default" profile
        │                     close bootstrap input
        ▼                              ▼
  load runtime configuration ◄─────────┘
        │   the profile's LED blinks slowly (0.5 s) while loading:
        │   create mixer, join Wi-Fi + wait for the mixer, open input + display
        ├─ ready ──► LEDs show the bindings, start listening to controls
        └─ failed ─► all profile and binding LEDs blink fast (0.125 s) for
                     10 s, then MixGo exits with the error (the systemd
                     service restarts it: back to the profile selection)
```

`--config` (or a positional file argument) skips the bootstrap step - unless
the file is itself a bootstrap configuration (it has `profiles`): then
`mixgo config/bootstrap.yml` starts the profile selection like `--bootstrap`. The
service script `script/start-mixgo.sh` runs MixGo with `config/bootstrap.yml`;
extra arguments are passed on, e.g. `script/start-mixgo.sh --log-level debug`.

## Runtime configuration format

```yaml
input:
  type: gpio                 # gpio | portmidi
  channel: 0                 # MIDI channel, zero based (0 = channel 1)
  # device: MIDIMATE II Port 1   # portmidi only: MIDI device name

display:                     # optional, omit to run without LEDs
  type: gpio

output:
  type: cq                   # cq | qu | xr | ui24
  address: 192.168.1.50:51325
  # poll_interval: 5s        # re-read the mixer state (default 5s, "off")

network:                     # optional: join this Wi-Fi before starting
  ssid: MyStageWifi
  password: my-wifi-password

bindings:
  - action: mute_channel
    control: 17
    target: 0x51
    on_value: 1
    mode: toggle
    led: 26
```

### `input`

| Key | Required | Values | Notes |
|-----|----------|--------|-------|
| `type` | yes | `gpio`, `portmidi` | `portmidi` needs a build with `make build` (PortMidi support). |
| `channel` | no | `0`–`15` (default `0`) | Zero based: `0` is MIDI channel 1. For `gpio` any value works; keep `0`. |
| `device` | portmidi only | device name | Exact name as logged at start-up (`found MIDI input name=...`). |

### `output`

| Key | Required | Values | Notes |
|-----|----------|--------|-------|
| `type` | yes | `cq`, `qu`, `xr`, `ui24` | Allen & Heath CQ, Allen & Heath QU, Behringer X Air, Soundcraft Ui24R. |
| `address` | yes | `host:port` | CQ and QU: port `51325` (MIDI over TCP). X Air: port `10024` (OSC over UDP). Ui24R: port `80` (WebSocket). |
| `poll_interval` | no | Go duration (min. `100ms`) or `off`; default `5s` | How often MixGo re-reads the state of all bound targets. See [Mixer state](#mixer-state). |

### `network`

Optional. When set, MixGo connects the Raspberry Pi to this Wi-Fi network with
NetworkManager (`nmcli`) and waits until the mixer answers before the controls
go live. Use it to switch between e.g. the home network and the mixer's own
Wi-Fi on stage, depending on the profile selected at start-up.

| Key | Required | Values | Notes |
|-----|----------|--------|-------|
| `ssid` | yes | network name | Up to 32 bytes. |
| `password` | no | 8–64 characters | WPA passphrase. Omit for open networks. |
| `hidden` | no | `true` / `false` (default) | Set for networks that do not broadcast their SSID. |
| `interface` | no | e.g. `wlan0` | Wi-Fi device; default: chosen by NetworkManager. |
| `sudo` | no | `true` / `false` (default) | Run `nmcli` as `sudo -n nmcli` if the MixGo user may not change networks (`Not authorized to control networking`). Needs password-less sudo, the default for the Raspberry Pi OS user. Likely needed when MixGo runs as the systemd user service (`resources/mixgo.service`): without a login session NetworkManager often refuses changes. |
| `timeout` | no | Go duration, e.g. `2m` | Give up after this time: all LEDs blink fast, then MixGo exits with an error (systemd then restarts it). Default `60s`. |

What happens at start-up:

1. If the network is not the active one, MixGo (re)creates the
   NetworkManager connection `mixgo-<ssid>` once per start, with the security
   settings given explicitly (WPA/WPA2 personal with a password, none
   without), and activates it: `nmcli connection up id mixgo-<ssid>`. Later
   attempts only activate it. It is set to autoconnect, so NetworkManager also
   uses it by itself; list or remove such connections with
   `nmcli connection show` / `nmcli connection delete id mixgo-<ssid>`.
2. It checks that the mixer answers: CQ and QU accept the MIDI/TCP
   connection (which MixGo then keeps), X Air answers an OSC `/info` request.
3. Until both succeed it retries every 3 s (log: `network not ready,
   retrying`), then logs `network ready` and starts. Meanwhile the selected
   profile's LED blinks slowly; after `timeout` all LEDs blink fast.

The password is stored in plain text in the configuration file: keep it out
of version control, and restrict access (`chmod 600 config/<file>.yml`).
NetworkManager keeps the connection afterwards and may switch back to a
network with higher autoconnect priority only when this one is lost.

### `display`

| Key | Required | Values | Notes |
|-----|----------|--------|-------|
| `type` | no | `gpio` or empty | Required as soon as any binding has an `led`. |

### `bindings`

| Key | Required | Values | Notes |
|-----|----------|--------|-------|
| `action` | yes | `mute_channel`, `mute_group`, `tap_delay`, `command` | Legacy spellings `MuteChannel`, `MuteGroup`, `TapDelay` are accepted. |
| `control` | yes | `0`–`127` | GPIO: BCM GPIO number. MIDI: CC number. Must be unique in a file. |
| `target` | yes* | `0`–`127` | Mixer specific, see the mixer guide. Hex (`0x51`) or decimal (`81`). *Not used by `command`. |
| `command` | for `command` | `shutdown` | See [Commands](#commands). |
| `on_value` | yes | `0`–`127` | The value that means "pressed". GPIO: `1`. MIDI: usually `127`. |
| `mode` | no | `absolute` (default), `toggle`, `momentary` | See [Modes](#modes). |
| `led` | no | `0`–`127` | BCM GPIO number of the LED for this binding. |
| `long_press` | no | see [Long press](#long-press) | A second action when the control is held. |

### Actions

| Action | Effect | Mixers |
|--------|--------|--------|
| `mute_channel` | Mutes or unmutes one channel (input, FX, output, main). | CQ, QU, X Air, Ui24R |
| `mute_group` | Mutes or unmutes a mute group. | CQ, QU, X Air, Ui24R |
| `tap_delay` | Sends a tap tempo event for the delay FX. Reacts to presses only. | CQ, QU, X Air, Ui24R |
| `command` | Runs a host command on the Raspberry Pi, see [Commands](#commands). Reacts to presses only. | all |

MixGo refuses to start if a binding uses an action the configured mixer does
not support.

### Targets per mixer

What `target` means depends on the mixer. The CQ and the Ui24R have their own
guides ([readme-cq18t.md](readme-cq18t.md), [readme-ui24r.md](readme-ui24r.md)).

**QU** (numbers from the Qu MIDI Protocol V1.9; `target` is the hex channel
number written in decimal):

| `mute_channel` | Hex | `target` |
|----------------|-----|----------|
| Inputs 1–32 | `20`–`3F` | 32–63 (input 1 = `32`) |
| Stereo inputs 1–3 | `40`–`42` | 64–66 |
| FX returns 1–4 | `08`–`0B` | 8–11 |
| FX sends 1–4 | `00`–`03` | 0–3 |
| Mixes 1, 2, 3, 4, 5-6, 7-8, 9-10 | `60`–`66` | 96–102 |
| Main LR | `67` | 103 |
| Groups 1-2 to 7-8 | `68`–`6B` | 104–107 |
| Matrix 1-2, 3-4 | `6C`, `6D` | 108, 109 |
| DCA groups 1–4 | `10`–`13` | 16–19 |

`mute_group`: mute groups 1–4 = `target` 0–3.

**X Air** (OSC; the console's own numbering, grouped by tens):

| `mute_channel` | OSC address | `target` |
|----------------|-------------|----------|
| Inputs 1–16 | `/ch/01/mix/on` … `/ch/16/mix/on` | 1–16 |
| Aux in (17-18) | `/rtn/aux/mix/on` | 17 |
| FX returns 1–4 | `/rtn/1/mix/on` … | 21–24 |
| FX sends 1–4 | `/fxsend/1/mix/on` … | 31–34 |
| Buses 1–6 | `/bus/1/mix/on` … | 41–46 |
| Main LR | `/lr/mix/on` | 50 |
| DCAs 1–4 | `/dca/1/on` … | 61–64 |

`mute_group`: mute groups 1–4 = `target` 1–4 (`/config/mute/1` …). The XR12
and XR16 have fewer inputs and buses.

### Long press

A binding can have a second action that runs when its control is held:

```yaml
  - action: mute_channel      # short press: toggle the FX 2 return
    control: 17
    target: 0x52
    on_value: 1
    mode: toggle
    led: 26
    long_press:               # held for 0.8 s: shut the Raspberry Pi down
      action: command
      command: shutdown
```

| Key | Required | Values | Notes |
|-----|----------|--------|-------|
| `action` | yes | `mute_channel`, `mute_group`, `command` | Mutes toggle on every long press. |
| `target` | for mutes | `0`–`127` | As for bindings. |
| `command` | for `command` | `shutdown` | See [Commands](#commands). |
| `led` | no | `0`–`127` | LED showing the state of the long press mute target (or flashing for a command). |
| `time` | no | Go duration, at least `300ms`; default `800ms` | How long the control must be held. |

- The long press action runs as soon as the hold time is reached, while the
  control is still held. Releasing it afterwards does nothing.
- On a control with `long_press`, the short action runs on **release** (it can
  only be told apart from a long press then). Tap tempo still uses the time of
  the press, but fast tapping is better done on a control without
  `long_press`.
- Only bindings that react to presses can have a long press: `mode: toggle`,
  `tap_delay` or `command`. `absolute` and `momentary` react to holding the
  control, which would conflict.
- Long press needs press and release events: GPIO switches, and MIDI
  controllers that send a value on press and another on release.

### Commands

The `command` action runs a fixed host command - on a short press as a
binding of its own, or as a long press (recommended for `shutdown`, so a
stray tap cannot switch the Pi off on stage). Its LED, if any, flashes once
as acknowledgement.

| `command` | Runs | Effect |
|-----------|------|--------|
| `shutdown` | `sudo -n shutdown -P now` | Shuts the Raspberry Pi down cleanly and powers it off. Wait until its green activity LED stays off before unplugging the power. |

The Raspberry Pi has no power switch: "powered off" means the system is halted
and the processor stopped, while the board still draws a little current from
the supply until it is unplugged. To switch an external supply or relay off
as well, the `gpio-poweroff` overlay can drive a GPIO pin at power-off (see
the Raspberry Pi `config.txt` documentation).

Commands need password-less sudo for the MixGo user (the default for the
Raspberry Pi OS user). Without it the log shows `command failed ... a
password is required`.

### Modes

A control reports a value when it changes: GPIO switches send `1` on press and
`0` on release, MIDI controllers send their configured CC values. The mode
decides how this becomes a mute state.

| Mode | Behaviour | Use with |
|------|-----------|----------|
| `absolute` | Muted while the value equals `on_value`, unmuted otherwise. | Latching switches, MIDI controllers that send 127/0 per state. |
| `toggle` | Every press flips the mute state, releases are ignored. | Momentary foot switches (most common). |
| `momentary` | Muted only while the switch is held. | Talkback/cough button style use. |

`tap_delay` ignores the mode setting and reacts to every press. `toggle` is not
allowed for `tap_delay`. `toggle` and `momentary` require `on_value` > 0.

`toggle` flips the mixer's actual state: if a mute was released on the
console, the next press mutes, and vice versa (see [Mixer state](#mixer-state)).

### Mixer state

MixGo keeps the state of all bound targets in line with the mixer: LEDs and
`toggle` switches follow changes made on the console, in a mixer app or by a
scene recall. What can be read depends on the mixer:

| Mixer | Mutes | Delay tempo | How |
|-------|-------|-------------|-----|
| CQ | `mute_channel` (mute groups are kept locally: the CQ reports them wrongly) | no (not in the CQ protocol) | "Get" request per target at start-up and every `poll_interval`; reads the mute changes the CQ sends by itself; reads the target back 1 s after every command. |
| X Air | `mute_group`, `mute_channel` | yes | OSC query per target at start-up and every `poll_interval`; `/xremote` subscription (renewed every 8 s) for changes; reads back 1 s after every command. |
| Ui24R | `mute_channel`, `mute_group` | yes (FX BPM) | The console sends its complete state when MixGo connects and then every change made by other clients; MixGo keeps it and reports it at start-up and every `poll_interval`. Its own commands are not echoed, so the read-back reports MixGo's own state. |
| QU | `mute_group`, `mute_channel` | no (see the note below) | "Get System State" once per connection; reads the mute changes the Qu sends by itself. |

After a button press the LED and the `toggle` state change immediately. For
one second MixGo ignores what the mixer reports for that target - the answer
to a poll that was in flight when the button was pressed still carries the old
state - and then reads the target back.

For the delay tempo, the `tap_delay` LED blinks at the tempo the mixer
reports - from start-up on, and again when the delay time is changed on the
mixer. On the CQ and QU it blinks at the tempo MixGo measured.

Notes per mixer:

- **X Air:** the tempo is read from parameter `01` of the FX slot given as
  `target` - the same parameter MixGo writes the tapped tempo to. Put a delay
  effect in that slot; with another effect type the LED blinks at a
  meaningless rate. The X Air sends changes only to clients that renewed
  `/xremote` within 10 s; MixGo does this by itself, independent of
  `poll_interval`.
- **QU:** the Qu has no request for a single parameter. MixGo sends the
  "Get System State" request once after each (re)connect; the Qu then pushes
  its parameter state. The QU protocol documents that push as NRPN data, and
  mutes are Note messages, so mutes may only be known after their first
  change. From then on MixGo follows every mute change the Qu transmits. The delay tempo is not read: the delay time messages in the
  current Qu protocol (V1.9) are addressed differently from the messages
  MixGo sends, and the mapping could not be verified without hardware.

The start-up log shows the mode, e.g. `state_sync="poll every 5s"`,
`"push only"` (`poll_interval: off`) or `unsupported`. If the mixer is not
reachable, MixGo keeps retrying and logs once
`failed to query mixer state, retrying`, then `mixer state query recovered`.

### LED behaviour

| Action | LED |
|--------|-----|
| `mute_channel`, `mute_group` | On while muted. Updated after a command was sent successfully and whenever the mixer reports a change. All bindings on the same target share the state. |
| `tap_delay` | Short flash (40 ms) on each tap. After two taps it flashes on every beat of the measured tempo. X Air and Ui24R: blink at the mixer's delay tempo from start-up and follow changes made on the mixer. |
| bootstrap profile | On while MixGo waits for a selection. After the selection only the selected profile's LED is used: it blinks slowly (0.5 s on/off) while the profile is loading (mixer, Wi-Fi, input, display) and goes off when the controls are live. |
| start-up failure | All profile and binding LEDs blink together, fast (0.125 s on/off), for 10 s; then MixGo exits with the error, and the systemd service restarts it. Covers a failed network or mixer connection, an unavailable GPIO pin and similar. |

## Bootstrap configuration format

```yaml
input:
  type: gpio
  channel: 0

display:
  type: gpio

timeout: 30s                  # how long to wait for a selection (default 30s)
default: config-cq-gpio.yml   # used when nothing was selected in time

profiles:
  - control: 17               # press switch on GPIO 17 ...
    on_value: 1               # (default 1)
    led: 26                   # ... (LED on GPIO 26 is lit while waiting) ...
    config: config-cq-gpio.yml  # ... to run this profile
  - control: 27
    led: 22
    config: config-xr.yml
```

| Key | Required | Notes |
|-----|----------|-------|
| `input`, `display` | `input` yes | Same format as in the runtime configuration. Used only while selecting; afterwards the selected configuration's own `input` and `display` are opened. |
| `timeout` | no | Go duration: `10s`, `1m`. Default `30s`. |
| `default` | no | Configuration used on timeout. Without it MixGo exits with an error on timeout. Must be valid, MixGo refuses to start otherwise. |
| `profiles[].control` | yes | Unique per file. |
| `profiles[].on_value` | no | Default `1`. |
| `profiles[].led` | no | Requires `display.type`. |
| `profiles[].config` | yes | Path relative to the bootstrap file. |

The same switches can be used for profile selection and later for bindings
inside the selected profile: MixGo waits until the selection switch is
released (at most 3 s) before the selected configuration takes over, so the
release is not seen as a binding event.

All profile configurations are checked at start-up. A profile whose
configuration is missing or invalid is logged (`profile not available`) and
not offered - its LED stays off. Without any usable profile MixGo starts the
`default` configuration directly.

## How to create a new configuration

1. Copy the existing file closest to your setup, for example
   `cp config-cq-gpio.yml config-mygig.yml`.
2. Set `input` (see the hardware guide) and `output` (see the mixer guide).
3. Write one binding per switch: pick the `action`, look up the `target` in the
   mixer guide, choose a `mode`, add an `led` if wired.
4. Test it directly:
   ```bash
   ./bin/mixgo --config config/config-mygig.yml --log-level debug
   ```
   MixGo validates the file first and lists every problem it finds.
5. Add it as a profile to `bootstrap.yml` (the service starts with the
   bootstrap selection), or make it the `default` there.

## Validation messages

| Message (excerpt) | Fix |
|-------------------|-----|
| `field ... not found in type config.Config` | Unknown or misspelled key. Keys are snake_case (`on_value`, not `OnValue`). |
| `control N is already used by bindings[M]` | Each control may appear only once per file. |
| `display.type is required when a binding uses an led` | Add `display: {type: gpio}`. |
| `on_value must be greater than zero in toggle mode` | Use `on_value: 1` (GPIO) or `127` (MIDI). |
| `toggle mode is not applicable to tap_delay` | Remove `mode` from the `tap_delay` binding. |
| `a binding with long_press needs mode toggle` | Add `mode: toggle`, see [Long press](#long-press). |
| `command must be "shutdown"` | Set `command: shutdown` for `action: command`. |
| `mixer "qu" does not support mute_channel` | Use an action the mixer supports, see [Actions](#actions). |
| `output.address: must be host:port` | Include the port, e.g. `192.168.1.50:51325`. |
| `output.poll_interval must be "off" or at least 100ms` | Use e.g. `5s`, or `off` to disable polling. |
| `network.password must be 8 to 64 characters long` | WPA passphrases have 8–63 characters (64 hex digits for a raw key). Omit `password` for open networks. |
| `network not ready, retrying ... The Wi-Fi network could not be found` | Wrong SSID, network out of range or not up yet (MixGo keeps retrying), or a hidden network without `hidden: true`. |
| `802-11-wireless-security.key-mgmt: property is missing` | Only with MixGo versions before the `mixgo-<ssid>` connections: nmcli could not derive the security type. Update MixGo; optionally remove the broken connection: `nmcli connection delete id <ssid>`. |
| `Secrets were required, but not provided` | Wrong password, or the network uses WPA3 only (not supported, switch the access point to WPA2 or WPA2/WPA3 mixed). |
| `network not ready, retrying ... Not authorized to control networking` | Set `sudo: true` or allow the user to manage NetworkManager. |
| `network not ready, retrying ... mixer not reachable` | Wi-Fi is up but the mixer does not answer: check `output.address`, and for CQ/QU that no other client holds the single MIDI/TCP connection. |

## Files in this directory

| File | Input | Mixer |
|------|-------|-------|
| `bootstrap.yml` | GPIO | – (profile selector) |
| `config-cq-gpio.yml` | GPIO foot switches + LEDs | Allen & Heath CQ |
| `config-cq.yml` | USB MIDI foot controller | Allen & Heath CQ |
| `config-qu.yml` | USB MIDI foot controller | Allen & Heath QU |
| `config-xr.yml` | USB MIDI foot controller | Behringer X Air |
| `config-ui24.yml` | GPIO foot switches + LEDs | Soundcraft Ui24R |
