# llama-launcher

[![Release](https://img.shields.io/github/v/release/airiclenz/llama-launcher)](https://github.com/airiclenz/llama-launcher/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE.md)
[![Go Reference](https://pkg.go.dev/badge/github.com/airiclenz/llama-launcher/launcher.svg)](https://pkg.go.dev/github.com/airiclenz/llama-launcher/launcher)

A terminal tool for managing local LLM servers through named configuration profiles. Supports [llama.cpp](https://github.com/ggerganov/llama.cpp), [Ollama](https://ollama.com), [LM Studio](https://lmstudio.ai), [Splash](https://github.com/incoai/splash) (an MLX-based server for Apple Silicon), and [vLLM](https://github.com/vllm-project/vllm) as backends. Define your models and parameters once in a YAML file, then load and switch between them with a single command or an interactive TUI.

`llama-launcher` is a process manager, not a request router: it starts and stops LLM servers and tells them which model to load. Clients talk to each server directly via its native address. The launcher exits after dispatching work, consuming zero resident memory while the server runs.

<p align="center">
  <img src="media/screen_1.png" alt="llama-launcher interactive menu with server status, memory readout, and actions" width="600">
</p>

<p align="center">
  <img src="media/screen_2.png" alt="llama-launcher profile picker" width="550">
</p>

## Install

### Homebrew (macOS and Linux)

```bash
brew tap airiclenz/tap
brew install llama-launcher
```

The formula installs prebuilt binaries for macOS and Linux on arm64 and amd64, so no Go toolchain is needed. It installs the `llama-launcher` CLI and the optional `llama-launcher-mcp` control-plane adapter (see [Remote control from a container](#remote-control-from-a-container-mcp)). The adapter is inert until you start it. The formula also installs bash, zsh and fish completions (see [Shell completions](#shell-completions)).

### From source

Requires Go 1.26+.

```bash
make build      # => ./llama-launcher, for local testing
```

Installation is deliberately Homebrew-only; `make install` just points you there.

## Requirements

Building from source needs Go 1.26+; the Homebrew binaries need no toolchain. At run time the launcher shells out to these programs, looked up on `PATH`. Only the backend binaries you actually start are needed, and a missing helper disables the one feature that uses it rather than the whole launcher.

| Program | OS | Used for | Without it |
|---------|----|----------|------------|
| `llama-server`, `ollama`, `lms`, `splash`, `vllm` | all | Starting the backend a profile names (`lms` also stops LM Studio) | Starting that backend fails with `server binary not found` |
| `lsof` | macOS, Linux | Finding the process listening on the shared port: `stop`, and the port-conflict check before a start | `stop` cannot find the server by its port, and a taken port is not reported with its holder |
| `ps` | macOS, Linux | Naming a port's occupant, a server's uptime, finding a Splash or vLLM that is still loading | Occupants go unnamed, uptime shows `0s`, a loading Splash or vLLM is not found |
| `tail` | macOS, Linux | `llama-launcher logs` and the menu's *Show log* | The log cannot be shown |
| `sysctl`, `vm_stat`, `ioreg` | macOS | The TUI's [memory readout](#memory-readout) | The readout is left out (`ioreg` only feeds the GPU fields) |
| `security` | macOS | Moving a literal `api_key` into the Keychain | The secret-store offer is not made |
| `secret-tool` | Linux | Moving a literal `api_key` into the Secret Service | The secret-store offer is not made |
| `sh` / `cmd /C` | macOS, Linux / Windows | Running an [`api_key_cmd`](#api-keys) | The key cannot be resolved |
| `open` | macOS | The menu's *Edit config* (opens the file in your default app) | — |
| `$VISUAL`, else `$EDITOR` | Linux, Windows | The menu's *Edit config* | *Edit config* is not offered |
| `llama-launcher` | all | `llama-launcher-mcp` runs the CLI for every tool call (`--llama-launcher-bin`) | The adapter refuses to start |

On Windows the launcher has no unix process control, so it neither starts nor stops `llama-server`, `ollama serve`, `splash` or `vllm` (see [Supported platforms](#supported-platforms)).

## Quick start

```bash
# First run generates an example config, reloads it and opens the profile menu
llama-launcher
# => Created example config at: ~/.config/llama-launcher/config.yaml

# Edit the config with your model paths; the menu picks changes up on its own
llama-launcher
```

## Configuration

The config lives at `~/.config/llama-launcher/config.yaml` (override with `--config` or `LLAMA_LAUNCHER_CONFIG`). The generated example is fully commented and documents every option — [`internal/launcher/defaults/config.yaml`](internal/launcher/defaults/config.yaml) is the complete reference. A minimal config looks like this:

```yaml
servers:
  llamacpp: true

models_dir: ~/Models     # base directory for model files (llamacpp)

defaults:                # shared by all profiles
  gpu_layers: 99
  threads: 8
  context_size: 8192

profiles:
  qwen-coder:
    title: "Qwen 2.5 Coder 32B"
    server: llamacpp
    model: qwen2.5-coder-32b-q4_k_m.gguf   # relative to models_dir
    context_size: 32768
    is_favourite: true                     # pinned to the top of menus

  llama-8b:
    server: llamacpp
    model: llama-3.1-8b-instruct-q5_k_m.gguf
```

Parameters merge in three tiers: **profile > defaults > built-in fallbacks**. "Not set" is always distinct from zero. Not every parameter applies to every backend — the commented example config has the full parameter/backend matrix.

Other top-level options control launcher behaviour (`auto_stop_server`, `auto_unload`, `log_retention`, and the startup wait `startup_stall_timeout` / `startup_max_wait`) and the TUI (`display_centered`, `auto_close`, `sort_alphabetically`, `refresh_duration`, and the memory readout below).

`log_retention: N` deletes logs older than N days whenever a server starts (`0` or unset keeps them). A profile may set its own `log_retention` to keep its logs longer or shorter than the global value — `0` keeps them; a profile without one uses the global value. `llama-launcher logs clean` ignores both and uses its own `--days`.

### Backends

| Backend | Default address | Model reference |
|---------|-----------------|-----------------|
| `llamacpp` | `127.0.0.1:8080` | File path (relative to `models_dir` or absolute) |
| `ollama` | `localhost:11434` | Ollama model name (e.g. `llama3.1:8b`, pulled first) |
| `lmstudio` | `localhost:1234` | LM Studio model key (e.g. `lmstudio-community/meta-llama-3.1-8b-instruct`) |
| `splash` | `127.0.0.1:8000` | Hugging Face `owner/repo` id (e.g. `mlx-community/Qwen3.8-27B-4bit`), installed once via `splash serve --model …`; or, with `--model-dir <path>` in `extra_args`, the name the API reports for a Model on local disk (`owner/repo`, optionally `:VARIANT`) |
| `vllm` | `127.0.0.1:8000` | Hugging Face `owner/repo` id (e.g. `Qwen/Qwen3-8B`) or an absolute path to a local model directory |

vLLM and Splash both default to `127.0.0.1:8000`. To run them side by side, give one of the Profiles a distinct `port`; otherwise both target one address, and only one server can hold an address at a time ([ADR-0006](.capcom/knowledge/decisions/adr-0006.md)).

For each backend, the launcher knows how to start the server (fork-and-detach for `llamacpp`, `splash` and `vllm`; `ollama serve` for Ollama; `lms server start` for LM Studio) and how to stop it. `stop` is unconditional — the launcher does not distinguish servers it started from servers that were already running (see [ADR-0001](.capcom/knowledge/decisions/adr-0001.md)). Multiple instances may run concurrently as long as each binds a distinct `host:port`.

#### Ollama

A Profile's own `context_size` is sent with the load request as `options.num_ctx`; `defaults.context_size` is not inherited for Ollama, so a Profile without its own value loads at Ollama's default context length. Ollama reloads a Model whenever a request's options differ, so the size holds only while your clients send the same `num_ctx` — or run the Ollama server with `OLLAMA_CONTEXT_LENGTH` set instead. No other Profile parameter reaches Ollama.

#### Splash

Splash, like `llamacpp`, is restarted to switch models: each profile starts `splash serve --model <owner/repo>` with its own settings, plus `--model-dir <path>` from its `extra_args` when it serves a Model from local disk.

- **Put `splash` on `PATH`.** The launcher runs whatever `splash` command it finds there. For a source checkout, use a small wrapper script rather than a symlink — the checkout's script finds its own directory from the path it was called by, which a symlink breaks:

  ```bash
  printf '#!/bin/sh\nexec "$HOME/Repos/splash/splash" "$@"\n' > ~/.local/bin/splash && chmod +x ~/.local/bin/splash
  ```

  A launcher or MCP adapter started by launchd does not see your shell's `PATH`, so its `PATH` must include the wrapper's directory (e.g. `~/.local/bin`) too.
- **Install each model once, by hand.** Run `splash serve --model <owner/repo>` in a terminal; the first run downloads the model, which can take around twenty minutes. The launcher checks the Hugging Face cache (`$HF_HUB_CACHE`, else `$HF_HOME/hub`, else `$XDG_CACHE_HOME/huggingface/hub`, else `~/.cache/huggingface/hub`) for the installed model and refuses a profile whose model is not there, naming that command. It never starts the download itself ([ADR-0014](.capcom/knowledge/decisions/adr-0014.md)). A profile whose `extra_args` carry `--model-dir <path>` is the exception: it names a local GGUF file or GGUF/MLX directory, and the launcher runs no install check for it. The path must be absolute or start with `~`, and must exist; `model` is then the name the API reports, `owner/repo` optionally followed by `:VARIANT`, and `extra_args` reach Splash as written.
- **Parameters.** `context_size` becomes `--max-context`, and `host` / `port` become `--host` / `--port`. Sampling parameters are ignored. Pass any other Splash flag — reasoning effort, KV format, max memory — through the profile's `extra_args`.
- **Network access.** Splash refuses requests whose `Host` names a host it does not know. When a profile's `host` is not loopback (for example `0.0.0.0` or a LAN address), the launcher adds `--allowed-host` for the machine's hostname and its short form (`Apollo-II.local` and `Apollo-II`), so LAN clients can reach it by IP or by hostname. Add `--allowed-host` to `extra_args` only for other names, such as a reverse proxy or a DNS alias. A Splash bound to `0.0.0.0` is still probed, listed and stopped by its configured address; the launcher's own checks reach it over loopback.

#### vLLM

[vLLM](https://github.com/vllm-project/vllm), like `llamacpp` and Splash, is restarted to switch models: each profile starts `vllm serve <model>` with its own settings, and unloading the model stops the server.

- **Put `vllm` on `PATH`.** The launcher runs whatever `vllm` command it finds there — usually the script in the virtualenv or `uv tool` directory vLLM was installed into. A launcher or MCP adapter started by launchd does not see your shell's `PATH`, so its `PATH` must include that directory too.
- **Model references.** `model` is a Hugging Face `owner/repo` id (e.g. `Qwen/Qwen3-8B`) or an absolute path to a local model directory, passed to `vllm serve` as-is. There is no install check: vLLM downloads a missing model itself.
- **The first start downloads the model.** vLLM fetches a model it does not have yet before it starts listening, so the first start of a profile can take a long time. The launcher waits for it up to `startup_max_wait`; raise that for a large model. While it downloads or loads, `status` shows the server as `starting…` and `stop` can end it.
- **Parameters.** `context_size` becomes `--max-model-len`, `parallel` becomes `--max-num-seqs`, and `host` / `port` become `--host` / `--port`. Sampling parameters are ignored. Pass any other vLLM flag — `--gpu-memory-utilization`, `--dtype`, `--served-model-name` — through the profile's `extra_args`.
- **API key.** A configured `api_key` is exported as `VLLM_API_KEY` into the server's environment, never put on the command line (see [API keys](#api-keys)).
- **Shared default address.** vLLM and Splash both default to `127.0.0.1:8000`. Give one of the profiles a distinct `port` to run both at once.

### API keys

Each entry in the `servers` section can carry an optional API key by switching from the bool form to the mapping form (`enabled` defaults to `true` when omitted):

```yaml
servers:
  llamacpp:
    api_key: "secret"
  lmstudio:
    enabled: true
    api_key: "lm-studio-abc123..."
  ollama: false
```

The key doesn't have to live in the file. `api_key_cmd` names a command whose standard output *is* the key — typically a lookup in your secret store:

```yaml
servers:
  llamacpp:
    api_key_cmd: "security find-generic-password -s llama-launcher -a llamacpp -w"
```

The command is handed whole to a shell (pipelines work) and runs once at startup for every enabled server, and again only when you change the command. Because any line there runs as you, on macOS and Linux the launcher runs it only from a config file you own that nobody else can write: a file owned by another account, or group- or world-writable, stops the launcher with an error naming the file and the fix (`chmod 600 <path>`), and nothing runs. `config validate` does not check this — the next load does. Set `api_key` or `api_key_cmd`, never both. If you *do* want a literal key to stay in the file, set `plaintext_key_ok: true` on the entry so nothing offers to move it into a secret store.

While a literal key sits in the file without `plaintext_key_ok: true`, running `llama-launcher` with no arguments raises one offer before the menu — move the key(s) into your machine's secret store (the entry's `api_key` line becomes an `api_key_cmd` line, and only after the stored key has been read back through it), not now (asked again next launch), or never for these entries (records `plaintext_key_ok: true`). Subcommands never prompt, so they print a one-line warning naming the entries, the config file this run read, and the ways out by hand instead.

The launcher is not a proxy, so what the key does depends on the backend:

| Backend | Effect of `api_key` |
|---------|---------------------|
| `llamacpp` | Exported as `LLAMA_API_KEY` into the launched server's environment — llama-server then rejects client requests without `Authorization: Bearer <key>` (its `/health` endpoint stays open). Deliberately never put on the command line, so the key does not show up in `ps`. |
| `lmstudio` | LM Studio manages its own token: enable *Require API token* in its Server Settings, generate a token there, and paste it here so the launcher's health checks and model loads keep working. |
| `ollama` | Ollama has no native authentication. Set a key only when the instance sits behind an authenticating reverse proxy; the launcher then sends it with its own requests. |
| `splash` | Exported as `SPLASH_API_KEY` into the launched server's environment — Splash then rejects client requests without `Authorization: Bearer <key>`. Never put on the command line. |
| `vllm` | Exported as `VLLM_API_KEY` into the launched server's environment — vLLM then rejects requests to its `/v1/*` endpoints without `Authorization: Bearer <key>`. Never put on the command line. |

`api_key_cmd` has the same effect as `api_key` for every backend: the key it prints is used exactly as a literal `api_key` would be.

In all cases the launcher attaches the key as a `Bearer` header to the HTTP calls it makes itself (health checks, model load/unload, model listing). The config file is created with mode 0600. For `llamacpp`, an `extra_args` `--api-key` does not replace the configured key: llama-server appends it, so *both* keys are accepted (observed on llama.cpp b10851) — and that literal extra key *is* visible in `ps`. To change the key, change `api_key` rather than adding an override.

Log text the launcher shows you — `llama-launcher logs`, the menu's *Show log*, the log tail printed when a server dies at start, and the MCP `tail_log` tool — has the configured key and any `--api-key` value replaced with `[redacted]`. The log files on disk are left as the server wrote them.

### Memory readout

The TUI's status header shows a live memory + swap readout (macOS), fully customizable via `memory_status_format` — colored spans, 24-bit colors, and bar-graph gauges:

```yaml
memory_status_format: "{bold}Free RAM:{reset} {yellow}{free_ram} {bright-blue}{free_ram_pct}{reset} {used_ram_pct:bar} ✦ {bold}Swap:{reset} {yellow}{swap_used}{reset} ✦ {bold}GPU:{reset} {gpu_util_pct:bar}"
```

<details>
<summary>Placeholders, style tags, and bar syntax</summary>

#### Placeholders

| Placeholder | Value |
|-------------|-------|
| `{free_ram}` | Available RAM (free + inactive + speculative + purgeable pages), humanised |
| `{used_ram}` | `total_ram - free_ram`, humanised |
| `{total_ram}` | Total physical RAM, humanised |
| `{compressed_ram}` | Bytes held by the kernel's memory compressor, humanised |
| `{swap_used}` / `{swap_total}` / `{free_swap}` | Swap in use / allocated / remaining, humanised |
| `{free_ram_pct}` / `{used_ram_pct}` | Rounded integer percentages of total RAM (e.g. `38%`) |
| `{swap_used_pct}` | Percentage of allocated swap; `0%` when swap is disabled |
| `{gpu_util_pct}` | GPU `Device Utilization %` from `ioreg` (Apple Silicon only) |
| `{gpu_used_ram}` / `{gpu_alloc_ram}` | Unified RAM held by / allocated to the GPU (Apple Silicon only) |

Byte values are rendered macOS-style: 1024-based units with one decimal (`12.4GB`), whole values drop the decimal (`8GB`). Unknown placeholders are left in place.

#### Style tags

| Tags | Effect |
|------|--------|
| `{black}` `{red}` `{green}` `{yellow}` `{blue}` `{magenta}` `{cyan}` `{white}` `{gray}` | Standard ANSI colors |
| `{bright-red}` … `{bright-white}` | Bright ANSI variants |
| `{0}` … `{255}` | 256-color palette index, e.g. `{208}` |
| `{#rrggbb}` | Exact 24-bit color, e.g. `{#7aa2f7}` (short `{#rgb}` works too) |
| `{bold}` `{dim}` `{reset}` | Text styles / back to terminal default |

Named colors are resolved by your terminal theme; palette-index and hex colors render the same everywhere. A template without style tags or bars keeps the classic all-dim rendering; as soon as it contains one, you control all styling yourself.

#### Bar graphs

Any percentage placeholder can render as a value-less bar gauge: `{pct_name:bar[:width[:color[:bgcolor]]]}`. Trailing parts are optional and fall back to the `memory_status_bar` block:

```yaml
memory_status_bar:    # defaults for every {..._pct:bar} token
  width: 10           # cells, clamped to 1–40
  color: green        # filled portion
  background: gray    # empty portion
```

Bars fill with block glyphs (eighth-block partials give 8 fill levels per cell) against a solid background — one continuous strip. Colors accept the same three forms as style tags. Malformed tokens are passed through literally, so typos are visible rather than silently dropped.

</details>

See the [technical design doc](llama-launcher.TDD.md) for full schema details and behavior.

## Usage

### Interactive mode

Run without arguments to get the TUI menu. It adapts to three states:

- **Stopped** — select a profile to start the server and load a model
- **Running with model** — switch models, unload model, stop server, show log, show model config, edit config
- **Running (no model)** — load a profile, stop server, show log, edit config

**Edit config** opens the config file with `open` on macOS (the default app for `.yaml` files). On other platforms it runs `$VISUAL`, or `$EDITOR` if `$VISUAL` is unset, in the terminal (a value with flags such as `code -w` works) and waits for the editor to exit. If neither is set, the menu leaves the item out.

**Switch model** asks before loading: after you pick a profile it lists only the parameters that change (`old → new`, `—` where one side does not set it), and enter (or a click on `[ Switch ]`) switches while `q` (or a click on `[ Cancel ]`) cancels. The button under the pointer lights up; a click anywhere else in the popup does nothing. Without a terminal it prints the same list and asks `Switch? [y/N]`.

The menu takes the mouse as well as the keyboard: the selection follows the pointer as you hover over the rows, a click picks the row under it, and the scroll wheel moves the selection. A click or wheel scroll closes an information popup, as any key does. The still-loading popup and the numbered fallback are keyboard-only.

When more than one instance is running, the relevant actions (stop, unload, show log) present an instance picker disambiguated by `host:port`.

Each profile row shows its title, the effective context size the backend will actually receive (compacted to `4K` / `65K` / `131K` / `1M`), a `[server]` tag when more than one backend is enabled, and the `★` favourite marker:

```
▸ DeepSeek Coder V2 Lite    65K  [LLaMA.cpp]
  Qwen 2.5 32B             131K  [LLaMA.cpp]
  reasoning-phi                  [Ollama   ]
```

The `reasoning-phi` row is blank because that Ollama Profile sets no `context_size` of its own — for Ollama only a Profile's own value is sent (`defaults.context_size` is not inherited), and the column only shows what the backend is actually sent.

### CLI commands

```bash
llama-launcher load <profile> [--restart]   # Activate a profile (no-op if already active; --restart forces)
llama-launcher reload [target]              # Re-activate an instance's active profile with the current config
llama-launcher unload [profile]             # Unload model from the matching instance
llama-launcher start [--profile p]          # Start server without a model (llamacpp, splash, vllm need --profile)
llama-launcher stop [target]                # Stop a server (target = host:port or backend name)
llama-launcher status [--json]              # Show all running instances (--json for structured output)
llama-launcher list [--json]                # List available profiles (--json for structured output)
llama-launcher logs [target] [-f]           # Tail an instance's log
llama-launcher logs clean [--days N|--all]  # Remove old log files
llama-launcher autostart print <profile>    # Print a launchd plist that loads a profile at login
llama-launcher autostart install <profile>  # Load a profile now and at every login (macOS)
llama-launcher autostart remove <profile>   # Stop loading a profile at login (macOS)
llama-launcher config validate              # Check config file for errors
llama-launcher config init [--force]        # Generate example config (--force overwrites)
llama-launcher config reset                 # Reset config to the example (overwrites)
llama-launcher version                      # Print version
llama-launcher completions bash|zsh|fish    # Print a shell completion script
```

#### Shell completions

`completions` prints a script that completes subcommands, flags, profile names (after `load`, `unload`, `start --profile` and `autostart print|install|remove`) and enabled backend names (after `stop`, `reload` and `logs`). The names are read from your config on every tab press, so new profiles complete without regenerating the script; with no config, only subcommands and flags complete. A tab press never runs an `api_key_cmd`.

```bash
# bash (~/.bashrc) — eval rather than source <(…), which the bash 3.2 that ships with macOS ignores
eval "$(llama-launcher completions bash)"

# zsh (~/.zshrc, after compinit)
source <(llama-launcher completions zsh)

# fish
llama-launcher completions fish > ~/.config/fish/completions/llama-launcher.fish
```

A server that is still loading its model (llama.cpp answers its health endpoint with 503 for the whole load) is a first-class instance: `status` and the interactive menu show it as `starting…`, and `stop` / `unload` can target it. A plain `load` refuses to displace a still-loading server so a mistyped command cannot throw away a long model load; pass `--restart` to stop and replace it ([ADR-0010](.capcom/knowledge/decisions/adr-0010.md)). Splash and vLLM bind their port only once the model has loaded, so the launcher finds a loading Splash or vLLM server by its process instead (a launch for that host and port with nothing listening yet) and treats it the same way ([ADR-0015](.capcom/knowledge/decisions/adr-0015.md)). Windows is the exception: the launcher cannot read the process table there, so a loading Splash or vLLM stays hidden until it is ready. When a load started from the interactive menu outlasts the startup wait, the menu does not report an error: it keeps watching in a `Still loading` popup that ticks the elapsed time, prints the usual confirmation once the server is ready, and reports an error only if the server stops running. Press Esc to return to the menu and leave the server loading. `llama-launcher load` (and `start --profile`) does the same without a popup: it prints a `Still loading <profile>… m:ss` line every 10 seconds and exits 0 once the server is ready, or exits 3 if the server stops running or is still not healthy after `startup_max_wait` (default 10 minutes) from the start of the load. Ctrl+C ends the command and leaves the server loading.

A server that rejects the configured `api_key` (it answers every backend probing its address with 401 or 403) does not vanish either: `stop` still stops it by signalling whatever listens there, and reports `Stopped server at <host:port>` because no backend could identify it. `load` and `unload` against it fail with the "check api_key" error, and `auto_stop_server` leaves it alone. Only an explicit `stop` touches it. `status`, the menu and every server listing show it as `auth failed at <host:port> — check api_key in the servers section`, and `status --json` reports it as an entry with `"backend": ""`, `"running": false` and `"auth_failed": true` (every other entry carries `"auth_failed": false`).

### Start at login (macOS)

`autostart install <profile>` makes launchd load a profile every time you log in:

```bash
llama-launcher autostart install chat
# => Installed launch agent: /Users/you/Library/LaunchAgents/com.github.airiclenz.llama-launcher.chat.plist
# => Loading chat now, and at every login (output: /Users/you/.config/llama-launcher/logs/autostart-chat.log).
```

The agent runs `llama-launcher --config <your config> load <profile>` once and exits; the server it starts keeps running, and nothing restarts it if it stops. Installing loads the profile **right away**, exactly as `load` would — replacing whatever holds its address, and stopping other servers when `auto_stop_server` is set. Installing again replaces the agent. The agent records your config path, the launcher's path and the `PATH`, `HF_HOME`, `HF_HUB_CACHE` and `XDG_CACHE_HOME` of the shell you ran it in, so run it again after moving any of them. The job's own output goes to `autostart-<profile>.log` in `log_dir`.

`autostart remove <profile>` unloads the agent from launchd and deletes the plist; a server it started keeps running (`llama-launcher stop` stops it). `autostart print <profile>` writes the plist to stdout without installing anything, on any OS — to inspect it or install it by hand. `install` and `remove` need launchd and exit with an error elsewhere.

### When the port is already taken

Starting a llama.cpp server checks the target port first, and refuses before forking if another process is listening there:

```
Error: port 1111 is already in use — LLaMA.cpp cannot bind 0.0.0.0:1111
Listening now:
  PID 15481 (llama-server)
  PID 62070 (Code Helper (Plugin))
Stop the occupying process, or give this profile a different `port` — in its own section or under `defaults`
```

Any interface counts: a process holding `127.0.0.1:<port>` blocks a `0.0.0.0` bind just as a wildcard listener does. That case is worth knowing about, because a foreign listener on loopback also *shadows* your server — the launcher's health probes reach the squatter instead, so `status` reports nothing running and every command waits out a timeout before answering. Editors and IDEs are a common source: VS Code's Remote-SSH and Dev Containers automatically forward ports from the remote machine onto the same local port number, which will quietly take over a port your local server already owns. `lsof -nP -iTCP:<port> -sTCP:LISTEN` shows every holder.

## Remote control from a container (MCP)

`llama-launcher` itself has no network surface — it is a one-shot CLI ([ADR-0002](.capcom/knowledge/decisions/adr-0002.md)). When a client on another machine needs to control which model is running — typically a coding agent in a container reaching back to the host — an **optional, separate** binary, `llama-launcher-mcp`, exposes the lifecycle commands as [MCP](https://modelcontextprotocol.io) tools over HTTP. It runs on the host, implements every tool by shelling out to the CLI, and never proxies inference traffic ([ADR-0008](.capcom/knowledge/decisions/adr-0008.md)).

Tools: `list_profiles`, `server_status`, `tail_log` (read) and `load_profile`, `unload_model`, `start_server`, `stop_server` (mutating, omitted under `--read-only`).

**Trust model:** access is gated by a **source-IP allowlist**, not a token. Bind the listener to the host's container-facing bridge interface (not `0.0.0.0`) and allow the container — by IP, CIDR, hostname, or simply by naming the bridge interface so any IP the bridge hands the container is covered. The client receives no secret it could leak — appropriate when the remote is a cloud LLM agent you don't want to hand credentials to.

```bash
llama-launcher-mcp --listen 192.168.64.1:7331 --allow-interface bridge100
#   --listen           container-facing bridge IP:port (not 0.0.0.0)
#   --allow-interface  local interface whose subnet(s) to allow; repeatable
#   --allow            client IP, CIDR, or hostname; repeatable; loopback by
#                      default. Hostnames resolve once at startup — prefer
#                      --allow-interface or a private CIDR (192.168.64.0/24).
#   --llama-launcher-bin  path to the CLI (default: PATH lookup)
#   --config           llama-launcher config path, forwarded to each call
#   --read-only        expose only the read tools
```

Then point the container's MCP client at `http://192.168.64.1:7331/mcp` — no token, just the URL.

## Using llama-launcher as a Go library

The launcher is importable as well as runnable: the `launcher/` package is a curated Go API over the same core, so your program can load a profile, see what is running, and stop or unload it in-process instead of shelling out to the CLI ([ADR-0011](.capcom/knowledge/decisions/adr-0011.md), [TDD §16](llama-launcher.TDD.md#16-public-library-facade)).

```bash
go get github.com/airiclenz/llama-launcher/launcher@v1.8.1
```

```go
cfg, err := launcher.LoadConfig(launcher.DefaultConfigPath(), func(warning string) {
	log.Printf("config warning: %s", warning)
})
if err != nil {
	return err
}
profile, err := cfg.ResolveProfile("qwen-coder") // merged with defaults (an Ollama Profile keeps only its own context_size), model path resolved
if err != nil {
	return err
}
go func() { // the lifecycle verbs block — run them off your UI goroutine
	inst, started, err := launcher.LoadProfile(cfg, profile, false,
		func(step string) { log.Printf("step: %s", step) },       // progress
		func(notice string) { log.Printf("notice: %s", notice) }, // e.g. the drift notice
	)
	if err != nil {
		log.Printf("load failed: %v", err)
		return
	}
	log.Printf("%s serving at %s (server started: %v)", profile.Name, inst.Addr(), started)

	// Stop is also how you cancel a load that is still in flight.
	if _, err := launcher.Stop(inst.Addr()); err != nil {
		log.Printf("stop failed: %v", err)
	}
}()
```

The rest of the surface is `DiscoverRunningInstances(cfg)`, `Unload(backend, addr)`, and five sentinels for `errors.Is`: `ErrConfigNotFound`, `ErrNotRunning`, `ErrStartupTimeout`, `ErrLoadCanceled` and `ErrUnsupported`. The library never writes to your stderr except through `Config.Reload`, the CLI's re-read entry point — re-read a changed config by calling `LoadConfig` again. Warnings arrive through the callbacks, and a `nil` callback discards them. `Unload` acts only on the backend you name: when another backend's server holds the address it returns an error matching `ErrNotRunning` and touches nothing.

`ErrStartupTimeout` is the one worth handling explicitly: it means the activation wait expired, not that the load failed. The launcher deliberately leaves the server running, so treat it as "not yet" and keep watching the address with `DiscoverRunningInstances`. `ErrLoadCanceled` is its counterpart: the server the load started was stopped before it became healthy — the result of calling `Stop` on that address from another goroutine — and the load returns promptly instead of waiting out the window. A server that crashes mid-load instead comes back as a plain error with its log tail.

Two caveats before you wire it in: there is **one config per process** (per-server API keys land on a process-global backend registry, so the last `LoadConfig` wins — and its addresses are the only ones where `Stop` or `Unload` acts on a server that answers 401/403; anywhere else, and before any `LoadConfig`, such a server is `ErrNotRunning` and is left alone), and the **lifecycle verbs block** — a managed activation waits as long as the server keeps making startup progress — up to `startup_max_wait` (default 10 minutes), or `startup_stall_timeout` (default 30 seconds) without progress — plus up to ~20 more seconds when a restart has to stop the current occupant — so call them from a goroutine and serialize your own calls against the same address. The one exception is cancellation: a `Stop` while a `LoadProfile` on that address is still waiting is how you cancel it.

### Supported platforms

The package **compiles on macOS, Linux and Windows**, and each verb works wherever its mechanism exists ([ADR-0012](.capcom/knowledge/decisions/adr-0012.md)). No build tags, no stubs on your side.

| Platform | What you get |
|---|---|
| macOS | Everything. |
| Linux | Everything. (Only the TUI's macOS-specific memory readout is dropped.) |
| Windows | Everything the launcher drives over HTTP: discovery, model load/unload against Ollama or LM Studio, and `LoadProfile` against a server that is **already running**. LM Studio start/stop works via the `lms` CLI. Starting `llama-server`, `splash`, `vllm` or `ollama serve` is refused (wrapping `ErrUnsupported`) because Windows lacks the unix process control the launcher would need to stop it again, and stopping a running llama-server, Ollama, Splash or vLLM server is refused the same way (the error wraps `ErrUnsupported`). |

## Building

Requires Go 1.26+.

```bash
make build             # Build the binary (for local testing)
make build-mcp         # Build the optional MCP control-plane adapter
make test              # Unit tests (go test ./...)
make cross             # Cross-compile gate: build + vet for darwin/linux/windows
make check             # test + cross — run this before committing; starts no process
make test-integration  # Real-backend integration suite (host only; see below)
make test-all          # Both test layers (host only)
make dist              # Build the release archives + SHA256SUMS into dist/
make release-status    # Release gate and publish-step report [RELEASE=vX.Y.Z]
make release-smoke     # Verify a published release [RELEASE=vX.Y.Z]
make clean             # Remove the binaries
```

`make cross` is the platform contract as a check ([ADR-0012](.capcom/knowledge/decisions/adr-0012.md)): it builds and vets the whole tree — test files included — for macOS, Linux and Windows, so a portability regression fails here instead of in an importing client's CI.

GitHub Actions runs `make check` on macOS and Linux for every push to `main` and every pull request (`.github/workflows/ci.yml`).

Releases are cut locally with `go run ./cmd/release` ([ADR-0017](.capcom/knowledge/decisions/adr-0017.md)); the maintainer runbook is [`docs/releasing.md`](docs/releasing.md).

`make test-integration` starts and stops **real** servers (llama-server, Ollama, LM Studio, Splash) on the machine running it — run it manually on the host, never in CI or a container. Each test skips when its backend binary is not on `PATH`. Set `INTEGRATION_MODEL_LLAMACPP` (absolute `.gguf` path), `INTEGRATION_MODEL_OLLAMA`, and/or `INTEGRATION_MODEL_LMSTUDIO` to exercise the model load/unload steps. The Splash tests (`TestSplashLifecycle`, `TestSplashStopWhileLoading`, and `TestSplashWildcardHost`, which binds Splash to `0.0.0.0`) run only with `INTEGRATION_MODEL_SPLASH` set to an already-installed `owner/repo` (a Model in the Hugging Face cache, not a `--model-dir` one). `TestSplashModelDir` serves a Model from local disk through a `--model-dir` Profile and runs only with `INTEGRATION_SPLASH_MODEL_DIR` set to that Model's GGUF file or GGUF/MLX directory; a large Model on an external disk can take longer than the suite's 5-minute bound, so run it alone with a longer `-timeout`.

The version is read from the `VERSION` file and injected at build time.

## Architecture

All code lives in `internal/launcher/`, with the public `launcher/` package a thin facade over it. Five LLM servers are implemented behind a common `LLMServer` interface: llama.cpp, Ollama, LM Studio, Splash, and vLLM. The optional MCP adapter is a separate binary under `cmd/llama-launcher-mcp/` and is the only component with a network listener.

The launcher does not persist runtime state. Each command rediscovers running servers by probing the addresses in your config and asking each server's own API which model is loaded. `llama-launcher logs` covers launcher-managed servers only.

The architectural decisions are written down as [decision records](.capcom/knowledge/decisions.md); the domain language is in the [glossary](.capcom/knowledge/glossary.md); the technical design doc is [llama-launcher.TDD.md](llama-launcher.TDD.md).

| Path | Purpose |
|------|---------|
| `~/.config/llama-launcher/config.yaml` | Configuration |
| `~/.config/llama-launcher/logs/` | Server log files for instances the launcher started, named `<backend>-<port>-<profile>-<timestamp>.log` (`<backend>-<port>-<timestamp>.log` for `ollama serve`) so each instance's log is told apart |

## License

[MIT](LICENSE.md)
