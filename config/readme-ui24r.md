# Soundcraft Ui24R

How to configure MixGo for a Soundcraft Ui24R: network connection, channel
and mute group numbers, and tap delay. For the general file format see
[README.md](README.md), for wiring switches and LEDs see
[readme-rpi-zero2w.md](readme-rpi-zero2w.md).

The Ui24R has no MIDI or OSC control. MixGo talks to it like the console's own
web app does: text messages over a WebSocket on port 80. Soundcraft does not
document this protocol; MixGo follows the community maintained
[soundcraft-ui](https://github.com/fmalcher/soundcraft-ui) library (and
[UI24RBridge](https://github.com/MatthewInch/UI24RBridge)).

## Quick start

1. Connect the Raspberry Pi to the console: on the same network as the
   console's network port, or on the console's Wi-Fi hotspot.
2. Set `output.address` to `<Ui24R IP address>:80`. On the console's own
   hotspot the address is usually `10.10.1.1`.
3. Add bindings with targets from the tables below. All targets are **zero
   based**.

```yaml
output:
  type: ui24
  address: 10.10.1.1:80
```

See [config-ui24.yml](config-ui24.yml) for a complete example.

| Function | `action` | Message | Readable |
|----------|----------|---------|----------|
| Mute an input, line in, player, FX return, subgroup, AUX, VCA | `mute_channel` | `SETD^i.0.mute^1` | yes |
| Mute group 1–6, "mute all FX", "mute all" | `mute_group` | `SETD^mgmask^<bit mask>` | yes |
| Delay tempo (tap) | `tap_delay` | `SETD^f.2.bpm^120` | yes |

## Channel targets (`action: mute_channel`)

| Channels | `target` | Example |
|----------|---------:|---------|
| Inputs 1–24 | 0–23 | input 5 = `4` |
| Line in L / R | 24–25 | |
| Media player L / R | 26–27 | |
| FX returns 1–4 | 28–31 | FX 3 return = `30` |
| Subgroups 1–6 | 32–37 | |
| AUX sends 1–10 | 38–47 | AUX 1 = `38` |
| VCAs 1–6 | 48–53 | |

Stereo linked channels (inputs, line in, player, AUX) are muted together, as
in the console's web app: muting input 3 of the linked pair 3/4 also mutes
input 4. The console reports the links, so changing them needs no change in
the configuration.

MixGo does not mute the master. A channel that is muted by an active
mute group stays muted when MixGo unmutes the channel itself.

## Mute group targets (`action: mute_group`)

| Mute group | `target` |
|------------|---------:|
| Mute groups 1–6 | 0–5 |
| Mute all FX | 22 |
| Mute all | 23 |

The console keeps all mute groups in one bit mask. To switch one group, MixGo
sends the mask it last received from the console with that group's bit
changed, so the other groups keep their state (as the soundcraft-ui library
does). If the console's state comes without the mask, MixGo logs a warning and
starts from "no group active". Right after (re)connecting, a mute group
command waits until the console sent its state.

## Tap delay (`action: tap_delay`)

| FX | `target` |
|----|---------:|
| FX 1–4 | 0–3 |

MixGo measures the time between the taps (up to three) and sets the FX's tempo
in BPM (20–400). The tempo is only used by FX types with a tempo, such as the
delays; assign a delay to the FX unit on the console.

The LED blinks at the FX's tempo from start-up and follows tempo changes made
on the console or in the app.

## Mixer state

The Ui24R has no request for a single value. When MixGo connects, the console
sends its complete state, and afterwards every change made by other clients
(the web app, the tablet app, a snapshot recall). MixGo keeps the state of the
bound targets and reports it at start-up and every `poll_interval`.

| When | What MixGo does |
|------|-----------------|
| Start-up | Connects; the LEDs show the console's state as soon as it arrives. |
| Any time | Follows the changes the console sends. |
| Every `poll_interval` | Reports the state it knows, and reconnects if the connection dropped (the console then sends its state again). |
| After each command | The console does not confirm MixGo's own changes; the LEDs show the state MixGo sent. |

MixGo sends a keep-alive message every second, as the console closes idle
connections.

## Troubleshooting

| Log message | Cause |
|-------------|-------|
| `dial ws://...: ...` | Wrong `output.address`, or the Pi is not on the console's network. Open `http://<address>` in a browser to check. |
| `no state from Ui24R` | The console accepted the connection but did not send its state in time. |
| `mute group must be 0-5 ...` | Unsupported `mute_group` target, see the table above. |
| `channel 54 out of range` | `mute_channel` target above 53. |

Run MixGo with `--log-level debug` to see the messages it sends (`ws out`) and
the state it receives.
