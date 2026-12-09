# Raspberry Pi Zero 2 W: GPIO foot switches and LEDs

How to wire foot switches and LEDs to a Raspberry Pi Zero 2 W and write the
matching MixGo configuration. For the general file format see
[README.md](README.md), for mixer targets see [readme-cq18t.md](readme-cq18t.md).

## Quick start

1. Wire each foot switch between **3.3 V** and a free GPIO (table below).
2. Wire each LED as **GPIO → resistor → LED → GND**.
3. Put the GPIO numbers into the configuration: switch GPIO → `control`,
   LED GPIO → `led`, `on_value: 1`.
4. Test with `./bin/mixgo --config config/<file>.yml --log-level debug`.

## Before you start

| Topic | Note |
|-------|------|
| Header | The Zero 2 W ships without a pin header. Solder a 2×20 header or buy the **Zero 2 WH** (header pre-soldered). |
| Voltage | GPIOs are **3.3 V only**. Never connect 5 V to a GPIO. |
| Numbering | MixGo uses **BCM GPIO numbers** (`GPIO17` → `control: 17`), **not** physical header pin numbers. |
| WiFi | The Zero 2 W supports **2.4 GHz WiFi only**. The network the mixer is on must offer 2.4 GHz. |
| USB MIDI | Only needed for `portmidi` input: use the micro-USB port marked **USB** (not PWR) with an OTG adapter. |
| Build | 64-bit Raspberry Pi OS: `GOOS=linux GOARCH=arm64 make build-pure`. 32-bit OS: `GOOS=linux GOARCH=arm GOARM=7 make build-pure`. `build-pure` has GPIO input only; PortMidi needs `make build` on the Pi itself. |
| Permissions | The user running MixGo needs GPIO access (on Raspberry Pi OS: member of the `gpio` group). |

## 40-pin header (BCM numbers)

The Zero 2 W uses the standard Raspberry Pi 40-pin layout. Pin 1 is the square
pad, next to the SD card slot.

| Use | BCM | Pin | | Pin | BCM | Use |
|----:|----:|----:|:-:|:----|:----|:----|
| **3.3 V** | – | 1 | | 2 | – | 5 V ⚠ |
| ✗ (I²C, pull-up) | GPIO2 | 3 | | 4 | – | 5 V ⚠ |
| ✗ (I²C, pull-up) | GPIO3 | 5 | | 6 | – | **GND** |
| ○ | GPIO4 | 7 | | 8 | GPIO14 | ✗ (UART TX) |
| **GND** | – | 9 | | 10 | GPIO15 | ✗ (UART RX) |
| **Switch 1** | GPIO17 | 11 | | 12 | GPIO18 | ○ (I²S audio) |
| **Switch 2** | GPIO27 | 13 | | 14 | – | **GND** |
| **LED 2** | GPIO22 | 15 | | 16 | GPIO23 | **Switch 3** |
| **3.3 V** | – | 17 | | 18 | GPIO24 | **Switch 4** |
| ○ (SPI) | GPIO10 | 19 | | 20 | – | **GND** |
| ○ (SPI) | GPIO9 | 21 | | 22 | GPIO25 | **Switch 5** |
| ○ (SPI) | GPIO11 | 23 | | 24 | GPIO8 | ○ (SPI) |
| **GND** | – | 25 | | 26 | GPIO7 | ○ (SPI) |
| ✗ (HAT EEPROM) | GPIO0 | 27 | | 28 | GPIO1 | ✗ (HAT EEPROM) |
| ○ | GPIO5 | 29 | | 30 | – | **GND** |
| ○ | GPIO6 | 31 | | 32 | GPIO12 | **LED 5** |
| **LED 4** | GPIO13 | 33 | | 34 | – | **GND** |
| **LED 3** | GPIO19 | 35 | | 36 | GPIO16 | **Switch 6** |
| **LED 1** | GPIO26 | 37 | | 38 | GPIO20 | **LED 6** |
| **GND** | – | 39 | | 40 | GPIO21 | ○ |

Legend: **bold** = recommended assignment below, ○ = free but not
recommended (see notes), ✗ = avoid.

Why some pins are avoided:

- **GPIO2/3** have fixed 1.8 kΩ pull-up resistors on the board, so the
  pull-down MixGo enables cannot work.
- **GPIO0/1** are reserved for HAT identification.
- **GPIO14/15** are the serial console if it is enabled.
- **GPIO0–8** are pulled *high* while the Pi boots, so an LED on them glows
  during boot. They work as switch inputs, but keep LEDs on GPIO 9–27.
- **GPIO18–21** are used by I²S audio HATs, **GPIO7–11** by SPI, if enabled.

## Recommended pin assignment

Six switches with one LED each. Switch 1 / LED 1 match the shipped
`config-cq-gpio.yml` and `bootstrap.yml`, switch 2 / LED 2 match the commented
second profile in `bootstrap.yml`.

| # | Switch | Switch pin | Other side of switch | LED | LED pin | LED cathode (–) |
|---|--------|-----------:|----------------------|-----|--------:|-----------------|
| 1 | GPIO17 | 11 | 3.3 V (pin 1 or 17) | GPIO26 | 37 | GND (pin 39) |
| 2 | GPIO27 | 13 | 3.3 V (pin 1 or 17) | GPIO22 | 15 | GND (pin 14) |
| 3 | GPIO23 | 16 | 3.3 V (pin 1 or 17) | GPIO19 | 35 | GND (pin 34) |
| 4 | GPIO24 | 18 | 3.3 V (pin 1 or 17) | GPIO13 | 33 | GND (pin 34) |
| 5 | GPIO25 | 22 | 3.3 V (pin 1 or 17) | GPIO12 | 32 | GND (pin 30) |
| 6 | GPIO16 | 36 | 3.3 V (pin 1 or 17) | GPIO20 | 38 | GND (pin 39) |

Use a shared 3.3 V wire for all switches and a shared GND wire for all LEDs.

## Wiring a foot switch

MixGo configures switch pins as inputs with the internal **pull-down**
resistor. The pin reads `0` while open and `1` while the switch connects it to
3.3 V.

```
 3.3 V (pin 1) ────────┐
                       │
                    ┌──┴──┐
                    │  ⏚  │  foot switch (normally open)
                    └──┬──┘
                       │
                      [1 kΩ]  optional: protects the pin
                       │
 GPIO17 (pin 11) ──────┴─────── [10 kΩ] ── GND   optional: for long cables
```

| Part | Value | Why |
|------|-------|-----|
| Foot switch | Momentary, normally open (SPST-NO) | Works with `mode: toggle`, `momentary` and `tap_delay`. |
| Series resistor (optional) | 1 kΩ | Limits current if the pin is ever set to output by mistake. |
| External pull-down (optional) | 10 kΩ to GND | The internal pull-down (about 50 kΩ) is weak. Add this for cables longer than about 1 m or if you see phantom presses. |

Switch types:

| Switch | Config | Result |
|--------|--------|--------|
| Momentary (soft-touch, most foot switches) | `mode: toggle` | Each press flips mute on/off. |
| Momentary | `mode: momentary` | Muted while held. |
| Momentary | `action: tap_delay` | Each press is one tap. |
| Latching (click on, click off) | `mode: absolute` | Switch position = mute state. The state is sent on the first change after start-up, not at start-up. |

## Wiring an LED

MixGo drives LED pins **high (3.3 V) for "on"**. Connect the LED's long leg
(anode, +) towards the GPIO through a resistor, the short leg (cathode, –) to
GND.

```
 GPIO26 (pin 37) ──[ R ]──►|── GND (pin 39)
                          LED
                     anode   cathode
                     (long)  (short)
```

| LED colour | Typical forward voltage | Resistor | Current |
|------------|------------------------:|---------:|--------:|
| Red, yellow | 2.0 V | 330 Ω | ≈ 4 mA |
| Green | 2.1 V | 330 Ω | ≈ 4 mA |
| Blue, white | 3.0 V | 100 Ω | ≈ 3 mA |

Formula: `R = (3.3 V − forward voltage) / current`. Stay at or below about
**8 mA per pin** and **50 mA for all GPIOs together**. Use high-efficiency LEDs
for stage visibility. For bright LEDs or LED rings, switch them with a
transistor (e.g. BC337 or 2N2222, 1 kΩ base resistor) from the 5 V rail
instead of driving them from the GPIO directly.

## Configuration

Recommended pins as a runtime configuration for a CQ-18T (targets explained in
[readme-cq18t.md](readme-cq18t.md)):

```yaml
input:
  type: gpio
  channel: 0                # not used for GPIO, keep 0

display:
  type: gpio                # required because bindings use LEDs

output:
  type: cq
  address: 192.168.1.50:51325

bindings:
  # Switch 1 / LED 1: tap delay. LED flashes on tap, then blinks at the tempo.
  - action: tap_delay
    control: 17
    target: 1               # informational for CQ, see readme-cq18t.md
    on_value: 1
    led: 26

  # Switch 2 / LED 2: mute FX 1 return, press to toggle.
  - action: mute_channel
    control: 27
    target: 0x51
    on_value: 1
    mode: toggle
    led: 22

  # Switch 3 / LED 3: mute FX 2 return, press to toggle.
  - action: mute_channel
    control: 23
    target: 0x52
    on_value: 1
    mode: toggle
    led: 19

  # Switch 4 / LED 4: mute group 1, press to toggle.
  - action: mute_group
    control: 24
    target: 0x00
    on_value: 1
    mode: toggle
    led: 13
```

Rules for GPIO configurations:

| Key | Value for GPIO |
|-----|----------------|
| `input.type` | `gpio` |
| `control` | BCM number of the **switch** pin |
| `led` | BCM number of the **LED** pin |
| `on_value` | `1` (pressed) |
| `display.type` | `gpio` whenever an `led` is set |

A pin must not be used as a switch and as an LED, and each switch only once
per file.

### Bootstrap with the same switches

Switches 1 and 2 can select the profile at power-up. Their LEDs flash to
confirm the selection.

```yaml
input:
  type: gpio
  channel: 0
display:
  type: gpio
timeout: 30s
default: config-cq-gpio.yml
profiles:
  - control: 17             # switch 1
    led: 26                 # LED 1
    config: config-cq-gpio.yml
  - control: 27             # switch 2
    led: 22                 # LED 2
    config: config-xr.yml
```

## Testing the hardware

Test the wiring with `pinctrl` before starting MixGo. It is preinstalled on
current Raspberry Pi OS; older releases have `raspi-gpio` with similar
commands.

| Check | Command | Expected |
|-------|---------|----------|
| Switch: enable input with pull-down | `pinctrl set 17 ip pd` | – |
| Switch: read while released | `pinctrl get 17` | `... lo` |
| Switch: read while pressed | `pinctrl get 17` | `... hi` |
| LED on | `pinctrl set 26 op dh` | LED lights |
| LED off | `pinctrl set 26 op dl` | LED dark |

Then run MixGo with debug logging:

```bash
./bin/mixgo --config config/config-cq-gpio.yml --log-level debug
```

| Log line | Meaning |
|----------|---------|
| `listening to gpio pin pin=GPIO17 control=17` | Switch pin is configured. |
| `using gpio pin for LED pin=GPIO26` | LED pin is used for the first time. |
| `unmapped input ... control=N` | A switch changed that has no binding. |
| `failed to set mute ... error=dial ...` | The mixer is not reachable, see the mixer guide. |

## Troubleshooting

| Symptom | Likely cause | Fix |
|---------|--------------|-----|
| `gpio pin N not found` | Wrong number or no GPIO access | Use BCM numbers, check `gpio` group membership. |
| `initialise gpio host` error | No GPIO access, or not running on a Pi | Check permissions. GPIO only works on the Pi. |
| Switch never triggers | Switch wired to GND instead of 3.3 V | MixGo expects pressed = 3.3 V. |
| Phantom or double presses | Long cable, weak pull-down, contact bounce | Add a 10 kΩ pull-down, shorten or shield cables. |
| Mute toggles twice per press | Contact bounce longer than MixGo's debounce (a level must be stable for 30 ms) | Check with `--log-level debug`: two `set mute` lines per press. Add a 100 nF capacitor across the switch, or replace the switch. |
| LED always on | LED on GPIO 0–8 during boot, or wired GPIO → LED → 3.3 V | Move to GPIO 9–27, wire the cathode to GND. |
| LED never lights | LED reversed | Long leg towards the resistor and GPIO. |
| LED very dim | Resistor too large, or blue/white LED with 330 Ω | Use the resistor table above. |
| Mute LED stays dark although the switch works | Mixer did not accept the command | The LED only follows successfully sent commands; check the network. |
