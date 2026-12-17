# agyhub

Turn `agy --hub` into a direct-connect, instant-open mobile PWA with one command.

## Why `agyhub`?

Antigravity's official **Web Remote Control** routes every request through Google's relay servers, making mobile access noticeably slow and sluggish.

`agy --hub` fixes the network path by serving the same desktop-grade UI directly from your machine—so your phone can connect straight to your computer over Tailscale or a private network without touching Google's servers.

**But exposing raw `agy --hub` to a phone still hurts on every launch:**
- Its frontend ships **15.2 MB of JS/CSS (`main.js` alone is 14.5 MB)** with `Cache-Control: no-cache`—forcing network revalidation on every open and full multi-MB re-downloads whenever iOS evicts the WebView cache.
- It has no mobile PWA shell (Home Screen icon, standalone viewport, instant snapshot, or seamless iOS Add-to-Home-Screen auth) and forces reloads whenever `agy --hub` restarts.

`agyhub` sits as a single-binary Go proxy in front of `agy --hub` to give you **direct connection + native-like cold starts**:

| | Official Web Remote Control | Raw `agy --hub` + Tailscale | `agyhub` |
|---|---|---|---|
| **Network path** | Phone → Google relay → your Mac (slow) | Direct to your machine | Direct to your machine (`tailscale` \| `cloudflare` \| `none`) |
| **15.2 MB JS/CSS** | Slow relay + cold loads | `gzip` (4.68 MB) + `no-cache` every open | **Brotli (4.03 MB)** + `immutable` + Service Worker precache |
| **iPhone cold open** | Seconds of loading | Seconds of blank screen | **0–50 ms** last-frame DOM snapshot + usable draft box; **~300 ms** live takeover |
| **Boot RPCs (~30)** | Serial WAN round-trips | WAN round-trips after JS boots | Parallel `0.2 ms` localhost prewarm + 0-RTT WebSocket |
| **iOS PWA & restarts** | Re-auth / slow resume | No PWA wrapper, reload on hub restart | Built-in icon/manifest, 1-scan iOS PWA pairing, live CSRF injection (zero reload) |

## Loading Speed: Raw `agy --hub` vs `agyhub`

Measured against a live `agy --hub` instance (`main.js` 14.54 MB + CSS/Prism 0.67 MB = **15.21 MB uncompressed**, **30 boot RPCs**):

| Metric | Raw `agy --hub` | `agyhub` | Why it's faster |
|---|---|---|---|
| **First-visit asset transfer** | `4.68 MB` (`gzip`) | **`4.03 MB`** (`br`, -14%) | Pre-compressed Brotli static cache |
| **Static asset caching** | `Cache-Control: no-cache` | **`public, max-age=31536000, immutable`** | Zero revalidation round-trips + SW precache |
| **Repeat open network bytes** | 5 revalidation requests (or full `4.68 MB` on iOS cache eviction) | **`0 B`** for shell & JS/CSS | Served straight from Service Worker & browser cache |
| **Time to first screen (mobile, ~50–100 ms RTT)** | **~1.5–4 s** warm / **3–8 s+** cold | **`0–50 ms`** | Instant last-frame DOM snapshot; draft input usable immediately |
| **Time to interactive (React + 30 boot RPCs)** | **~2–6 s+** | **`~300–500 ms`** | Local JS parse + T=0 WebSocket + 30 boot RPCs prewarmed over `0.2 ms` localhost |

```text
Tap Home Screen icon (T=0)
  ├─ [0~50ms]   Pixel-identical last-frame DOM snapshot + interactive draft composer
  ├─ [50~300ms] Three paths in parallel:
  │              1. Browser parses cached 14.5MB main.js locally (0 network wait)
  │              2. <head> shim opens /connect-websocket at T=0
  │              3. Go proxy fires ~30 learned read-only boot RPCs over 0.2ms localhost
  └─ [~300ms]   main.js hits prewarmed responses in RAM -> React mounts seamlessly
```

---

## For AI Agents: Automated Setup

If you are an AI coding agent setting up `agyhub` for the user, execute the steps below in order:

### 1. Detect prerequisites

```bash
# Required: Antigravity CLI (`agy --hub`)
command -v agy || ls ~/.local/bin/agy /opt/homebrew/bin/agy /usr/local/bin/agy

# Tunnel backend (detect which one is ready)
command -v tailscale && tailscale status --json | head -c 200   # Preferred: private tailnet
command -v cloudflared                                          # Alternative: public quick tunnel
```

Choose `--tunnel` based on what is available:
- **`tailscale` (default, recommended)**: use when `tailscale` is installed, logged in (`BackendState == "Running"`), and MagicDNS + HTTPS certificates are enabled.
- **`cloudflare`**: use when Tailscale is unavailable and `cloudflared` is installed (or install with `brew install cloudflared`).
- **`none`**: use when the user already has their own reverse proxy or LAN URL (`--tunnel none --listen 0.0.0.0:4401 --public-url https://<host>`).

### 2. Install `agyhub`

**macOS / Linux:**

```bash
# Prebuilt GitHub release (with automatic `go install` fallback) -> ~/.local/bin/agyhub
curl -fsSL https://raw.githubusercontent.com/what1f/agyhub/main/scripts/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
```

**Windows (PowerShell):**

```powershell
# Prebuilt GitHub release -> %LOCALAPPDATA%\agyhub\bin\agyhub.exe (auto-added to User PATH)
irm https://raw.githubusercontent.com/what1f/agyhub/main/scripts/install.ps1 | iex
```

Or from a local clone of this repo (requires Go toolchain matching `go.mod`): `make install` (macOS/Linux) or `go install ./cmd/agyhub` (Windows).

### 3. Launch, save config, and verify

```bash
# Start agy --hub + proxy + tunnel and persist flags to ~/.agyhub/config.json
agyhub up --tunnel tailscale --save
# (Or swap `tailscale` for `cloudflare`)

# Verify health
agyhub status --json
```

Verify the JSON output has:
- `"hub_up": true`
- `"proxy_up": true`
- `"state.public_url"` populated with an `https://...` URL

### 4. Pair the user's phone

- Display the QR code with `agyhub qr` (or print the one-scan pairing link with `agyhub url --pair` if the terminal cannot render QR codes).
- **Security**: Never persist or share the pairing URL/token outside the user's session.
- Tell the user:
  1. Scan the QR code with iPhone Camera (opens Safari and sets an `HttpOnly` session cookie).
  2. In Safari, tap **Share → Add to Home Screen** (authenticated Safari sessions receive a pairing `start_url` in `manifest.webmanifest`, so the standalone Home Screen PWA signs in automatically on first launch).
- Optional (macOS & Windows): ask if the user wants login auto-start via `agyhub service install`.

### 5. Troubleshooting

| Symptom / Error | Resolution |
|---|---|
| `agy binary not found` | Install Antigravity CLI, or pass `--agy-bin /path/to/agy` |
| `tailscale serve failed` / MagicDNS or HTTPS disabled | Enable MagicDNS and HTTPS Certificates in Tailscale Admin Console (`DNS` tab), or use `--tunnel cloudflare` |
| `cloudflared not found` | `brew install cloudflared` (macOS), `winget install Cloudflare.cloudflared` (Windows), or Cloudflare Releases |
| `agyhub: command not found` | macOS/Linux: add `export PATH="$HOME/.local/bin:$PATH"` to `~/.zshrc` or `~/.bashrc`; Windows: open a new PowerShell window |

---

## Quick Start (Manual)

**macOS / Linux:**

```bash
curl -fsSL https://raw.githubusercontent.com/what1f/agyhub/main/scripts/install.sh | sh
agyhub up
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/what1f/agyhub/main/scripts/install.ps1 | iex
agyhub up
```

Scan the QR code with iPhone Camera → Safari Share → **Add to Home Screen**.

---

## Configuration

Every CLI flag has a matching `AGYHUB_*` environment variable and can be saved once with `--save` or `agyhub config save`.

Precedence: **CLI flags > `AGYHUB_*` env vars > `~/.agyhub/config.json` > defaults**.

| Flag | Env Var | Default | Description |
|---|---|---|---|
| `--tunnel` | `AGYHUB_TUNNEL` | `tailscale` | `tailscale` \| `cloudflare` \| `none` |
| `--auth` | `AGYHUB_AUTH` | `token` | `token` \| `none` |
| `--token` | `AGYHUB_TOKEN` | auto (`~/.agyhub/token`) | Custom access token |
| `--hub-port` | `AGYHUB_HUB_PORT` | `4400` | Upstream `agy --hub` port |
| `--listen` | `AGYHUB_LISTEN` | `127.0.0.1:4401` | Local proxy listen address |
| `--serve-port` | `AGYHUB_SERVE_PORT` | `18441` | `tailscale serve --https` port |
| `--public-url` | `AGYHUB_PUBLIC_URL` | auto | Public URL override (for `--tunnel none`) |
| `--agy-bin` | `AGYHUB_AGY_BIN` | auto | Path to `agy` binary |
| `--prewarm` | `AGYHUB_PREWARM` | `true` | Enable 0-RTT localhost boot RPC prewarming |
| `--snapshot` | `AGYHUB_SNAPSHOT` | `true` | Enable instant last-frame DOM snapshot |

### Examples

```bash
# Use Cloudflare Quick Tunnel instead of Tailscale
agyhub up --tunnel cloudflare --save

# Tailscale without token auth (private tailnet only)
agyhub up --tunnel tailscale --auth none --save

# Bring your own reverse proxy / LAN
agyhub up --tunnel none --listen 0.0.0.0:4401 --public-url https://agy.example.com

# Auto-start on login (macOS launchd / Windows Task Scheduler)
agyhub service install
```

## Commands

```bash
agyhub up [flags]                    # Start hub, proxy, tunnel, and print QR
agyhub down [--all]                  # Stop tunnel, proxy, and hub
agyhub status [--json]               # Check hub, proxy, prewarm RPC count, and tunnel
agyhub url [--pair]                  # Print base URL (or one-scan pairing URL)
agyhub qr [--plain]                  # Re-display terminal QR code
agyhub token [show|rotate|set <t>]   # Manage access token (rotate immediately reloads proxy)
agyhub config [show|save|reset]      # Inspect or persist resolved configuration
agyhub service [install|uninstall|status]
```

## Security Notes

- Access token is generated with `crypto/rand` and stored in `~/.agyhub/token` (`0600`), never written to `config.json`, `state.json`, or passed on child process CLI arguments.
- Session cookies use `HMAC-SHA256(token)` with `HttpOnly` + `SameSite=Lax` (+ `Secure` on HTTPS). `agyhub token rotate` invalidates all existing sessions immediately.
- Boot RPC prewarming strictly whitelists idempotent unary read-only methods (`Get*`, `List*`, `Fetch*`, `Has*`, `Read*`, `Check*`, `Query*`, `Load*`, `Status*`, `Search*`, `Describe*`) and rejects any mutating procedure.
