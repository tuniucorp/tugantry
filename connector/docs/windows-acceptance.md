# Windows Acceptance Checklist (x64 Installer)

**English** | [简体中文](windows-acceptance.zh-CN.md)

This template tracks manual clean-install, upgrade, pairing, and browser verification for `connector-<version>-windows10-x64-setup.exe` on **Windows 10** and **Windows 11**. Every row starts as **Pending** and must be verified on real hardware or clean VMs rather than assumed from macOS cross-builds.

## Build & Environment Metadata

- Installer filename & SHA-256: fill from `build-manifest.json` and `.sha256`
- Source commit SHA: fill from `build-manifest.json`
- Tester, timestamp, and machine/VM ID: to be filled
- Windows version, OS build, x64 architecture (`winver` screenshot): to be filled
- Installed WebView2 version: to be filled
- Node.js / npm presence (`Get-Command node,npm -ErrorAction SilentlyContinue`): MUST be absent on clean-install test machines
- Local port 1420 listener check (`Get-NetTCPConnection -State Listen -LocalPort 1420 -ErrorAction SilentlyContinue`): MUST be empty
- Test account & unshared task name: record task name only (never save tokens, device codes, or cookies)

## Verification Matrix

| Item | Procedure & Pass Criteria | Result | Evidence |
| --- | --- | --- | --- |
| Negative release check | Build log shows `WINDOWS_RELEASE_REQUIRES_CUSTOM_PROTOCOL` panic when built without `tauri/custom-protocol`. | Pending | Build log |
| Clean build | Build script exits 0; unit tests and PE embedded resource verification pass against `build-manifest.json`. | Pending | `build-manifest.json`, logs |
| Real Windows resource check | Run `release_assets_tests::packaged_frontend_matches_renderer` on Windows and verify `1 passed`. | Pending | `win10-installed.json`, `win11-installed.json` |
| Windows 10 clean install | Install as standard user (WebView2 present, no Node.js, no `:1420`). Launch offline and confirm full settings UI renders within 30s. | Pending | `win10-offline.png`, timing |
| Upgrade over previous version | Keep existing non-sensitive config and pairing state, exit tray process, install new EXE over existing version without uninstalling; config and credentials remain intact. | Pending | `win10-upgrade.png`, before/after notes |
| File digest verification | Verify installer, main executable, `frpc.exe`, and `agent-browser.exe` match `build-manifest.json` on both Windows 10 and 11. | Pending | `win10-installed.json`, `win11-installed.json` |
| Device pairing | Connect online, enter TuGantry server URL, click Connect, approve in browser, and confirm **Connected** on both desktop app and `/skills/local-computer`. | Pending | Redacted status screenshot |
| Local browser task | Complete one-click Chrome for Testing install; inside an unshared task ask TuGantry to open `https://example.com`, read the page title, and capture a screenshot. | Pending | `browser-task.png`, output |
| Tray quit & restart recovery | Exit from system tray, confirm old processes terminate, relaunch app, confirm auto-reconnect without re-pairing, and repeat page read. | Pending | Screenshots & task log |
| Windows 11 re-verification | Repeat offline UI startup, digest check, device pairing, browser task, and restart recovery on Windows 11 x64. | Pending | `win11-offline.png`, screenshots |
| Dev compatibility | Confirm standard `npm run dev` still works and Mac tests/frontend build remain green. | Pending | Command output |

## Verifying Installed Binaries

Run from the build delivery directory on the Windows test machine (requires neither Node.js nor Rust):

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\verify-windows-install.ps1 `
  -ManifestPath .\build-manifest.json `
  -InstallerPath .\connector-0.4.2-windows10-x64-setup.exe `
  -InstallDirectory '<actual-install-dir>' `
  -OutputPath .\win10-installed.json
```

Use `win11-installed.json` on Windows 11. Any missing file or SHA-256 mismatch exits non-zero and must not be marked passing.

## Sign-off Criteria

- Mark **Accepted** only after all core checks pass and attach tester name, date, installer SHA-256, and redacted evidence.
- On any failure, record reproduction steps, expected vs actual behavior, and redacted logs; rebuild and re-verify against the new digest before distribution.
