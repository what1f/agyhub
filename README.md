# agyhub

Turn `agy --hub` into an instant-open mobile PWA with one command.

Single static Go binary, zero runtime dependencies, secure by default (`--auth token`), pluggable tunnel (`tailscale` | `cloudflare` | `none`), and full environment variable configuration.

## Why it feels instant on iPhone

```text
Tap Home Screen icon (T=0)
  ├─ [0~50ms]   Pixel-identical last-frame DOM snapshot + interactive draft composer
  ├─ [50~300ms] Three paths in parallel:
  │              1. Browser parses cached 15MB main.js (immutable + Brotli 4.1MB first fetch)
  │              2. <head> shim opens /connect-websocket at T=0 & skips HTTPS priming fetch
  │              3. Go proxy fires learned read-only boot RPCs over 0.2ms localhost in parallel
  └─ [~300ms]   main.js hits 0ms prewarmed responses in RAM -> React mounts & takes over draft
```

- **Zero-reload hub restarts**: The proxy injects live `x-codeium-csrf-token` on every HTTP & `/connect-websocket` frame, so restarting `agy --hub` never forces a phone reload.
- **Seamless iOS Add-to-Home-Screen auth**: Scanning the QR code authenticates Safari with an `HttpOnly` cookie and serves a pairing `start_url` in `manifest.webmanifest` exclusively to authenticated sessions, so the isolated iOS Home Screen PWA signs in automatically on first launch.

## Install

```bash
# One-line install (GitHub Release binary or go install fallback)
curl -fsSL https://raw.githubusercontent.com/what1f/agyhub/main/scripts/install.sh | sh

# Or from a local checkout
make install
```

## Quick Start

```bash
# Default: Tailscale Serve + token auth + terminal QR code
agyhub up
```

Scan the QR code with iPhone Camera → Share → **Add to Home Screen**.

## Tunnel & Auth Options

Every flag has a matching `AGYHUB_*` environment variable and can be saved once with `agyhub config save`.

Precedence: **CLI flags > `AGYHUB_*` env vars > `~/.agyhub/config.json` > defaults**.

| Flag | Env Var | Default | Description |
|---|---|---|---|
| `--tunnel` | `AGYHUB_TUNNEL` | `tailscale` | `tailscale` \| `cloudflare` \| `none` |
| `--auth` | `AGYHUB_AUTH` | `token` | `token` \| `none` |
| `--token` | `AGYHUB_TOKEN` | auto-generated (`~/.agyhub/token`) | Custom access token |
| `--hub-port` | `AGYHUB_HUB_PORT` | `4400` | Upstream `agy --hub` port |
| `--listen` | `AGYHUB_LISTEN` | `127.0.0.1:4401` | Local proxy listen address |
| `--serve-port` | `AGYHUB_SERVE_PORT` | `18441` | `tailscale serve --https` port |
| `--public-url` | `AGYHUB_PUBLIC_URL` | auto | Public URL override (for `--tunnel none`) |
| `--agy-bin` | `AGYHUB_AGY_BIN` | auto | Path to `agy` binary |
| `--prewarm` | `AGYHUB_PREWARM` | `true` | Enable 0-RTT localhost boot RPC prewarming |
| `--snapshot` | `AGYHUB_SNAPSHOT` | `true` | Enable instant last-frame DOM snapshot |

### Examples

```bash
# Configure once in ~/.zshrc (or run `agyhub config save`)
export AGYHUB_TUNNEL=cloudflare
export AGYHUB_AUTH=token
agyhub up

# Tailscale without token (trusted tailnet only)
agyhub up --tunnel tailscale --auth none --save

# Bring your own reverse proxy / LAN
agyhub up --tunnel none --listen 0.0.0.0:4401 --public-url https://agy.example.com

# Auto-start on macOS login
agyhub service install
```

## Commands

```bash
agyhub up [flags]                    # Start hub, proxy, tunnel, and print QR
agyhub down [--all]                  # Stop tunnel, proxy, and hub
agyhub status [--json]               # Check hub, proxy, prewarm RPC count, and tunnel
agyhub url [--pair]                  # Print base URL (or pairing URL)
agyhub qr [--plain]                  # Re-display terminal QR code
agyhub token [show|rotate|set <t>]   # Manage access token (rotate immediately reloads proxy)
agyhub config [show|save|reset]      # Inspect or persist resolved configuration
agyhub service [install|uninstall|status]
```

## Security Notes

- Access token is generated with `crypto/rand` and stored in `~/.agyhub/token` (`0600`), never written to `config.json`, `state.json`, or passed on child process CLI arguments.
- Session cookies use `HMAC-SHA256(token)` with `HttpOnly` + `SameSite=Lax` (+ `Secure` on HTTPS). Running `agyhub token rotate` invalidates all existing sessions immediately.
- Boot RPC prewarming strictly whitelists idempotent unary read-only methods (`Get*`, `List*`, `Fetch*`, `Has*`, `Read*`, `Check*`, `Query*`, `Load*`, `Status*`, `Search*`, `Describe*`) and rejects any mutating procedure.
