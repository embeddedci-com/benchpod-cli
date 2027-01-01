# benchpod-cli

`benchpod` is the EmbeddedCI **BenchPod** command-line tool. It talks to a
pod over its network JSON API (TLS on port 8443), over USB (the pod's USB network adapter,
and its console for recovery), or through embeddedci.com (`--connection embeddedci:<name>`), and drives the pod's hardware: signal generation, ADC capture,
logic-analyzer pins, Wi-Fi configuration, firmware flashing over SWD, SPI NOR
flash programming, and the pod's own firmware, policies and cloud link. Every
command and flag is listed in the [command reference](#command-reference).

New pod? `benchpod setup` walks the
[getting-started](https://www.embeddedci.com/docs/benchpod-getting-started) steps
for you: it finds the pod, gets it on the network, sets the board I/O voltage,
registers it with embeddedci.com and saves the connection, skipping whatever is
already done.

## Standalone Wi-Fi bridge

Run `benchpod discover` after phone setup. Use the advertised name on a trusted LAN.
Briefly press PAIR only when prompted. The Mac generates its own private key and pins the
bridge certificate on first contact. A reboot briefly interrupts downstream devices.

```sh
benchpod wifi-bridge pair benchpod-bridge-abcdef
benchpod wifi-bridge status benchpod-bridge-abcdef
benchpod wifi-bridge update benchpod-bridge-abcdef
benchpod wifi-bridge reset benchpod-bridge-abcdef   # for a pod or another network
```

For a bridge that a pod manages, leave the name out: `status`, `restart` and `reset` then go through
the pod on USB, or the one that `--connection` names. `benchpod set-wifi` changes its network, and `benchpod wifi-bridge mode generic` lets it serve other devices too.

## Breaking changes in 0.10

CLI 0.10 drives BenchPod firmware 4.0 (client API 2). Keep CLI 0.9 for pods you do not update.

- **Firmware 4.0 only.** Against firmware 3.x only `status`, `flash-self`, `install-blobs`,
  `dfu`, `bootsel`, `discover` and `identity` run; every other command exits with the new code
  `7` and `this pod needs firmware 4.0: benchpod flash-self`. A newer pod still exits `6`.
  `discover` marks such pods from their mDNS `api`.
- **Error codes only.** The CLI classifies and words every refusal by its code (`BP0001` and
  up) from the catalog it ships with, never by its text. `BP0002`, `BP0017` and `BP0060` exit
  `7`; the busy codes `4`; the others `3`. A refusal without a code is shown as the pod wrote it.
- **TLS on the LAN.** Firmware 4.0 answers its JSON API on Ethernet and Wi-Fi on 8443 (TLS)
  only; the CLI uses it and pins the certificate on first use. `--tls off` only works after
  `benchpod lan-tls https-only off`. New: `benchpod lan-tls scpi on|off`. The `lan-tls`
  switches only work over USB or embeddedci.com.
- **JSON over USB.** `set-wifi`, `show-network`, `scan-wifi`, `clear-wifi`, `identity wipe`,
  `sig-policy`, `cloud ca`, `cloud proxy`, `install-blobs`, `usb-reattach`, `la voltage` and
  `flash` over USB send JSON over the pod's USB network adapter; the console is only for
  `status`, `dfu`, `identity`, `lan-policy`, `usb-network`, `log` and the new `net-reset`.
  With USB networking off: `benchpod usb-network on --connection usb`. The console blob
  upload for firmware before 3.9.0 is gone.
- **Signatures.** `sig-policy set` is gone: firmware 4.0 always requires signatures (`BP0074`).
- **Removed commands and flags.** `stream`, `la pullup`, `set-bench-pod` (use
  `set-connection`), `--connection serial` (use `usb`), `generate --amplitude/--offset` (8-bit
  levels; use `--path` with `--amplitude-v`/`--offset-v`, or `--amplitude-ma`/`--offset-ma`),
  `--sample-rate-mhz`, `--duration-ms`, `--delay-us`. `la voltage 3300` (bare millivolts) is
  refused: a bare number is volts.
- **Renamed flags.** `--output-filename` is `--out` (`BENCHPOD_OUT`); `capture`, `measure` and
  `test` take `--format` (was `--output`); `sensor export` writes to `--out`/`-o`;
  `flash-self` and `sensor start` take `--addr` (was `--address`).
- **Exit codes.** Usage mistakes the commands find exit `2` (some exited `1`). `benchpod ci`
  results moved to `10` (failed), `11` (drift regression) and `12` (invalid), so they never
  clash with the codes 0 to 7 of [Exit codes](#exit-codes); a ci usage error is `2`, an
  unreachable pod `5`, update the CLI `6`, update the pod `7`.
- **Wiring profiles** come from the pod only (firmware 3.10.8 moved them there); the
  embeddedci.com profile fallback and `la voltage` saving to it are gone.
- The `--json` output is unchanged.

## Installation

Pre-built binaries for **macOS, Linux and Windows** (amd64 + arm64) are attached
to every [GitHub release](https://github.com/embeddedci-com/benchpod-cli/releases).

### Homebrew (macOS / Linux)

```sh
brew trust embeddedci-com/tap
brew install --cask embeddedci-com/tap/benchpod
```

Recent versions of Homebrew ask you to trust a tap before they load anything from it.

This taps `embeddedci-com/homebrew-tap` and installs the `benchpod` binary;
`brew upgrade --cask benchpod` later picks up new releases. The macOS binary is
not Apple-notarized, so the cask's post-install hook strips the
`com.apple.quarantine` attribute that Homebrew sets — otherwise macOS Gatekeeper
would refuse to run the unsigned binary (even from the terminal). This
deliberately bypasses Gatekeeper for our own binary; if you'd rather not, use a
notarized build (not currently produced) or build from source.

### Direct download

Grab the archive for your OS/arch and put the binary on your `PATH`. The
`releases/latest/download/…` URLs always point at the newest release. For
example, macOS arm64:

```sh
curl -fsSL -o benchpod.tar.gz \
  https://github.com/embeddedci-com/benchpod-cli/releases/latest/download/benchpod_Darwin_arm64.tar.gz
tar -xzf benchpod.tar.gz benchpod
sudo mv benchpod /usr/local/bin/
benchpod --version
```

Swap `Darwin_arm64` for `Darwin_x86_64`, `Linux_x86_64`, `Linux_arm64`, etc. On
Windows download `benchpod_Windows_x86_64.zip` and extract `benchpod.exe`.
`releases/latest/download/checksums.txt` verifies the download. From the first release built
with it on, `checksums.txt.sigstore.json` next to it proves `checksums.txt` came from this repo's
release workflow ([cosign](https://docs.sigstore.dev/cosign/system_config/installation/) 2.4 or
newer):

```bash
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/embeddedci-com/benchpod-cli/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
shasum -a 256 --ignore-missing -c checksums.txt
```

> **macOS, direct download only:** if you fetch the archive with a *browser*
> (not curl/Homebrew) it gets the quarantine flag and double-clicking is
> blocked. Run it from the terminal, or clear the flag once:
> `xattr -d com.apple.quarantine /usr/local/bin/benchpod`.

### From source

You need Go (see `go.mod` for the version), then `make build`. On macOS the
build requires cgo (`CGO_ENABLED=1`, the default for a native build) because USB
serial-port enumeration uses the IOKit framework; Linux and Windows are pure Go.

### Linux: keep ModemManager off the pod

On Linux, ModemManager probes new USB serial ports as if they were modems, which
garbles the pod's USB console for its first seconds. The release archives include
`packaging/linux/70-benchpod.rules`; install it once:

```bash
sudo cp packaging/linux/70-benchpod.rules /etc/udev/rules.d/
```

```bash
sudo udevadm control --reload-rules && sudo udevadm trigger
```

It sets `ENV{ID_MM_DEVICE_IGNORE}="1"` for the pod's USB IDs: `1209:EC10` (the pod's own
pid.codes ID, firmware releases after 4.0.4), `0483:5740` (ST's stock CDC
ID, firmware up to 4.0.x; it also matches other ST CDC devices) and
`1209:0001` (pre-release 3.9.0 builds), and `TAG+="uaccess"`, which lets the
user signed in at the desktop open the console without joining the `dialout` group. Over
SSH, or without the rule, add yourself to `dialout` (`sudo usermod -aG dialout $USER`,
then log in again). On firmware 3.9.0 and later the network commands need neither: over
`--connection usb` the CLI finds the pod from this computer's end of its USB network link.

### OpenOCD (for `flash`)

The `flash` command shells out to **OpenOCD**, which must be installed
separately and on your `PATH`. It needs a build with the `cmsis_dap_tcp`
backend (post-0.12.0) — on macOS that currently means
`brew install --HEAD open-ocd`. See [Flashing: CMSIS-DAP](#flashing-cmsis-dap)
below.

### dfu-util (for `flash-self`)

`flash-self` reflashes a **pod's own firmware** over USB DFU (STM32) and
shells out to **dfu-util**. The Homebrew cask declares it as a dependency, so
`brew install --cask embeddedci-com/tap/benchpod` pulls it in automatically;
otherwise `brew install dfu-util` (or your distro's package). See
[Flashing the pod itself](#flashing-the-pod-itself-stm32-usb-dfu) below.

Firmware from 3.5.0 on stores iCE40 gateware separately in W25Q flash.
Only pods with a built-in ESP32-C3 need its Wi-Fi image. After writing the firmware, `flash-self` waits for the
pod's USB console and installs the ones it lacks from the same release (or from `blobs/`
next to a local `.bin`); `install-blobs` does that step on its own (on the pod `--connection` names: a network
address or a pod name found on the LAN goes over the network, and a pod that answers under
another name is refused), and `set-wifi` runs it
first when the ESP32-C3 image is missing. If the flashed pod answers but does not list its
blob slots (its `blob_status` fails), `flash-self` still exits 0, since the firmware is in, but
prints a warning that names the blobs it skipped; install them with `benchpod install-blobs`,
which treats the same failure as an error. `flash-self` also refuses an image that does not
fit the pod's flash (a 1 MB STM32H563 cannot take firmware built for the 2 MB part).

Releases can publish a signed manifest, `<asset>.sig`, next to `bench_pod_stm32.bin` and each
`blob-*.bin`. `flash-self` and the blob install check it against the release keys (plus your
developer key, if `~/.config/benchpod/fw-signing-dev.key` exists) and print one line, for
example `signature: ok (release-1 key 9b5cc58445e62d88, release 3.6.0)` or `signature: none (this
release is not signed)`. A local file's signature is read from `<file>.sig`. Firmware that
checks signatures itself also gets the manifest with each USB upload, and its verdict is
printed as `pod signature check: ...`. `flash-self` refuses a downloaded firmware image whose
signature is missing or fails (`--allow-unsigned` flashes it anyway) and downloads over https
only; a local file and the blobs are only reported on.

## Connection

The global `--connection` flag is the single place that says where and how to
reach the pod; the transport is inferred from its value:

| `--connection` value             | Transport                                              |
|----------------------------------|--------------------------------------------------------|
| `192.168.1.5[:8080]`             | The pod's network TCP/JSON API (Ethernet or Wi-Fi).    |
| `benchpod-a1b2c3`, `a1b2c3`      | The pod with that name (as on its label and in `discover`): its address found on the LAN over mDNS, else `usb:benchpod-a1b2c3`. See below. |
| `/dev/tty...`, `COM3`            | USB, explicit console device path.                     |
| `usb`                            | USB, the console auto-detected by probing the ports.   |
| `usb:<name>`                     | USB, the pod with that name (`usb:benchpod-a1b2c3`) when several are plugged in; plain `usb` then lists them (not yet tested with two physical pods). |
| `embeddedci:<name>`              | Through embeddedci.com to the pod with that name on your account (see below). |
| *(omitted)*                      | the default saved by `benchpod discover --save`, `benchpod setup` or `benchpod set-connection`. |

**TLS.** Firmware 4.0 serves the API on Ethernet and Wi-Fi on port 8443 with TLS only
(plaintext 8080 answers on its USB network adapter). For a network address on the default
port (`192.168.1.5`, `:8080`, a pod name) `benchpod` connects to 8443 first, with nothing to
set up, and falls back to plaintext 8080 only when the pod has no TLS port (firmware before
3.9.3, for `flash-self`) and has never been pinned. The pod's certificate is
pinned the first time (trust on first use) in `known_pods.json` next to the
config; a different certificate later stops the command with both fingerprints.
`:8443` means TLS only, any other port and the USB network adapter mean
plaintext, and `--tls on|off` overrides. See [LAN TLS](#lan-tls-encrypted-lan-api).

**Pod names.** A value shaped like a pod's name, `benchpod-a1b2c3` or just
`a1b2c3` (optionally with `.local`), is looked up the way `discover` finds pods: an
mDNS browse of the LAN for up to 3 seconds, which ends as soon as the pod answers.
The CLI does this itself because the system resolver it is built with does not
resolve `.local` names. A pod that does not answer on the LAN is looked for on USB,
as `usb:benchpod-a1b2c3`. Any other hostname (`lab-pod.example.com`) goes to the
system resolver as before.

The global flags are also settable via a `BENCHPOD_*` environment variable
(`BENCHPOD_CONNECTION=usb`, `BENCHPOD_TIMEOUT=2m`, `BENCHPOD_CONFIG_FILE`,
`BENCHPOD_OUT`), with precedence flag > env > default. Command flags
are flags only.

The firmware itself is unauthenticated; `benchpod login` is independent of the
device path and authenticates with `embeddedci-server` (device-login flow) for
cloud features. Direct firmware commands on the network or USB do not send tokens.

**USB networking.** The pod's USB device is also a network adapter that carries the
full network API on a fixed address (`10.237.x.y`, its own point-to-point link: the
computer keeps its default route and DNS, and the link is plaintext 8080). With a USB
connection (`usb` or a device path) every pod command sends its JSON over that adapter,
so the whole CLI works over one USB cable. The USB console is only used for what firmware
4.0 keeps there: `status`, `dfu`, `identity`, `lan-policy`, `usb-network` and
`net-reset`. USB networking is off while Wi-Fi is configured on the pod (`set-wifi` turns
it off; `clear-wifi` over the pod's network address, or `net-reset` over USB, back on) or
when its `usb-network` setting is off (`benchpod usb-network on --connection usb`). If a
command says the adapter is not up, unlock the screen (macOS ignores a new adapter
while it is locked) and run `benchpod usb-reattach`. `benchpod usb-bridge` carries
the pod's cloud link over the same cable.

The USB network adapter works with the in-box drivers of macOS, Linux and Windows 11
(tested). Windows 10 (1903 or newer) is supported but not tested: if the adapter shows
up without a driver there, open Device Manager, update its driver, and pick "UsbNcm
Host Device" from the list of network adapters.
Firmware up to 4.0.x uses ST's USB ID `0483:5740` (later releases use `1209:EC10`, which needs no ST driver): on a Windows computer with ST's Virtual COM Port
driver installed, that driver can claim the whole pod, which then shows up as one COM
port without the network adapter. Uninstall it for the pod (Device Manager, Ports,
"STMicroelectronics Virtual COM Port", Uninstall device, tick "Attempt to remove the
driver", then replug the pod); the steps are in the firmware's
[USB serial interface](https://github.com/embeddedci-com/benchpod-firmware/blob/main/docs/usb-serial-interface.md) docs.
WSL2 and Docker on Windows are not tested: Windows routes the pod's `10.237.x.y` address
itself, so a WSL2 distribution or a container on the host network should reach it with
`--connection <that address>`, but USB auto-detect and mDNS may not work from inside them.

**Firmware 3.x.** This CLI drives firmware 4.0. Against a pod with firmware 3.x it runs only
what upgrades or inspects the pod: `status`, `flash-self`, `install-blobs` (firmware 3.9.0
and later), `dfu`, `bootsel`, `discover` and `identity`; every other command stops with exit
code `7` and `this pod needs firmware 4.0: benchpod flash-self`. See
[Firmware and CLI levels](#firmware-and-cli-levels). CLI 0.9 keeps working with firmware 3.x.

Which command works over which connection:

| Connection          | Commands |
|---------------------|----------|
| Network address     | Every pod command except the USB console ones below. Settings the pod changes only over USB or the cloud (`lan-pairing`, `lan-clients` changes, `lan-tls` switches, `cloud ca`/`proxy` changes) go over the pod's own USB link when its USB-C cable is in this computer; otherwise they are refused with their code, as are `identity wipe` and `usb-network`. |
| USB                 | Every pod command, as JSON over the pod's USB network adapter. With USB networking off (Wi-Fi configured), the pod's Ethernet or Wi-Fi address from its console `status` when this computer reaches it (its external LAN policy applies there), and the command says so. |
| `embeddedci:<name>` | `flash-self`, `status`, `ping`, `la voltage`, `la pull`, `la status`, `la step`, `la pins`, `la dir`, `i2c`, `generate`, `lan-policy`, `sig-policy`, `cloud ca show`, `cloud ca clear`, `cloud proxy` (show, set, clear), `set-wifi`, `show-network`, `scan-wifi`, `clear-wifi`, `deregister`. |
| USB console only    | `dfu`, `bootsel`, `net-reset`, `usb-network`, `usb-bridge`, `lan-policy set` over USB; `flash-self` uses USB DFU (or, with `--connection embeddedci:<name>`, embeddedci.com). A saved address or `embeddedci:` default falls through to USB auto-detection, a device path still selects the port, and an explicit `--connection embeddedci:<name>` is refused. |

A command that cannot use the connection it is given says so and names what to use
instead.

### Through embeddedci.com

`embeddedci:<name>` is the form the Python SDK and the MCP server take. The CLI looks
the name up in your account's pod list and sends each command to
`POST /api/benchpod/devices/{id}/command`, which relays it over the pod's own cloud
link and returns the pod's reply: the same single-reply JSON commands the network
API takes, so the output is the same. It needs:

- A sign-in: `BENCHPOD_API_KEY` (an `eci_...` key, sent as `Authorization: ApiKey`)
  when set, else the `benchpod login` session.
- The pod online on embeddedci.com, and no other session holding its lease (the web
  app, a CI job or the SDK): a held lease exits with code 4 (busy), an offline pod
  with code 5 (unreachable).
- For a change to persisted settings (`cloud proxy set`, `cloud ca clear`, the policy
  `set`s): an organization owner or admin (API keys: the `benchpod:admin` scope).

`BENCHPOD_API_BASE` points the CLI at another embeddedci-server (default
`https://www.embeddedci.com`), as it does for the SDK.

#### Organizations

embeddedci.com scopes pods to an organization. Without `--org` every cloud call acts in
the organization active on your account (the last one you switched to in the web
app), so `embeddedci:<name>` only finds that organization's pods. `--org` (or
`BENCHPOD_ORG`) picks another of yours by id, slug or name, and goes to the server as
the `X-Organization-Id` header on every signed-in request:

```bash
benchpod --org test-lab status --connection embeddedci:benchpod-7a32b5
BENCHPOD_ORG=test-lab benchpod flash-self --network --connection embeddedci:benchpod-7a32b5
```

When a pod name is not found, the error names the organization that was searched and,
when the pod is in another of your organizations, the `--org` that reaches it. An API
key belongs to the organization it was created in.

Commands that stream data or need a direct link to the pod do not go through
embeddedci.com: `capture`, `measure`, `test`, `flash --file`, `spi-flash`, `usb-flash`,
`cloud ca set`, `register`, the USB-only commands and `discover`. Over a cloud
connection they refuse with a message pointing to the web app, the Python SDK or
pytest plugin (which take `embeddedci:<name>` for those too), or a network/USB
connection. `flash --build` (a build uploaded to embeddedci.com) does work over a
cloud connection: embeddedci.com runs OpenOCD. The CLI has no UART command of its own: `benchpod ci` steps read the DUT's UART (the profile's pins, or the board's USB serial port with `port: usb`), and the web app's Terminal and the SDK open it interactively.

### One wiring profile

The pod keeps its wiring profiles itself (the web app's Pins pane, the SDK and MCP read the
same ones; `benchpod wiring` lists and saves them): which LA channel carries which signal.
Commands that take pins (`flash`, `spi-flash`, `i2c`, `sensor start`, ...) take the ones you
leave out from the profile named by `--wiring-profile`, else the pod's default:

| Command     | Flag         | Profile field |
|-------------|--------------|---------------|
| `flash`     | `--swclk`    | `swd_swclk`   |
| `flash`     | `--swdio`    | `swd_swdio`   |
| `flash`     | `--tck`, `--tms`, `--tdi`, `--tdo`, `--trst` | `jtag_tck`, `jtag_tms`, `jtag_tdi`, `jtag_tdo`, `jtag_trst` (optional) |
| `flash`     | (none: no flag)  | `debug_port`: `"swd"` or `"jtag"`, optional (see JTAG targets) |
| `flash`     | `--nreset`   | `swd_nreset`  |
| `flash`     | `--target`   | `swd_target`  |
| `spi-flash` | `--sck`, `--mosi`, `--miso`, `--cs` | `spi_sclk`, `spi_mosi`, `spi_miso`, `spi_cs` |
| `detect`    | (none: no pin flags) | `swd_swclk`, `swd_swdio`, the JTAG fields, `supply`, `uart_rx`, `uart_tx` and the signals named in [`benchpod detect`](#benchpod-detect) |

Flags always win. The log says which values came from the profile (`[benchpod] flash: SWCLK
LA11, SWDIO LA12 from the pod's wiring profile; ...`) or that the flags were used. Firmware
before 3.10.8 kept one profile on embeddedci.com instead; CLI 0.10 reads only the pod's.

### Shared config

`config.json` in `~/.config/benchpod-cli/` (or `$XDG_CONFIG_HOME/benchpod-cli/`) holds
the saved connection. It is shared: the Python SDK and the MCP server read its
`connection` key as their default pod when they are given none, so `benchpod
set-connection` (or `discover --save`, `setup`) picks the pod for all three. Only the
CLI writes it.

```json
{
  "version": 1,
  "connection": "embeddedci:benchpod-a1b2c3",
  "last_serial": "/dev/cu.usbmodem1101"
}
```

| Key           | Meaning |
|---------------|---------|
| `version`     | Format version, `1`. Written on every save; a file without it is version 1. |
| `connection`  | The default `--connection` value: an address, a device path, `usb` or `embeddedci:<name>`. |
| `last_serial` | The USB device most recently auto-detected as a pod, probed first next time (CLI only). |
| `sensor_library` | The sensor library version for `benchpod sensor` and the Python SDK (`latest` or a release); absent means the version each pins. Set it with `benchpod sensor library --version <v> --save`. |
| `bench_pod_addr` | Legacy: an address saved by old CLI versions, read as `connection` when that is empty. |

Readers ignore keys they do not know. `token.json` next to it holds the
`benchpod login` session, which the MCP server also uses.

## CLI usage

```sh
# First time: guided setup (find, network, I/O voltage, register, save):
benchpod setup
benchpod setup --la-voltage 3.3V --yes      # non-interactive

# Save a default connection so later commands can omit --connection:
benchpod set-connection 192.168.1.5
benchpod set-connection benchpod-a1b2c3     # by name: saves its LAN address, or usb:benchpod-a1b2c3
benchpod set-connection usb

# Find every pod on this machine and this LAN, and check each one works:
benchpod discover
benchpod discover --save     # save it as the default when exactly one is found

# Reachability / state:
benchpod ping
benchpod status            # readable summary
benchpod status --json     # the pod's raw status reply

# Hardware (network):
benchpod la voltage 3.3V                          # the DUT's I/O voltage for now (it normally comes from the wiring profile)
benchpod la voltage 5V                            # digital board v4: 5 V I/O (see the 5 V page linked under la voltage)
benchpod generate --waveform sine --freq 1kHz --path 3v3 --amplitude-v 1 --offset-v 1.65 --duration 2s   # DAC waveform
benchpod measure --waveform sine --samples 1024   # DAC + ADC loopback
benchpod capture --samples 1024 --format csv      # ADC snapshot
benchpod test ...
benchpod la pull 3 up                             # LA pin pull resistor: up, down or off (digital v4: every pin, strength picked by the pod)
benchpod la status
benchpod la step --la 6 --steps 200 --delay 500us --dir-la 7 --direction 1
benchpod la pins                                  # every LA pin: function, level, pull-up, direction, warnings
benchpod la pins 1-4                              # only LA1-LA4
benchpod la dir 9,10 dut_output                   # the pod refuses push-pull drivers on these pins
benchpod i2c start --sda 1 --scl 2 --hz 400000    # the pod as an I2C master (gateware v55+)
benchpod i2c xfer 0x48 --write 0d --read 2        # hex in, hex out

# Network (over the pod's USB network adapter):
benchpod set-wifi
benchpod show-network     # the pod's IP (wired lease included), SSID, state, RSSI
benchpod scan-wifi        # networks the pod's Wi-Fi sees
benchpod clear-wifi
benchpod net-reset        # no network reaches the pod: forget Wi-Fi, reset Ethernet (USB console)

# One USB cable (no Wi-Fi configured):
benchpod capture --connection usb ...   # network commands use the pod's USB network adapter
benchpod usb-bridge                     # the pod's cloud link through this computer (Ctrl-C stops it)
benchpod usb-reattach                   # re-enumerate on USB (macOS: after unlocking the screen)

# Firmware:
benchpod flash ...        # flash a TARGET/DUT wired to the pod (SWD via OpenOCD CMSIS-DAP; --build: an uploaded build)
benchpod spi-flash ...    # read/erase/program an SPI NOR flash on four LA pins (network)
benchpod detect           # which chip is wired to the pod: SWD, JTAG, pin programmers, ESP32, USB (firmware with dap_id for SWD/JTAG)
benchpod usb-host [on|off]           # the pod hosts the board's USB port and shows the device (firmware 4.0.3+)
benchpod usb-flash FILE              # flash a board over USB: UF2, PICOBOOT, DFU, drive, Teensy, Arduino, ESP32 (firmware 4.0.3+)
benchpod usb-check TEST              # check the board's USB firmware: enumeration time, current, suspend, resets, dropouts (firmware 4.0.3+)
benchpod usb-hid [list|capture]      # the board's HID interfaces and input reports (firmware 4.0.3+)
benchpod bootsel          # reboot a (retired) RP2350 pod into its UF2 bootloader (USB console only)
benchpod dfu              # reboot an STM32 pod into its USB DFU bootloader (USB console only)
benchpod flash-self                  # fetch latest firmware + flash the POD over USB DFU (STM32)
benchpod flash-self --enter-dfu      # …rebooting a running pod into DFU first
benchpod flash-self ./fw.bin         # …flashing a specific local build instead
benchpod install-blobs               # gateware and other images required by this pod
benchpod install-blobs --connection 192.168.1.5   # …to the pod at that address, over the network
benchpod install-blobs --dir stm32h563/build/blobs   # …from a local firmware build

# Cloud auth (optional):
benchpod login [--server-url https://www.embeddedci.com]
benchpod register --connection 192.168.1.5
benchpod deregister ...
benchpod logout

# Pod policies (cloud with --device-name, or USB):
benchpod lan-policy --device-name benchpod-baea06          # show
benchpod lan-policy set locked --device-name benchpod-baea06
benchpod sig-policy --connection usb                       # show (always required)

# Device identity (USB only):
benchpod identity --connection usb                         # show
benchpod identity wipe --connection usb                    # erase the key, make a new one

# Cloud link behind a company network (USB or LAN):
benchpod cloud ca set acme-root.pem --connection usb
benchpod cloud ca show
benchpod cloud proxy set proxy.corp:3128 --user alice   # prompts for the password
benchpod cloud proxy clear
```

Flags that take a physical quantity accept it with its unit: `--freq 2kHz`,
`--sample-rate 10MHz`, `--duration 2s`, `--delay 50us`, and `benchpod la voltage 3.3V`.
CLI 0.10 dropped the older flags with the unit in their name (`--sample-rate-mhz`,
`--duration-ms`, `--delay-us`).

`deregister` is the inverse of `register`: it detaches the pod from the
logged-in account and clears the pod's cloud configuration so it stops
connecting. The server **keeps** everything recorded for that pod (captures,
waveforms, wiring) and only marks the device disabled — registering the same pod
again for the same account brings the device and its data back. Registering it
for a *different* account gives that account a fresh device and leaves the
previous owner's history untouched, which is how a pod changes hands:

```bash
benchpod deregister --connection <pod-ip>       # identifies the pod by its own key
benchpod deregister --device-name <name>        # …for a pod you can no longer reach
```

Running `register` again on the same pod is always safe: it refreshes the pod's
cloud settings and keeps its device, name and history, even after a deregister.
A pod registered in an organization you are not in cannot be claimed until
someone there deregisters it, on the BenchPod page or with `benchpod deregister
--device-name <name>`. The pod does not need to be online for that. Deleting or
disabling an account deregisters its pods automatically.

`register` names the pod after its mDNS name (`benchpod-a1b2c3`) unless you pass
`--device-name`. Names identify pods, so each is unique within an organization:
if another pod already has it, pick another name. It then waits up to `--wait` (default 30s) for the pod to connect, and if it does
not, prints the pod's last connection error and exits non-zero.

#### Pod policies: LAN and signatures

Two settings the pod keeps in its config flash:

| `lan-policy` | What the LAN TCP port allows                                              |
|--------------|---------------------------------------------------------------------------|
| `open`       | everything (the default)                                                   |
| `locked`     | read and instrument control only; config and firmware need cloud or USB   |
| `off`        | nothing: no LAN listener, no mDNS. The cloud and USB keep working          |

`sig-policy` (how firmware and blob signatures are treated) is always `required` from
firmware 4.0: the pod requires signed network updates (including USB networking), and the policy cannot be
loosened (`BP0074`). Install firmware you built yourself over USB DFU (`benchpod flash-self
./fw.bin`).

`benchpod lan-policy` and `benchpod sig-policy` show the policy; `lan-policy set <value>`
changes the LAN policy. Pick the pod with `--device-name` / `--device-id` (through
embeddedci.com, like `deregister`) or with `--connection usb` (`sig-policy` over the pod's
USB network adapter, `lan-policy set` over its console). Over the LAN the commands can only
show the policy: the pod refuses changes from the LAN.

```
$ benchpod lan-policy --device-name benchpod-baea06
LAN policy of benchpod-baea06: locked (read and instrument control only on the LAN)
```

- Over the cloud a change needs an organization owner or admin (an API key needs
  the `benchpod:admin` scope).
- With `lan-policy off`, LAN tools stop working until it is set back: SCPI/VISA,
  hwe2e `TestHW` and LAN `discover`. Set it back over the cloud or USB.
- Firmware without these commands gets "this firmware has no LAN policy; update
  the pod's firmware".

#### LAN TLS: encrypted LAN API

The pod's API on port 8443 is the same as on 8080, over TLS. From firmware 4.0 it is the only
port the JSON API answers on over Ethernet and Wi-Fi (HTTPS-only is on by default), and SCPI is
off until you switch it on. The pod makes its own key and self-signed certificate on first boot
and keeps it across updates; `benchpod` pins it on first use, so this needs no action from you.
`benchpod lan-tls` shows it:

```
$ benchpod lan-tls --connection 192.168.1.220
LAN TLS of 192.168.1.220:8080 (connected over TLS)
  port        8443
  https-only  on
  scpi        off
  sessions    1
  certificate CN=benchpod-baea06 (generated, EC P-256), valid to 9999-12-31
  names       benchpod-baea06, benchpod-baea06.local
  sha256      3f1c...
  pinned      yes, for 192.168.1.220:8443
```

- `benchpod lan-tls https-only off` turns plaintext 8080 back on for Ethernet and
  Wi-Fi (for older tools); `on`, the default, takes only TLS there. The pod keeps
  8080 on its USB link either way.
- `benchpod lan-tls scpi on` turns SCPI on: it then answers on 8443 and on 8080 (on
  the LAN, 8080 takes SCPI only while HTTPS-only is on); `off` turns it off again.
- `benchpod lan-tls set-cert --cert pod.pem --key pod.key` installs your own
  certificate (with its chain) and unencrypted key; `regenerate` makes a new
  self-signed one. Both update this computer's pin.
- After a change made elsewhere, `benchpod lan-tls trust` pins the new certificate
  (`--sha256` makes it check the value first); `forget` drops the pin.
- `--tls-ca ca.pem` verifies a certificate signed by your own CA (and the host
  name) instead of pinning.
- A TLS handshake costs the pod about 0.5 s; `benchpod` keeps the pod's session
  ticket for an hour in `tls_sessions.json` (mode 0600, next to the pins), so later
  runs resume in about 40 ms.
- `https-only`, `scpi`, `regenerate` and `set-cert` only work over USB
  (`--connection usb`, the pod's USB network adapter) or through embeddedci.com
  (`--connection embeddedci:<name>`): the pod refuses them from Ethernet and Wi-Fi,
  TLS or not (`BP0042`). Given the pod's network address while its USB-C cable is in
  this computer, `benchpod` sends them over that pod's own USB link. The pod's USB
  console has the same switches (`lan-tls https-only on|off`, `lan-tls scpi on|off`).
- `benchpod lan-tls show --pem > pod.pem` saves the certificate, for curl or socat
  (VISA raw sockets have no TLS; see the firmware API docs, LAN TLS).

#### Device identity: show and wipe

The pod's identity is an Ed25519 key in its own flash sector; its name
`benchpod-a1b2c3` is the first three bytes of the public key, and embeddedci.com
knows the pod by that key. The firmware makes the key once, on a blank sector,
and never writes over a record it does not recognize (an older or newer layout,
or damage): such a pod stays offline and says why, rather than lose the key it
is registered with.

```
$ benchpod identity --connection usb
Identity of the pod on /dev/cu.usbmodem1101: none: unknown identity record (magic 0xc0ffee02 v2), not replaced
The pod stays offline without an identity. Recover it with: benchpod identity wipe --connection usb
```

`benchpod identity wipe` erases the key and makes a new one. It works only over
USB (`--connection usb` or a serial device path): the CLI reads the identity on the
pod's console and sends the wipe (`identity_wipe`) over its USB network adapter; the
pod refuses it over the LAN and the cloud (`BP0043`), so it needs someone at the pod.
With USB networking off, `benchpod usb-network on --connection usb` turns it on. The CLI
shows the current identity and asks before it wipes (`--yes` skips the question
for scripts); the pod also checks a confirmation token (the current short id, or
`unknown`), so a stray command cannot wipe a key.

After a wipe the pod is a new pod to embeddedci.com, and its cloud login is
refused until it is registered again:

1. `benchpod deregister --device-name <old name>`: the old record keeps its
   captures, waveforms and wiring, and the name is freed. Works while the pod is
   offline; an organization owner or admin can also do it on the BenchPod page.
2. Power-cycle the pod, so it advertises its new name on the LAN.
3. `benchpod register --connection <pod address> --device-name <old name>`.
4. Set the wiring profile again on the BenchPod page.

No server-side login reset is needed: the host-bound login state (`ws_auth.v2`)
belongs to the old record.

#### Cloud link: company CA and HTTP proxy

On a network whose proxy inspects TLS, the pod's cloud link fails: the proxy
re-signs embeddedci.com with a company root the pod does not trust. Some networks
also only reach the internet through an HTTP proxy. `benchpod cloud` sets both
over the pod's USB network adapter (`--connection usb`) or through embeddedci.com
(`--connection embeddedci:<name>`: `cloud proxy` show, set and clear, `cloud ca` show
and clear; the CA upload needs USB, and a change needs an organization owner or
admin). The LAN (`--connection <address>`) can show them; the pod refuses changes
from the LAN. With USB networking off, `benchpod usb-network on --connection usb`
turns it back on:

```
$ benchpod cloud ca set acme-root.pem --connection usb
acme-root.pem: 1 certificate
  CN=Acme Root CA,O=Acme Corp
    SHA-256 3b1f...c2d9
Company CA of 10.237.8.85:8080 is now 1 certificate
  CN=Acme Root CA,O=Acme Corp
    SHA-256 3b1f...c2d9
The pod reconnects to the cloud, trusting this CA in addition to its built-in roots.

$ benchpod cloud proxy set proxy.corp:3128 --user alice --connection usb
Proxy password:
HTTP proxy of 10.237.8.85:8080 is now proxy.corp:3128 (with a user and password)
The pod reconnects to the cloud through proxy.corp:3128.
```

- `cloud ca set` takes a PEM file with one or more certificates (at most 16 KB
  as PEM). It checks them first, prints each subject and SHA-256, warns about a
  certificate that is not marked as a CA, refuses anything that is not a
  certificate (a private key, for example), and uploads only the certificate
  blocks. The CA is used in addition to the built-in roots; host name and chain
  checks stay on. `cloud ca clear` removes it.
- `cloud proxy set <host:port>` with `--user` takes the password from
  `--password`, `--password-stdin` or a prompt. The pod never reports the
  password back and the CLI never prints it. `cloud proxy clear` removes the proxy.
  With a LAN address as the target, the CLI first warns that the LAN API is plain
  TCP and the password would cross the network unencrypted.
- `show` (the default) reports what the pod holds. The pod reconnects to the
  cloud after every change.
- The pod refuses `set` and `clear` from the LAN, whatever its LAN policy: only
  USB or the cloud link may change the company CA or the proxy (`BP0042`). The
  CLI shows the code, the reason and to rerun with `--connection usb`:

  ```
  $ benchpod cloud proxy clear --connection 192.168.1.50
  [benchpod] cloud proxy clear: the pod refused: BP0042: cloud_proxy cannot be changed over the LAN: change it from the cloud or over USB; run this over USB with --connection usb, or from the cloud (https://embeddedci.com/docs/errors#BP0042)
  ```

Run `benchpod <command> -h` for the flags of any subcommand.

#### Flashing: CMSIS-DAP

`flash` always drives **host-side OpenOCD** — the pod holds no flash
intelligence and OpenOCD's exit code is the verdict. The pod runs a CMSIS-DAP
processor locally and OpenOCD's `cmsis-dap` **TCP backend** ships whole DAP
transfers (`DAP_Transfer`/`DAP_TransferBlock`), so a flash is one round-trip per
DAP command instead of thousands of per-bit round-trips — fast even over the
network. Works on **TCP** (`dap_start`), over the network or over USB on the pod's
USB network adapter (firmware 4.0 has no probe on its console). It needs a **recent OpenOCD with the `cmsis_dap_tcp` backend**
(post-0.12.0; e.g. `brew install --HEAD open-ocd`); the CLI checks for the
backend up front and fails with clear advice if it is missing.

The legacy per-bit `remote_bitbang` path has been retired — the pod no longer
speaks it.

#### SPI flash

`spi-flash` reads, erases and programs a 25-series SPI NOR flash (W25Q, MX25,
GD25, IS25, ...) wired to four LA pins, through the pod's SPI master. It needs
gateware v45 or newer (`spi_master` in the features table; the CLI checks first)
and the LA voltage set. Network (TCP) connection only for now. Pins you leave out
come from the pod's wiring profile (see
[One wiring profile](#one-wiring-profile)).

```bash
PINS="--sck 3 --mosi 4 --miso 5 --cs 6"
benchpod spi-flash id $PINS                          # JEDEC ID, size, status register
benchpod spi-flash write fw.bin $PINS --nreset       # erase, program, verify
benchpod spi-flash write app.bin $PINS --addr 0x100000 --hz 4000000
benchpod spi-flash read dump.bin $PINS               # whole part (or --addr/--len, e.g. --len 1M)
benchpod spi-flash erase $PINS --addr 0 --len 64K    # or --chip
```

`write` erases the range the file covers (whole 4 KB sectors, 1 MB per command),
programs it in 768-byte chunks, and has the pod read every chunk back
(`--no-erase`, `--no-verify` skip those steps). `--hz` picks the SCK rate (the
pod rounds down, 190 kHz to 6 MHz) and `--mode` is the SPI mode, 0 to 3 (modes 1
and 2 need gateware v55 or later). 3-byte addresses
reach the first 16 MB.

With `--nreset` the DUT is held in reset (its NRST wired to the pod's reset
pin) for the whole run, so its own controller stays off the SPI bus. At the end
the CLI always releases the SPI pins and then the reset, also after an error or
Ctrl-C. The pod does not clear block-protect bits; a part that ships protected
fails the write with "write enable did not stick".

#### Flashing over USB

`usb-flash` flashes a board over the pod's USB host port (firmware 4.0.3 and later): UF2
bootloaders (Pico, Adafruit), PICOBOOT (Pico and Pico 2 with a `.bin` or `.hex`), drag-and-drop drives (DAPLink: NUCLEO, nRF DK, micro:bit), USB DFU
and STM32 DfuSe, Teensy, Arduino AVR and SAMD bootloaders, and ESP32. You never pick a mode: the
CLI chooses it from the file and from the USB device that shows up (`--mode` overrides). Use the
pod's network address, not `--connection usb`: while the pod hosts USB it is off the computer's USB.

```bash
benchpod usb-host on --port usb_a      # optional: host mode for 60 s, then show what enumerated
benchpod usb-host                      # the device: IDs, strings, speed, interfaces
benchpod usb-flash pico-app.uf2        # starts host mode itself when it is off
benchpod usb-flash app.hex --port usb_c --timeout 3m
benchpod usb-check enumerate           # then check the board's USB firmware: see "benchpod usb-check"
benchpod usb-hid capture               # and the HID reports it sends
```

The board's own USB cable goes in the pod's USB-A host port (board v4 and later, `--port usb_a`,
the default there). Older pods use their USB-C connector through a breakout (`--port usb_c`).

#### Flashing the pod itself (STM32, USB DFU)

`flash` programs a *target* wired to the pod. To flash the **pod's own
firmware** there are two paths, mirroring how the two pod MCUs boot:

- **RP2350 pod** — drag-and-drop UF2. `benchpod bootsel` reboots a running pod
  into the UF2 drive; for a blank board hold the physical BOOT0 button. Drop
  `firmware.uf2` onto the `RPI-RP2` drive (or use `picotool`).
- **STM32 pod** — USB DFU via `dfu-util`, no SWD probe needed. A first-time user
  just runs `benchpod flash-self` with **no arguments**: the latest prebuilt
  firmware is fetched automatically (no toolchain, no manual download), the pod
  is detected in DFU mode — with on-screen guidance and a wait if it isn't yet —
  and dfu-util writes it.

  ```
  benchpod flash-self
  ```

  The device must be in its ROM DFU bootloader; `flash-self` waits (up to
  `--wait`, default 60s) and tells you how to get there:
  - **first flash / blank board:** hold **BOOT0 high at reset** (hardware only —
    a board with no firmware can't be driven over USB yet), then run the command.
    When it has written the firmware, **tap RESET** on the pod: after a DFU entered
    with the BOOT button, the ST bootloader does not start the new firmware by
    itself (no need to unplug the cable). `flash-self` says so and waits for the
    pod to come back before it installs the blobs.
  - **re-flash a running pod:** add `--enter-dfu` to reboot it into DFU for you
    (equivalent to `benchpod dfu` first):
    ```
    benchpod flash-self --enter-dfu
    ```

  **Which pod gets flashed.** With several pods on USB, `flash-self` flashes only the DFU
  device of the pod `--connection` names (`usb:benchpod-a1b2c3`). A pod's DFU serial is its
  MCU serial, the same 12 hex digits as its USB console serial; the CLI remembers it
  (`pod_serials` in `config.json`) whenever it talks to the pod over USB, and pins `dfu-util`
  to it with `-S`. If that pod's DFU device is not present, it refuses and lists the DFU
  devices it found. For a pod you put in DFU by hand whose serial is not known yet, pass
  `--dfu-serial <serial>` (or `--any-dfu-device` when only one DFU device is present). With
  no pod named and one DFU device present, it flashes that one and prints its serial; with
  several, it refuses and lists them.

  Overrides: a local path (`benchpod flash-self ./bench_pod_stm32.bin`), an
  explicit `--firmware-url`, or a pinned `--firmware-version v0.0.5`.

- **Over the network instead of DFU** (`--network`): the pod receives the image
  over its own network API, stages it in PSRAM, checks its SHA-256 and writes it
  to flash itself, then restarts. No dfu-util and no bootloader. Over the USB
  cable this uses the pod's USB network adapter (firmware 3.9.0 and later, no
  Wi-Fi configured); with `--connection <address>` it goes over Ethernet or
  Wi-Fi (an external LAN policy of `locked` or `off` refuses it there).
  Afterwards the gateware and other board-specific images are installed the same way.

  ```
  benchpod flash-self --network                          # over the USB cable
  benchpod flash-self --network --connection 192.168.1.42 # over the LAN
  ```

  DFU stays the default: it needs nothing from the running firmware, so it also
  brings back a pod whose firmware does not start. If power is lost while the pod
  writes its flash (a few seconds), only DFU recovers it.

- **Through embeddedci.com** (`--connection embeddedci:<name>`): for a pod you
  reach only over the cloud. The CLI hands the update to embeddedci.com, which
  streams it to the pod over the pod's own cloud link (the path the web app's
  Update button takes), and follows the job until the pod is back. With no
  argument (or `--firmware-version <tag>`) embeddedci.com installs that published
  release, firmware and blobs together (`--skip-blobs` and `--blobs-dir` are
  ignored there, with a note). A file or URL (your own build, dev builds
  included) is uploaded with its `.sig` when there is one; that installs the
  firmware only, and the pod's signature policy decides whether it takes it.
  `--dry-run` has the pod stage and verify the image, then drops it. Ctrl-C aborts
  the update unless the pod is already writing its flash.

  ```
  benchpod flash-self --connection embeddedci:benchpod-7a32b5             # latest release
  benchpod --org test-lab flash-self --connection embeddedci:benchpod-7a32b5 ./bench_pod_stm32.bin
  benchpod flash-self --connection embeddedci:benchpod-7a32b5 --dry-run ./bench_pod_stm32.bin
  ```

  It needs an owner or admin of the pod's organization (API keys: the
  `benchpod:admin` scope), the pod online on embeddedci.com and no other session
  holding its lease; each refusal says which. `--org` picks the organization when
  the pod is not in your active one (see [Organizations](#organizations)).

The prebuilt firmware is fetched from the public
[`embeddedci-com/benchpod-firmware`](https://github.com/embeddedci-com/benchpod-firmware)
releases (the firmware source repo is private); a published `.sha256` is
verified when present. Under the hood `flash-self` runs
`dfu-util -a 0 --dfuse-address 0x08000000:leave -D <firmware.bin>`; `:leave`
starts the new firmware once the write verifies when the firmware entered DFU
(`--enter-dfu`, `benchpod dfu`). After a DFU entered with the BOOT button, the pod
needs a RESET press instead. The firmware side is the `dfu`
console command, which jumps to the STM32 system-memory bootloader (the same
flow the firmware `make flash-dfu` target uses).

## CI runs: `benchpod ci`

`benchpod ci` runs a whole hardware-in-the-loop suite from one file committed next to the
tests, `benchpod-ci.yaml`: flash the DUT, check that it boots, measure its current, run
pytest and any other test command, and record everything in a run folder. The same
command runs on a laptop and in a CI job. The run never needs embeddedci.com; when you are
signed in it is uploaded there at the end, so the Builds page shows it next to the build and
compares it with earlier runs.

```bash
benchpod ci                                   # runs ./benchpod-ci.yaml on the default pod
benchpod ci -f nrf/benchpod-ci.yaml --pod benchpod-a1b2c3
benchpod ci --step boot --step hil            # only these steps
benchpod ci --firmware build/app.elf          # another image than firmware.file
benchpod ci --repeat 10 --keep-going          # a soak run
benchpod ci validate                          # check the file, drive nothing
benchpod ci diff embeddedci-runs/<a> embeddedci-runs/<b>
benchpod ci list --suite process-node-hil     # runs on embeddedci.com
benchpod ci show <run id>
benchpod ci diff <run id>                     # with the previous run of its suite and DUT
benchpod ci upload embeddedci-runs/<run>      # a run made offline
```

### What a run does

1. Reads and checks the file (every problem is reported with its line).
2. Runs `firmware.build` when the run flashes, and hashes the image.
3. Picks the pod: `--pod` (a pod name or any `--connection` value: an address, `usb`,
   `embeddedci:<name>`), else the default connection (`--connection`,
   `BENCHPOD_CONNECTION`, the saved `set-connection` target), else the pods on the LAN and
   USB network links: the only one, or with several the first one nobody is using. Pods on
   embeddedci.com are only used when named (`--pod embeddedci:<name>`).
4. Takes the pod's lease for the whole run (below), then checks `require` and records the
   pod's firmware, gateware, board, calibration and wiring profile.
5. Runs the steps in order. A step marked `required: true` that fails stops the run (the
   steps after it are recorded as skipped); every other step runs whatever happened before.
6. Cleans up, always, also after a failure or Ctrl-C: by default DAC output stopped, both
   target-power supplies off, emulated sensors stopped, pull resistors off.
7. Checks the run's health (the pod still answers and did not reboot, the lease held),
   writes the run folder and prints a summary with the failed cases.

### The pod lease

While a run holds the pod, the web app, the desktop app, MCP sessions and other runs get a
"busy" answer for anything that drives it (reading its status keeps working). On the LAN and
USB the lease lives in the pod itself (firmware with the `lease` feature); through
embeddedci.com it is the server's device lease. It is renewed every 15 seconds on the pod
(every 100 seconds on embeddedci.com) and released at the end, also on Ctrl-C; if the CLI
dies it expires on its own after 5 minutes. Every command the run sends to the pod carries
the lease's id, and so do the commands of its pytest and run steps (the SDK reads
`BENCHPOD_LEASE`).

A pod that is in use when the run starts ends it at once with exit code 12 and who holds it;
`--wait 10m` waits for it instead. A pod whose firmware has no lease gets one warning and the
run goes on without one. A lease lost during the run (someone stopped the run from the web
app, the pod rebooted) makes the run invalid (exit code 12). The step that is running stops
at once (a pytest or run step is stopped like at its timeout, and the cases it recorded so far
are kept), the steps left are skipped, and cleanup still runs, without the lease (if another session took the pod meanwhile, the pod
refuses it, and `logs/cleanup.log` says so).

`benchpod status --json` shows the pod's lease as `local_lease` (holder, purpose, seconds left).

### pytest and run steps: what they get

pytest and `run` steps run as child processes in the file's directory, with the file's `env`
and these variables, so the tests drive the same pod under the same lease:

| Variable | Value |
|---|---|
| `EMBEDDEDCI_RUN_DIR` | the run folder (absolute) |
| `EMBEDDEDCI_RUN_ID` | the run id |
| `EMBEDDEDCI_RUN_STEP` | the step id |
| `EMBEDDEDCI_RUN_T0` | the run's start, Unix seconds, so traces share one timeline |
| `EMBEDDEDCI_KEEP_TRACES` | `all`, `failed` or `none` (the file's `keep.traces`) |
| `BENCHPOD_CONNECTION` | the chosen pod's connection |
| `BENCHPOD_HW_ADDR` | its `host:port` when it is on the LAN or USB network link, else unset |
| `BENCHPOD_WIRING_PROFILE` | the wiring profile the run uses |
| `BENCHPOD_LEASE` | the lease id the run holds; the SDK joins that lease instead of taking its own |

With `EMBEDDEDCI_RUN_DIR` and `EMBEDDEDCI_RUN_STEP` set, the embeddedci pytest plugin writes
its results to `parts/<step>.json` (cases with their traces and `measure()` values) and the
run merges them. With an SDK too old for that, the cases come from pytest's own JUnit XML
(passed with `--junitxml`), and without either, from pytest's exit status. A pytest step
first checks that `import embeddedci` works in its interpreter (`python3`, or the step's
`python:`, which can be several words such as `uv run python`) and says how to install it if
not.

A `run` step passes or fails on its exit status; with `results:` its cases come from a JUnit
XML file the command writes (`junit:<path>`, relative to the file) or from `go test -json`
on its standard output (`gotest-json`).

### The run folder

Default: `./embeddedci-runs/<start time UTC>-<suite>/`, or `--out DIR`.

| Path | What |
|---|---|
| `run.json` | the record: the suite and DUT, inputs (firmware hash, tests commit, pod, wiring snapshot, tool versions, GitHub run), health, every case with its outcome, duration, message, measurements and pod-call statistics |
| `junit.xml` | the same cases as JUnit XML, for any CI that reads it |
| `logs/<step>.log` | each step's output (capped at 8 MB); `logs/cleanup.log` |
| `trace/<case>.ndjson` | the pod calls of a case, one JSON object per line (kept per `keep.traces`) |
| `att/` | large request and reply payloads a trace points to |
| `parts/<step>.json` | what the pytest plugin wrote for a step |

Secrets (passwords, tokens, keys) are removed from traces before they are written.

### Uploading runs

At the end of a run the CLI uploads the run folder to embeddedci.com, as the file's `upload:`
says: `auto` (the default) when this machine is signed in (`benchpod login`, or
`BENCHPOD_API_KEY` with the `benchpod:control` or `jobs:submit` scope), `true` always (a run
without a sign-in stops before it touches the pod), `false` never. `--no-upload` skips it for
one run. The summary ends with the run's URL, and run.json gets `uploaded` (the run's `id`
and `url` on embeddedci.com; `run_id` stays the local id).

What goes up: run.json, junit.xml, the logs, and the traces the keep policy keeps: with
`keep.traces: failed` (the default) only those of failed and errored cases, with `all` every
case's, with `none` none, plus the attachments those traces point to. `parts/` is already
merged into run.json and stays local. embeddedci.com takes a run.json of up to 20 MB, files of
up to 64 MB and 512 MB per run; traces, attachments and logs are kept there for 30 days, the
run itself for good. A failed upload is a warning: the run's exit code stays what the tests
made it, and `benchpod ci upload <run folder>` sends it later.

### `benchpod-ci.yaml` reference

```yaml
version: 1
suite: process-node-hil          # required: the name runs are stored and compared under
dut: process-node                # required: the board on the pod; "none" for a pod-only suite
wiring: process-node             # the pod's stored wiring profile (default: the pod's default)
require:
  pod_firmware: ">=3.10.12"      # not met: the run is invalid (exit 12) and nothing is driven
firmware:
  build: make -C firmware        # optional; runs in this file's directory before flashing
  file: firmware/build/app.elf   # the image to flash (relative to this file)
  # or an uploaded build:  build_id: <id>   or   repo: acme/firmware, ref: main (artifact: app.elf)
  flash: {target: target/stm32f4x.cfg}   # optional overrides of the wiring profile's SWD settings
env:
  BENCH_OPTION: "1"              # for every step; values may use ${VAR}
timeout: 20m                     # the whole run (default 60m)
keep: {traces: failed}           # all | failed | none
cleanup: default                 # or none, or a list: [dac_stop, power_off, sensors_off, pulls_off]
upload: auto                     # auto (when signed in) | true | false
baseline: main                   # after the upload, compare with the last valid run on this branch
gate: drift                      # optional: every drift allowance gates (exit 11); default: per metric
steps:
  - id: boot                     # stable id: the case id across runs (default: from name)
    power_cycle: {until: "APP_OK", timeout: 10s, off_ms: 500}
    required: true
    expect:
      boot_ms: {max: 600, drift: 20%, fail_on_drift: true}
  - id: idle-current
    measure_power: {duration: 2s}
    expect:
      mean_ma: {min: 5, max: 20}
  - id: console
    uart_expect: {send: "status\n", until: "ready>", timeout: 5s}
  - id: hil
    pytest: {path: tests, args: [-m, hardware]}
    expect:
      "tests/test_heater.py::test_heater/settle_ms": {max: 900}
  - id: api
    run: go test ./e2e -json
    results: gotest-json
  - wait: 2s
  - power_off: {}
```

With `firmware` set and no `flash` step, the run flashes first (a required step with the id
`flash`); the firmware is flashed once also with `--repeat`. Flash settings (SWD pins, target
config, reset) come from the wiring profile, like `benchpod flash`; `firmware.flash` takes
`target`, `swclk`, `swdio`, `nreset`, `load_address`, `target_power`, `verify`, `reset`,
`connect_under_reset` and `openocd`. `target_power` is a supply (`5v`, `external`, `3v3` or `1v8`);
`1`, `2` and `internal` still work but warn.

Every step has exactly one of these keys, plus optional `id`, `name`, `required`, `timeout`
and `expect`:

| Step | What it does | Metrics |
|---|---|---|
| `flash: {}` | Flashes the firmware. | |
| `power_on: {}` | Sets the profile's I/O voltage (only while the supply is off), then turns on the profile's supply (`5v`, `external`, or on a BenchPod v4 `3v3` or `1v8`, see [`benchpod wiring`](#benchpod-wiring)). | |
| `power_off: {}` | Turns the profile's supply off. | |
| `power_cycle: {until, timeout, off_ms, port, dtr, rts, baud}` | Power off, wait `off_ms` (default 500), power on; with `until` (a regex) it reads the DUT's UART (the profile's `uart_rx`/`uart_tx`/`uart_baud`) until it matches within `timeout` (default 10s). `port: usb` reads the board's USB serial port instead (see below). | `boot_ms`: power on to the match |
| `uart_expect: {until, send, timeout, port, dtr, rts, baud}` | Sends `send` (optional) to the DUT's UART and waits up to `timeout` (default 5s) for `until`. `port: usb` as above. | `match_ms` |
| `measure_power: {duration}` | Records the profile's supply for `duration` (default 2s). | `mean_ma`, `peak_ma`, `min_ma`, `mean_v` |
| `wait: 2s` | Waits. | |
| `pytest: {path, args, python}` | Runs pytest (`pytest: tests` is short for `{path: tests}`). | the tests' `measure()` values |
| `run: <command>` | Runs a shell command; `results: junit:<path>` or `results: gotest-json` reads its cases. | numeric JUnit properties |

The two UART steps read the soft UART on the profile's LA pins by default. `port: usb` reads the
serial port of the board the pod hosts over USB instead (firmware 4.0.3 and later): a CDC ACM port,
or the FTDI, CP210x or CH34x chip of a dev kit. No LA pin or I/O voltage is involved, so the
profile needs no `uart_rx`, but USB host mode must be on (`benchpod usb-host on`) with the board
enumerated. `baud` (default: the profile's `uart_baud`, else 115200; 300 to 3000000) is real on a
USB-serial chip; a board's own USB port ignores it. `dtr` and `rts` (default `true` on the pod)
set the control lines, which many boards use to reset or enter their loader:
`uart_expect: {port: usb, dtr: false, rts: false, until: "ready>"}`. `dtr`, `rts` and `baud` only
apply with `port: usb`. While the port is open, `usb-flash` and `usb-check` are refused.

`capture` steps are not supported yet: capture from a pytest step for now. The UART and
power steps need a direct link to the pod (its address or `usb`); through embeddedci.com
only `flash` (an uploaded build), the power steps without `until` and `wait` run natively.

`expect` sets limits on a step's metrics: `min` and `max` fail the case when the value is
outside them; `drift` (`20%` or `0.2`) is the change allowed against an earlier run, shown by
`benchpod ci diff` and the baseline compare; `fail_on_drift: true` makes a change beyond it
against the baseline fail the run (see [Baseline gating](#baseline-gating)); `{}` records the
value without limits. Every metric of a native step is
recorded, limited or not. On a pytest or run step the keys are `"<case id>/<measurement>"`
and add limits to what the tests record; a case that does not record an expected
measurement fails.

Durations are `500ms`, `10s`, `2m`, `1h30m`, or a number of seconds. Any string may use
`${VAR}` (from `env`, then the environment; an unset variable is an error) and
`${VAR:-default}`; `$${` is a literal `${`, and a bare `$VAR` is left for the shell.

### Baseline gating

With `baseline: <branch>` the run, once uploaded, is compared on embeddedci.com with the last
valid run of the same suite and DUT on that branch, and the summary prints the headline:

```
Baseline main (run 3f9c...): 0 newly failing, 1 fixed, 2 drifted, 1 beyond a gated drift
```

A measurement whose change against the baseline is beyond its `drift` allowance fails the run
with exit code 11 when the metric says `fail_on_drift: true`, or the file says `gate: drift`
(every measurement with a drift allowance gates, including the ones a test records with
`measure()`; `fail_on_drift: false` on a metric opts it out). Exit code 11 only replaces a
passing run's 0: a failed or invalid run keeps its 10 or 12. Without a baseline run on the
branch yet, or when the run was not uploaded, the compare is skipped with a note and gates
nothing.

### In GitHub Actions

`benchpod ci` runs the same in a workflow; the action
[`embeddedci-com/submit-job-action/ci`](https://github.com/embeddedci-com/submit-job-action)
installs the CLI and runs it. In Actions it also:

- **Signs in without a secret.** With no `BENCHPOD_API_KEY` and no `benchpod login` session,
  a job with `permissions: id-token: write` signs in with its GitHub OIDC token (audience
  `https://embeddedci.com`, or `EMBEDDEDCI_OIDC_AUDIENCE`). embeddedci.com exchanges it for a
  token of the organization that trusts the repository (its GitHub repositories in the
  organization settings, with the pods the repository may drive). That token reaches cloud
  pods (`--pod embeddedci:<name>`) and uploads the run. A self-hosted runner next to a LAN pod
  needs no sign-in for the run itself, only for the upload.
- **Records the workflow run.** run.json gets `trigger: github` and `inputs.github`: the run id,
  attempt, URL, workflow and actor.
- **Writes the step summary.** With `$GITHUB_STEP_SUMMARY` set, it appends a Markdown summary:
  suite, DUT, outcome and counts, the run's URL, the failed cases with the first line of their
  message, the measurements outside their limits or beyond their drift, and the baseline
  headline.

With the GitHub Actions token, a flash step on a cloud pod (and `benchpod flash --build ...
--connection embeddedci:<pod>`) has embeddedci.com flash the uploaded build through the cloud
route, within the run's lease. The pod must be one the repository may drive, and the build
from a repository the organization trusts.

### Exit codes of `benchpod ci`

Codes 0 to 7 mean what they mean for every other command ([Exit codes](#exit-codes)); a run's
results are 10 and up, so a script never mistakes one for the other (CLI 0.10 moved them from 2,
3 and 4).

| Code | Meaning |
|---|---|
| `0` | Every case passed (skipped and expected failures included). |
| `1` | A file or setup error: the YAML, the firmware build, a missing wiring profile, `upload: true` without a sign-in. |
| `2` | Usage: a bad flag or argument. |
| `5` | The pod did not answer, or no pod was found. |
| `6` | The pod's firmware needs a newer benchpod CLI. |
| `7` | The pod's firmware is too old for this CLI (firmware before 4.0: `benchpod flash-self`). |
| `10` | A test failed or errored, or a required step failed. |
| `11` | The run passed, but a gated measurement drifted beyond its allowance against the baseline (see [Baseline gating](#baseline-gating)). |
| `12` | The run is not valid: the pod was in use, `require` was not met, the pod rebooted or stopped answering, the lease was lost, a capture lost samples, or the run was interrupted. |

## Command reference

Every command and flag. "Network" means the pod's TCP/JSON API (`--connection
<address>`), "USB" its USB console (`--connection usb` or a device path). Run
`benchpod <command> -h` for the same list in the terminal. `benchpod completion
bash|zsh|fish|powershell` prints a shell completion script, and `benchpod --version`
the CLI version.

### `benchpod` (global flags)

These apply to every command. The CLI keeps its files in
`~/.config/benchpod-cli/` (or `$XDG_CONFIG_HOME/benchpod-cli/`): `config.json`
for the saved connection (shared with the SDK and MCP, see [Shared config](#shared-config))
and `token.json` for the embeddedci.com session.

| Flag                | Default                          | Purpose                                                           |
|---------------------|----------------------------------|-------------------------------------------------------------------|
| `--connection`      | (saved `set-connection` target)  | Network address, pod name (`benchpod-a1b2c3`), device path, `usb`, or `embeddedci:<name>` (through embeddedci.com); see [Connection](#connection). |
| `--config-file`     | `~/.config/benchpod-cli/config.json` | The CLI's config file, where `set-connection` saves the default. |
| `--out`             | (stdout)                         | Write command output to this file instead of stdout (`benchpod ci` takes `--out` as its run folder). Also `BENCHPOD_OUT`. |
| `--timeout`         | `0` (per-command default)        | Overall command deadline; `0` uses each command's own default.    |
| `--tls`             | `auto`                           | TLS to the pod's LAN API: `auto` (8443 when the pod has it, pinned on first use), `on` (TLS only) or `off` (plaintext 8080; firmware 4.0 answers it on the LAN only after `benchpod lan-tls https-only off`). Also `BENCHPOD_TLS`. See [Connection](#connection). |
| `--tls-ca`          | (none)                           | PEM file of CA certificates: verify the pod's certificate and name against them instead of pinning. Also `BENCHPOD_TLS_CA`. |
| `--org`             | (the active organization)        | The embeddedci.com organization cloud calls act in: its id, slug or name. Also `BENCHPOD_ORG`. See [Organizations](#organizations). |
| `--wiring-profile`  | (the pod's default profile)      | The wiring profile stored on the pod that fills in the pins a command leaves out (`flash`, `i2c`, `spi-flash`, ...). Also `BENCHPOD_WIRING_PROFILE`. See [`benchpod wiring`](#benchpod-wiring). |
| `--no-firmware-report` | `false`                       | Do not report firmware and blob updates to embeddedci.com (also `BENCHPOD_NO_FIRMWARE_REPORT=1`); see [Firmware-update reports](#firmware-update-reports). |

`BENCHPOD_DEBUG=1` prints the USB console traffic (`[serial]` lines: the ports probed, each command and its reply) to stderr. Without it only problems show: a port that would not open, a reply that timed out or came back short.

### Firmware-update reports

When you are signed in to embeddedci.com (`benchpod login` or `BENCHPOD_API_KEY`),
`flash-self` and `install-blobs` tell embeddedci.com which pod they updated, so the
server keeps each pod's firmware history next to what the pod reports when it
connects. A report holds the pod's identity public key and name, the firmware and
gateware versions before and after, the blobs installed, how they were installed
(`dfu`, `usb_network`, `usb_console`, `lan`), the CLI version and the time. Nothing
else from your computer is sent.

The report never slows down or fails an update: it is sent with a short timeout,
nothing is sent when you are not signed in, and a report that could not be sent
(offline) is kept in `~/.config/benchpod-cli/firmware-reports.jsonl` for one more
try on a later run. Turn it off with `--no-firmware-report` or
`BENCHPOD_NO_FIRMWARE_REPORT=1`.

### Exit codes

Scripts can tell why a command failed from its exit code. The error is printed on
stderr with a `[benchpod]` prefix.

| Code | Meaning                                                                                   |
|------|-------------------------------------------------------------------------------------------|
| `0`  | Success.                                                                                  |
| `1`  | Any other error.                                                                          |
| `2`  | Usage: a bad flag, argument or subcommand.                                                |
| `3`  | Refused: the pod refused the command (a locked LAN, a missing role, a bad request).       |
| `4`  | Busy: the pod or one of its engines is in use (a cloud job's lease, another session).     |
| `5`  | Unreachable: nothing answered on the pod's address, no pod was found on USB, or the pod is offline on embeddedci.com or not on your account there. |
| `6`  | Update the CLI: the pod's firmware needs a newer benchpod CLI (see [Firmware and CLI levels](#firmware-and-cli-levels)). |
| `7`  | Update the pod: its firmware is older than this CLI drives (firmware before 4.0: run `benchpod flash-self`), or it lacks what the command needs (`BP0002`, `BP0017`, `BP0060`). `benchpod detect` exits `7` too when it found nothing because the pod's firmware does not run the SWD and JTAG ID read through embeddedci.com (before 4.0.11). |
| `8`  | `benchpod detect` found no chip. |
| `9`  | `benchpod detect`: target power is off, so nothing was probed. |
| `10` | `benchpod sequence run`: a bench fault (the pod, the link or a step the pod could not run), not the device. (`benchpod ci` uses `10` and up for its own results.) |
| `11` | `benchpod sequence run`: inconclusive, the run stopped early with no failing fault, so nothing was proven. |

`benchpod sequence run` exits `0` for `passed`, `1` when the device under test failed a check or a fault, `10` for a bench
fault and `11` for an inconclusive run, so a script can tell a failing device from a broken bench.

`benchpod ci` has its own exit codes (a CI result, not a command's): see
[Exit codes of `benchpod ci`](#exit-codes-of-benchpod-ci).

#### Firmware and CLI levels

Every JSON command the CLI sends to the pod (on the LAN, over USB networking and through
embeddedci.com) carries `"client_api"`, the pod API level this CLI was built for (2), and
`"client"`, its name and version (`"cli 0.10.0"`). The pod announces its own level in `status`;
it goes up only when the firmware changes a reply in a way an older CLI would misread.

This CLI drives firmware 4.0 (level 2) only. Before a pod's first command it reads the pod's
status once and stops when the level does not match:

- A pod above level 2 needs a newer CLI: exit code `6`.
- A pod below level 2 (firmware 3.x announces no level, which counts as 1) needs firmware 4.0:
  exit code `7`, with `this pod needs firmware 4.0: benchpod flash-self`.

`status`, `flash-self`, `install-blobs`, `dfu`, `bootsel`, `discover` and `identity` still run
against a pod of any level: `status` prints the same line as a warning, and the firmware commands
are how such a pod is updated or rolled back. Against firmware 3.x they send what 3.x takes.

```text
[benchpod] la voltage: this pod's firmware 3.10.13 is too old for this benchpod CLI (pod API 1, this CLI needs 2): this pod needs firmware 4.0: benchpod flash-self
[benchpod] la voltage: this pod's firmware 5.0.0 needs a newer benchpod CLI (pod API 3, this CLI handles 2): brew upgrade --cask benchpod, or download the latest release from https://github.com/embeddedci-com/benchpod-cli/releases/latest
```

A pod that no longer takes commands from a CLI this old refuses them with `BP0030`, which
the CLI reports the same way. Update the CLI as you installed it (see
[Installation](#installation)). Commands that only talk to embeddedci.com or work locally are
not affected, and neither is the USB console.

#### Error codes

Every refusal a script or user acts on has a stable error code (`BP0001` and up), and firmware
4.0 sends only the code and its values. The CLI shows the code, what went wrong and what to run,
from the error catalog it ships with, plus a link to the code's page; `benchpod explain <code>`
prints the whole entry. The exit code follows the code:

- `4` (busy): a session, the bus engine, the storage, a lease or the pod in use (`BP0003`,
  `BP0004`, `BP0005`, `BP0016`, `BP0025`, `BP0047` to `BP0052`, `BP0066`).
- `7` (update the pod): `BP0002`, `BP0017`, `BP0060`.
- `6` (update the CLI): `BP0030`.
- `3` (refused): every other code.

A refusal without a code (a bad argument, a failure only a person reads) is printed word for
word as the pod sent it, with exit code `3`. The CLI never reads a refusal's text.

### `benchpod versions`

Show the selected profile, local paths, installed components and target versions. The desktop and
firmware versions represent the qualified combination. Check live hardware separately.

| Flag | Meaning |
|---|---|
| `--json` | Include the signed manifest content in machine-readable form |

### `benchpod check`

Recheck the installed signature, file digests, CLI version, Python package versions and dependencies.

| Flag | Meaning |
|---|---|
| `--json` | Print a machine-readable report. Check the exit status and Stage on failure. |
| `--verbose` | Include Python version, platform, file count and total verified bytes |
| `--pod` | Optionally compare status on a specific connection against firmware, gateware and API targets |

### `benchpod support-bundle`

Save a local report with `benchpod support-bundle > support.json`. Review it before sharing.
It includes only status, platform, version targets, profile, sizes and counts. No pod is contacted.
The command succeeds if it can write the report, including when OK is false.

### `benchpod update`

Install into a new private environment and switch only after verification. Supply a feed on each
update. Omitting profile and channel keeps the current ones. No pod or global packages are changed.

| Flag | Meaning |
|---|---|
| `--repair` | Reinstall the same signed manifest and profile from the original mirror or exact --channel and --release. Keeps rollback history. |
| `--from` | HTTPS feed or offline directory, also BENCHPOD_DIST_SOURCE |
| `--key` | Independently trusted Ed25519 public PEM, also BENCHPOD_DIST_KEY |
| `--release` | Request the exact numeric distribution version |
| `--channel` | stable, preview or dev |
| `--developer` | Managed SDK and OpenHTF |
| `--ai` | Managed SDK and MCP |
| `--all` | Managed SDK, MCP and OpenHTF |
| `--python` | Python matching the signed major.minor version |

### `benchpod rollback`

Check and reactivate the previous managed environment. Existing processes continue until restarted.
The highest accepted sequence for each channel remains in force.

### `benchpod managed TOOL [ARGS...]`

Run `cli`, `python`, `mcp` or `desktop /absolute/path/to/executable` with the managed components.
For example, `benchpod managed cli --version`. The bootstrap binary stays in place.
Desktop uses its existing CLI and MCP command overrides and needs a path without spaces.

### `benchpod dist`

Work with signed distribution feeds. Set BENCHPOD_DIST_HOME to an absolute path for a separate
test environment. The default is ~/.embeddedci/distributions. Keep that directory private.
Obtain your trusted key separately from the feed. The initial installation saves the key locally.

### `benchpod dist cleanup`

Stop programs using older environments first. The current and previous toolsets are retained.
Only directories recorded as retired by this manager are eligible.

| Flag | Meaning |
|---|---|
| `--dry-run` | Preview eligible directories (default) |
| `--apply` | Delete the listed retired installations |

### `benchpod dist verify`

Verify the manifest for this platform and every artifact without activating anything.

| Flag | Meaning |
|---|---|
| `--from` | HTTPS feed or offline directory, also BENCHPOD_DIST_SOURCE |
| `--key` | Independently trusted Ed25519 public PEM, also BENCHPOD_DIST_KEY |
| `--release` | Request the exact numeric distribution version |
| `--channel` | stable, preview or dev |

### `benchpod dist mirror`

Copy the verified selection to a fresh directory. Transfer it to a machine with matching OS,
architecture and Python. Use the directory as the feed root without specifying a release.

| Flag | Meaning |
|---|---|
| `--from` | HTTPS feed or offline directory, also BENCHPOD_DIST_SOURCE |
| `--key` | Independently trusted Ed25519 public PEM, also BENCHPOD_DIST_KEY |
| `--release` | Request the exact numeric distribution version |
| `--channel` | stable, preview or dev |
| `--dest` | New directory for an offline copy |

### `benchpod plugin`

Configure an AI client to run the managed MCP environment.

### `benchpod plugin install CLIENT`

Choose `claude` or `codex` for user-level MCP registration via the client CLI, `cursor` for
~/.cursor/mcp.json or `desktop` for the verified Claude Desktop extension path. Approve any
client prompts. The first three use the benchpod-managed server name and follow the current
environment on restart. Avoid enabling a second copy through a marketplace.

| Flag | Meaning |
|---|---|
| `--native` | Claude Code or Codex only. Clone the signed manifest’s plugin commit and register its local marketplace. Requires Git and network. Native plugins use their own runtime and update independently. Choose either native or direct registration to avoid duplicate tools. |
| `--dry-run` | Print the intended registration without applying it |

### `benchpod setup`

For a workstation only, choose one profile below. For example,
`benchpod setup --all --from ./offline --key ./trusted.pem`. This requires the matching
Python with venv and pip. All files are cached for verification and recovery. Firmware,
desktop and hosted assets are staged for their own installers. Start managed commands with
`benchpod managed`. Without a profile, setup runs the original hardware wizard.

| Flag | Meaning |
|---|---|
| `--from` | HTTPS feed or offline directory, also BENCHPOD_DIST_SOURCE |
| `--key` | Independently trusted Ed25519 public PEM, also BENCHPOD_DIST_KEY |
| `--release` | Request the exact numeric distribution version |
| `--channel` | stable, preview or dev |
| `--developer` | Managed SDK and OpenHTF |
| `--ai` | Managed SDK and MCP |
| `--all` | Managed SDK, MCP and OpenHTF |
| `--python` | Python matching the signed major.minor version |


Guided first-time setup. It walks the getting-started steps in order and skips each
one that is already done:

1. **Find the pod** over USB and on the LAN (like `discover`). With `--connection`
   it sets up the pod at that address or USB device instead. It stops when it finds
   none or more than one.
2. **Network**: a pod with no address gets one. Choose Ethernet (setup waits up to
   two minutes for its DHCP lease) or Wi-Fi (SSID and password, like `set-wifi`).
   A pod this computer reaches only over its USB network link (firmware 3.9.0+) already
   works from here: setup offers Ethernet, Wi-Fi or USB only. `--ssid` picks Wi-Fi, and
   `--yes` without it USB only. The pod's built-in Wi-Fi turns its USB networking off;
   a Wi-Fi bridge (BenchPod v4) leaves it on.
3. **Board I/O voltage**: 1.8 V or 3.3 V, or 5 V on a digital v4 pod, the DUT's logic
   level (like `la voltage`).
   One already set is kept unless `--la-voltage` is given. The pod forgets it on a
   restart, so setup also saves it (`la_mv`) to the pod's active wiring profile, keeping
   every other field: through embeddedci.com when this machine is signed in and the pod
   is on that account, else on the pod itself, which needs no account. A new pod with no
   profile gets one named `default`, made active. A pod that has profiles but none active
   is left as it is: pick one with `benchpod wiring default <name>`. A voltage already on
   the pod but missing from the profile is saved too. If the save fails, setup warns and
   goes on.
4. **embeddedci.com**: an unregistered pod is registered to your account, signing in
   first (`login`) when there is no session, and its new wiring profile gets the I/O
   voltage. A pod registered to your account is named; one registered to another
   account is explained (sign in with the address your activation email was sent to,
   `benchpod login --force`) and left alone.
5. **Save the connection** (like `discover --save`): the pod's Ethernet or Wi-Fi
   address becomes the default when it has one, so the default keeps working from other
   machines and after the pod moves to another desk or lab. A pod that only has its USB
   network link (firmware 3.9.0+, no Ethernet or Wi-Fi) is saved as `usb`, not as its
   `10.237.x.y` address, which only works while it is plugged into this computer. A
   `--connection` given to setup is saved as it is. The `pytest` line in the next steps
   uses the saved connection.

It ends with the next steps: SWD wiring (SWCLK on LA11, SWDIO on LA12, GND), a
`benchpod flash` line, the `pytest` line and the getting-started guide.

```text
$ benchpod setup --la-voltage 3.3V

1/5  Find the pod
     Looking over USB and on the LAN (mDNS)...
     Found a BenchPod: USB /dev/cu.usbmodem1101, network 192.168.1.221:8080, firmware v3.8.0.

2/5  Network
     Done: the pod is on the network at 192.168.1.221:8080.

3/5  Board I/O voltage
     Set to 3.3 V on the pod and saved to its wiring profile on embeddedci.com.

4/5  embeddedci.com
     Done: registered to your account (you@example.com) as benchpod-baea06.

5/5  Save the connection
Default connection set to network/TCP 192.168.1.221:8080 (saved to ~/.config/benchpod-cli/config.json).
```

When the pod runs firmware older than the latest release, step 1 also prints the update
command (`benchpod flash-self --enter-dfu`); setup does not flash on its own.


| Flag               | Default | Purpose                                                                 |
|--------------------|---------|-------------------------------------------------------------------------|
| `--la-voltage`     | (ask)   | Board I/O voltage to set: `1.8V` or `3.3V`, or `5V` on a digital v4 pod. Without it, a voltage already set is kept and an unset one is asked for. |
| `--ssid`           | (ask)   | Join this Wi-Fi network when the pod has no Ethernet or Wi-Fi address (instead of asking), also when it works over USB. |
| `--password-stdin` | off     | Read the Wi-Fi password from the first line of stdin (with `--ssid`). Without it the password is prompted for. |
| `--no-register`    | off     | Do not register the pod with embeddedci.com (it works over the LAN without an account). |
| `--yes`            | off     | Never prompt: register without asking, and fail with a message naming the flag to pass when an answer is needed. |

### `benchpod set-connection <address|name|device|usb|embeddedci:name>`

Save the default connection (a network address, a device path, `usb` or
`embeddedci:<name>`) in the config file, so later commands can leave out
`--connection`. A pod name (`benchpod-a1b2c3` or `a1b2c3`) is looked up on the LAN
over mDNS and saved as the pod's Ethernet or Wi-Fi address, so later commands do not
look it up again; a pod heard only on USB (or on its USB network link) is saved as
`usb:benchpod-a1b2c3`. The Python SDK and the MCP server read the same value (see
[Shared config](#shared-config)). No flags.

### `benchpod discover`

Find every pod on USB and on the LAN (mDNS), check each one answers its API, and
report whether it is registered. When this machine is signed in (`benchpod login`),
a registered pod is also checked against that account: discover names it when it is
yours, and says so when it is registered to a different account (usually a second
account; a pod set up for you is on the account your activation email was sent to).
A pod advertises itself on each of its interfaces; when this computer hears it on the
pod's USB network link (firmware 3.9.0+), discover shows and uses that address and
lists the LAN one next to it (`LAN address 192.168.1.220:8080`). `--save` stores the
LAN address when the pod has one, and `usb` when it was only heard on its USB link: a
`10.237.x.y` address only works while the pod is plugged into this computer, so it is
never saved; `usb` finds the pod again on any port.

The API level a pod advertises over mDNS (`api` in its TXT record, firmware 4.0 and later; none
is level 1) marks a pod this CLI does not drive: `needs firmware update` for firmware before 4.0
(update it with `benchpod flash-self`), `needs a newer CLI` for a pod above level 2. See
[Firmware and CLI levels](#firmware-and-cli-levels).

A pod on USB is listed with its name (`benchpod-a1b2c3`), which `--connection usb:<name>` takes when
several are plugged in. It also gets a `MAC` line: its Ethernet MAC and, on firmware after 3.10.7 with
Wi-Fi, the MAC it uses on Wi-Fi (`not known yet` until a `benchpod scan-wifi` or a join). Give
them to your network admin when the network hands out addresses only to registered devices.

| Flag              | Default | Purpose                                                         |
|-------------------|---------|-----------------------------------------------------------------|
| `--save`          | off     | Save the pod as the default connection when exactly one is found: its Ethernet or Wi-Fi address first, `usb` for a pod only on its USB link, else its USB console device. |
| `--no-usb`        | off     | Skip probing USB ports.                                          |
| `--no-network`    | off     | Skip mDNS browsing of the LAN.                                   |
| `--wait`          | `3s`    | How long to browse the LAN for mDNS replies.                     |
| `--probe-timeout` | `2s`    | How long each USB port gets to answer `status`.                  |

### `benchpod ping`

Connectivity check over the network or through embeddedci.com. No flags.

### `benchpod status`

A short summary of the pod over the network or through embeddedci.com
(`--connection embeddedci:<name>`): firmware version (and whether a newer
release exists, when GitHub answers within a few seconds), gateware, board, the board
I/O (LA) voltage or "not set", the supplies (5 V and external, on a BenchPod v4 also 3.3 V and 1.8 V, each on or off),
the power draw (each supply that is on and, on boards with the pod's own current monitor,
the pod's draw and the total it takes from USB),
the network address and link, the cloud registration (and, when this machine is
signed in, whether the pod is on your account), and a cloud job's lease when one
holds the pod. With firmware 3.9.0+ a `USB` line shows the pod's USB network address
and warns when the USB port powering the pod offers only default USB power (500 mA),
which may not carry the pod plus a DUT on the 5 V supply. On a two-board pod whose
digital board and analog module use different flat-cable pinouts, a `DAC` line says
`off: board/module pinout mismatch` (the pod keeps the DAC off and refuses DAC commands with
`BP0080`). Over USB it asks over the pod's USB network adapter when that is up, else it prints
the console's `status` text.

```text
BenchPod at 192.168.1.220:8080
  Firmware      3.8.0 (latest)
  Gateware      48
  Board         stm32h563 v3
  I/O voltage   3.3 V
  Supplies      5 V off, external off
  Network       192.168.1.220 (ready), Wi-Fi connected
  MAC           Ethernet 02:35:c7:76:b7:9b, Wi-Fi 7c:e8:b1:c5:ca:6c
  Cloud         registered, connected, on your account as benchpod-baea06
```

The `Supplies` line lists every target power supply: `5 V`, `external` and, on a BenchPod v4
(firmware with feature `supply_3v3_1v8`), `3.3 V` (J1 pin 17) and `1.8 V` (J1 pin 18), for
example `5 V on, external off, 3.3 V on, 1.8 V on`. Earlier firmware enables both at boot. With profile-aware firmware both start off unless enabled in the active profile.
scripts and the MCP server switch them (`power_on` with `supply`).

The `MAC` line (firmware after 3.10.7) has the Ethernet MAC and, on a pod with Wi-Fi, the MAC it
uses on Wi-Fi, or `not known yet` until a `benchpod scan-wifi` or a join tells the pod. Through
embeddedci.com the pod sends a shorter status without them: the pod's Settings tab on the web
shows them.

| Flag     | Default | Purpose                                                       |
|----------|---------|---------------------------------------------------------------|
| `--json` | off     | Print the pod's raw `status` JSON instead of the summary (network and embeddedci.com). It asks with `"caps":false`, so firmware after 3.10.10 answers with `features_rev` and, while a run holds the pod, `local_lease` (holder, purpose, seconds left) instead of the capability list. |

### `benchpod generate`

Start DAC waveform output (network or embeddedci.com).

Give the waveform in volts with `--path`, `--amplitude-v` and `--offset-v`, or in mA on the 4-20 mA
output with `--amplitude-ma` and `--offset-ma`: the pod calibrates it and plays it at the DAC's
full 16 bits, about 50 µV a step on the 3.3 V output. One of the two is required: firmware 4.0
has no 8-bit levels for `generate` (CLI 0.10 dropped `--amplitude` and `--offset` here).

```bash
benchpod generate --waveform sine --freq 1kHz --path 3v3 --amplitude-v 1.48 --offset-v 1.65
```

| Flag                | Default | Purpose                                                   |
|---------------------|---------|-----------------------------------------------------------|
| `--waveform`        | (required) | `sine`, `square` or `sawtooth`.                        |
| `--freq`            | `1kHz`  | Output frequency with its unit, e.g. `2kHz`; a bare number is Hz. |
| `--path`            |         | DAC output for the volts: `3v3`, `5v` or `12v`.           |
| `--amplitude-v`     |         | Peak in volts on `--path`, 16-bit and calibrated.         |
| `--offset-v`        |         | Center in volts on `--path`, with `--amplitude-v`.        |
| `--amplitude-ma`    |         | Peak in mA on the 4-20 mA output (J9), 16-bit.            |
| `--offset-ma`       |         | Center in mA on the 4-20 mA output, with `--amplitude-ma`. |
| `--duration`        | `0`     | How long to play, e.g. `2s` or `500ms`; `0` runs until the next command. |
| `--sample-rate`     | auto    | FPGA sample-clock rate, e.g. `10MHz`; leave it out to auto-pick. |

### `benchpod capture`

Blocking ADC snapshot (network). Prints the samples.

| Flag                | Default | Purpose                                              |
|---------------------|---------|------------------------------------------------------|
| `--samples`         | `256`   | Number of ADC samples, 1-4096.                       |
| `--format`          | `json`  | Output format: `json`, `csv` or `ndjson`.            |
| `--sample-rate`     | max     | ADC sample rate, e.g. `100kHz`; leave it out for the maximum (400 kSPS). |

### `benchpod measure`

DAC plus ADC loopback capture (network): play a waveform and capture the ADC. It keeps the
8-bit `--amplitude` and `--offset` codes (the pod builds the waveform at 8 bits for it).

| Flag                | Default | Purpose                                              |
|---------------------|---------|------------------------------------------------------|
| `--waveform`        | (required) | `sine`, `square` or `sawtooth`.                   |
| `--freq`            | `1kHz`  | Output frequency with its unit, e.g. `2kHz`; a bare number is Hz. |
| `--amplitude`       | `127`   | Half-scale amplitude code, 0-127.                    |
| `--offset`          | `128`   | DC offset code, 0-255.                               |
| `--samples`         | `256`   | Number of ADC samples, 1-4096.                       |
| `--format`          | `json`  | Output format: `json`, `csv` or `ndjson`.            |
| `--sample-rate`     | auto    | Sample-clock rate, e.g. `10MHz`; leave it out to auto-pick. |

### `benchpod test`

A diagnostic sample pattern made by the pod's MCU, without the FPGA (network).

| Flag        | Default | Purpose                                                                  |
|-------------|---------|--------------------------------------------------------------------------|
| `--pattern` | `sine`  | `sine`, `counter`, `ramp` or `const` (`const` when only `--value` is set). |
| `--value`   | `255`   | Constant byte value, 0-255, for the `const` pattern.                      |
| `--samples` | `256`   | Number of samples, 1-4096.                                               |
| `--format`  | `json`  | Output format: `json`, `csv` or `ndjson`.                                |

### `benchpod adc-range [show|normal|low|test]`

Show the ADC input range, switch it, or self-test it (firmware 3.9.5 and later; the
low range needs analog module v3r4 or later). Over the network and through
embeddedci.com. No flags.

| Range    | Full scale | Resolution        | Input impedance |
|----------|------------|-------------------|-----------------|
| `normal` | ±32.8 V    | about 1 mV/count  | about 1 MΩ      |
| `low`    | ±5.46 V    | about 167 µV/count | 1.82 MΩ: use 1x leads, not 10x probes |

The range applies to the `ext`, `cal1` and `current_in` inputs. It stays until it is
changed, the analog path goes `off` or to `cal2`, or the pod restarts; captures taken
meanwhile are scaled for it. On a board without the low range, `low` is refused.

`test` drives the 5 V output into the `cal1` loopback at 1 V and 3.5 V and reads each
point in both ranges. Disconnect anything on the 5 V output first. It prints each
point and exits non-zero when the ranges disagree by more than 5 % + 30 mV.

```bash
benchpod adc-range low
benchpod adc-range test
```

### `benchpod sequence`

Timed sequences (pod firmware with the `sequences` feature; older firmware answers "this pod's
firmware is too old"). A sequence is a Python function, a small subset of the language, that the
pod compiles and runs on its own clock. Each step starts at its deadline on the pod's clock, so
the gaps between steps do not depend on the network, the USB link or embeddedci.com. The pod needs
the `xip_seq` blob (`benchpod install-blobs`; without it BP0108). The pod runs one sequence at a
time: another command during an `--async` run answers BP0105.

```python
# pulse.py
@on_pod
def pulse(bp, width=1 * ms):
    try:
        bp.gpio("READY").high()      # time 0
        sleep(width)
    finally:
        bp.gpio("READY").low()       # always runs, also after Ctrl-C
```

```bash
benchpod sequence check pulse.py::pulse             # compiles here, no pod needed
benchpod sequence run pulse.py::pulse --arg width=1ms
benchpod sequence show seq/1-pulse.seq.json.gz     # a run the Python SDK saved; works offline
```

The function is found by name at any indentation. A decorator line above it (`@on_pod`,
`@on_pod(...)`) is skipped. The pod's line numbers are the file's. Pin names (`"READY"`) come
from the pod's default wiring profile, or the one `--wiring-profile` names.

#### Connection drops

On a pod with request ids (firmware feature `request_ids`, features revision 38) every command that changes
something carries a fresh `req_id`. When the connection drops before the reply (a TCP reset, a USB network
hiccup, embeddedci.com failing on the way), the CLI sends the same line again with the same id, up to three
times: the pod runs it once and answers the repeat. A `seq run` is then read back by its run id, as if nothing
had happened; an error stays the same error. This covers `seq run`, `spi-flash` and every other command on the
LAN, the USB network and embeddedci.com. A pod without the feature gets no id and no resend: a command lost
mid-way fails with the connection error, and you check the pod before running it again.

### `benchpod sequence run FILE.py[::FUNCTION]`

Compile the function on the pod and run it. It prints a table with one row per step (the file line,
the section, the command, its timing level, the planned time, the time the step started and how late
it was), a summary of the hard and bounded steps, the faults with their file lines, the function's return value
and one closing line (`PASSED  pulse.py::pulse on benchpod-30a9f1 (run 7): 4 steps, 1 warning, worst late 3.2 us (#1)`; `-v` adds the executor's diagnostics). Times are microseconds since the start of the section (the body, or `finally`).

Each body step runs at one of three timing levels, shown in the `LEVEL` column. `hard`: nothing runs on
the CPU at the deadline. The pod writes the step's FPGA frames into the gateware's arm buffer before it,
and a timer edge applies them, so the step lands within one FPGA clock (41.7 ns) of its plan, checked on
the FPGA's own timestamp (measured on the bench: within +-0.05 us). That needs gateware 70 or later and
room for the arm: `gpio` steps about 41 us or more apart all run hard, closer ones alternate hard and
bounded or stay bounded; steps on I2C (power) or CAN, `setup()` and `finally` steps never run hard.
The `LATE` column of a hard step is in ns. `bounded`: only an FPGA
write that the pod prepared before the run happens at the deadline, so the step starts within 2 us of
its planned time. That is `gpio` on one pin (`high`, `low`, `set`, `open_drain`, `input`, `release`),
`gpio.pulse` / `la_step`, `trigger_out`, `dac_output` levels, `power_on` / `power_off` (`5v`, `external`),
`can.write` (up to 32 bytes), `spi.xfer` (up to 12 bytes), `i2c.write` (1 to 6 bytes), `adc_read` (a source
already routed, no `range`) and `sensor.fault` (`no_response`, `bus_stuck`) / `sensor.fault_clear`, each when its
conditions hold (see the SDK's sequences page for them). `best_effort`: the whole command runs at its deadline, as a
single command would (tens of us to ms). `setup()` and `finally` steps are always best effort. A step
with no `sleep` or `at` before it is moved after the previous step on its resource (`chained`).

A bounded step that starts more than 2 us late is a warning (`timing`), not a failure: the step ran
and the exit code is not changed. A hard step is different: one that lands off its plan by more than
84 ns (one FPGA clock plus the counter's sync), is deferred by a frame on the link, collides, is not
applied as armed, or whose arm failed so it ran bounded (`ran bounded` in the notes) is a `timing`
fault with `guarantee_broken`, and it fails the run (verdict `error`, exit code 1). The summary line
`hard: N steps, worst late X ns, P ppm` comes from the run's `timing` (`hard_steps`, and `fpga.ppm`,
the FPGA clock against the sequence clock); without `fpga` (the sync failed) the steps ran bounded. Before anything moves, the pod checks the schedule: a gap the program
asks for (a `sleep` or `at`) that is shorter than the resource needs (two writes on the FPGA link, a
step train that starts while another runs) is refused with BP0110, and `--require bounded` refuses a
program with a best-effort step, `--require hard` one with a step that would not run hard (BP0111). Both are printed as `FILE:LINE: message` and the fix, with
exit code 2, like a source error. The timing flags need pod firmware with the `sequence_timing`
feature; on an older pod the command stops with exit code 7 before anything is sent.

**Waiting for an edge** (pod firmware with the `sequence_wait` feature, features revision 34, gateware 70 or
later). In the sequence, `bp.wait_for(rising("ACK"), timeout=10 * ms)` (`falling(pin)` and `edge(pin)` too, or
`bp.wait_for("ACK", edge="rising", timeout=...)`) stops the body until that pin has the edge, and the steps
after it are timed from the edge on the FPGA's clock. The first one comes at least 60 us after the edge (2.06 ms
when the timeout is over 100 ms; a closer step moves to that time and says `after the edge`). The wait is a row
with the level `wait` and a note: `rising edge on LA2 at 1.204 ms, waited 1.200 ms` (the edge's time since t0, and how
long the pod waited; `seen N us late` when the pod saw the edge later than its detection time). No edge within the
timeout is a `wait_timeout` fault (the DUT's: verdict `failed`), the steps after it do not run and `finally`
does. The pin must be an input: BP0113 (`seq_wait_unavailable`) refuses a pin the pod drives.
`--start-on PIN[:EDGE]` makes t0 itself an edge: the pod prepares and arms the whole run, then waits for the
edge on PIN (`rising`, `falling` or `edge`; default rising) for `--start-timeout` (default 10 s) and the body
runs from it. The first line of the output says what t0 was (`t0: rising edge on LA6 after waiting 3.400 ms`, or
`t0: timer` without `--start-on`). No edge in time is a `start_timeout` fault (the bench's: verdict `error`) and
nothing in the body ran. `--start-on` cannot be combined with `--trigger-out` or `--capture` (BP0113; `bp.wait_for`
works with `--capture`). With `--capture` the default channels include the pins the waits watch.

**Control flow and serial waits** (pod firmware with the `sequence_flow` feature, features revision 35). A
sequence can use `if`/`elif`/`else`, `for i in range(...)` (at most 10000 iterations in all), `while` inside
`with deadline(T, fault=True):`, `break`, `continue` and variables, a polled `bp.wait_for(condition, timeout=,
every=)` and the serial waits `bp.uart.wait_for(b"OK", timeout=)` and `bp.can.wait_for(id, timeout=)`: the steps after a
UART or CAN wait come 60 us after the pod saw the bytes or the frame (a UART match is seen within about 0.35 ms of
the last byte). On a pod without the feature the command stops with exit code 7 before anything is sent. The
table lists every occurrence of a step: with loops it gets an `ITER` column (`2`, or `1.0` in nested loops; `-`
outside a loop), a `deadline` row says whether the block ran out and how long it took (`deadline ran out, waited
5.000 ms`), a polled, UART or CAN wait is a row with the level `wait` and no pin, a step moved by the 20 us rule says
`after a decision`. Rows are in time order (planned time, then step index); the `hard:` and `bounded:` summary lines count runs (`11 runs of 3 steps`). The pod lists the first 128 occurrences and then each step's last one; past that the output says
how many were `not listed` and gives each looped step's count, faults and late min / mean / max (`step 1: x 1000,
0 faults, late 0.9 / 2.0 / 4.1 us`), and a `late decisions:` line counts the decisions that came late (the pod moves
the timeline instead of running the next step late). A `deadline` fault (a `fault=True` block ran out) is the DUT's:
verdict `failed`. In `--json` the steps carry `iter`, `anchor_us`, `after_decision` and `expired`, and the result
`steps_cut`, `steps_truncated` (`dropped`, `per_step`) and `timing.late_decisions`.

**Safety: safe state, monitors, link loss** (pod firmware with the `sequence_safety` feature, features revision 36;
on an older pod the command stops with exit code 7 before anything is sent). A sequence can watch the DUT while its
body runs and put the bench into a safe state on its own, without waiting for the computer:

```python
@on_pod
def charge(bp):
    with setup():
        bp.power_on("5v")
    with safe_state():                  # runs on an emergency, before finally
        bp.gpio("CHG_EN").low()
        bp.power_off("5v")
    try:
        monitor(bp.gpio("ESTOP").read() == 0, every=100 * us, on_fail="safe_state", name="estop")
        bp.gpio("CHG_EN").high(max_duration=50 * ms)
        sleep(40 * ms)
        bp.gpio("CHG_EN").low()
    finally:
        bp.power_off("5v")
```

`with safe_state():` (at most 16 calls and 100 ms of sleep, straight-line) runs when the body is tripped, then
`finally` runs. A trip comes from a `monitor(...)` with `on_fail="safe_state"`, a lost link (`link`), Ctrl-C
(`abort`), the run's timeout (`timeout`), an output held past its `max_duration=` (`max_duration`), more timing
misses than `max_misses` (`max_misses`) and, with `--safe-state-on any_fault`, any other fault that stops the body
(`fault`). By default a failed `check()`, `fail()`, a step error or a wait timeout stops the body and runs
`finally` only. `monitor(condition, every=, on_fail=, confirm=, name=)` checks a GPIO or ADC condition on the pod's own
schedule (50 us or more for a GPIO read, 500 us or more for an ADC read; at most 4 monitors, together at most 40 % of
the pod's time); `on_fail` is `"fault"` (a `monitor` fault, the body goes on, the verdict is `failed`), `"abort"` or
`"safe_state"`. `max_duration=` on `gpio`, `dac_output`, `power_on` and `current_out` puts the output back to its
default when its time is up (a `max_duration` fault, the DUT's: verdict `failed`). A monitor the pod cannot run is
refused with BP0115 (`FILE:LINE:` and the fix, exit code 2). A `safe_state` step that fails is a `safe_state` fault (the
bench's: verdict `error`), and the others still run. A run with an ADC monitor cannot have `--capture` (BP0112).

**Link loss.** A run whose connection closes trips at once, with or without `--async`: Ctrl-C of a run without
`--async` closes the connection, and the pod runs `safe_state` and `finally` itself. For a connection that stays open
but is dead (a pulled cable, a dropped WebSocket) an `--async` run has a heartbeat: every status poll is a command
on the run's connection, and the pod trips when none arrives for `--link-timeout`. The default is 2 s over a LAN
or USB connection and 10 s over embeddedci.com; the CLI polls at most every quarter of it. A lost link is a
`connection` fault (the bench's: verdict `error`). A run without `--async` sends no commands while it runs, so it has no
heartbeat and `--link-timeout` makes the run an `--async` one. If the CLI loses the connection of an `--async` run, it stops with an
error naming the run id; the pod has tripped its safe state by then.

The output gets these sections when the program uses them (the names are the SDK's `result.monitors`,
`result.safe_state`, `result.link` and `result.max_duration`; times are since t0):

```text
monitors:
  M  NAME   LINE  EVERY   ON_FAIL     SAMPLES  VIOLATIONS  FIRST      MIN  MAX
  0  estop  10    100 us  safe_state  412      1           41.200 ms  0    1    tripped, reaction 44 us
safe_state: ran (monitor 0), trigger 41.250 ms, first effect 41.294 ms, reaction 44 us
link: timeout 2000 ms, last command seen 40.100 ms
max_duration:
  LINE  OUTPUT  LIMIT      SET       RESET      LATE
  12    LA13    50.000 ms  1.000 ms  51.000 ms  13 us  expired
run health: 0 misses, pod load 12.5 %, monitors used 310.0 us
```

`FIRST` is the first violating sample, `MIN` and `MAX` the values the condition read (a GPIO 0 or 1, an ADC in
volts; one per read), and the notes say `slipped` samples (a sample that fell inside a timed step waits for it),
`confirm N`, read errors and gaps. `reaction` is the time from the violating sample to the first effect of
`safe_state`. `run health` is `timing.misses` (a bounded step late past its bound or a hard step off its plan; with
`max_misses` the miss after it is a `timing` fault with `max_misses_exceeded` and fails the run), `timing.load_pct`
(the pod's busy share of the body) and `timing.monitor_ns`. `yield:` shows how often the pod gave the network a tick
and what it answered during the run (`timing.yield`). A `hard lead:` line (`timing.fpga.lead_min_ns`) is the least time
from reaching a hard step to its edge, and `hard steps off their plan:` (`timing.fpga.broken`) appears only when a hard step
missed its plan. `--json` keeps all of it: the result's `monitors`, `safe_state`, `link` and `max_duration`, and in
`timing` the `misses`, `max_misses`, `load_pct`, `monitor_ns`, `yields`, `yield` and in `fpga` `lead_min_ns`,
`lead_min_step` and `broken`. The `safe_state` steps are in `steps` with `sec` `safe_state`.

The CLI sends the compiled program's `prog_hash` with the run: the pod holds one program for every client, and if the
web app or another connection compiled another one in between, the run is refused (BP0106) and the CLI compiles and runs
once more. The CLI never sends `sequence run` twice for one command.

`Ctrl-C` aborts the run: the pod stops the body, runs the `finally` block and the result is printed.
A second `Ctrl-C` stops waiting. The global `--timeout` is how long the pod lets the run take
(default 60 s, at most 600 s).

Exit code 0: the verdict is passed (the run is done with no failing fault and no failed check). 1: it failed, errored, was inconclusive or was aborted. 2: the
source does not compile, or the pod refuses the program at one of its lines (BP0110, BP0111, BP0112, BP0113, BP0115); the
error is printed as `FILE:LINE:COL: message` and the fix. 3 to 7 as for
any command (BP0105 is 4, busy).

| Flag      | Default | Purpose |
|-----------|---------|---------|
| `--arg`   | (none)  | A parameter of the function as `name=value`, repeatable. The value is JSON when it parses (`3`, `true`, `"text"`), a time with a unit (`1ms`, `250us`, `2s`) is seconds, anything else is text. |
| `--verbose`, `-v` | `false` | Also print the executor's diagnostics: the t0 line, the timing summary (hard and bounded steps, ppm, load), the worst lateness and the truncation note. The default is the table, the faults and one closing line. |
| `--run-timeout` | `60s` | How long the pod lets the run take (up to `10m`); the same as the global `--timeout`. |
| `--json`  | `false` | Print the pod's result as JSON: `ok`, `run_id`, `status`, `value`, `steps` (`i`, `line`, `cmd`, `sec`, `planned_us`, `issued_us`, `end_us`, `late_us`, `ok`, `ran`, and with timing levels `level`, `resource`, `effect_us`, `masked_ns`, `late_ns`, `trigger`, `chained`, `conflict_with`, and for hard steps `fpga_ts`, `ran_bounded`, `guarantee_broken`; a `wait_for` step has `la`, `edge`, `timeout_us`, `measured_us` (the edge), `waited_us`, `seen_late_us`, `fpga_ts`, and the step after it may have `after_edge`), `faults` (a timing fault may have `guarantee_broken` or `max_misses_exceeded`), `checks`, `monitors`, `safe_state`, `link`, `max_duration`, `timing` (`bounded_steps`, `hard_steps`, `fpga` with `clk_hz`, `t0_ts`, `ppm`, `arm_ns`, `status_ns`, `slack_ns`, `prep_ns`, `check_ns`, `gap_ns`, `max_late_us`, `max_late_step`, `max_masked_ns`) and, with the options, `trigger_out`, `mark_steps`, and `t0_source` (`timer` or `start_on`), `start_on` and `t0_edge_fpga_ts`. With `--capture` each step also has `measured_us`, `error_us` and `measured_width_us`, and the result a `verdict`. |
| `--require` | (none) | `bounded`: refuse the run (BP0111, exit 2) when a body step would run best effort; `hard`: when one would run below hard (needs the `sequence_hard` feature, gateware 70 or later). The error names the first one and its line. |
| `--trigger-out` | (none) | A pin (an LA channel number, `LA9` or a wiring name) that gets a 1 us high pulse at t0, for a scope or logic analyzer. When the first bounded step is within about 23 us of t0 the pulse rides in that step's write. |
| `--mark-steps` | (none) | A pin that is driven low before t0 and toggles with every body step (in the same write as a bounded step), and goes low again when the body ends. |
| `--allow-overlap` | `false` | Run steps that collide on one resource anyway and mark the later one (`overlaps step N`), instead of refusing the run (BP0110). A write that would hold interrupts off for over 60 us is always refused. |
| `--start-on` | (none) | Start the run on an edge: `PIN` or `PIN:EDGE`, where PIN is an LA channel number, `LA6` or a wiring name and EDGE is `rising` (default), `falling` or `edge` (either). t0 is that edge. Needs `sequence_wait`; not with `--trigger-out` or `--capture`. |
| `--start-timeout` | `10s` | How long `--start-on` waits for its edge (`500ms`, `30s`; 1 ms to 10 min). No edge in time fails the run (`start_timeout`, verdict `error`) with nothing run. |
| `--safe-state-on` | `emergency` | Which faults run the sequence's `safe_state` block: `emergency` (a monitor with `on_fail="safe_state"`, a lost link, Ctrl-C, the timeout, `max_duration`, `max_misses`) or `any_fault` (every fault that stops the body). Needs `sequence_safety`. |
| `--link-timeout` | `2s` (LAN, USB), `10s` (embeddedci.com) | A polled run's heartbeat (`--link-timeout` makes the run polled): the pod runs `safe_state` and `finally` when no command arrives on the run's connection for this long (`200ms` to `10m`; `0` turns it off). Needs `sequence_safety`; the default is sent only to a pod that has the feature. |
| `--capture` | off | Record the pins during the run and show when each step really happened (see below). `--capture=1,2,READY` names the LA channels (numbers, `laN` or wiring names); alone it uses the pins the program drives, or all 14. |
| `--capture-adc` | (none) | Also record the ADC from this source: `ext`, `cal1`, `cal2` or `current_in`. On its own it records the ADC only. |
| `--capture-rate` | the pod picks | LA sample rate of the capture, for example `12MHz` (24 MHz divided by a whole number, at most 12 MS/s). |
| `--capture-pins` | the pins the program drives | The LA channels to record (numbers, `laN` or wiring names), for example `--capture-pins 1,2,READY`; implies `--capture`. `--capture=LIST` still works. |
| `--capture-file` | (none) | Write the capture to FILE: a VCD of the LA channels; the ADC counts go to `FILE.adc.csv`. (`--save` is the old name.) |

```bash
benchpod sequence run pulse.py::pulse --arg width=1ms
benchpod sequence run boot.py::boot --arg hold=5ms --wiring-profile nucleo --json
benchpod sequence run edge.py::edge --require bounded --trigger-out LA9 --mark-steps LA10
benchpod sequence run pulse.py::pulse --capture --capture-file pulse.vcd
benchpod sequence run after_trigger.py::go --start-on TRIG:falling --start-timeout 30s
```

**Measured runs** (`--capture`, pod firmware with the `sequence_capture` feature): the pod records
the LA channels (and the ADC with `--capture-adc`) on its own clock from 100 us before the start to
1 ms after the last step. The table gets a MEASURED and an ERROR column (measured minus planned,
in microseconds since t0) for `gpio`, `trigger_out` and pulse (`gpio.pulse`, `la_step`) steps whose
pin the CLI can read from the source line (a name from the wiring profile, `"LA5"` or a number; a
pin held in a variable is not measured). A step is matched to the nearest edge of the right
direction within 25 us of its effect (a best-effort step: 50 us before to 2 ms after its start); a
pulse also shows its width. Other steps show `-`. The CLI does no windowed checks (`stays_in`,
`settles_within`); use the Python SDK for those. Reading the samples needs a LAN or USB
connection (not embeddedci.com). A capture the pod cannot arm is refused with BP0112 and the fix.
The memory holds 5.4 ms at 12 MS/s, 49 ms at 4 MS/s and 0.69 s at 3 MS/s; a longer window is cut
and the capture line says `truncated`.

The last line is the verdict: `passed`, `failed` (a fault of the device under test or a failed
`check`), `error` (a fault of the bench: a step the pod could not run) or `inconclusive` (the run
stopped early with no failing fault). `timing`, `capture` and `unsplit` faults are warnings and do not
fail the run. Exit code 0 is a `passed` verdict.

**Choosing the function.** `::FUNCTION` may be left out when the file has exactly one function decorated with
`@on_pod` (also `@on_pod(...)` and `@benchpod.on_pod`): `benchpod sequence run pulse.py`. With none or several the
command exits 2 and lists them; name one as `FILE.py::FUNCTION`.

**Calling functions** (pod firmware with `sequence_calls`). A sequence may call other functions of the same file (or imported from a module next to it), with
the pod first: `pulse(bp, "A")` as a statement, `v = settle(bp)` or `return settle(bp)`. The CLI sends the functions
the sequence calls (and the ones they call) before it, as one source, and keeps every function on its own file
line, so the steps table, errors and faults name the file line of the function the step is in.

```python
def pulse(bp, pin, width=10 * us):
    bp.gpio(pin).high()
    sleep(width)
    bp.gpio(pin).low()

@on_pod
def boot(bp, n=3):
    for i in range(n):
        pulse(bp, "STROBE", width=50 * us)
```

Each call is copied where it is written, so it costs nothing at run time. Define the called functions above the
sequence, or import them from a module next to the file (`from rigs import pulse`, then `pulse(bp, "A")`; the
module is found in the file's folder, `.rigs` and `pkg.rigs` work too, and a helper is imported under its own
name, not `as` another). Helpers from another file go first in the source, and the CLI keeps a map from the pod's
line numbers to the files: errors, the steps table, faults, checks and prints show `rigs.py:12` for a line of the
helper (`--json` result lines count lines of the program text); recursion, a call inside an expression, `monitor`/`with task` in a called function, more than 8 functions
or calls more than 3 deep are refused (exit 2, with the pod's own message and line). A pod without the feature gets
a "update the pod" message (exit 7) before anything is sent.

**Printing** (pod firmware with `sequence_print`). `print(...)` or `log(...)` in a sequence records a line in the result
with its time (up to 8 values, 4 of them numbers; allowed in `setup()`, the body, tasks, called functions and
`finally`, not in `safe_state()`). The run prints each as `print FILE:LINE: TIME [SECTION] text` after the checks, and
`--json` has `prints` and `prints_dropped` (the pod keeps 64 lines a run).

### `benchpod sequence check FILE.py[::FUNCTION]`

Compile the function and print its steps and parameters, or the error as `FILE:LINE:COL: message` with the fix
(exit code 2). No pod, no connection and no login: the compiler is the pod's own, built into this program as
WebAssembly, so what compiles here compiles on the pod. With `--pod` the connected pod does the compile instead (a
dry run; no pin moves and the pod keeps no program).

| Flag     | Default | Purpose |
|----------|---------|---------|
| `--json` | `false` | Print `{"ok":true,"steps":N,"params":[...]}`, or for an error `{"ok":false,"code","line","col","message","fix"}`. |
| `--pod`  | `false` | Ask the connected pod to compile instead of compiling here (adds `prog_bytes` to the answer and checks the pod's firmware has what the function uses). |

### `benchpod sequence show FILE.seq.json.gz`

Print a saved run the way `seq run` printed it live: the steps table, the tasks, monitors, safe state
and run health, the faults with their file lines, the checks and the verdict. The file is a run the
Python SDK saved (`SequenceResult.save()`, or the `seq/<n>-<name>.seq.json.gz` files a pytest run
folder keeps; plain `.json` of the same document works too). It reads the file only: no pod, no
connection and no login, so it works on a laptop with nothing attached. Fault lines name the source
file the program came from, as the SDK saved it.

Times follow `seq run`: microseconds since the start of the section. A run with a capture (measured
steps) also gets the MEASURED and ERROR columns. The verdict line is the default policy's verdict
for the saved result; when the file records another one (a project that turned a fault into a
warning), a `recorded verdict:` line follows it. A retried run says how many earlier attempts the
file holds. The exit code is 0 for any readable file, whatever the run's verdict.

| Flag     | Default | Purpose |
|----------|---------|---------|
| `--json` | `false` | Print the saved document (decompressed) as JSON, unchanged. |

For an HTML report of a whole pytest session, see the Python SDK's `--benchpod-html` option.

### `benchpod sensor`

Emulate sensors for the DUT (pod firmware with the `sensors` capability; older firmware
gets "this pod's firmware is too old for sensor emulation; update the firmware"). The pod
plays I2C, SPI and UART sensors on LA channels and analog sensors on its analog outputs,
from a **definition** in YAML or JSON (the format of the public sensor library,
[github.com/embeddedci-com/benchpod-sensors](https://github.com/embeddedci-com/benchpod-sensors),
`docs/format.md`). Up to 4 I2C sensors (on one bus or several), 1 SPI sensor, 1 UART
sensor and 2 analog sensors (one per analog output) run at once, each an instance with a
name (1 to 16 characters of `a-z`, `0-9` and `_`; the definition's `name` by default, so
a longer definition name needs `--instance`). I2C, SPI and UART sensors run on the pod's
emulation FPGA image, which the first one loads (about 2 s); it stays loaded after
`benchpod sensor stop` until `benchpod sensor image` switches it. From gateware v65 that image has
no SWD, JTAG, SPI master or I2C master, so `flash`, `spi-flash`, `i2c start` and `expansion`
switch the pod to the loop image first (about 3 s), or stop with an error while sensors run:
run `benchpod sensor stop` first, or flash before `benchpod sensor start`. The pod's limits: UART
8N1 only, no data-ready pin on the SPI target, one FIFO sensor at a time, conversion and
command times of at most 65.535 ms (4 distinct ones per I2C sensor), no `excitation: adc`
yet, `bus_stuck` of at most 1 s. A sensor keeps running after the command that started it, until
`benchpod sensor stop`, a reboot or a firmware update. The pod commands work over the
network and through embeddedci.com; `library`, `export` and an offline `validate` need no
pod.

A definition argument is a file (`.yaml`, `.yml` or `.json`), `-` for stdin, or the name
of a library entry (`bme280`). YAML is read with the YAML 1.2 rules: only `true` and
`false` are booleans, so a key such as `on:` stays the word "on".

**The sensor library.** This CLI pins a library version (0.1.0) and carries its files, so
the default works offline and never changes under a script. Pick another version, or
`latest`, with `--version`, the `BENCHPOD_SENSOR_LIBRARY` environment variable, or
`sensor_library` in `config.json` (`benchpod sensor library --version latest --save`), in
that order. Other versions are downloaded once from the library's GitHub release and
cached per version under the user cache directory (`<cache>/embeddedci/benchpod-sensors`,
moved with `BENCHPOD_SENSOR_CACHE`; the Python SDK uses the same cache). Without a
network the cache serves, then the built-in version, with a warning.

```bash
benchpod la pull 1 up && benchpod la pull 2 up          # I2C needs pull-ups
benchpod sensor start bme280 --pin sda=2 --pin scl=1 --set temperature_c=22.5
benchpod sensor set bme280 temperature_c=40
benchpod sensor fault bme280 no_response --duration 2s
benchpod sensor status
benchpod sensor stop
```

### `benchpod sensor library`

List the library's definitions and stimuli (name, kind, label) and the version in use.

| Flag        | Default | Purpose                                                                 |
|-------------|---------|-------------------------------------------------------------------------|
| `--version` | (none)  | Library version: `latest`, a release such as `0.2.0`, or `default` (the pinned one). |
| `--save`    | `false` | Save `--version` in `config.json` (`sensor_library`) for the CLI and the Python SDK; `default` clears it. |
| `--offline` | `false` | Do not download: use the cache or the built-in version.                 |

### `benchpod sensor export <name>`

Write a library definition (YAML, as stored) to stdout or a file: a starting point for
your own part.

| Flag              | Default | Purpose                                                       |
|-------------------|---------|---------------------------------------------------------------|
| `--out`, `-o`     | (stdout) | Write to this file.                                          |
| `--version`       | (none)  | Library version (default: the pinned one, or the saved one).  |
| `--format-doc`    | `false` | Write the library's format reference (`docs/format.md`) instead. |

```bash
benchpod sensor export bmp280 -o sensors/my_baro.yaml
```

### `benchpod sensor validate <file|name>`

Check a definition. The header (`format: 1`, `kind`, `name`, `params`, at most 32 KB of
JSON) is checked here; with a pod connection (`--connection` or the saved one) the pod
then compiles it without keeping it (a dry-run `sensor_define`) and reports the params,
or the error with its place, for example `registers[4].s16be: unknown name 'ax' at 17`.

| Flag        | Default | Purpose                                              |
|-------------|---------|------------------------------------------------------|
| `--version` | (none)  | Library version for a library name.                  |
| `--offline` | `false` | Check the header only, even with a pod connection.   |

### `benchpod sensor start <file|name>`

Upload a definition (in chunks small enough for a cloud command) and start it. Set the
LA voltage first, and the pull-ups for I2C. I2C, SPI and UART sensors run on the pod's
emulation FPGA image, which it loads when another runs (about a second); the DAC control
loop and deep DAC replay are unavailable meanwhile. Starting an instance that runs
replaces it. It prints the params `sensor set` takes.

| Flag         | Default | Purpose |
|--------------|---------|---------|
| `--pin`      | (none)  | `role=channel`, repeatable. I2C `sda`, `scl` (default: the wiring profile's `i2c_sda`/`i2c_scl`) and `drdy`; SPI `sclk`, `mosi`, `miso`, `cs` (default: the profile's `spi_*`; the emulated SPI target has no data-ready pin); UART `tx` (pod to DUT RX) and `rx`; analog `output=dac` (default) or `output=current`. A channel is `1`-`14` or `la1`-`la14`; another word is a name in the pod's wiring profile (a role such as `i2c_sda` or a signal such as `DRDY`), resolved to its channel here. |
| `--instance` | (the definition's name) | Instance name, 1 to 16 characters of `a-z`, `0-9` and `_`. |
| `--addr`     | (none)  | I2C: the definition's address or one of its `alt_addresses` (`0x77`). |
| `--set`      | (none)  | Initial value as `key=number`, repeatable. |
| `--baud`     | `0` (the definition's) | UART: override the baud rate. |
| `--version`  | (none)  | Library version for a library name. |

```bash
benchpod sensor start gps_nmea --instance gps --pin tx=9 --set lat_deg=50.85 --set lon_deg=4.35
benchpod sensor start sensors/my_adc.yaml --pin sda=2 --pin scl=1 --addr 0x49
```

### `benchpod sensor set <instance> <key=value>...`

Change what a running sensor reports; the DUT sees it on its next read or message. The
pod refuses a value outside its param's range and names the range. No flags.

### `benchpod sensor stimulus`

A stimulus plays sensor values (and faults) over time; one is loaded at a time and it may
drive several instances (`env.temperature_c`, or `temperature_c` when one runs).

### `benchpod sensor stimulus load <file>`

Upload a stimulus, replacing the loaded one. A `data` segment's `file:` (CSV `t,value`,
relative to the stimulus file) is sent inline. No flags.

### `benchpod sensor stimulus start`

Play the loaded stimulus. It ends after its last segment (signals hold their last value)
unless it has `repeat: true`.

| Flag   | Default | Purpose                                         |
|--------|---------|-------------------------------------------------|
| `--at` | `0s`    | Start this far into the stimulus, e.g. `12.5s`. |

### `benchpod sensor stimulus stop`

Stop the stimulus; the values stay where it left them. No flags.

### `benchpod sensor fault <instance> <type|clear>`

Make a running sensor misbehave now: `stuck`, `offset`, `gain`, `no_response`, `corrupt`,
`bus_stuck`, `garbage`, `drop`, `baud_error`, `open` or `short` (see the format's faults
section). `clear` ends its faults.

| Flag         | Default | Purpose |
|--------------|---------|---------|
| `--duration` | `0s` (until cleared) | How long the fault lasts, e.g. `2s`. |
| `--param`    | (none)  | The param a `stuck`, `offset` or `gain` fault applies to. |
| `--value`    | (none)  | `offset` or `gain` amount, `drop` probability, `baud_error` percent, or a `stuck`/`open`/`short` value. |
| `--register` | (none)  | `corrupt`: the register (`0xF9`). |
| `--mask`     | (none)  | `corrupt`: the XOR mask (`0x01`). |
| `--rate`     | (none)  | `garbage`: bytes per second (the pod's default is 100). |

### `benchpod sensor stop [instance]`

Stop an instance, or every one when none is named: the pod releases its pins and forgets
the definition, and the command prints the names it stopped. The emulation FPGA image stays
loaded. No flags.

### `benchpod sensor status`

The running sensors (slot, pins, address, values, faults with the time left, bus counters
such as `writes` and `last_write`), the stimulus and the FPGA image. A long list comes from
the pod in pages; this reads them all.

| Flag     | Default | Purpose                          |
|----------|---------|----------------------------------|
| `--json` | `false` | Print the pod's reply as JSON.   |

### `benchpod sensor image [loop|deep|emulation]`

Without an argument, show the FPGA image the pod runs; with one, switch to it (2 to 3 s):
`loop` (the closed-loop DAC), `deep` (deep DAC replay) or `emulation` (the I2C, SPI and
UART sensors, gateware v54+). The pod never switches back by itself, so after
`benchpod sensor stop`, `benchpod sensor image loop` brings the control loop back; it
refuses to leave the emulation image while I2C, SPI or UART sensors run. From gateware v65 the
emulation image has no SWD, JTAG, SPI master or I2C master (see
[`benchpod sensor`](#benchpod-sensor)); the commands that need one switch to the loop image
by themselves. No flags.

```bash
benchpod sensor image          # The pod on ... runs the emulation FPGA image (image 2, gateware v54)
benchpod sensor stop && benchpod sensor image loop
```

### `benchpod la`

Logic-analyzer pin control: the bank voltage, pull-ups, step pulses, the pin list and
pin directions. Pins are `1`-`14` or `la1`-`la14`. All of them work over the network and through
embeddedci.com; `la voltage` also works over USB.

### `benchpod la voltage [VOLTAGE]`

Show or set the LA bank's I/O voltage, which must match the DUT's: `1.8V` or `3.3V`
(also `1800mV` or `3.3`: a bare number is volts), or `5V` on a pod with the digital board v4
([5 V I/O](https://embeddedci.com/docs/benchpod-targets/5v-rs485#5v-io): the I/O reference (VREF OUT, J1 pin 21)
goes to 5 V, and the output then shows VREF OUT). Leave it out to show the setting. The pod refuses
LA capture, UART, SWD flash, pull-ups and sensor emulation until it is set;
1.8 V needs a v3 pod, and the pod refuses a change while an LA pin is in use. Works
over the network, over USB and through embeddedci.com.

| Flag | Meaning |
|---|---|
| `--vref pod` | J1 pin 21 is VREF OUT only. Do not connect a DUT supply. |

The pod forgets the voltage on a restart. When this machine is signed in
(`benchpod login` or `BENCHPOD_API_KEY`) and the pod is registered to that account, setting it over the
network or an `embeddedci:` connection also saves it to the pod's wiring profile on
embeddedci.com (only `la_mv` changes), which the server applies on every connect.
A failed save is a warning; the pod setting still stands. Over USB it is set on the
pod only.

### `benchpod la pull`

`benchpod la pull PIN up|down|off`: pull an LA pin up or down, or switch its pull
resistor off. `PIN` is 1-14 (or `la1`). The pod picks the resistor and reports its
value (`ohms`), what the pin does now (`state`) and the directions it can pull
(`dirs`). Which pins have one depends on the board: today LA1-LA6 pull up, LA7/LA8
pull down and LA9-LA14 have none. Another direction is refused with BP0024 ("LA7
supports pull-down only on this board"), and `up` or `down` on a pin without a
resistor with BP0023; `off` works on every pin. The pull-ups pull to the LA bank
voltage, 1.8 V or 3.3 V (firmware 3.10.12 and older refuses them at 1.8 V). Firmware before the `la_pull_dir` feature only takes on/off:
the CLI then sends that and checks the direction itself. No flags.

```bash
benchpod la pull 1 up
benchpod la pull 7 down
benchpod la pull 7 off
```

### `benchpod la status [PIN]`

Report the pull state of one pin, or the bitmask of the engaged ones. No flags.

### `benchpod la step`

Pulse an LA pin N times, for step/dir stepper drivers. The FPGA times the train.

| Flag          | Default | Purpose                                                      |
|---------------|---------|--------------------------------------------------------------|
| `--la`        | (required) | LA pin to pulse, e.g. `6` or `la6`.                       |
| `--steps`     | (required) | Number of pulses, positive.                               |
| `--delay`     | (required) | High and low half-period, e.g. `50us` or `1ms`.           |
| `--dir-la`    | (none)  | Direction pin, driven before stepping.                       |
| `--direction` | `0`     | Level for `--dir-la`: `0` or `1`.                            |

### `benchpod la pins [PINS]`

List all 14 LA pins, or only PINS (a pin, a list or a range: `9`, `9,10`, `9-12`,
`la9`, or a name from the pod's wiring profile): what each one is used for (and by whom), its GPIO mode and
level, its live level, its pull resistor, its direction (see `la dir`) and its
warnings. A warning line follows the table for each pin that has one: a pull-up on
under a push-pull output (it only costs current), or a pin driven high or pulled up
while the pod's target power is off (that powers an unpowered DUT through its pins;
ignore it when the DUT has its own supply). Directions and warnings need gateware v55
or later; older pods show every pin as `unknown`. A list too large for one cloud reply
(a long sensor instance name on every pin) is read in parts by itself: in pages on firmware
after 4.0.0 (`la_pins_paged`), else in two halves (firmware after 3.10.12; older firmware
answers "reply too large" then).

| Flag     | Default | Purpose                          |
|----------|---------|----------------------------------|
| `--json` | off     | Print the pod's reply as JSON.   |

### `benchpod la dir [PINS DIR]`

Tell the pod which way each pin's DUT signal goes, so it never drives against the
DUT. `DIR` is `dut_input`, `dut_output`, `bidir` or `unknown` (the default after a
restart). `PINS` is a pin, a list or a range (`9`, `9,10`, `9-12`, `la9`), a name from
the pod's wiring profile (`uart_rx`, `DRDY`), or `all`. On a pin wired to a DUT
output the pod refuses every push-pull driver: a GPIO output, UART TX, the SPI clock,
data out and chip select, SWD, step pulses and an emulated sensor's outputs. Open
drain, I2C and inputs stay allowed. A pin that is driven cannot be marked `dut_output`
until it is released. With no arguments it lists every pin. Prints the pins it
changed, in the `la pins` table. Needs gateware v55 or later. No flags.

```bash
benchpod la dir 9,10 dut_output
benchpod la dir
```

### `benchpod i2c`

The pod as an I2C master on any two LA pins (gateware v55 and later): read and write
registers of a chip on the DUT's board, or scan the bus. `i2c start` opens the
session and it stays open across runs until `i2c stop`. SWD, SPI and I2C sessions
exclude each other. Bytes are hex in and hex out. All of them work over the network
and through embeddedci.com. A pod with older firmware answers with the update it
needs (`benchpod flash-self`).

```bash
benchpod la pull 1 up
benchpod la pull 2 up
benchpod i2c start --sda 1 --scl 2 --hz 400000
benchpod i2c scan                          # 0x48 0x76
benchpod i2c xfer 0x48 --write 0d --read 2 # 01 17
benchpod i2c stop
```

### `benchpod i2c start`

Claim two LA pins as an I2C master. From gateware v65 the emulation FPGA image has no I2C
master: with no digital sensor running the pod is switched to the loop image first (about 3 s);
with one running the command fails, so run `benchpod sensor stop` first. Pins are `1`-`14` (or `la1`) or names from the
pod's wiring profile; the ones you leave out are its `i2c_sda` and `i2c_scl`. The bus
needs pull-ups: with `--pullups pod` both pins must be LA1-LA6 with their pull-up on
(`benchpod la pull 1 up`; at a 1.8 V LA bank that needs firmware newer than 3.10.12). The pod never switches a
pull-up by itself. Prints the pins and the rate the pod uses: 400 kHz runs at about
364 kHz, 1 MHz at about 923 kHz, and slow edges (weak pull-ups, long wires) make it a
bit slower again, never faster.

| Flag        | Default | Purpose                                                             |
|-------------|---------|---------------------------------------------------------------------|
| `--sda`     | (profile `i2c_sda`, else required) | LA pin for SDA, 1-14 or a wiring name.   |
| `--scl`     | (profile `i2c_scl`, else required) | LA pin for SCL, 1-14 or a wiring name.   |
| `--hz`      | `100000` | SCL rate in Hz, 10000 to 1000000.                                  |
| `--pullups` | `pod`   | `pod` (the pod's pull-ups on LA1-LA6) or `external` (the board's).  |

### `benchpod i2c xfer <addr>`

Write, read, or write then read one device. `addr` is the 7-bit address (`0x48`,
`48h` or `72`). `--write` bytes go out after the address; then, after a repeated
START, `--read` bytes come back (the last one NACKed). With neither it probes the
address. Prints the bytes read as hex (`01 17`), or `0x48: ack` when nothing was
read. A byte that is not acknowledged is an error that says which: the address, a
written byte, or the read.

| Flag      | Default | Purpose                                                        |
|-----------|---------|----------------------------------------------------------------|
| `--write` | (none)  | Bytes to write, up to 128, hex: `0d`, `"0d 1f"` or `0x0d1f`.   |
| `--read`  | `0`     | Bytes to read after the write, 0 to 248.                       |

### `benchpod i2c scan`

Probe each address and print the ones that acknowledge, in hex (`0x48 0x76`).

| Flag     | Default | Purpose                  |
|----------|---------|--------------------------|
| `--from` | `0x08`  | First address to probe.  |
| `--to`   | `0x77`  | Last address to probe.   |

### `benchpod i2c status`

Show the session's pins, rate and pull-ups, or that there is none. No flags.

### `benchpod i2c stop`

End the session and release both pins. No flags.

### `benchpod expansion [chip]`

GPIO expander boards: off-the-shelf I2C and SPI breakouts that add GPIOs on 2 to 5 LA
pins. The Python SDK (`bp.expansion`) and the MCP server's `expansion` tool attach and drive
them, with the pins named `EXT1`..`EXTn`. Without a chip, this lists the chips they drive:
bus, LA pins used, pins gained, LA voltage and directions. With an I2C chip, it reads every
pin of it through the pod's I2C master and prints its direction and live level, named as the
SDK names them. It only reads; nothing on the chip changes. An MCP23017 is read with the
register layout it has after power-up.

An open `benchpod i2c start` session is used as it is. Otherwise the command (on gateware v65
and later, after switching the pod from the emulation image to the loop image, or failing
while sensors run) opens one on
`--sda` and `--scl` (default: the wiring profile's `i2c_sda` and `i2c_scl`) and closes it
afterwards; with `--pullups pod` the pull-ups must be on (`benchpod la pull 1 up`). SPI
expanders (MCP23S17, 74HC595, 74HC165) are not read by the CLI: use the SDK or the MCP server.

```bash
benchpod expansion                                     # the chip list
benchpod expansion tca9555 --addr 0x20 --sda 1 --scl 2
benchpod expansion mcp23017 --addr 0x20,0x21 --pullups external --json
```

**INA current monitors (µA currents).** The pod's own current monitors step about 125 µA, too coarse
for a sleep current. Put a shunt in series between the pod's target-power output and the DUT and an INA
breakout across it (IN+ on the supply side; IN- and the bus pin on the DUT side), and give the chip
(`ina226`, `ina228`, `ina238`, `ina219`, `ina260`, `ina3221`) and `--shunt` in ohms. The command probes
the chip (manufacturer and die ID where it has them), resets and configures it for continuous
conversion, and prints the current through the shunt, the bus voltage and the power; `--seconds N`
measures for N seconds and prints the mean, minimum and maximum. With 10 ohm an INA226 resolves
0.25 µA up to about 8 mA. The LA voltage must be 3.3 V or 5 V (the chips do not run at 1.8 V). The SDK
(`bp.expansion("ina226", shunt_ohm=10)` with `measure_power(monitor=True)`, or `monitor="<name>"` with several) and the MCP server's
`expansion` tool keep the monitor attached; the CLI resets and reads it once per run and leaves it
running.

```bash
benchpod expansion ina226 --shunt 10 --sda 1 --scl 2
benchpod expansion ina228 --shunt 10 --max-current 0.001 --seconds 5 --json
```

**Monitors in the wiring profile.** The profile's optional `monitors` key (at most 8 entries) describes
the INA breakouts on the bench, so the command needs no flags. `benchpod expansion <chip>` takes what
the flags leave out from the entries whose `chip` matches: with `--addr` the entry at that address,
without it every matching entry (each one is read). Explicit flags win. The entry's `name` is printed
next to the chip (and is `name` in the JSON); without one it is `chip@0xAA` (ina3221: `.channel`
appended). `--shunt` is only required when no entry supplies `shunt_ohm`. `benchpod wiring save`
checks the key: `chip` and `addr` (a number, 64 is 0x40) are required; `shunt_ohm` is required
except for the ina260; `channel` is for the ina3221 (1-3); `sda`/`scl` (LA 1-14, default the profile's
`i2c_sda`/`i2c_scl`) must be the same pair for all monitors; `averaging`, `conversion_time` (seconds,
at most 0.01) and `max_current` (amps) are optional; (`addr`, `channel`) and names are unique.

```json
"monitors": [
  {"chip": "ina226", "addr": 64, "shunt_ohm": 10.0, "name": "dut", "sda": 13, "scl": 14,
   "averaging": 16, "conversion_time": 0.0011, "max_current": 0.001}
]
```

```bash
benchpod expansion ina226                  # reads every ina226 entry of the profile
benchpod expansion ina226 --addr 0x40 --seconds 5
```

| Flag        | Default | Purpose                                                             |
|-------------|---------|---------------------------------------------------------------------|
| `--addr`    | (the chip's first address) | The 7-bit address, or several for chips on one bus: `0x20,0x21`. |
| `--sda`     | (profile `i2c_sda`) | LA pin for SDA when no I2C session is open.             |
| `--scl`     | (profile `i2c_scl`) | LA pin for SCL when no I2C session is open.             |
| `--hz`      | (the chip's limit) | SCL rate when a session is opened: 400 kHz, or 100 kHz for the PCF8574. |
| `--pullups` | `pod`   | `pod` (the pod's pull-ups on LA1-LA6) or `external` (the breakout's). |
| `--json`    | `false` | Print JSON.                                                         |
| `--shunt`   | (required for INA chips) | INA monitors: the shunt resistor in ohms (the INA260 has its own 2 mohm). |
| `--channel` | `1`     | ina3221: channel 1-3.                                               |
| `--seconds` | `0`     | INA monitors: measure this long (mean, min, max); 0 is one reading. |
| `--averaging` | `16`  | INA monitors: conversions averaged per result: 1, 4, 16, 64, 128, 256, 512 or 1024 (ina219: 1-128). |
| `--conversion-time` | `1.1ms` | INA monitors: per shunt and bus conversion, the nearest the chip has (50µs to 8.2ms). |
| `--max-current` | (chip default) | INA monitors: largest current in amps (`0.001`): ina219, ina228 and ina238 pick the narrowest range covering it. |

### `benchpod flash`

Flash an SWD target wired to the pod, through host-side OpenOCD and the pod's
CMSIS-DAP backend (network or USB). From gateware v65 SWD and JTAG are not in the emulation
FPGA image: on a pod running sensors `flash` switches it to the loop image (about 3 s), or fails
while sensors run (`benchpod sensor stop` first, or flash before `benchpod sensor start`). See
[Flashing: CMSIS-DAP](#flashing-cmsis-dap). Over the network and embeddedci.com,
`--swclk`, `--swdio`, `--nreset` and `--target` default to the pod's wiring profile (see
[One wiring profile](#one-wiring-profile)).

`--build`, `--repo` and `--ref` flash a build uploaded to embeddedci.com (the
`upload-artifact` GitHub action or the pytest `build_report` fixture) instead of a
`--file`. Over embeddedci.com (`--connection embeddedci:<pod>`) embeddedci.com runs
OpenOCD, so nothing needs installing here; on the network or USB the file is downloaded
and flashed by the local OpenOCD. Both need `benchpod login` or `BENCHPOD_API_KEY`.

```bash
benchpod flash --connection embeddedci:bench-1 --repo acme/firmware --ref main
benchpod flash --build 3f9c2a1e-... --target-power 5v
```

Without `--artifact` the build's `.elf` is flashed, else its `.hex`, else its `.bin`.
An omitted `--target` falls back to the target the build recorded. A flash run by
embeddedci.com always verifies and resets: `--no-verify`, `--no-reset`,
`--keep-reset-init`, `--openocd`, `-c` and `--openocd-arg` only apply to a local run.

| Flag                       | Default | Purpose                                                                 |
|----------------------------|---------|-------------------------------------------------------------------------|
| `--swclk`                  | (profile `swd_swclk`, else required) | LA pin for SWCLK, 1-14 (`1` or `la1`).     |
| `--swdio`                  | (profile `swd_swdio`, else required) | LA pin for SWDIO, 1-14.                    |
| `--tck`, `--tms`, `--tdi`, `--tdo` | (profile `jtag_tck`, `jtag_tms`, `jtag_tdi`, `jtag_tdo`) | LA pins for JTAG, 1-14. When all four are known, flash can use JTAG (see JTAG targets below). |
| `--trst`                   | (profile `jtag_trst`, else not wired) | LA pin for JTAG nTRST (optional).                          |
| `--target`                 | (profile `swd_target`, else none) | OpenOCD target config, passed as `-f`, e.g. `target/stm32f1x.cfg`. |
| `--file`                   | (none)  | Firmware image to flash, used with `--target`.                          |
| `--build`                  | (none)  | Flash a build uploaded to embeddedci.com instead of `--file`: its build id (the upload's `build_id`), or `latest` for the newest one matching `--repo`/`--ref`. |
| `--repo`                   | (none)  | With `--build`: the GitHub repository of the uploaded build, `owner/name`. |
| `--ref`                    | (none)  | With `--build`: its branch or tag, e.g. `main`.                         |
| `--artifact`               | (`.elf`, `.hex`, then `.bin`) | With `--build`: the file to flash when the build holds several. |
| `--server-side`            | (on over embeddedci.com) | With `--build`: embeddedci.com runs OpenOCD. `--server-side=false` downloads the file and flashes it here (the default on the network and USB). |
| `--load-address`           | (none)  | Load address for a raw `.bin` image.                                    |
| `--nreset`                 | (profile `swd_nreset`, else off) | The target's NRST is wired to the pod's reset pin (DUT header J1 pin 22); turns on connect-under-reset. `--nreset=false` overrides the profile. |
| `--no-connect-under-reset` | off     | Do not hold the target in reset while connecting.                       |
| `--no-verify`              | off     | Do not verify after programming.                                        |
| `--no-reset`               | off     | Do not reset the target after programming.                              |
| `--keep-reset-init`        | off     | Keep the target config's reset-init clock boost (cleared by default because it glitches the link). |
| `--target-power`           | (none)  | Switch a target power supply on first: `5v` (the pod's 5 V), `external`, or on a BenchPod v4 `3v3` or `1v8`. `1`, `2` and `internal` still work but warn. Server-side flashes take `5v` and `external` only. |
| `--openocd`                | (`PATH`) | Path to the `openocd` binary.                                          |
| `--command`, `-c`          | (none)  | Extra OpenOCD command, repeatable, appended last.                       |
| `--openocd-arg`            | (none)  | Extra raw OpenOCD argument, repeatable, appended last.                  |
| `--rx`                     | (profile `uart_rx`) | ESP32: LA pin on the target's TXD0.                         |
| `--tx`                     | (profile `uart_tx`) | ESP32: LA pin on the target's RXD0.                         |
| `--boot`                   | (profile signal `BOOT`, `IO0` or `IO9`) | ESP32: LA pin on the target's IO0 (IO9 on the C3/C6), driven open-drain. |
| `--device`                 | (found from the chip's ID) | `avr-updi`, `pic`, `efm8`, `attiny-tpi`, `xmega`, `msp430`: the chip, for example `ATtiny1616` or `MSP430FR2433`; checked against the ID the chip answers. |
| `--clk`                    | (profile signal `ICSPCLK`, `C2CK`, `TPICLK`, `PDI_CLK` or `SBWTCK` / `TEST`, else `swd_swclk`) | Those targets: LA pin on the chip's clock line. |
| `--data`                   | (profile signal `UPDI`, `ICSPDAT`, `C2D`, `TPIDATA`, `PDI_DATA` or `SBWTDIO` / `RST`, else `swd_swdio`) | Those targets: LA pin on the chip's data line. |
| `--reset`                  | (profile signal `MCLR` or `RESET`, else `nrst`) | `pic` and `attiny-tpi`: `nrst` (the pod's reset pin; `--nreset` says the same) or the LA pin on the chip's MCLR or RESET. |
| `--erase`                  | `chip` | Those targets: `chip` (before the first write when the image has flash; also unlocks a locked chip), `page` (only the pages written; the TPI chips erase their whole code section) or `none`. |
| `--info`                   | off     | Those targets: only enter programming mode and read the chip ID; nothing is written. |

Pass `--target` (with `--file` or `--build`) or at least one `-c`/`--openocd-arg`.

#### JTAG targets

The pod's probe also speaks JTAG (firmware with the `jtag` feature, gateware 61 or newer; the
emulation FPGA image has no JTAG before gateware 65; from 65 `flash` switches the pod to the loop image
itself, or stops with an error while sensors run). There is no transport flag. `flash` picks the port in this order:

1. Pin flags win. At least one of `--tck`, `--tms`, `--tdi`, `--tdo`, `--trst` and no
   `--swclk`/`--swdio` means JTAG (the missing JTAG pins come from the wiring profile; if the set
   is still incomplete, `flash` stops with a usage error). `--swclk` or `--swdio` and no JTAG
   flag means SWD. With both kinds of flags, or neither, go on to step 2.
2. The wiring profile's optional `debug_port` field, `"swd"` or `"jtag"` (absent or null means
   automatic). If that port's pins are incomplete, `flash` fails and names the missing profile
   fields, for example `debug_port is jtag but jtag_tdo is not set`. `benchpod wiring save`
   rejects any other value.
3. Automatic: JTAG when all four JTAG pins are known (`jtag_tck`, `jtag_tms`, `jtag_tdi`,
   `jtag_tdo` in the profile; `jtag_trst` is optional) and either no SWD pins are known or the
   target is JTAG-only: an OpenOCD target named `esp32`, `esp32s2`, `gd32vf103`, `fe310` or
   `k210`, or one starting with `riscv`. Otherwise SWD, so a profile with both pin sets and no
   `debug_port` keeps flashing ARM parts over SWD.

The log line `flash: JTAG (...)` or `flash: SWD (...)` says which step chose the port. Set
`"debug_port": "jtag"` on a board with both pin sets to flash it over JTAG without flags. OpenOCD then runs
with `transport select jtag`. TCK, TMS, TDI and TDO must reach the target's pins, with a common
ground. A profile may share pins between the two sets only as `jtag_tck` = `swd_swclk` and
`jtag_tms` = `swd_swdio`. A pod without the JTAG feature is refused before the probe is armed.

```bash
benchpod flash --tck 1 --tms 2 --tdi 3 --tdo 4 --target target/riscv.cfg --file app.elf
```

#### ESP32 targets

With `--target esp32` (or `esp32s2`, `esp32s3`, `esp32c3`, `esp32c6`, ...) the pod flashes an
ESP32-family target through the chip's UART ROM bootloader instead of SWD, the way esptool does:
no OpenOCD, no esptool, no USB cable to the target. The usual flags keep their meaning: `--file`
is a `.bin` (written at `--load-address`, default 0) or an ESP-IDF `build/flasher_args.json`,
`--nreset` says EN is on the pod's reset pin (DUT header J1 pin 22), and `--no-reset` leaves the
target in its loader. Only `--rx` (the target's TXD0), `--tx` (RXD0) and `--boot` (IO0, IO9 on the
C3/C6) are new. Wire GND too; 3.3 V I/O.

```bash
benchpod flash --target esp32s3 --file build/flasher_args.json --boot 6 --nreset
benchpod flash --target esp32 --file build/app.bin --load-address 0x10000 --rx 3 --tx 4 --boot la6 --nreset
```

Each region is uploaded into the pod, written at 460800 baud and checked against the chip's MD5;
at the end the target is reset into the new image. EN may also be a wiring-profile signal named
`EN`. Needs the pod's network (its address, or `usb` with USB networking) and firmware with the
`esp_flash` command. Over embeddedci.com use the Python SDK (`bp.flash(target="esp32", ...)`) or
the MCP server.

#### Chips without SWD or a bootloader (AVR, PIC, EFM8, ATtiny TPI, XMEGA, MSP430)

These targets are programmed over the chip's own programming protocol, run by the pod on its LA
pins (firmware with the `prog_flash` feature; the protocols live in the `xip_prog` blob, so run
`benchpod install-blobs` after a firmware update):

| `--target` (aliases)        | Chips                                          | Pins                                   |
|-----------------------------|------------------------------------------------|----------------------------------------|
| `avr-updi` (`updi`)         | tinyAVR 0/1/2, megaAVR 0, AVR DA/DB/DD         | UPDI on `--data`                       |
| `pic`                       | PIC16F1xxx, PIC16F18xxx, PIC18F Q (low-voltage entry) | ICSPCLK `--clk`, ICSPDAT `--data`, MCLR on `--reset` |
| `efm8` (`c2`)               | Silicon Labs EFM8, C8051F                      | C2CK `--clk`, C2D `--data`             |
| `attiny-tpi` (`tpi`)        | ATtiny4/5/9/10/20/40/102/104                   | TPICLK `--clk`, TPIDATA `--data`, RESET on `--reset` |
| `xmega` (`pdi`)             | AVR XMEGA                                      | PDI_CLK `--clk`, PDI_DATA `--data`     |
| `msp430` (`sbw`)            | MSP430 FRAM parts (MSP430FR2433), Spy-Bi-Wire (BenchPod 4.0.6 and later) | TEST (SBWTCK) `--clk`, RST (SBWTDIO) `--data`, no reset pin |

`--file` is an Intel HEX file (`.hex`), an ELF (`.elf`, 32-bit little endian) or a raw `.bin`
written at `--load-address` (default 0, into the flash). A `.hex` or `.elf` from avr-gcc or XC8
already has the EEPROM, fuses, user row and PIC configuration words at their usual addresses.

The pod holds no device tables. The CLI reads the chip's ID first (the pod's `info`), finds the chip
in its device table (`internal/progdev/prog_devices.json`, the same file the Python SDK uses, so the
two always agree), and cuts the image into the chip's memories (flash, EEPROM, fuses or
configuration words, user row or user ID), each written as one job with the chip's page size and
options (for a PIC also `cp_addr`, the code-protect word). `--device` names the chip when its ID is
shared or you want the check; without it the ID decides, and the CLI stops when the ID is not in
the table or fits chips that differ. The ID is also sent as `expect_id`, so the pod stops before it
erases anything on the wrong chip. Every page is read back and compared. Pins come from the flags,
else from wiring-profile signals with the chip's pin names (`UPDI`, `ICSPCLK`, `C2D`, `MCLR` ...),
else from `swd_swclk` and `swd_swdio`. `--info` is the wiring test: it only reads the ID.

A data line on an LA channel without a pull-up floats when released (on v3 boards only LA1-LA6 can pull up; LA9-LA14 have no resistor). Newer firmware then sends a warning, which the CLI prints to stderr as `warning: <text> (<code>)` once per job, in `flash` and in `detect` (`detect --json` has `warning` and `warning_code`). Use a channel with a pull-up (`benchpod la pins`) or add a 10k pull-up on the target.

```bash
benchpod flash --target avr-updi --info --data 5                 # read the chip ID only
benchpod flash --target avr-updi --device attiny1614 --data 5 --file build/app.hex
benchpod flash --target pic --clk 3 --data 4 --reset 5 --file app.hex
benchpod flash --target efm8 --clk 3 --data 4 --device EFM8BB10F8G --file app.hex
benchpod flash --target msp430 --clk 3 --data 4 --file app.hex     # TEST on LA3, RST on LA4
```

The CLI refuses a chip the pod's I/O voltage cannot program before anything is written: the
ATtiny4/5/9/10/20/40 program at 5 V only, which the pod's 1.8 and 3.3 V I/O cannot give (use the
board's own 5 V with a level shifter); a PIC chip erase needs the supply above the chip's brown-out
level (about 2.7 V on most parts), else use `--erase page` on an erased chip. If the pod refuses to
drive a pin because the wiring profile marks it as a DUT output (`BP0034`), mark the pin bidirectional
(`benchpod la dir ... bidir`, or `dut_dirs` in the profile) or fix the wiring. Needs the pod's network (its address, or `usb` with USB networking);
over embeddedci.com use the Python SDK or the MCP server.

### `benchpod usb-host [on|off|status]`

Turn the pod's USB host mode on or off, or show the USB device it sees (firmware 4.0.3 and
later; default `status`). In host mode the pod hosts the board's USB port for a while and
reports the device that enumerates: vendor and product ID, strings, speed, how long enumeration
took, the line state and the interfaces. `usb-flash` flashes the board over it. When the time
runs out the pod goes back to being a USB device by itself.

While the pod hosts, it is off the computer's USB (no USB console, no USB network adapter), so
start it over Ethernet, Wi-Fi or `--connection embeddedci:<name>`; over the pod's own USB link
the pod refuses it. A pod without the feature gets "needs firmware 4.0.3".

`on` keeps host mode for the global `--timeout` (default 60 seconds, 1 second to 1 hour).

| Flag     | Default | Purpose                                                              |
|----------|---------|----------------------------------------------------------------------|
| `--port` | `usb_a` on a pod with the USB-A host port (board v4 or later), else `usb_c` | `usb_a`, the USB-A host port (the board's own cable), or `usb_c`, the pod's USB-C connector through a breakout (D+, D- and GND to the board, 5 V from a supply into the pod's VBUS). Only with `on`. |
| `--json` | off     | Print the pod's reply as JSON.                                       |

```bash
benchpod usb-host on --port usb_a --timeout 2m
benchpod usb-host                  # USB host mode on the pod at ...: on, port usb_a, 112 s left
benchpod usb-host status --json
benchpod usb-host off
```

### `benchpod usb-flash FILE`

Flash the board on the pod's USB host port from a file (firmware 4.0.3 and later). The CLI
chooses the mode from the file and the device, so there is nothing to pick:

| The file and the device                          | Mode     | What happens                                                      |
|--------------------------------------------------|----------|-------------------------------------------------------------------|
| a `.uf2` file                                    | `uf2`    | Written to the drive of a UF2 bootloader (Pico, Adafruit, tinyuf2). |
| the Teensy loader (16C0:0478)                    | `teensy` | Teensy 3.x, 4.0, 4.1.                                             |
| a DFU interface (STM32 ROM loader, DFU boards)   | `dfu`    | USB DFU and STM32 DfuSe; `--address`, default `0x08000000` for a `.bin`. |
| an Arduino AVR or SAMD bootloader                | `avr`, `samd` | Caterina, optiboot, Mega 2560; SAMD21 and SAMD51.             |
| Espressif, or an ESP image (starts with `0xE9`) behind a USB-serial chip | `esp` | ESP32 over its ROM loader; `--address` is the flash offset (0 for a merged image). |
| a Pico or Pico 2 in BOOTSEL (2E8A:0003, 2E8A:000F) with a `.bin` or `.hex` file | `picoboot` | Erased, written and read back page by page through the PICOBOOT interface; a page that did not stick fails the flash. `--address` default `0x10000000`. |
| a mass-storage drive (DAPLink: NUCLEO, nRF DK, micro:bit) | `file` | The file is copied to the drive as an 8.3 name; the CLI sends this computer's time for the new file's dates. |

A `.hex` or `.dfu` file is converted to a binary with its address for `dfu`, `teensy`, `avr`,
`samd`, `esp` and `picoboot`; `uf2` and `file` send the file as it is. When it cannot tell (a USB-serial chip
with a plain binary, an unknown board) it stops and asks for `--mode`.

If host mode is off, `usb-flash` starts it and says so, waits for a device, uploads the file into
the pod, shows the progress (phase, done of total) and prints the result. It exits non-zero with
the pod's reason when the flash fails, and aborts the flash on Ctrl-C or when the deadline runs
out. Host mode stays on until its time runs out; `benchpod usb-host off` stops it. The global
`--timeout` is the whole deadline (default 5 minutes). The file goes to the pod first, so this
needs the pod's network address, not embeddedci.com.

| Flag         | Default | Purpose                                                              |
|--------------|---------|----------------------------------------------------------------------|
| `--mode`     | chosen from the file and the device | Override: `uf2`, `file`, `dfu`, `teensy`, `avr`, `samd`, `esp` or `picoboot`. |
| `--address`  | from a `.hex` or `.dfu` file, else `0x08000000` (`dfu`), `0x2000` (`samd`), `0x10000000` (`picoboot`), `0` | Flash address of the image for `dfu`, `teensy`, `avr`, `samd`, `esp` and `picoboot` (a multiple of 4096). A SAMD51 starts at `0x4000`; an ESP application at `0x10000`. |
| `--name`     | the file's name as 8.3 | `file` mode: the file name on the drive, such as `FIRMWARE.BIN`. |
| `--port`     | as `usb-host` | `usb_a` or `usb_c`, when host mode has to be started.            |
| `--no-leave` | off     | Keep the board in its bootloader at the end instead of starting the new firmware (`dfu`, `teensy`, `avr`, `samd`, `esp`, `picoboot`: stays in BOOTSEL). |
| `--verify`   | off     | `uf2`: after the write, compare the file with the loader's `CURRENT.UF2`. Only possible while the board is still in its loader (a UF2 file that keeps it in BOOTSEL); otherwise the note says the check was skipped. |
| `--check-fail-txt` | off | `file`: after the copy, wait for the drive to come back and fail the flash when it holds a `FAIL.TXT` (DAPLink says why it rejected the file there). |
| `--json`     | off     | Print the pod's final flash report as JSON.                          |

```bash
benchpod usb-flash pico-app.uf2
benchpod usb-flash firmware.bin --address 0x08000000     # STM32 in its ROM loader
benchpod usb-flash app.hex --port usb_c --timeout 3m
benchpod usb-flash firmware.bin --mode file --name APP.BIN --check-fail-txt
benchpod usb-flash app.bin --mode picoboot --address 0x10000000
benchpod usb-flash pico-app.uf2 --verify
```

The pod's read-back note (`verified 12 blocks`, `verify skipped: ...`, or the first line of
`FAIL.TXT`) is printed after a successful flash and quoted in brackets when the flash fails.

### `benchpod usb-check TEST`

Check the USB firmware of the board on the pod's USB host port: what a computer cannot measure
(firmware 4.0.3 and later). `TEST` is one of:

| Test        | What it does                                                                 |
|-------------|------------------------------------------------------------------------------|
| `enumerate` | Power-cycles the board through eFuse 1 and times power-on to its pull-up, to its device descriptor and to mounted (min, avg, max over the cycles). |
| `power`     | Samples the board's current and compares the average with the `bMaxPower` it declares. |
| `suspend`   | Suspends the bus, measures the current against the 2.5 mA a bus-powered device may draw, resumes the bus and checks that the board still answers. |
| `reset`     | Resets the port repeatedly and times the board's re-enumeration; a board that comes back with another vendor or product ID fails. |
| `replug`    | Drops VBUS for each length in `--off-ms`: the board re-enumerates, stays on the bus (its capacitance carried it) or fails. |
| `status`    | Shows the running check or the last result. |
| `abort`     | Stops a running check; the bus and eFuse 1 are put back. |

`enumerate`, `power`, `suspend` and `replug` switch eFuse 1 or measure its current, so wire the
board's USB VBUS to eFuse 1 (the 5 V supply) and switch it on first (the web app, the SDK's
`bp.power_on`, or a `power_on` step of `benchpod ci`); the currents are the board's own draw. If USB host mode is off, `usb-check` starts it and
says so, waits for the board, shows the progress and prints the result. It exits non-zero when the
check fails or stops early, aborts the check on Ctrl-C or when the deadline runs out, and leaves
host mode on until its time runs out (`benchpod usb-host off` stops it). While the pod hosts it
is off the computer's USB, so use its network address (or embeddedci.com), not `--connection usb`.
The global `--timeout` is the whole deadline (default 5 minutes).

| Flag              | Default | Purpose                                                              |
|-------------------|---------|----------------------------------------------------------------------|
| `--count`         | `10` (`enumerate`, `replug`), `20` (`reset`) | Cycles, 1 to 200 (`replug`: per length, 1 to 100). |
| `--off-ms`        | `500` (`enumerate`), `5,20,100,500` (`replug`) | `enumerate`: how long eFuse 1 stays off, 50 to 10000. `replug`: up to 6 dropout lengths in ms, 1 to 5000 each. |
| `--cycle-timeout` | `5000`  | `enumerate`, `reset`, `replug`: milliseconds to wait for the board after each cycle, 500 to 30000. |
| `--duration`      | `3s` (`power`), `1s` (`suspend`) | The measuring time, 200ms to 60s. |
| `--settle`        | `200ms` | `suspend`: the wait after the bus is suspended before measuring, 20ms to 5s. |
| `--port`          | as `usb-host` | `usb_a` or `usb_c`, when host mode has to be started.            |
| `--json`          | off     | Print the pod's final reply as JSON.                                 |

```bash
benchpod usb-check enumerate --count 20
benchpod usb-check power --duration 5s
benchpod usb-check suspend
benchpod usb-check replug --off-ms 5,20,100 --count 5 --json
benchpod usb-check status
```

### `benchpod usb-hid [list|capture]`

Show the HID interfaces of the board on the pod's USB host port and catch the input reports it
sends: a keyboard's keys, a mouse, a gamepad, a custom HID device (firmware 4.0.3 and later;
default `list`). The pod never sends anything to the device. If USB host mode is off, `usb-hid`
starts it and says so.

- `list`: the first two HID interfaces with their protocol (`keyboard`, `mouse` or `none`) and
  report descriptor as hex. A long descriptor is read to its end.
- `capture`: catches reports for `--duration` or until `--count` reports. Each line is the
  milliseconds since the capture started, the interface (`hid0`, `hid1`) and the report as hex
  (with several report IDs the first byte is the ID). Press a key or move the mouse meanwhile. The
  capture stops with the command; it also ends early when the board detaches, and the command
  says so. The pod refuses `usb-hid` while a `usb-flash` or `usb-check` runs.

| Flag         | Default | Purpose                                                              |
|--------------|---------|----------------------------------------------------------------------|
| `--instance` | `-1` (all) | Only this HID interface, `0` or `1`.                                 |
| `--count`    | `0`     | `capture`: stop after this many reports (0: run for `--duration`).   |
| `--duration` | `10s`   | `capture`: how long to catch reports, 1s to 1h.                      |
| `--port`     | as `usb-host` | `usb_a` or `usb_c`, when host mode has to be started.            |
| `--json`     | off     | Print the interfaces (`list`) or the reports (`capture`) as JSON.    |

```bash
benchpod usb-hid
benchpod usb-hid capture --duration 30s
benchpod usb-hid capture --count 5 --instance 1 --json
```

### `benchpod detect`

Find out which chip is wired to the pod. `detect` reads the target's IDs every way the wiring
profile (`--wiring-profile`, else the pod's default) allows and names the chip from an ID table
built into the CLI (a copy of the SDK's `detect_ids.json`, refreshed by
`scripts/sync-detect-ids.sh`):

| Method | Needs in the wiring profile | What it reads |
|--------|-----------------------------|---------------|
| `swd`  | `swd_swclk` and `swd_swdio` | The debug port, the core and the vendor's ID register (for example an STM32's DBGMCU_IDCODE). Firmware with `dap_id`. |
| `jtag` | `jtag_tck`, `jtag_tms`, `jtag_tdi`, `jtag_tdo` | The IDCODEs of the JTAG chain. An ST boundary-scan TAP names the STM32. Firmware with `dap_id`. |
| `usb`  | USB host mode already on (`benchpod usb-host on`) with a device mounted | VID:PID, the loader mode (Teensy HalfKay, BOOTSEL, DFU, ...) or the product string. `detect` never turns host mode on. Firmware 4.0.3 or later. |
| `updi`, `pic`, `c2`, `tpi`, `pdi`, `sbw` | A signal named for the protocol: `UPDI`; `ICSPCLK` and `ICSPDAT`; `C2CK` and `C2D`; `TPICLK` and `TPIDATA`; `PDI_CLK` and `PDI_DATA`; `SBWTCK` (or `TEST`) and `SBWTDIO` (or `RST`, BenchPod 4.0.6 and later) (the SWD pins are not a fallback) | The chip's ID through the same `prog_flash` info that `flash --target ... --info` uses. |
| `esp32` | `uart_rx`, `uart_tx` and a `BOOT`, `IO0` or `IO9` signal | The chip name from its UART ROM loader. |

`swd`, `jtag` and `usb` only read. The programmer and ESP32 probes put the chip into programming
mode and reset it ("invasive"); `--no-invasive` leaves them out. Nothing is probed while target
power is off (the profile's supply, else the 5 V or external one), and a pin that another function
owns (a UART, a GPIO, a sensor: see `benchpod la pins`) is skipped. SWD and JTAG on a pod without
the `dap_id` feature are listed as skipped with "needs pod firmware with dap_id"; update the pod
with `benchpod flash-self`.

Each finding is one line: the method, the chip with its vendor and core, the ID and the
confidence: `high` (an exact table match), `medium` (vendor and core known, not the part) or
`low` (only a debug port, or an unknown device, answered). Methods that were not probed follow as
`skipped` lines; a method the profile does not wire is only listed when you name it with
`--methods`. Exit code 0 when something was found, 8 when nothing was, 9 when target power is off.

| Flag            | Default | Purpose                                                            |
|-----------------|---------|--------------------------------------------------------------------|
| `--methods`     | all the wiring allows | Only these methods, comma separated: `swd`, `jtag`, `updi`, `pic`, `c2`, `tpi`, `pdi`, `esp32`, `usb`. |
| `--no-invasive` | off     | Only `swd`, `jtag` and `usb`: do not program pins, talk to an ESP32 ROM loader or reset the chip. |
| `--json`        | off     | Print the result as JSON: `powered`, `findings` (`method`, `chip`, `vendor`, `core`, `id`, `confidence`, `pins`, `raw`, `invasive`), `skipped` (`method`, `reason`) and `notes`. |

```bash
benchpod detect
# swd  STM32F446 (STMicroelectronics, Cortex-M4)  id 0x10006421  high
# jtag  Arm JTAG-DP (Cortex-M debug port) (Arm)  id 0x4ba00477  low
# jtag  STM32F446 (STMicroelectronics)  id 0x06421041  high
# skipped esp32: LA5 (uart_rx) is in use by uart
benchpod detect --no-invasive
benchpod detect --methods swd,jtag --json
```

### `benchpod spi-flash`

Read, erase and program a 25-series SPI NOR flash on four LA pins (network only). From
gateware v65 the emulation FPGA image has no SPI master: the command switches the pod to the
loop image first (about 3 s), or fails while sensors run (`benchpod sensor stop` first). See
[SPI flash](#spi-flash). These flags apply to every subcommand; the pins you leave out
come from the pod's wiring profile (see [One wiring profile](#one-wiring-profile)).

| Flag       | Default   | Purpose                                                              |
|------------|-----------|----------------------------------------------------------------------|
| `--sck`    | (profile `spi_sclk`, else required) | LA pin for SCK, 1-14.                      |
| `--mosi`   | (profile `spi_mosi`, else required) | LA pin for MOSI, 1-14.                     |
| `--miso`   | (profile `spi_miso`, else required) | LA pin for MISO, 1-14.                     |
| `--cs`     | (profile `spi_cs`, else required)   | LA pin for CS, 1-14.                       |
| `--hz`     | `1000000` | SCK rate in Hz; the pod uses the nearest rate at or below it (190 kHz to 6 MHz). |
| `--mode`   | `0`       | SPI mode `0` to `3` (CPOL = mode / 2, CPHA = mode % 2); `1` and `2` need gateware v55 or later. |
| `--nreset` | off       | Hold the DUT in reset through the pod's reset pin for the whole run.  |

### `benchpod spi-flash id`

Read the JEDEC ID, size and status register. No flags of its own.

### `benchpod spi-flash read OUT`

Read flash contents into a file (`-` for stdout).

| Flag     | Default | Purpose                                                      |
|----------|---------|--------------------------------------------------------------|
| `--addr` | `0`     | Flash address to read from.                                  |
| `--len`  | (to the end) | Bytes to read, e.g. `4096` or `1M`.                     |

### `benchpod spi-flash write FILE`

Erase, program and verify a raw image.

| Flag          | Default | Purpose                                                   |
|---------------|---------|-----------------------------------------------------------|
| `--addr`      | `0`     | Flash address to write at, e.g. `0x10000`.                |
| `--no-erase`  | off     | Do not erase first (the range must already be erased).    |
| `--no-verify` | off     | Do not read each chunk back.                              |

### `benchpod spi-flash erase`

Erase a range or the whole part.

| Flag     | Default | Purpose                                  |
|----------|---------|------------------------------------------|
| `--addr` | `0`     | First address to erase.                  |
| `--len`  | (none)  | Bytes to erase, e.g. `65536` or `1M`.    |
| `--chip` | off     | Erase the whole part instead of a range. |

### `benchpod flash-self [firmware.bin | URL]`

Flash the pod's own firmware over USB DFU (STM32) with dfu-util, then install its
blobs. With no argument it fetches the latest release. With `--network` it goes over
the pod's network API, and with `--connection embeddedci:<name>` through
embeddedci.com. See [Flashing the pod itself](#flashing-the-pod-itself-stm32-usb-dfu).

| Flag                 | Default      | Purpose                                                       |
|----------------------|--------------|---------------------------------------------------------------|
| `--enter-dfu`        | off          | First reboot a running pod into DFU over its USB console.     |
| `--wait`             | `1m` (60s)   | How long to wait for the pod to show up in DFU mode.          |
| `--firmware-version` | (latest)     | Fetch this release tag instead of the latest.                 |
| `--firmware-url`     | (latest)     | Download the firmware from this URL instead (https only).     |
| `--require-signature` | off | USB DFU only. Require a release key even for a local file. |
| `--expected-release` | unset | Require a release signature for this exact tag, e.g. v4.1.3. |
| `--allow-unsigned`   | off          | Flash a downloaded image whose signature is missing or fails (local development files are allowed by default). |
| `--dfu-serial`       | the named pod's | Flash only the DFU device with this MCU serial (the serial `dfu-util -l` shows). |
| `--any-dfu-device`   | off          | Flash the one DFU device present without checking whose it is (for a pod whose serial is unknown). |
| `--addr`             | `0x08000000` | Flash base address (STM32 main flash).                        |
| `--dfu-util`         | (`PATH`)     | Path to the `dfu-util` binary.                                |
| `--no-leave`         | off          | Stay in DFU after flashing instead of starting the firmware.  |
| `--skip-blobs`       | off          | Do not install the gateware and other board-specific images afterwards.   |
| `--blobs-dir`        | (next to the firmware) | Take the blobs from this directory.                 |
| `--network`          | off          | Update over the pod's network API instead of USB DFU: its USB network adapter (firmware 3.9.0+) or the `--connection` address. Needs running firmware; the DFU-only flags do not apply. |
| `--dry-run`          | off          | Through embeddedci.com (`--connection embeddedci:<name>`): the pod stages and verifies the image, then drops it; nothing is written. |

It prints a `signature:` line for the release's `.sig` (see
[dfu-util](#dfu-util-for-flash-self)) and exits non-zero when a downloaded image's signature
is missing or fails (unless `--allow-unsigned`), the firmware does not fit the pod's flash, the
download's checksum does not match, or dfu-util fails. A local file's signature is only reported.

### `benchpod install-blobs`

Install gateware and other images required by this pod (USB: over the
pod's USB network adapter when it is up, else the pod's network address; firmware 3.9.0
and later). Firmware before 3.9.0 took blobs over its console, which this CLI no longer
uses: update such a pod with `benchpod flash-self` (USB DFU). With USB networking off,
`benchpod usb-network on --connection usb` turns it back on. By
default they come from the release that matches the firmware the pod runs. Each
blob's signature is reported; for now a missing or failing one never stops it.
When the pod does not list its blob slots (its `blob_status` command fails), it installs
nothing and exits non-zero with the pod's reason.

A slot that holds the release's bytes (same SHA-256 and size) is not always one the firmware
runs, for example after a local dev build had installed the same image. So it also installs a
slot again, with a line that says why, when the firmware reports it as `outdated` or `missing`
in `blob_status`, or refuses to run code from it: for `xip_seq` it compiles a one-line sequence as
a dry run (refused with BP0108), for `xip` and `xip_prog` it runs the `xip` self-test (refused
with BP0083; skipped on boards that cannot run code from the W25Q). Afterwards it checks those
slots again and prints a warning when the firmware still refuses one: the blobs then belong to
another firmware build than the one the pod runs. `flash-self` does the same when it installs
the blobs.

Current releases pre-flash the Wi-Fi bridge separately and omit it from pod installs.
Use `benchpod wifi-bridge update` on a standalone bridge.

On older releases the `bridge` slot holds the Wi-Fi bridge's firmware (select it
with `--only bridge`, add `--force` to rewrite an identical image). With `--force`, after it writes that slot, the CLI
sends `{"cmd":"wifi_bridge","action":"update"}` so the pod pushes the image to the bridge
on its Ethernet port (also an older image or an EMC test build, which the pod never installs on
its own), then polls `wifi_status` for up to 60 seconds until the bridge reports
`updated to <version>`. With no bridge connected it prints a note and still succeeds (the image
stays in the slot); a push still running after 60 seconds is reported, not an error.
`--no-bridge-update` skips this step. Without `--force` nothing is pushed: the pod updates the
bridge by itself when the slot holds a newer release image.

On pods with a built-in ESP32-C3, its image (`esp`) goes last. Firmware from the release after 3.10.x keeps no copy of it
on the pod and writes it straight into the C3 instead: that takes about 2 minutes with the pod's
Wi-Fi down, and the CLI waits for it (also over a Wi-Fi link that drops meanwhile). Pods without a
built-in C3 (digital v3r3 and later) do not list `esp` and never get it.

After it installs a gateware image over the network API, it checks that the pod runs
the gateware its firmware carries. Going back from a newer build, the pod can keep
running the newer gateware (its startup check ran before the new images were in);
then the CLI reloads the running image from its new slot and says so. `flash-self`
does the same after it installs the blobs. When the reload fails, restarting the pod
(tap RESET) loads the right gateware.

| Flag        | Default         | Purpose                                                        |
|-------------|-----------------|----------------------------------------------------------------|
| `--release` | (the pod's)     | Take the blobs from this firmware release tag.                 |
| `--dir`     | (none)          | Take the blobs from this directory (holding `blobs-manifest.json`), e.g. `stm32h563/build/blobs`. |
| `--only`    | (all)           | Comma-separated slots to install: `gw0`, `gw1`, `gw2` (the sensor emulation image, gateware v54+), `esp` (pods with a built-in ESP32-C3), `xip`, `xip_prog` and `xip_seq` (code the pod runs from its W25Q; `xip_prog` holds the chip protocols of `prog_flash`, `xip_seq` the sequence compiler). Only these slots are checked as described above. |
| `--force`   | off             | Install even the blobs the pod already holds and runs (no checks first). |
| `--verify-installed` | off | Require current production slots, matching hashes and successful XIP self-tests and compiler dry run. |
| `--no-bridge-update` | off    | With `--force`: do not tell the pod to push the installed `bridge` image to its Wi-Fi bridge. |

### `benchpod dfu`

Reboot an STM32 pod into its USB DFU bootloader (USB). Then flash it with
`flash-self` or dfu-util.

| Flag    | Default | Purpose                         |
|---------|---------|---------------------------------|
| `--yes` | off     | Skip the confirmation prompt.   |

### `benchpod bootsel`

Reboot a (retired) RP2350 pod into its UF2 bootloader (USB).

| Flag    | Default | Purpose                         |
|---------|---------|---------------------------------|
| `--yes` | off     | Skip the confirmation prompt.   |

### `benchpod set-wifi`

Save Wi-Fi credentials and join. The CLI sends them as JSON (`wifi_set`) over the pod's USB
network adapter (or the `--connection` given: a network address or `embeddedci:<name>`).
Wi-Fi and USB networking are one or the other: once the credentials are stored, USB networking
turns off, and set-wifi follows the join on the address the pod's console reports. `clear-wifi`
over the pod's network address, or `net-reset` over USB, turns it back on. Installs the
ESP32-C3 image first when the pod lacks it; if the pod's image slots cannot be read, it stops
and says so (`--skip-blobs` sets Wi-Fi without the check). With USB networking off,
`benchpod usb-network on --connection usb` turns it back on.

With a Wi-Fi bridge on the pod's Ethernet port, the credentials go to the bridge instead (the
pod sends the password sealed), no ESP32-C3 image is needed, USB networking stays on, and
set-wifi waits up to 45 s for the bridge to join: it reports a wrong password or a network the
bridge cannot see. The pod keeps its Ethernet address.

| Flag               | Default    | Purpose                                                   |
|--------------------|------------|-----------------------------------------------------------|
| `--ssid`           | (required) | Wi-Fi SSID.                                               |
| `--password`       | (prompt)   | Wi-Fi password (visible in shell history; prefer the prompt or `--password-stdin`). |
| `--password-stdin` | off        | Read the password from the first line of stdin.           |
| `--skip-blobs`     | off        | Do not install a missing ESP32-C3 image first (not needed through a Wi-Fi bridge). |

### `benchpod show-network`

The pod's IP (the wired lease first) plus the stored Wi-Fi SSID, state and RSSI (`status` and
`wifi_status` over the pod's USB network adapter, or the `--connection` given). With a Wi-Fi
bridge, `Via: wifi-bridge`, State is the bridge's (`joining`, `connected`, `auth-failed`,
`no-ap`, ...) and `Problem:` says what the pod sees wrong with it. No flags.

### `benchpod scan-wifi`

List the Wi-Fi networks the pod sees, strongest first: RSSI, channel, security and SSID, to pick
one for `set-wifi` (`wifi_scan` over the pod's USB network adapter, or the `--connection`
given). The pod scans with its built-in Wi-Fi, or with a Wi-Fi bridge on its Ethernet port when
one is plugged in. A scan takes a few seconds; a pod that is joined to a network stays joined,
and a pod that is joining finishes that first (up to 30 seconds). No flags.

### `benchpod clear-wifi`

Erase the stored Wi-Fi credentials (`wifi_clear`). Wi-Fi goes down at once, no reboot needed,
and USB networking comes back on. The pod also erases the copy older firmware left on the
ESP32-C3 Wi-Fi chip, which takes a few seconds more. Over USB the CLI uses the pod's USB network
adapter, else (it is off while Wi-Fi is set) the pod's network address from its console. When no
network reaches the pod, use `benchpod net-reset`. No flags.

### `benchpod net-reset`

The way back to a pod that no network reaches (firmware 4.0, over the USB console): the pod
forgets its Wi-Fi credentials (its own flash and the ESP32-C3's, or the Wi-Fi bridge's), which
turns USB networking back on, and puts Ethernet back to autonegotiation with a PHY reset and a
new DHCP lease. The LAN and signature policies, the cloud settings and the device key stay. It
prints the pod's `net-reset` lines.

| Flag    | Default | Purpose                        |
|---------|---------|--------------------------------|
| `--yes` | off     | Skip the confirmation prompt.  |

### `benchpod wifi-bridge`

A bridge works in one of two modes:

- **BenchPod**: on the pod's Ethernet port, carrying only that pod's traffic. It has no address
  of its own. `status`, `mode`, `restart` and `reset` without NAME work on it, through the pod on USB or the one
  that `--connection` names. Change its network with `benchpod set-wifi`.
- **Generic** (standalone): serving every device on its Ethernet port. A pod that is paired with it can still
  manage it, as above. Without a pod, the CLI manages it over
  mutual TLS. Give the mDNS name shown by `benchpod discover` or a private IPv4 address, and use the same
  identifier for each command. Names follow DHCP address changes. `pair` with it first.

### `benchpod wifi-bridge pair`

Run with NAME and briefly press PAIR within one minute of the prompt. Not before: when no computer is
asking, a press opens the bridge's phone setup and takes it off the network (0.1.10). Only pair on a
trusted LAN. Protect the private credentials in `~/.config/benchpod-cli/bridges/`.
Use `--json` for machine-readable status.

| Flag | Default | Description |
| --- | --- | --- |
| `--json` | off | Print JSON. |

### `benchpod wifi-bridge status`

Without NAME: the bridge that the pod manages, as the pod sees it. It shows the mode, the state, the
network, signal and channel, the bridge's MAC address and firmware, whether it is genuine, and the
problem with its next step. When the pod sees no bridge, the command fails and says what to check.

```sh
benchpod wifi-bridge status --connection usb
```

```text
Mode:     BenchPod, carries only its pod's traffic
Pod:      10.237.4.1:8080
State:    connected
Network:  lab
Signal:   -52 dBm, channel 6
Bridge:   24:0a:c4:00:00:03, firmware 0.1.9, genuine
```

With NAME: the mode, firmware, slot, Ethernet and confirmation state of a standalone bridge.
In `--json`, `mode` says how the bridge is managed: `pod` (through the pod) or `standalone` (with NAME).
`bridge_mode` is the bridge's own mode, `pod` or `generic`; it is left out when the firmware is too old to
say it. `"setup":true` is there while phone setup is open. When the pod uses no bridge, `--json` succeeds and prints
`{"mode":"none","pod":"...","state":"absent"}`: `state` is the pod's own Wi-Fi state, `"builtin":true`
is added on a pod with built-in Wi-Fi, and `"bridge_ignored":true` when a bridge is there but built-in
Wi-Fi is set up.

| Flag | Default | Description |
| --- | --- | --- |
| `--json` | off | Print JSON. |

### `benchpod wifi-bridge mode`

Show what a bridge is for, or change it. The bridge keeps its Wi-Fi network, identity and pairing, and restarts.

```sh
benchpod wifi-bridge mode                                  # show the mode of the pod's bridge
benchpod wifi-bridge mode generic                          # every device on its Ethernet port
benchpod wifi-bridge mode pod                              # only this pod's traffic
benchpod wifi-bridge mode benchpod-bridge-abcdef pod       # a standalone bridge: look for a pod
```

Without NAME it goes through the pod on USB, or the one that `--connection` names (pod firmware 4.2.9 and bridge
firmware 0.1.10 or later). In `pod` mode the other devices on the same switch lose their network, so
the command asks first. With NAME, a bridge that goes to `pod` leaves the network. When no pod answers on its
Ethernet port within a minute, it comes back as a generic bridge.

`--json` prints `{"bridge_mode":"generic"}`, and for a change also `changed` and `confirmed` (`false`: the answer got
lost with the connection, which goes through the bridge).

| Flag | Default | Description |
| --- | --- | --- |
| `--yes` | off | Skip the confirmation prompt. |
| `--json` | off | Print JSON. |

### `benchpod wifi-bridge restart`

Restart the bridge that a pod manages, through the pod on USB or the one that `--connection` names. The
bridge keeps its settings. A pod that uses it for its network is offline for some seconds. When the
connection itself goes through the bridge, the answer can get lost: the command then reports the restart
as sent, and `--json` prints `"confirmed":false`. A standalone bridge has no such command: unplug its
power and plug it back in.

| Flag | Default | Description |
| --- | --- | --- |
| `--json` | off | Print JSON. |

### `benchpod wifi-bridge update`

Run with NAME to fetch the latest signed release directly. Select a release tag with
`--firmware-version` or supply a local FILE after NAME (a .bin with matching .bin.sig,
or a combined .bpu). Local images also accept your developer key on development bridges.
The CLI verifies the signature, skips an identical image and checks the running ELF
digest after reboot. Use `--json` for JSON. The default timeout is three minutes.

FILE can also be a signed EMC test build (`0.1.8-emc` or later, on a bridge that runs 0.1.8 or
later). The bridge then leaves the Wi-Fi and transmits without a break, so the CLI does not wait for it.
Hold its PAIR button for 3 seconds to go back to the normal firmware; its settings are kept.

| Flag | Default | Description |
| --- | --- | --- |
| `--json` | off | Print JSON. |
| `--firmware-version` | latest | Select a firmware release tag. |

### `benchpod wifi-bridge unpair`

Run with NAME to revoke this client and remove its local key. Use `--json` for JSON.
After a factory reset the bridge no longer knows this computer, so it cannot confirm an
unpair and `pair` fails against the old pinned certificate: run with `--local-only` to
forget the local credentials without contacting the bridge, then `pair` again.

| Flag | Default | Description |
| --- | --- | --- |
| `--json` | off | Print JSON. |
| `--local-only` | off | Remove the local credentials only; do not contact the bridge. |

### `benchpod wifi-bridge reset`

Erase a bridge's Wi-Fi, settings and pairings, so that it can be used with another pod or on
another network. Nobody has to hold its PAIR button. The bridge keeps its firmware, its label and
its identity certificate. The command lists what it erases and asks first.

```sh
benchpod wifi-bridge reset benchpod-bridge-abcdef      # a standalone bridge, paired with this computer
benchpod wifi-bridge reset --connection usb            # the bridge that a pod manages, through the pod
```

With NAME it needs bridge firmware 0.1.9 or later: run `wifi-bridge update` first on an older one. It
also removes this computer's stored credentials for the bridge. To use the bridge with a pod
afterwards, connect it to the pod's Ethernet port, unplug and replug its power, and run
`benchpod set-wifi`. Without a pod it opens its phone setup network after 12 seconds.

Without NAME it goes to the pod on USB, or the one that `--connection` names, and works with the
bridge firmware the pod already uses. The pod pairs with the bridge again by itself. A pod that is
reached through the bridge goes offline until `benchpod set-wifi` over USB.

| Flag | Default | Description |
| --- | --- | --- |
| `--yes` | off | Skip the confirmation prompt. |
| `--json` | off | Print JSON. |

### `benchpod usb-bridge`

Carry the pod's cloud link over USB through this computer, until Ctrl-C (USB). The
pod's USB network adapter has no router, so the pod cannot reach embeddedci.com over
it by itself. The bridge runs an HTTP CONNECT proxy on this computer's end of the
USB link and sets it as the pod's cloud proxy over that link (never the USB console:
the web app's setup wizard, terminals and other commands keep it); the pod then connects to
embeddedci.com through this computer's internet connection, with no Ethernet or
Wi-Fi. When it stops it clears the pod's proxy again. The proxy serves only the pod,
and only tunnels to port 443. It refuses to replace a proxy the pod already has
(`benchpod cloud proxy clear --connection usb` removes it). Needs firmware 3.9.0 or
later and no Wi-Fi configured on the pod.

On Windows the USB link is an unidentified network, which the firewall treats as
Public: allow `benchpod` through Windows Defender Firewall when it asks, or add an
inbound rule for TCP port 3128 from `10.237.0.0/16`, or the pod's connections to
the bridge are blocked.

| Flag           | Default | Purpose                                              |
|----------------|---------|------------------------------------------------------|
| `--port`       | `3128`  | TCP port of the proxy on this computer's USB address. |
| `--keep-proxy` | off     | Leave the pod's cloud proxy set when the bridge stops. |
| `--watch`      | off     | Wait for the pod and pick it up again after it is unplugged or restarted (how the background service runs it). It watches this computer's network interfaces for the pod's USB network link and reads, sets and clears the pod's proxy over that link; it never opens the USB console. With Wi-Fi configured on the pod there is no USB link, so it does nothing. |

### `benchpod usb-bridge install`

Run `benchpod usb-bridge --watch` in the background for this user, at every login: a
launchd agent on macOS (`~/Library/LaunchAgents/com.embeddedci.benchpod-usb-bridge.plist`,
log in `~/Library/Logs/benchpod-usb-bridge.log`), a systemd user unit on Linux
(`~/.config/systemd/user/benchpod-usb-bridge.service`; `loginctl enable-linger` keeps it
running while you are logged out), or a scheduled task at logon on Windows
(`BenchPod usb-bridge`). A pod with only USB then keeps its cloud link, and so the web
app, after this computer restarts. `--connection` is passed on, so
`--connection usb:<name>` installs it for one of several pods. On Windows, also let
the pod in through Windows Defender Firewall (see `usb-bridge`).

| Flag     | Default | Purpose                                              |
|----------|---------|------------------------------------------------------|
| `--port` | `3128`  | TCP port of the proxy on this computer's USB address. |

### `benchpod usb-bridge uninstall`

Stop and remove the background service, then clear the pod's cloud proxy when it still
points at this computer (the pod must be plugged in for that). No flags.

### `benchpod usb-bridge status`

Show whether the background service is installed and running. No flags.

### `benchpod usb-reattach`

Make the pod drop off the USB bus for half a second and connect again (`usb_reattach`). The
computer then sets up the console and the USB network adapter anew, as after replugging the
cable. macOS ignores a new network adapter while the screen is locked: run this after
unlocking when the pod was plugged in or rebooted meanwhile. The CLI sends it over the pod's
USB network adapter when that is up, else over the pod's network address from its console
`status` (or the `--connection` given); with neither, replug the cable. No flags.

### `benchpod login`

Authenticate with embeddedci.com (device-login flow) and print the account's email
address: `Logged in as you@example.com`. A no-op when a usable session exists
(`Already logged in as you@example.com`). Against a server or a token file that
predates the email, the user id is shown instead.

| Flag           | Default                      | Purpose                                                  |
|----------------|------------------------------|----------------------------------------------------------|
| `--server-url` | `https://www.embeddedci.com` | embeddedci-server base URL.                              |
| `--token-file` | `~/.config/benchpod-cli/token.json` | Token cache.                                      |
| `--no-browser` | off                          | Print the approval URL instead of opening a browser.     |
| `--force`      | off                          | Authenticate again even when a session exists.           |

### `benchpod logout`

Delete the cached tokens. Local only: no pod is deregistered.

| Flag           | Default                      | Purpose      |
|----------------|------------------------------|--------------|
| `--token-file` | `~/.config/benchpod-cli/token.json` | Token cache. |

### `benchpod register`

Register the pod reached with `--connection` to your account and provision it to
connect to embeddedci.com. Needs `benchpod login` first. Exits non-zero, with the
pod's last connection error, when the pod does not connect within `--wait`.

| Flag                     | Default                      | Purpose                                                    |
|--------------------------|------------------------------|------------------------------------------------------------|
| `--device-name`          | (the pod's own name)         | The pod's name on embeddedci.com, URL-safe and unique in the organization, e.g. `bench-01`. |
| `--wait`                 | `30s`                        | How long to wait for the pod to connect; `0` does not wait. |
| `--pod-host`             | `api.embeddedci.com`         | Host the pod connects to (`api.embeddedci.com` for embeddedci.com, else the `--server-url` host). |
| `--insecure-skip-verify` | off                          | Provision the pod to skip TLS certificate checks (bring-up only). |
| `--server-url`           | `https://www.embeddedci.com` | embeddedci-server base URL.                                |
| `--token-file`           | `~/.config/benchpod-cli/token.json` | Token cache.                                        |

### `benchpod deregister`

Detach the pod from your account (its data is kept) and clear its cloud
configuration. By default the pod reached with `--connection` is identified by its
key; `--connection embeddedci:<name>` is the same as `--device-name <name>`. It signs
in with `BENCHPOD_API_KEY` when that is set and `--token-file` is not given, else with
the `benchpod login` session; the policy commands do the same.

| Flag                | Default                      | Purpose                                                       |
|---------------------|------------------------------|---------------------------------------------------------------|
| `--device-name`     | (none)                       | Deregister the pod with this name instead (it may be offline). |
| `--device-id`       | (none)                       | Deregister the pod with this id instead.                       |
| `--keep-pod-config` | off                          | Leave the pod's cloud configuration in place.                  |
| `--server-url`      | `https://www.embeddedci.com` | embeddedci-server base URL.                                   |
| `--token-file`      | `~/.config/benchpod-cli/token.json` | Token cache.                                           |

### `benchpod rf`

Connect to a dedicated RF agent. Set `RF_CONNECTION` to its HTTPS origin,
`RF_TOKEN` to the provisioned token and `RF_CA_FILE` to its trusted certificate.
An explicit board overrides the environment. The default port is 8444.
Plain HTTP requires a numeric loopback address. The default pod stays unchanged.

| Flag | Purpose |
| --- | --- |
| `--board-token` | Agent bearer token. Prefer RF_TOKEN to avoid shell history. |
| `--ca-file` | PEM certificate bundle for this agent. |
| `--json` | Print compact JSON. |
| `--server-url` | EmbeddedCI base URL for cloud connections (default `https://www.embeddedci.com`). |
| `--token-file` | Path to the CLI login cache. |

For a registered agent, set `RF_CONNECTION=embeddedci:radio-lab` or pass
`embeddedci:radio-lab` as the board. Use `benchpod login` or a
`BENCHPOD_API_KEY` with `rf:control`. The LAN credentials stay local.
Firmware inspection and updates require a LAN connection.

### `benchpod rf register <name> <public-key>`

Register the public key printed by `benchpod-rf-agent -cloud-init -cloud-key PATH`.
Use the returned ID with the agent's `-cloud-device` flag. Keep the key file on the agent.

### `benchpod rf list`

List registered agents, their online status and SDK connection strings.

### `benchpod rf deregister <name or id>`

Disconnect an agent and disable its cloud login. Find the name or ID with `benchpod rf list`.

### `benchpod rf nbiot`

Run simulated cellular tests on an agent with IQ support.

### `benchpod rf nbiot attach [board]`

Run a simulated attach under a temporary lease, print the device state and event
timeline, then stop the cell. Try `benchpod rf nbiot attach embeddedci:radio-lab --profile lab-bad-sim`.

| Flag | Purpose |
| --- | --- |
| `--profile` | Choose `lab-echo` (valid SIM, default), `lab-bad-sim` (authentication failure) or `lab-reject` (unknown subscriber). |

### `benchpod rf discover`

List candidate HTTPS origins from the local _benchpod-rf._tcp service.

### `benchpod rf status [board]`

Read agent status, current lease summary and radio inventory.

### `benchpod rf capabilities [board]`

Show available operations for this backend.

### `benchpod rf ble`

Use the configured Bluetooth LE test peer.

### `benchpod rf ble scan [board]`

Acquire a temporary lease, scan allowed test devices and release the lease.

| Flag | Purpose |
| --- | --- |
| `--name` | Match the exact advertised name. |

### `benchpod rf wifi`

Use the dedicated Wi-Fi fixture.

### `benchpod rf wifi scan [board]`

Passively scan under a temporary lease. Use the Python SDK for operations
that need to keep scan handles alive after this command returns.

| Flag | Purpose |
| --- | --- |
| `--name` | Match the exact SSID. |
| `--radio` | Wi-Fi radio ID, wifi1 by default or wifi2 for the second radio. |

### `benchpod rf firmware`

Manage the Nordic USB peer connected to the RF agent. Firmware is pinned
and staged by the operator on the RF host.

### `benchpod rf firmware status [board]`

Inspect the running version, staged digest and physical reset requirement.

### `benchpod rf firmware update [board]`

Use a fresh lease to verify or install the staged image. Check the digest
against your trusted release. For installation press the Nordic side RESET
first. After USB re-enumeration check the running version with `firmware status`.

| Flag | Purpose |
| --- | --- |
| `--sha256` | Required expected SHA-256 of the staged application. |
| `--verify-only` | Validate the image without writing to hardware. |

### `benchpod vision`

AI Vision boards (BenchPod AI Vision): a camera on the device's screen that reads it and presses
it through an actuator. These commands register a board on embeddedci.com, the way `register`
does for a pod. `<board>` is the board's LAN address (host, `host:port` or URL). They sign in with
`BENCHPOD_API_KEY` (a key with the Control AI Vision scope) when that is set and `--token-file`
is not given, else with the `benchpod login` session.

### `benchpod vision register <board>`

Register the board at `<board>` in your active organization, then store the pairing on the board
(`PUT /api/v1/cloud`), after which it connects to embeddedci.com on its own. It reads the board's
key from its status, so the board must be reachable on the LAN. Running it again is harmless: the
same board keeps its registration and name. The board then shows in the BenchPod workspace on
embeddedci.com, and tests reach it from anywhere as `embeddedci:<name>`
(`AIVision("embeddedci:<name>")` in the Python SDK).

```bash
benchpod login
benchpod vision register 10.1.0.165
```

| Flag            | Default                      | Purpose                                                         |
|-----------------|------------------------------|-----------------------------------------------------------------|
| `--name`        | the board's host name        | The board's name on embeddedci.com (URL-safe).                  |
| `--board-token` | `AIVISION_TOKEN`             | The board's API token, when it has one.                         |
| `--pair-server` | `api.embeddedci.com` for embeddedci.com, else the `--server-url` host | Host the board connects to. |
| `--wait`        | `30s`                        | How long to wait for the board to connect (`0` = don't wait).   |
| `--server-url`  | `https://www.embeddedci.com` | embeddedci-server base URL.                                     |
| `--token-file`  | `~/.config/benchpod-cli/token.json` | Token cache.                                             |

When the board does not connect within `--wait`, the command fails with the board's last
connection error; the registration and the pairing stand and the board keeps retrying.

### `benchpod vision list`

The organization's AI Vision boards: name, online or offline, the `embeddedci:<name>` connection
and the id.

| Flag           | Default                      | Purpose                             |
|----------------|------------------------------|-------------------------------------|
| `--json`       | off                          | Print the boards as JSON.           |
| `--server-url` | `https://www.embeddedci.com` | embeddedci-server base URL.         |
| `--token-file` | `~/.config/benchpod-cli/token.json` | Token cache.                 |

### `benchpod vision deregister <name or id>`

Take the board out of the organization: it is disconnected and its logins are refused until it is
registered again.

| Flag            | Default                      | Purpose                                                    |
|-----------------|------------------------------|------------------------------------------------------------|
| `--unpair`      | (none)                       | The board's LAN address: also make it forget its pairing.  |
| `--board-token` | `AIVISION_TOKEN`             | The board's API token, when it has one.                    |
| `--server-url`  | `https://www.embeddedci.com` | embeddedci-server base URL.                                |
| `--token-file`  | `~/.config/benchpod-cli/token.json` | Token cache.                                        |

### `benchpod vision unpair <board>`

Make the board forget its embeddedci.com pairing (`DELETE /api/v1/cloud` on its LAN), so it stops
connecting. It stays registered until `benchpod vision deregister`.

| Flag            | Default          | Purpose                                 |
|-----------------|------------------|-----------------------------------------|
| `--board-token` | `AIVISION_TOKEN` | The board's API token, when it has one. |

### `benchpod lan-policy`

Show the pod's LAN policy: `open`, `locked` or `off`. See
[Pod policies](#pod-policies-lan-and-signatures). Over the cloud with
`--device-name`/`--device-id` or `--connection embeddedci:<name>`, or over USB; the
LAN can only show it. These flags
apply to `show` and `set` too.

| Flag            | Default                      | Purpose                                                  |
|-----------------|------------------------------|----------------------------------------------------------|
| `--device-name` | (none)                       | Go through embeddedci.com to the registered pod with this name. |
| `--device-id`   | (none)                       | Go through embeddedci.com to the registered pod with this id. |
| `--server-url`  | `https://www.embeddedci.com` | embeddedci-server base URL.                              |
| `--token-file`  | `~/.config/benchpod-cli/token.json` | Token cache.                                      |

### `benchpod lan-policy show`

Same as `benchpod lan-policy`.

### `benchpod lan-policy set <open|locked|off>`

Set the LAN policy (cloud with an owner or admin role, or USB).

### `benchpod wiring`

The wiring profiles stored on the pod: which DUT signal is on which LA channel, the I/O voltage,
the target power supply. A pod with current firmware keeps up to 16 named profiles (4096 bytes of JSON each,
16 KB in all), one of them its default; the SDK, the MCP server, the web app and these commands all
see the same ones. Works over the network and through embeddedci.com. Without a subcommand it prints
the default profile (or `--wiring-profile`). Commands that take pins fill in the ones you leave out
from that profile. Older firmware keeps one profile on embeddedci.com instead; these commands then
say to update the pod.

A profile is schema version 2: what it does not set is undefined (that pin is not wired, no I/O
voltage, no supply), and a command that needs it says which flag to pass. No flags.

The profile's target power output is its `supply` key: `"5v"` (the pod's 5 V), `"external"` (your
own supply), and on a BenchPod v4 `"3v3"` or `"1v8"` (the switched J1 pins 17 and 18). Profiles
from older firmware have an `efuse` key (`1` is `5v`, `2` is `external`), which is still read. The
pod refuses `3v3` and `1v8` on a board without them when you save (`BP0089`). `benchpod ci` follows
the profile's supply: `power_on`, `power_off`, `power_cycle` and the flash's power-up switch it, with
`supply` (firmware 4.0.7 and later) or `efuse` (older firmware). The 3.3 V and 1.8 V supplies have no
current monitor, so a `measure_power` step on a profile with one of them fails and says so.

Only one of the 3.3 V and 1.8 V outputs may be on by default (firmware 4.2.5 or later): switching the second
one on is refused with `BP0122`, and the first stays on. A board that needs both needs `"j1_3v3":true` and
`"j1_1v8":true` in the pod's active profile. This is not short-circuit protection: if J1 pins 17 and 18 are
bridged, the output that is on still reaches the other wire.

### `benchpod wiring list`

List the pod's profiles with their revision and size; `*` marks the default. No flags.

### `benchpod wiring show [NAME]`

Print a stored profile as JSON (default: the pod's default profile). No flags.

### `benchpod wiring export [NAME]`

The same as `show`, for redirecting into a file a repository keeps: `benchpod wiring export k66 > wiring.json`. No flags.

### `benchpod wiring save FILE`

Store a `.json` profile on the pod. A version 1 file (or one without a `version`) is upgraded first:
what it leaves out takes the old default pins' values (UART RX LA5 and TX LA4, I2C SDA LA1 and SCL LA2,
SWD LA11/LA12, 3.3 V, internal 5 V; not the wiring of any particular bench). Saving
a new profile leaves it inactive on profile-aware firmware. Earlier firmware activates the first save.

| Flag      | Default                 | Purpose |
|-----------|-------------------------|---------|
| `--name`  | (the pod's default profile) | The profile name: 1-40 characters, `a-z`, `0-9` and `-`. |
| `--force` | `false`                 | Replace a profile of that name that already exists (other than the default, which `save` always updates). |

### `benchpod wiring default [NAME]`

Show the active profile or apply `NAME` now and on every reboot. With profile-aware firmware,
saving a new profile leaves it inactive. Editing active settings applies them on save.
For example, save `{"version":2,"la_mv":3300,"j1_3v3":true,"j1_1v8":false,"can_enabled":false}`
to enable J1.17 and 3.3 V REF on activation. Never connect a DUT rail to J1.21.
Main target power remains explicit. CAN start wakes the transceiver.

### `benchpod wiring deactivate`

Clear the boot selection without deleting profiles. Main power stays unchanged.
v4 can switch off J1.17 and J1.18. REF off, CAN standby and physical signal isolation require v4.1.

### `benchpod wiring delete NAME`

Delete a stored profile. The default cannot be deleted (`BP0013`): make another one the default first. No flags.

### `benchpod wiring upgrade FILE`

Rewrite a version 1 wiring file as version 2, writing out the old default pins' values for what it
leaves out, so the file means the same with SDK 3.0 and later. The old file is kept as `FILE.v1.bak`.
No flags.

### `benchpod explain CODE`

What a BenchPod error code means and how to fix it, from the catalog built into the CLI (offline).
When the pod refuses a command, firmware with error codes sends a stable code (`BP0001` and up) and
the CLI shows it with the fix, for example
`wiring: the pod refused: BP0013: k66 is the pod's default wiring profile and cannot be deleted; make another profile the default first ...`.
Every code is also on [embeddedci.com/docs/errors](https://embeddedci.com/docs/errors). No flags.

### `benchpod lan-tls`

Show the pod's LAN TLS certificate, its SHA-256, the HTTPS-only and SCPI settings
and whether this computer has it pinned. See
[LAN TLS](#lan-tls-encrypted-lan-api). Over the network, USB or embeddedci.com.

| Flag    | Default | Purpose                                                          |
|---------|---------|------------------------------------------------------------------|
| `--pem` | off     | Print the certificate the pod presents on 8443, PEM, instead.    |

### `benchpod lan-tls show`

Same as `benchpod lan-tls`.

| Flag    | Default | Purpose                                                                       |
|---------|---------|-------------------------------------------------------------------------------|
| `--pem` | off     | Print the certificate the pod presents on 8443, PEM (for `curl --cacert`, socat `cafile=`). |

### `benchpod lan-tls https-only <on|off>`

`on` (the default from firmware 4.0): the pod refuses plaintext 8080 on Ethernet and
Wi-Fi and answers only on 8443 there; its USB link keeps 8080. `off`: plaintext 8080
on the LAN too. Only over USB (`--connection usb`) or embeddedci.com. Stored on the pod.

### `benchpod lan-tls scpi <on|off>`

`on`: SCPI answers on the pod's TCP ports (8443, and 8080; on the LAN 8080 takes SCPI
only while HTTPS-only is on), and the pod advertises `_scpi-raw._tcp`. `off` (the
default from firmware 4.0) closes SCPI sessions. Only over USB (`--connection usb`)
or embeddedci.com. Stored on the pod.

### `benchpod lan-tls regenerate`

A new key and self-signed certificate on the pod; this computer's pin follows.
Only over USB (`--connection usb`) or embeddedci.com.

### `benchpod lan-tls set-cert`

Install your own certificate and key. Checks them here first (they must match,
the key must not be encrypted, at most 7.6 KB together), uploads them over the
pod's USB network adapter (`--connection usb`; the pod refuses the upload from
Ethernet and Wi-Fi), checks the pod reports the new
certificate and updates the pin.

| Flag     | Default | Purpose                                                        |
|----------|---------|----------------------------------------------------------------|
| `--cert` | (none)  | PEM certificate file, optionally followed by its chain. Required. |
| `--key`  | (none)  | PEM private key file (EC P-256/P-384 or RSA), not encrypted. Required. |

### `benchpod lan-tls trust`

Pin the certificate the pod presents now, after a change made elsewhere (the
console, the web app, another computer). Prints its SHA-256: compare it with the
pod's console `lan-tls` or the web app's pod Settings.

| Flag       | Default | Purpose                                                   |
|------------|---------|-----------------------------------------------------------|
| `--sha256` | (none)  | Only trust a certificate with this SHA-256.               |
| `--keep-old` | `false` | Keep the current pin and add the certificate as a second one (`sha256_next`), for a rotation in advance. It becomes the pin when the pod presents it. With `--sha256` the pod need not present it yet. |

A pin also records the highest TLS version the pod has used (`tls`: `1.3`). After that, a
connection to the pod with an older version fails; `lan-tls forget` clears it if the pod was set
back to older firmware on purpose.

### `benchpod lan-tls forget`

Drop this computer's pin for the pod; the next TLS connection pins what it
presents.

### `benchpod lan-clients`

List the computers paired with the pod (firmware 4.0.1 and later). Over Ethernet and
Wi-Fi the pod answers only status to a computer that is not paired; `benchpod setup`
pairs this computer over the pod's USB-C cable on its own. The list marks this computer.
Over USB (the console or `--connection usb`), embeddedci.com (`--connection
embeddedci:<name>`), or a paired computer on the network.

### `benchpod lan-clients add`

Pair this computer: its TLS client key (made on first use, `client.key` and `client.crt`
next to `known_pods.json`) goes on the pod's list. Only over USB or embeddedci.com (as an
organization owner or admin), never over the network.

Given the pod's network address or name (`--connection 192.168.1.164`,
`benchpod-a1b2c3` or `benchpod-a1b2c3.local`), it reads the pod's status there and, when the
pod's USB-C cable is in this computer, pairs over that pod's own USB link: no need to pick
it among several pods on USB. Otherwise it says to plug the pod in over USB-C, or to use
`--connection embeddedci:<name>`. A computer that is paired already is told so. `remove`,
`clear` and `benchpod setup` take the USB link the same way, and so do `benchpod lan-pairing`
and the `lan-tls` changes. A command refused with `BP0081` (this computer is not paired) from a
pod whose USB-C cable is in this computer says to pair it now with `benchpod lan-clients add`.

| Flag        | Default         | Purpose                                                              |
|-------------|-----------------|----------------------------------------------------------------------|
| `--name`    | this host name  | The name the pod lists it under (1 to 23 characters).                |
| `--new-key` | off             | Make a new key, pair it and print its certificate and key PEM once, for a CI runner's `BENCHPOD_CLIENT_KEY_PEM` secret. Needs `--name`. |

A runner with `BENCHPOD_CLIENT_KEY_PEM` (or `BENCHPOD_CLIENT_CERT` and
`BENCHPOD_CLIENT_KEY`, files) uses that key instead of its own.

### `benchpod lan-clients remove`

`benchpod lan-clients remove <name|key>`: unpair every computer with that name, or the
one key that starts with these hex digits (8 or more). Only over USB or embeddedci.com.

### `benchpod lan-clients clear`

Unpair every computer. Only over USB or embeddedci.com.

### `benchpod lan-pairing [on|off]`

Show or set LAN pairing (firmware 4.0.1 and later). `on`, the default: a computer on
Ethernet or Wi-Fi drives the pod only once it is paired. `off`: every computer on the
network may, as before 4.0.1. Only over USB or embeddedci.com. Stored on the pod.

### `benchpod usb-network [show|on|off]`

Show the pod's USB network setting, or turn its USB network adapter on or off
(firmware 3.9.0 and later). With `off` the pod re-enumerates as its USB console only,
so the computer sees no network adapter; `on` brings the adapter back. The setting
is stored and is separate from `lan-policy`, which covers Ethernet and Wi-Fi.

Only the device changes it: `off` over `--connection usb` (the USB link itself, or
the console), `on` over the USB console (the link does not exist while it is off).
Over Ethernet, Wi-Fi or `--connection embeddedci:<name>` it can only be read.
`benchpod status` shows the adapter as "network off (turned off on the pod)".

### `benchpod log-level [error|warn|info|debug]`

Show or set how much the pod prints on its USB console (firmware newer than 3.10.12).
`info` is the default. `debug` also prints the trace of every command
(`[cmd] <- ...`, `[cmd] -> ok ...`) and each retry of the cloud, Wi-Fi and DHCP
reconnect loops; `warn` and `error` print less. Errors always print. The level is
stored on the pod, so it survives a reboot and a firmware update; it is the same
setting as the console's `log` command. Any connection may read or set it.

```bash
benchpod log-level          # Console log level of the pod at ...: info
benchpod log-level debug
```

### `benchpod log`

Print the pod's recent log (firmware newer than 4.2.9): the last 3 KB or so since it
started, each line with the pod's uptime in seconds in front. Use it for a support
question without a serial console. It has IP addresses and the device ID, but never
Wi-Fi names, passwords, tokens or keys. It works over every connection; over Ethernet
or Wi-Fi the computer must be paired.

| Flag | Default | Purpose |
|------|---------|---------|
| `--previous` | `false` | Print the log of the boot before the pod crashed instead. Empty when there was none. |
| `--json` | `false` | Print `{"log", "previous"}`: this boot's log and the one before a crash (`""` without). |

```bash
benchpod log
benchpod log --previous
```

### `benchpod reboot`

A soft reboot (the default) restarts the processor. The DAC and control loop stop,
the DUT supplies switch off during reset, and the pod keeps its settings. On digital v4,
the 3.3 V and 1.8 V DUT outputs turn on again at boot.

A hard reboot (`--hard`) cycles the pod’s own power on supported hardware, including
digital v4 with firmware advertising `power_cycle` in the `hw` list from `status`.
Pods without this capability refuse with `BP0093`. Use a soft reboot or manually
cycle power on those pods.

The command waits until the pod answers again and
prints one line. A reply or a dropped connection right after sending counts as success.
Works over Ethernet, Wi-Fi, `usb`, `usb:<name>` and `embeddedci:<name>`. Needs a firmware
with the `reboot` command.

| Flag        | Default | Purpose                                                      |
|-------------|---------|--------------------------------------------------------------|
| `--soft`    | (on)    | Restart the processor. Cannot be combined with `--hard`.     |
| `--hard`    |         | Power-cycle a pod that advertises `power_cycle`. |
| `--no-wait` |         | Return as soon as the pod has taken the reboot.              |

```bash
benchpod reboot            # Pod at 192.168.1.150:8080 rebooted (soft), firmware 4.0.7.
benchpod reboot --no-wait  # Reboot (soft) sent to the pod at 192.168.1.150:8080.
```

### `benchpod sig-policy`

Show the pod's signature policy (always `required` from firmware 4.0) and how many release
keys it trusts. Over embeddedci.com, the pod's USB network adapter or the LAN. There is no
`set`: CLI 0.10 dropped the loosening. These flags apply to `show` too.

| Flag            | Default                      | Purpose                                                  |
|-----------------|------------------------------|----------------------------------------------------------|
| `--device-name` | (none)                       | Go through embeddedci.com to the registered pod with this name. |
| `--device-id`   | (none)                       | Go through embeddedci.com to the registered pod with this id. |
| `--server-url`  | `https://www.embeddedci.com` | embeddedci-server base URL.                              |
| `--token-file`  | `~/.config/benchpod-cli/token.json` | Token cache.                                      |

### `benchpod sig-policy show`

Same as `benchpod sig-policy`.

### `benchpod sig-lock`

Show the pod's signature lock, or set one of its two locks (firmware with the `sig_lock`
feature). No command over the network undoes them: only `sig-lock clear confirm` on the pod's
USB serial console clears them (someone at the pod). A USB DFU install does not clear them. With no flags it prints the policy (`pq-required` or
`format1-allowed`) and the signing keys the pod knows, with revoked ones marked.

- `--require-pq`: from now on the pod accepts only format 2 manifests (`.sig2`). The pod
  refuses it unless the running firmware was installed from a format 2 manifest; `--force`
  sets it anyway.
- `--revoke <id> --kind <kind>`: the pod refuses manifests signed by this key. The id is 16 hex
  digits; the kind is `ed25519`, `lms` or `lms-release`.

A change asks you to type its confirm word (`require-pq` or `revoke-key`). Without a terminal
the command refuses unless you pass `--yes`. Works over USB, a paired LAN computer and
`embeddedci:<name>` (an organization owner or admin).

| Flag           | Default | Purpose                                                        |
|----------------|---------|----------------------------------------------------------------|
| `--require-pq` |         | Accept only format 2 manifests from now on.                    |
| `--force`      |         | With `--require-pq`: set it even if the running firmware was not installed from a format 2 manifest. |
| `--revoke`     | (none)  | Revoke the signing key with this id (16 hex digits).           |
| `--kind`       | (none)  | Kind of the key to revoke: `ed25519`, `lms` or `lms-release`.  |
| `--yes`        |         | Do not ask for the confirm word (for scripts).                 |

```bash
benchpod sig-lock                                    # policy and keys
benchpod sig-lock --require-pq
benchpod sig-lock --revoke 21c9791a92a93dd1 --kind lms --yes
```

### `benchpod loader-update`

Replace the pod's boot loader with the one in the running firmware's release (firmware with the
`loader_update` feature). An update over the air installs only the firmware; this brings a loader
with new signing keys or fixes onto the pod without USB DFU. `benchpod sig-lock` shows per key
whether the loader trusts it. The new loader runs from the next reset.

With `--check` it only asks the pod: `would-update`, `same`, or why not (with a reason). Without
it, it runs the check, shows the result, and asks you to type `update-loader`. If the pod already
has this release's loader, nothing is written. Without a terminal the command refuses unless you
pass `--yes`.

The write takes about 0.1 s. A power cut during it leaves the pod without a working loader; it
then needs BOOT0 and USB DFU (`benchpod flash-self`). Keep the pod powered. Works over USB, a
paired LAN computer and `embeddedci:<name>` (an organization owner or admin).

| Flag      | Default | Purpose                                      |
|-----------|---------|----------------------------------------------|
| `--check` |         | Only check, do not write.                    |
| `--yes`   |         | Do not ask for the confirm word (for scripts). |

```bash
benchpod loader-update --check
benchpod loader-update
benchpod loader-update --yes
```

### `benchpod identity`

Show the pod's device identity (USB). See
[Device identity](#device-identity-show-and-wipe). No flags.

### `benchpod identity show`

Same as `benchpod identity`.

### `benchpod identity wipe`

Erase the pod's device key and make a new one (USB only: the console shows the
identity, the wipe goes over the pod's USB network adapter). The pod then needs to be
registered again.

| Flag    | Default | Purpose                      |
|---------|---------|------------------------------|
| `--yes` | off     | Do not ask for confirmation. |

### `benchpod cloud`

How the pod reaches embeddedci.com: a company CA and an HTTP proxy. See
[Cloud link](#cloud-link-company-ca-and-http-proxy). Changes need USB or
`--connection embeddedci:<name>` (an organization owner or admin; `ca set` needs
USB); the LAN can show them.

### `benchpod cloud ca`

Show the company CA certificates the pod holds (same as `cloud ca show`).

### `benchpod cloud ca show`

Show the company CA certificates the pod holds. No flags.

### `benchpod cloud ca set <file.pem>`

Check a PEM file (at most 16 KB) and store its CA certificates on the pod. Over USB
only: through the pod's USB network adapter on firmware 3.9.0+ (which may change the CA,
physical presence; the pod's Ethernet and Wi-Fi refuse it, and embeddedci.com does not
carry the upload), or the USB console on older firmware. No flags.

### `benchpod cloud ca clear`

Remove the company CA; the pod trusts only its built-in roots again. No flags.

### `benchpod cloud proxy`

Show the pod's HTTP proxy (same as `cloud proxy show`).

### `benchpod cloud proxy show`

Show the pod's HTTP proxy. The password is never reported. No flags.

### `benchpod cloud proxy set <host:port>`

Set the pod's HTTP proxy.

| Flag               | Default  | Purpose                                                         |
|--------------------|----------|-----------------------------------------------------------------|
| `--user`           | (none)   | Proxy user name (Basic authentication).                         |
| `--password`       | (prompt) | Proxy password (visible in shell history; prefer the prompt or `--password-stdin`). |
| `--password-stdin` | off      | Read the password from the first line of stdin.                 |

### `benchpod cloud proxy clear`

Remove the HTTP proxy; the pod connects to the cloud directly. No flags.

### `benchpod ci`

Run the CI suite a `benchpod-ci.yaml` defines, on one pod, and record it in a run folder.
The same as `benchpod ci run`. See [CI runs: `benchpod ci`](#ci-runs-benchpod-ci) for what
a run does, the file's reference and the exit codes.

| Flag           | Default | Purpose |
|----------------|---------|---------|
| `--file`, `-f` | `benchpod-ci.yaml` | The suite definition. |
| `--pod`        | (the default connection, else the one pod found) | The pod: a name (`benchpod-a1b2c3`) or any `--connection` value. |
| `--firmware`   | (`firmware.file`) | Flash this image instead, or `build:<id>` for a build uploaded to embeddedci.com. |
| `--step`       | (all)   | Run only this step id; repeatable or comma-separated. |
| `--out`        | (`./embeddedci-runs/<UTC time>-<suite>`) | The run folder. |
| `--no-upload`  | off     | Do not upload the run to embeddedci.com, whatever the file's `upload:` says. |
| `--keep-going` | off     | Go on after a required step fails. |
| `--repeat`     | `1`     | Run the steps N times (the firmware is flashed once); each case records its attempt. |
| `--json`       | off     | Print run.json on stdout instead of the summary (step output goes to stderr). |
| `--wait`       | (fail at once) | Wait this long for a pod another session holds, e.g. `10m`. |

### `benchpod ci run`

The same as `benchpod ci`, with the same flags.

| Flag           | Default | Purpose |
|----------------|---------|---------|
| `--file`, `-f` | `benchpod-ci.yaml` | The suite definition. |
| `--pod`        | (the default connection, else the one pod found) | The pod. |
| `--firmware`   | (`firmware.file`) | Another image, or `build:<id>`. |
| `--step`       | (all)   | Only these step ids. |
| `--out`        | (`./embeddedci-runs/...`) | The run folder. |
| `--no-upload`  | off     | Do not upload the run. |
| `--keep-going` | off     | Go on after a required step fails. |
| `--repeat`     | `1`     | Run the steps N times. |
| `--json`       | off     | Print run.json on stdout. |
| `--wait`       | (fail at once) | Wait for a busy pod. |

### `benchpod ci validate`

Check `benchpod-ci.yaml` without driving any hardware: keys, step kinds, durations, regexes,
expect metrics, `${VAR}` references, the firmware file, and that `import embeddedci` works for
the pytest steps' interpreters. With `--pod` it also reads the pod's status and its stored
wiring profiles (nothing is powered, flashed or leased) and checks `require.pod_firmware`, the
wiring profile and that the UART and power steps can run over that connection. Exit codes as
for `benchpod ci` (`4` when `require` is not met).

| Flag           | Default | Purpose |
|----------------|---------|---------|
| `--file`, `-f` | `benchpod-ci.yaml` | The suite definition. |
| `--pod`        | (none)  | Also check this pod, read only. |
| `--json`       | off     | Print the result as JSON. |

### `benchpod ci diff <a> [<b>]`

Compare two runs: `a` the older, `b` the newer. Two run folders (or run.json files) are
compared here; run ids are compared by embeddedci.com. `benchpod ci diff <id>` compares that
run with the previous valid run of its suite and DUT on any branch (`--baseline main`: the
last one on that branch), `benchpod ci diff <a> <b>` the two runs.

The rules are the same here and on embeddedci.com, so both show the same diff for the same two
runs. Two runs compare when they have the same suite and DUT, are both valid and used the same
wiring; otherwise the output says why they are incomparable and lists only the inputs that
changed. A different pod, board or connection is compared and flagged. The output lists:

- the inputs that changed: every field of `inputs` that differs (firmware hash, tests commit,
  pod firmware, tool versions, ...), except the GitHub run and the wiring snapshot;
- cases newly failing, fixed, still failing, new, removed and newly skipped. A case repeated
  with `--repeat` counts as failing when any attempt failed, and its duration and
  measurements are its last attempt's. A case that failed in `a` and is skipped in `b` is
  newly skipped, not fixed;
- every measurement in both runs with its change, `(b - a) / |a|` (none when `a` is 0),
  marked `limit` when `b` is outside its limits, `drift` when it changed more than its
  `drift` (`b`'s, else `a`'s), else `within`;
- cases that took 50 % and 200 ms longer, and pod commands whose median latency (the cases'
  medians weighted by their call counts) went up 50 % and 2 ms.

`--json` prints the same JSON as embeddedci.com's compare, with `found` (false when there is
no earlier run to compare with) and `a_run`, a summary of run `a`.

| Flag         | Default | Purpose |
|--------------|---------|---------|
| `--json`     | off     | Print the diff as JSON (the shape embeddedci.com's compare returns). |
| `--baseline` | (the previous run) | With one run id: compare with the last valid run of its suite and DUT on this branch. |

### `benchpod ci upload <run folder>`

Upload a run folder to embeddedci.com: a run made offline, with `--no-upload`, or whose
upload failed. It sends what a run uploads at its end (see [Uploading runs](#uploading-runs))
and writes `uploaded` into run.json. A run that is uploaded already is refused unless
`--again` (it then becomes a second run there). Needs `benchpod login` or `BENCHPOD_API_KEY`.

| Flag      | Default | Purpose |
|-----------|---------|---------|
| `--again` | off     | Upload a run that is uploaded already. |

### `benchpod ci list`

List the organization's runs on embeddedci.com, newest first: start time, suite, DUT,
outcome, passed and failed counts, the tests' branch and the run id (and the pod, when the
organization has more than one). With more runs than `--limit` it prints the `--before` value
for the next page.

| Flag       | Default | Purpose |
|------------|---------|---------|
| `--suite`  | (all)   | Only this suite. |
| `--dut`    | (all)   | Only this DUT. |
| `--build`  | (all)   | Only the runs of this build (its id on embeddedci.com). |
| `--pod`    | (all)   | Only the runs on this pod (its name or id). |
| `--ref`    | (all)   | Only the runs of tests on this branch. |
| `--before` | (newest) | The page after this time (the previous page's `next_before`). |
| `--limit`  | `20`    | How many runs, at most 200. |
| `--json`   | off     | Print the server's reply as JSON. |

### `benchpod ci show <run id|run folder>`

Show one run, from embeddedci.com by its id or from a local run folder or run.json: suite,
DUT, outcome and counts, its URL, the pod, firmware and tests commit, the failed cases with
their messages, and every measurement with its limits.

| Flag     | Default | Purpose |
|----------|---------|---------|
| `--json` | off     | Print the run as JSON (from embeddedci.com: the stored run.json with its id, URL, build and files). |

## Development

### Makefile targets

| Target        | What it does                                                 |
|---------------|--------------------------------------------------------------|
| `make build`  | Build `bin/benchpod` for the host.                           |
| `make run`    | Build and run the binary (pass args via `ARGS="..."`).       |
| `make test`   | `go test ./...`.                                             |
| `make vet`    | `go vet ./...`.                                              |
| `make fmt`    | `go fmt ./...`.                                              |
| `make tidy`   | `go mod tidy`.                                               |
| `make clean`  | Remove `bin/`.                                               |

## Releasing

Releases are cut by [GoReleaser](https://goreleaser.com) (`.goreleaser.yaml`)
from the `release` workflow, triggered by pushing a `v*` tag:

```sh
git tag v0.1.0 && git push origin v0.1.0
```

The tag is the version (GoReleaser sets `main.version` from it). Before anything
is published, the workflow checks that the tag is `vX.Y.Z` on a commit in `main`
and runs the full `ci` workflow (vet, tests, snapshot build).

The job runs on a **macOS** runner (the macOS binaries need cgo/IOKit; Linux and
Windows cross-compile from there with cgo off) and produces:

- the **GitHub Release** in this repo, with all six archives + `checksums.txt` —
  created with the workflow's default `GITHUB_TOKEN`;
- the updated `benchpod` cask in **`embeddedci-com/homebrew-tap`**. That tap is a
  separate repo, so the default token can't push to it; the cask step uses a
  **`TAP_GITHUB_TOKEN`** secret (a PAT with write access to the tap repo).

Every push/PR also runs a GoReleaser `--snapshot` build (`ci` workflow) so a
cross-platform break is caught before tagging.

## Layout

| Path                       | Purpose                                                                       |
|----------------------------|-------------------------------------------------------------------------------|
| `cmd/benchpod-cli/`        | CLI entry point and all subcommands (Cobra + Viper).                          |
| `internal/tcpclient/`      | TCP/JSON API client (commands, sessions, identity, SWD).                      |
| `internal/serialconsole/`  | USB CDC-ACM serial console client and port auto-detection.                    |
| `internal/openocd/`        | OpenOCD wrapper used by the `flash` command.                                  |
| `internal/spiflash/`       | SPI NOR flash driver over the pod's `spi_*` JSON commands (`spi-flash`).      |
| `internal/benchpodconfig/` | Local config (the saved `set-connection` target).                            |
| `internal/serverapi/`      | HTTP client for `embeddedci-server` (device-login, refresh).                  |
| `internal/authstore/`      | Token cache (`~/.config/benchpod-cli/token.json`).                            |
| `internal/ci/`             | `benchpod ci`: the `benchpod-ci.yaml` format, run.json, JUnit and `go test -json` readers, traces, diff. |
| `internal/seq/` | Timed sequences: finds a Python function and runs it on the pod's own clock (`sequence`). |
| `internal/sensors/` | Sensor definitions and stimuli, library version, and the pod's `sensor_*` commands. |
| `internal/progdev/` | Chip table and logic for the pod's `prog_flash` (generated from embeddedci-python). |
| `internal/detect/` | ID table and mapping behind `benchpod detect` (SWD, JTAG, USB to chip name). |
| `internal/errcatalog/` | Firmware error catalog (BP codes), synced by `scripts/sync-error-catalog.sh`. |
| `internal/cloudpod/` | Sends pod commands through embeddedci.com instead of the LAN port. |
| `internal/fwsign/` | Checks the signed manifests of firmware release assets. |
| `internal/expansion/` | GPIO expander chips and reading their pins over the pod's I2C master. |
| `internal/currentmonitor/` | External INA current monitors over the pod's I2C master. |
| `internal/features/` | Firmware and gateware feature table, synced by `scripts/sync-feature-map.sh`. |
