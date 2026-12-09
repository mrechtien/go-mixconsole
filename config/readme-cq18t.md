# Allen & Heath CQ-18T

How to configure MixGo for an Allen & Heath CQ-18T: network connection,
muting channels, FX and mute groups, reading the mixer state, and tap delay. Values are taken from the
[CQ MIDI Protocol V1.2.0, Issue 5](https://www.allen-heath.com/content/uploads/2024/06/CQ_MIDI_Protocol_V1_2_0_iss5.pdf).
For the general file format see [README.md](README.md), for wiring switches
and LEDs see [readme-rpi-zero2w.md](readme-rpi-zero2w.md).

## Quick start

1. Connect the CQ's network port and the Raspberry Pi to the same network.
2. Set `output.address` to `<CQ IP address>:51325`.
3. Add bindings: `mute_channel` / `mute_group` with a target from the tables
   below, `tap_delay` for the delay.
4. On the CQ, assign **Soft Key 3** to the **tap tempo** of your delay FX.

```yaml
output:
  type: cq
  address: 192.168.1.50:51325
```

## What MixGo can control on a CQ

| Function | MixGo action | CQ MIDI message | Supported |
|----------|--------------|-----------------|-----------|
| Mute an input, stereo input, USB, BT, FX, output, Main LR | `mute_channel` | NRPN, MSB `0x00` | yes |
| Mute a mute group (1–4) | `mute_group` | NRPN, MSB `0x04` | no (see Step 2b) |
| Tap tempo for the delay | `tap_delay` | Note On, Soft Key 3 | yes |
| Read mute state (LEDs, `toggle`) | – (automatic) | NRPN get, `B0 60 7F` | yes |
| Read delay tempo | – | not in the CQ MIDI protocol | no |
| DCA mute | – | NRPN, MSB `0x02` | no |
| Scene recall, levels, pan | – | Program change / NRPN | no |

## Step 1: Network connection

The CQ accepts MIDI over TCP/IP on its network port.

| Setting | Value | Note |
|---------|-------|------|
| Protocol | MIDI over TCP/IP | MixGo keeps one connection open and reconnects automatically. |
| Port | `51325` | Fixed. |
| MIDI channel | 1 | Fixed on the CQ. MixGo always sends on channel 1. |
| Connections | only **one** at a time | Close the *Allen & Heath MIDI Control* app (or any other network MIDI client) while MixGo runs. |
| `poll_interval` | default `5s` | Optional. How often MixGo re-reads the mute state, `off` to rely on start-up query and pushed changes only. See [Step 2b](#step-2b-mixer-state). |

How to:

1. Connect the CQ's network port to a router or access point. The Pi
   Zero 2 W only supports **2.4 GHz** WiFi.
2. Look up the CQ's IP address in its network settings. Give it a fixed address
   (static IP or a DHCP reservation in the router) so the configuration keeps
   working.
3. Enter it with port `51325`:
   ```yaml
   output:
     type: cq
     address: 192.168.1.50:51325
   ```
4. From the Pi, check that the port is reachable:
   ```bash
   nc -vz 192.168.1.50 51325
   ```

## Step 2: Mutes

### Mute targets (`action: mute_channel`)

The `target` is the parameter number (LSB) from the CQ mute table. Write it as
hex (`0x51`) to match the A&H documentation, or as decimal (`81`). Both mean
the same.

| CQ channel | `target` (hex) | `target` (decimal) |
|------------|---------------:|-------------------:|
| Input 1 | `0x00` | 0 |
| Input 2 | `0x01` | 1 |
| Input 3 | `0x02` | 2 |
| Input 4 | `0x03` | 3 |
| Input 5 | `0x04` | 4 |
| Input 6 | `0x05` | 5 |
| Input 7 | `0x06` | 6 |
| Input 8 | `0x07` | 7 |
| Input 9 | `0x08` | 8 |
| Input 10 | `0x09` | 9 |
| Input 11 | `0x0A` | 10 |
| Input 12 | `0x0B` | 11 |
| Input 13 | `0x0C` | 12 |
| Input 14 | `0x0D` | 13 |
| Input 15 | `0x0E` | 14 |
| Input 16 | `0x0F` | 15 |
| Stereo input 1 (St1) | `0x18` | 24 |
| Stereo input 2 (St2) | `0x1A` | 26 |
| USB | `0x1C` | 28 |
| Bluetooth (BT) | `0x1E` | 30 |
| **FX 1** | `0x51` | 81 |
| **FX 2** | `0x52` | 82 |
| **FX 3** | `0x53` | 83 |
| **FX 4** | `0x54` | 84 |
| Main LR | `0x44` | 68 |
| Out 1 (or stereo Out 1/2) | `0x45` | 69 |
| Out 2 | `0x46` | 70 |
| Out 3 (or stereo Out 3/4) | `0x47` | 71 |
| Out 4 | `0x48` | 72 |
| Out 5 (or stereo Out 5/6) | `0x49` | 73 |
| Out 6 | `0x4A` | 74 |

For linked stereo outputs use the number of the first output of the pair.

> **Muting FX:** `0x51`–`0x54` mute the FX returns. Muting the delay FX
> return is the usual "delay off" foot switch. The shipped `config-cq.yml`
> uses decimal `81` and `82`, i.e. FX 1 and FX 2.

### Mute group targets (`action: mute_group`)

| CQ mute group | `target` |
|---------------|---------:|
| Mute group 1 | `0x00` (0) |
| Mute group 2 | `0x01` (1) |
| Mute group 3 | `0x02` (2) |
| Mute group 4 | `0x03` (3) |

The target is **zero based**: mute group 1 is `target: 0`. Mute groups
themselves (which channels belong to a group) are set up on the CQ.

### Choosing the mode

| Hardware | Recommended mode | Behaviour |
|----------|------------------|-----------|
| GPIO momentary foot switch | `toggle` | Each press mutes / unmutes. |
| GPIO momentary foot switch | `momentary` | Muted while held. |
| GPIO latching foot switch | `absolute` | Switch position = mute state. |
| MIDI controller sending 127/0 per state | `absolute` with `on_value: 127` | Controller state = mute state. |
| MIDI controller sending 127 on every press | `toggle` with `on_value: 127` | Each press mutes / unmutes. |

MixGo always sends explicit "mute on" / "mute off" messages, so `toggle` also
works for mute groups (the CQ's own MIDI toggle message does not support mute
groups). The state it toggles from is the CQ's own, see the next step.

## Step 2b: Mixer state

MixGo reads the mute state of every bound `mute_channel` target from the CQ,
so LEDs and `toggle` switches stay correct when mutes are changed on the
console, in the CQ MixPad app or by a scene recall.

Mute groups cannot be read: the CQ answers a "get" for a mute group with
"off" even while the group is muted, and it does not report the group itself
when it changes (only the mutes of its member channels). MixGo therefore keeps
the state of a `mute_group` binding locally: it starts as "unmuted" and only
changes with MixGo's own commands. If a mute group is switched on the console,
the next `toggle` press may send the state the group already has; press again.

| When | What MixGo does |
|------|-----------------|
| Start-up | Sends a "get" request for each bound target. LEDs show the CQ's state as soon as the answers arrive. |
| Every `poll_interval` (default `5s`) | Repeats the requests. This also re-establishes a dropped connection. |
| Any time | Reads the mute messages the CQ sends by itself when a mute changes. |
| After each command | The LED follows the command immediately. For 1 s, answers for that target are ignored (an answer to a poll in flight during the press still carries the old state), then the target is read back, so the LED shows what the CQ actually did. |

```yaml
output:
  type: cq
  address: 192.168.1.50:51325
  poll_interval: 5s     # optional; "off" disables periodic polling
```

The "get" request is the mute parameter followed by a data increment with
value `7F`; the CQ answers with a regular mute message:

```
Get:     B0 63 MB   B0 62 LB   B0 60 7F
Answer:  B0 63 MB   B0 62 LB   B0 06 00   B0 26 01|00
```

Only targets used in bindings are tracked. Tap delay and mute groups have no
readable state.

## Step 3: Tap delay

The CQ calculates the delay tempo itself from repeated taps. MixGo triggers
**Soft Key 3** of the CQ on every press of the `tap_delay` switch, and the CQ
measures the time between the presses.

### On the CQ

1. Set up a delay on one of the FX slots (e.g. FX 1).
2. Assign **Soft Key 3** to **tap tempo** of that FX. Soft key assignment is
   done on the CQ (or in the CQ MixPad app); it is not part of the MIDI spec,
   see the CQ user guide for details.
3. Do not use Soft Key 3 for anything else.

### In MixGo

```yaml
  - action: tap_delay
    control: 17       # switch (GPIO 17) or MIDI CC
    target: 1         # not used by the CQ; write the FX number as a reminder
    on_value: 1       # 1 for GPIO, usually 127 for MIDI
    led: 26           # optional: flashes on tap, then blinks at the tempo
```

| Detail | Value |
|--------|-------|
| Message sent | `90 32 7F` (Note On, note `0x32` = D3 = Soft Key 3, velocity 127) |
| `target` | Ignored by the CQ. Which FX gets the tempo is decided by the Soft Key 3 assignment. |
| Number of `tap_delay` bindings | One. Every `tap_delay` binding presses Soft Key 3. |
| Longest tap interval | 2.4 s. A longer pause starts a new measurement (LED only). |
| LED | Flashes on every tap. After two taps it blinks at the tempo MixGo measured. The CQ calculates its own tempo; the LED is a close approximation. |
| Release | MixGo only sends the press (Note On), no Note Off. |

Soft key notes from the spec, for reference:

| Soft Key | Note | Press | Release |
|----------|------|-------|---------|
| 1 | C3 | `90 30 7F` | `80 30 00` |
| 2 | C#3 | `90 31 7F` | `80 31 00` |
| 3 | D3 | `90 32 7F` | `80 32 00` |

## Complete example (GPIO foot switches)

Four switches on a Raspberry Pi Zero 2 W, pins as in the
[recommended assignment](readme-rpi-zero2w.md#recommended-pin-assignment):

```yaml
#
# Allen & Heath CQ-18T with four GPIO foot switches and LEDs.
#
input:
  type: gpio
  channel: 0

display:
  type: gpio

output:
  type: cq
  address: 192.168.1.50:51325

bindings:
  # Switch 1: tap delay (Soft Key 3 = tap tempo of FX 1 on the CQ)
  - action: tap_delay
    control: 17
    target: 1
    on_value: 1
    led: 26

  # Switch 2: delay return on/off (FX 1)
  - action: mute_channel
    control: 27
    target: 0x51
    on_value: 1
    mode: toggle
    led: 22

  # Switch 3: reverb return on/off (FX 2)
  - action: mute_channel
    control: 23
    target: 0x52
    on_value: 1
    mode: toggle
    led: 19

  # Switch 4: mute group 1 (e.g. all vocals)
  - action: mute_group
    control: 24
    target: 0x00
    on_value: 1
    mode: toggle
    led: 13
```

## Complete example (USB MIDI foot controller)

Same functions from a MIDI foot controller that sends CC 0–3 with value 127
on press and 0 on release (adjust to your controller):

```yaml
input:
  type: portmidi
  device: MIDIMATE II Port 1   # name as logged at start-up
  channel: 0                   # controller sends on MIDI channel 1

output:
  type: cq
  address: 192.168.1.50:51325

bindings:
  - action: tap_delay
    control: 0
    target: 1
    on_value: 127
  - action: mute_channel
    control: 1
    target: 0x51
    on_value: 127
    mode: toggle
  - action: mute_channel
    control: 2
    target: 0x52
    on_value: 127
    mode: toggle
  - action: mute_group
    control: 3
    target: 0x00
    on_value: 127
    mode: toggle
```

## Message reference

What MixGo sends for a mute, useful when comparing with a MIDI monitor:

```
Mute on:   B0 63 MB   B0 62 LB   B0 06 00   B0 26 01
Mute off:  B0 63 MB   B0 62 LB   B0 06 00   B0 26 00
           └ MSB ┘    └ LSB ┘    └ data ┘   └ on/off ┘

MB = 00 for mute_channel, 04 for mute_group
LB = target
```

Examples:

| Function | Bytes |
|----------|-------|
| Input 1 mute on | `B0 63 00 B0 62 00 B0 06 00 B0 26 01` |
| FX 1 mute on | `B0 63 00 B0 62 51 B0 06 00 B0 26 01` |
| Main LR mute off | `B0 63 00 B0 62 44 B0 06 00 B0 26 00` |
| Mute group 2 mute on | `B0 63 04 B0 62 01 B0 06 00 B0 26 01` |
| Tap (Soft Key 3) | `90 32 7F` |

## Troubleshooting

| Symptom | Likely cause | Fix |
|---------|--------------|-----|
| `failed to set mute ... dial ... i/o timeout` | Wrong IP, CQ off, Pi on another network | Check `address`, `nc -vz <ip> 51325`. |
| Connection refused or repeatedly dropped | Another MIDI client holds the only TCP MIDI connection | Close the A&H MIDI Control app or other network MIDI clients. |
| Wrong channel mutes | Hex/decimal mix-up (`51` vs `0x51`) | `0x51` = 81 = FX 1; `51` (decimal) = `0x33`, not a CQ mute. |
| Mute group off by one | Group numbers are zero based | Mute group 1 = `target: 0`. |
| Tap does nothing | Soft Key 3 not assigned to tap tempo | Assign Soft Key 3 on the CQ. |
| Tap changes the wrong FX | Soft Key 3 assigned to another FX | Change the assignment on the CQ; `target` has no effect. |
| Tempo on CQ differs from LED blink | LED shows MixGo's own measurement | The CQ's tempo is authoritative. Tap evenly 3–4 times. |
| Start-up error `mixer "cq" does not support ...` | Unsupported action | Only `mute_channel`, `mute_group`, `tap_delay`. |
| `failed to query mixer state, retrying` | CQ not reachable (yet) | MixGo retries every `poll_interval`; LEDs update once `mixer state query recovered` is logged. |
| LEDs stay off at start-up although channels are muted | No answer to the state query | Check the connection (see above); run with `--log-level debug` and look for `received mute state`. |
