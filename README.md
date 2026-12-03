# BLEDOM Controller

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

An advanced web-based controller for "BLEDOM" Bluetooth Low Energy (BLE) LED light strips. This project provides a self-hosted agent that connects directly to your light strip, exposing a rich web interface for real-time control, powerful Lua scripting for custom animations, and robust scheduling.

## Features

- **Full Web Interface:** Control power, color, brightness, and hardware effects from any browser.
- **Lua Scripting Engine:** Write and save your own custom color patterns and animations directly in the UI.
- **High-Level Effects API:** Simple Lua functions like `breathe()`, `strobe()`, and `fade()` for creating complex animations with one line of code.
- **Live Pattern Editor:** A full-featured code editor (CodeMirror) is built into the web UI for creating, editing, and deleting Lua patterns.
- **MQTT & Home Assistant:** Full MQTT integration with Home Assistant Auto-Discovery. Control power, color, brightness, and trigger Lua patterns via MQTT. Status changes are broadcasted in real-time via MQTT and WebSockets.
- **Agent-Side Scheduling:** Use standard cron syntax to schedule commands (e.g., `power on`, `run pattern sunrise.lua`). Schedules are saved and persist across restarts.
- **On-Device Scheduling:** Sync the device's time and set its internal on/off schedule.
- **Dockerized & Cross-Platform:** Easy deployment using Docker and Docker Compose. On Linux, `tinygo/x/bluetooth` talks to the host BlueZ daemon over the system D-Bus socket, so the container does not need its own BlueZ stack.
- **Automatic Reconnection:** The agent constantly monitors the BLE connection and will automatically reconnect and resume patterns if the device disconnects.
- **Event-Driven Architecture:** Robust internal design featuring a centralized state, event bus, and a unified command pattern for reliable operation and easy extensibility.

## Getting Started

The easiest way to run the BLEDOM Controller is with Docker and Docker Compose.

### Prerequisites

- A Linux host with a working Bluetooth adapter (e.g., a Raspberry Pi, NUC, or any server).
- [Docker](https://docs.docker.com/engine/install/) and [Docker Compose](https://docs.docker.com/compose/install/) installed on the host.
- The host's BlueZ service must be running and not actively used by another application.
- The container must have access to the host system D-Bus socket at `/var/run/dbus/system_bus_socket`.

### Installation

1.  **Clone the repository (or just use the image):**
    If you want to run the controller without building it yourself, you can use the official Docker image from GitHub Container Registry:
    ```sh
    docker pull ghcr.io/azaone/bledom-controller:latest
    ```
    Alternatively, clone the repository to use the provided `compose.yml`:
    ```sh
    git clone https://github.com/AzaOne/bledom-controller.git
    cd bledom-controller
    ```

2.  **Prepare configuration and data:**
    - Copy `config.json.example` to `config.json` and edit it to configure your MQTT broker settings and Home Assistant discovery (enabled by default).
    - Set `server.enable_pprof` to `true` when you need runtime profiling endpoints (`/debug/pprof/*`).
    - The `patterns/` directory contains your Lua scripts. You can add your own `.lua` files here before starting.
    - Create the writable directory with `mkdir -p data`. The example config stores schedules in `data/schedules.json`. To migrate an existing installation, copy your existing schedules there, set `schedules_file` to `data/schedules.json`, and mount the directory as in the updated Compose example. The scheduler saves by atomically replacing the file. A single-file bind mount cannot be replaced.
    - For a preconfigured schedule on a fresh installation, copy `schedules.json.example` to `data/schedules.json`.

3.  **Run with Docker Compose:**
    First, create your own `compose.yml` file from the example:
    ```sh
    cp compose.example.yml compose.yml
    ```
    Then, start the controller in the background. Docker will automatically pull the image from GHCR if it's not present locally:
    ```sh
    docker compose up -d
    ```
    The example mounts the system D-Bus socket from the host and set `DBUS_SYSTEM_BUS_ADDRESS`, which allows `tinygo/x/bluetooth` to use the host BlueZ daemon via D-Bus.

4.  **Access the Web UI:**
    Open your web browser and navigate to `http://<your-host-ip>:8080`. An empty `server.allowed_origins` accepts the browser origin matching the request scheme, host and port. Set an explicit list for a reverse proxy that terminates HTTPS. Existing configs with a localhost-only list need the LAN origin or an empty list. The controller will automatically scan for and connect to your BLEDOM device.

## Usage

### Main Controls
- **Power, Color, Brightness:** Use the sliders and color pickers for direct control. These actions will stop any running Lua pattern.
- **Hardware Effects:** Select one of the built-in device patterns. This will also stop any running Lua pattern.

### Lua Patterns & Editor
- **Run a Pattern:** Select a pattern from the "Lua Patterns" dropdown and click "Run Pattern".
- **Stop a Pattern:** Click "Stop Pattern" to cancel the currently running script.
- **Unlock the editor:** Set `server.editor_token` to a strong random secret in the agent config and restart. Enter the token in the Lua panel on each browser connection. An empty token disables remote code loading, saving and deletion. Use HTTPS when sending the token outside a trusted LAN.
- **Edit a Pattern:**
    1. In the "Pattern Editor" section, select a file and click "Load".
    2. Make your changes in the code editor.
    3. To save, ensure the filename is correct and click "Save Pattern". To create a new file, change the filename to something new before saving.

### Scheduler (Agent)
The scheduler uses standard cron syntax to automate tasks. Older entries with unsupported commands are paused on load and remain available for editing.

- **Cron Syntax:** `MINUTE HOUR DAY-OF-MONTH MONTH DAY-OF-WEEK`
  - Use [crontab.guru](https://crontab.guru/) to easily build expressions.
- **Available Commands:**
    - `power on` / `power off`: Turns the lights on or off.
    - `pattern [filename.lua]`: Runs a specific Lua pattern file. Example: `pattern sunrise.lua`.

### MQTT and Home Assistant

Home Assistant discovery creates a separate BLEDOM Controller bridge device with a connection diagnostic, then links the LED strip device to it using `via_device`. The existing light entity unique ID is retained.

The default device topic is `bledom/strip`. Customize its two segments with `mqtt.topic_prefix` and `mqtt.device_id`. Subscribe to the device topic for the retained JSON snapshot of the agent's cached state. Send an empty JSON object to `bledom/strip/get` to republish it.

Stop the old agent and migrate automations to **bledom/strip/set** before starting the new version. Publish commands without retain. A single payload may combine power-on, color, brightness and effect. Send power-off on its own.

| Old command under bledom/ | New JSON payload |
|---|---|
| power/set | `{"state":"ON"}` or `{"state":"OFF"}` |
| brightness/set | `{"brightness":65}` |
| color/set | `{"color":{"r":255,"g":120,"b":0}}` |
| pattern/run | `{"effect":"sunrise.lua"}` |
| pattern/stop | `{"effect":"IDLE"}` |

Clear obsolete retained messages by publishing an empty retained payload to each previously used topic under the old prefix: `power/state`, `brightness/state`, `color/state`, `color/state/hex`, `pattern/state`, `availability`, `connection`, and any of the five command topics above that held retained commands. Keep the existing client ID and discovery prefix to retain the Home Assistant entity.

Subscribe to `bledom/bridge/devices` for capabilities, `bledom/bridge/state` for agent availability and `bledom/strip/availability` for Bluetooth availability. Send `{}` to `bledom/bridge/request/info` and subscribe to `bledom/bridge/response/info` for the protocol version and device count.

### Profiling (pprof)
If `server.enable_pprof` is enabled, the agent exposes profiling endpoints:

- `http://<host>:8080/debug/pprof/`
- `http://<host>:8080/debug/pprof/heap`
- `http://<host>:8080/debug/pprof/goroutine`

Example heap snapshot:
```sh
go tool pprof http://<host>:8080/debug/pprof/heap
```

## Lua API Reference

Patterns can use base Lua operations, math, string and table functions, and the clock helpers `os.date` and `os.time`. File, process, package and debug APIs are disabled.

#### Core Functions
- `set_power(boolean)`: Turns the LEDs on (`true`) or off (`false`).
- `set_color(r, g, b)`: Sets the color (values `0-255`).
- `set_brightness(value)`: Sets the brightness (value `1-100`).
- `sleep(milliseconds)`: Pauses the script. This sleep is cancellable by the "Stop Pattern" button.
- `should_stop()`: Returns `true` if the user has requested the pattern to stop. Check this in long loops to make your scripts responsive.
- `print(message)`: Logs a message to the agent's console output.

#### High-Level Effects
These are blocking functions that run a complete animation. They are also cancellable.

- `breathe(duration_ms)`: Performs a smooth pulse from 1% to 100% brightness and back. Set the color first.
  - *Example:* `set_color(0, 255, 255); breathe(4000)`
- `strobe(r, g, b, duration_ms, frequency_hz)`: Flashes a color for a total duration at a specific frequency.
  - *Example:* `strobe(255, 255, 255, 5000, 10)`
- `fade(r1, g1, b1, r2, g2, b2, duration_ms)`: Smoothly transitions from a start color to an end color.
  - *Example:* `fade(255, 0, 0, 0, 0, 255, 3000)`
- `fade_brightness(start_brightness, end_brightness, duration_ms)`: Smoothly transitions the brightness from a start value to an end value. Brightness values are 1-100. The color should be set beforehand. 
  - *Example:* `fade_brightness(100, 20, 2000)`: 2 second fade out to 20% brightness.


## Building from Source

If you prefer to run the agent without Docker:

1.  **Install Prerequisites:**
    - Go 1.25+
    - A Linux host with BlueZ running and the current user allowed to talk to the system D-Bus.
      - **Debian/Ubuntu:** `sudo apt update && sudo apt install bluez dbus`
      - **Arch Linux:** `sudo pacman -S bluez dbus`

2.  **Run the build script:**
    Local builds and CI use the same script. It checks Go formatting, verifies module checksums, syncs the embedded UI, runs `go vet` and race-enabled tests, then writes Linux amd64 and arm64 binaries to `build/`. The race detector requires a C compiler on the build host.
    ```sh
    ./build.sh
    ```

Run `./build/bledom-controller-linux-amd64 --version` to print the embedded Git description. Release tags follow the `MAJOR.MINOR.PATCH` format without a `v` prefix, for example `0.1.16`. Create a tag and push it with `git tag 0.1.16` and `git push origin 0.1.16`. The build embeds the latest matching tag, commit distance, abbreviated commit hash and a `-dirty` suffix when tracked files have changes. Before the first numeric release tag, the version falls back to the abbreviated commit hash.

3.  **Run the agent:**
    The binary includes the web UI. Keep the `patterns/` directory in the working directory if you want the default pattern path to work unchanged. If a local `web/` directory is present, it is used as a live override for frontend development.
    ```sh
    ./build/bledom-controller-linux-amd64
    ```

If you change files under `web/`, resync the embedded copy before rebuilding:
```sh
go run ./internal/server/webassets/cmd/syncweb
```

## Project Structure

- `cmd/agent/main.go`: Application entry point.
- `internal/agent`: Core agent logic, ties all services together.
- `internal/core`: Core domain models, state management, event bus, and unified command pattern.
- `internal/ble`: Handles Bluetooth LE connection and command packets.
- `internal/lua`: The Lua scripting engine and Go function bindings.
- `internal/mqtt`: Handles MQTT connections, HA Auto-Discovery, and message mapping.
- `internal/server`: The WebSocket and HTTP server.
- `internal/scheduler`: The cron-based job scheduler.
- `web/`: Source frontend HTML, CSS, and JavaScript.
- `internal/server/webassets/dist/`: Generated copy of `web/` that is embedded into the binary.
- `patterns/`: Default location for user-created Lua patterns.
- `Dockerfile`: Defines the container for production deployment.
- `compose.yml`: Easy-to-use Docker Compose file for deployment.

## Contributing

Contributions, issues, and feature requests are welcome! Feel free to check the [issues page](https://github.com/AzaOne/bledom-controller/issues).

## License

This project is licensed under the MIT License. See the [LICENSE](./LICENSE) file for details.
