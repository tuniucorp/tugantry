# TuGantry Connector

**English** | [简体中文](README.zh-CN.md)

**TuGantry Connector** (`org.tugantry.connector`) is the Windows 10/11 and macOS Tauri 2 / Rust desktop execution component for the **Local Computer** (`local-computer`) skill. Users open `/skills/local-computer` in TuGantry to download the installer, pair devices via Device Code Flow, view real-time connection status, and revoke devices. FRP runs purely as an internal encrypted transport layer and is never exposed as an agent skill, generic network proxy, or user-editable tunnel config.

## Key Capabilities

- **Configurable Server URL & Device Code Pairing**: Accepts any HTTPS TuGantry server URL (plus loopback `http://127.0.0.1:*` / `http://localhost:*` for local development) with system browser OIDC/built-in login confirmation and idempotent polling.
- **OS Credential Storage**: Persists device credentials securely in macOS Keychain (`org.tugantry.connector`) or Windows Credential Manager; only the trusted Rust process reads credentials when opening a tunnel.
- **Pinned Sidecars with Digest Verification**:
  - `frpc 0.71.0` verified by official release SHA-256 checksums and managed under an isolated child process environment.
  - `agent-browser 0.34.0` local sidecar built from pinned source + patches (`scripts/vendor:agent-browser`), supporting structured browser automation (tabs, snapshots with stable DOM refs, clicks, option state verification, form input, uploads/downloads, screenshots, and visible DOM text).
- **Strict FRP Lease Translation**: Translates short-lived Backend leases into ephemeral `0600` FRP TOML + TLS CA files pointing strictly to fixed loopback adapter ports from the capability registry; cleans up temp files on disconnect.
- **Local Diagnostics & Log Export**: Exposes an authenticated diagnostic endpoint on `127.0.0.1:24870` (per-lease adapter token required) and exports structured offline diagnostic ZIP archives covering the past 7 days.
- **Dedicated Browser Profile & Chrome Management**: Uses an isolated Chrome for Testing profile (`~/.agent-browser/browsers/`) separate from your daily browser, with one-click installation inside the app.

## Local File Exchange

Users can open the managed File Exchange folder directly from the app and drop one or more files into it, or click **Add Local File** to create an independent copy with deduplicated naming (`name (1).ext`):

- `files list` discovers top-level regular files in the exchange folder and registers local SHA-256 metadata without uploading file bodies; hidden files, symlinks, subdirectories, empty files, files larger than **100 MiB**, and active browser temporary files (`.crdownload`, `.part`, `.tmp`, `.download`, or modified within the last 2 seconds) are skipped.
- Single discovery scans up to **256 MiB** per batch; filenames exceeding **120 UTF-8 bytes** must be shortened or added via the picker copy flow.
- `local-computer files import` transfers a registered `transfer_id` into the active task workspace under `generated/local-computer/...` after verifying byte length and SHA-256 (never overwriting existing workspace files and never auto-deleting exchange files before the **24-hour** expiry).
- Browser downloads go to the exchange folder as short-lived transfers rather than directly into container workspaces; browser uploads only accept explicit `transfer_id` items exported via `local-computer files export`.

## Chrome for Testing Installation Timeout

During first-time setup, "Downloading and installing..." downloads **Chrome for Testing** from `googlechromelabs.github.io` / `storage.googleapis.com` via the bundled `agent-browser 0.34.0` binary (120s per HTTP attempt, up to 3 attempts; 15m overall timeout).

If a local proxy slows down large downloads, finish or cancel the in-app task and run a manual direct install:

```bash
# macOS (direct network bypass for this command only)
env -u HTTP_PROXY -u HTTPS_PROXY -u ALL_PROXY -u http_proxy -u https_proxy -u all_proxy \
  NO_PROXY='*' no_proxy='*' \
  '/Applications/TuGantry Connector.app/Contents/MacOS/agent-browser' install
```

On Windows (with Node.js installed):

```powershell
npx --yes agent-browser@0.34.0 install
```

Re-open TuGantry Connector and confirm both **Chrome for Testing installed** and **Local Chrome ready** turn green.

## Local Development & Sidecar Vendoring

Prerequisites: Node.js 24+, Rust 1.93.0+, Xcode Command Line Tools (macOS) or Visual Studio 2022 C++ Build Tools + Windows 10 SDK (Windows).

```bash
cd connector
npm ci
npm run vendor    # Downloads/verifies frpc and builds patched agent-browser sidecar
npm test
npm run dev
```

`npm run dev` builds the sandboxed Vite frontend (`src/`) while running the Tauri Rust backend (`src-tauri/`). Note that TuGantry disables the Connector service by default on self-hosted backends until an Administrator enables and configures it in **SKILLS -> 本地电脑使用** (or sets `CONNECTOR_ENABLED=true` and `CONNECTOR_FRP_*` env vars).

## Cross-Platform Packaging & Distribution

Official open-source releases produced by [`.github/workflows/release-connector.yml`](../.github/workflows/release-connector.yml) ship **unsigned** installers together with `SHA256SUMS.txt` and `manifest.json` so anyone can verify build integrity or self-sign locally if needed:

- **macOS (`*.dmg`)**: Move `TuGantry Connector.app` to `/Applications`, then open it via **System Settings -> Privacy & Security -> Open Anyway** (or clear the download quarantine attribute with `xattr -dr com.apple.quarantine "/Applications/TuGantry Connector.app"`).
- **Windows (`*-setup.exe`)**: Click **More info -> Run anyway** on the Windows Defender SmartScreen prompt, or verify the checksum against `SHA256SUMS.txt` beforehand.

### macOS Apple Silicon / Intel (Local Build & Optional Self-Signing)

Build unsigned local DMGs directly:

```bash
cd connector
npm ci
npm run dist:mac:arm64
# Optional Intel x64 build on Apple Silicon (requires rustup target add x86_64-apple-darwin):
CONNECTOR_BUILD_PLATFORM=darwin-x64 npm run dist:mac:x64
```

If you want to sign and notarize builds with your own Apple Developer ID certificate:

```bash
xcrun notarytool store-credentials my-notary-profile \
  --apple-id '<your-apple-id>' \
  --team-id '<YOUR_TEAM_ID>'

cd connector
CI=true APPLE_SIGNING_IDENTITY="Developer ID Application: Your Org (<TEAM_ID>)" \
  TUGANTRY_NOTARY_PROFILE=my-notary-profile \
  npm run dist:mac:notarized
```

### Windows 10 / 11 x64

NSIS per-user installers (`connector-*-windows10-x64-setup.exe`) can be built natively on Windows or cross-compiled from macOS using `cargo-xwin`, LLVM/LLD, NSIS, and 7-Zip:

```powershell
# Native Windows build from a clean commit checkout:
.\connector\scripts\build-windows.ps1 -SourceCommit '<40-char-commit-sha>'
```

```bash
# macOS cross-build to Windows x64:
rustup target add --toolchain 1.93.0 x86_64-pc-windows-msvc
cd connector
npm run build:windows:cross -- '<40-char-commit-sha>'
```

See [Windows Acceptance Checklist](docs/windows-acceptance.md) ([中文版](docs/windows-acceptance.zh-CN.md)) for post-build verification on clean Windows 10/11 machines. After building installers, Admins can publish them on any HTTPS file server or object storage and enter the macOS / Windows download URLs directly inside **SKILLS -> 本地电脑使用**.

## Backend HTTP Protocol

The desktop client communicates exclusively through these versioned endpoints:

```text
POST   /api/v1/connectors/device-authorizations
POST   /api/v1/connectors/device-token
GET    /api/v1/connectors/lease
POST   /api/v1/connectors/heartbeat
DELETE /api/v1/connectors/lease
DELETE /api/v1/connectors/current
GET    /api/v1/settings/connectors
POST   /api/v1/settings/connectors/config          (PUT/DELETE supported for Admin setup)
GET    /api/v1/settings/connectors/pairing/{user-code}
POST   /api/v1/settings/connectors/pairing/{user-code}/approve
DELETE /api/v1/settings/connectors/{connector-id}
```

FRP 0.71.0 HTTP plugins do not support arbitrary auth headers, so `frps` runs alongside the `/connector-frp-plugin` sidecar inside the same Pod (`deploy/k8s/connector-frps.yaml`). `frps` calls loopback `/handler`, and the plugin authenticates to `/internal/v1/connectors/frp/auth` using the shared `CONNECTOR_FRP_PLUGIN_TOKEN` (never embedded in URLs, FRP metadata, or desktop clients).

## Security Boundaries

- The web renderer has no Node.js, arbitrary filesystem, shell, or network permissions; CSP blocks direct external fetches, and IPC is restricted to typed Tauri commands.
- The desktop app only opens `/skills/local-computer?user_code=...` under the user-configured TuGantry origin.
- No SSH, SOCKS, HTTP CONNECT, arbitrary URL forwarding, arbitrary port exposure, or custom FRP config editing is permitted.
- Heartbeats run every **30s** with empty bodies; abnormal client termination expires leases after a **90s** backend window.
- Agent runtimes never receive device credentials, FRP tokens, adapter tokens, client IPs, or tunnel ports.
