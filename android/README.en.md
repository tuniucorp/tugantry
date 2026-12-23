# TuGantry Android Client

[简体中文](README.md) | **English**

`android/` is the open-source Android client for **TuGantry** built with Kotlin and a hardened Android `WebView`. Unlike single-tenant builds with hardcoded domains, users enter their own self-hosted HTTPS server origin on first launch, with automatic OIDC SSO host detection and explicit SHA-256 fingerprint pinning for self-signed / bare-IP deployments.

## Capabilities & Security Boundaries

- **Configurable Self-Hosted Origin**: Enter any deployed HTTPS endpoint (for example `https://ai.example.com` or `https://14.103.208.48`) plus an optional external OIDC SSO host, or prefill via `tugantry://connect?server=...`. Includes a launcher **Switch Server** app shortcut.
- **Strict In-App Isolation**: [NavigationPolicy.kt](app/src/main/java/org/tugantry/app/NavigationPolicy.kt) confines in-app browsing exclusively to the confirmed workspace origin and optional SSO origin, blocking cleartext HTTP, path traversal, file pickers, microphone capture, and downloads outside the workspace origin.
- **Explicit Certificate Fingerprint Pinning**: [TlsPinning.kt](app/src/main/java/org/tugantry/app/TlsPinning.kt) never ignores SSL errors blindly. When connecting to a self-signed cluster, the app inspects the leaf certificate and displays its `SHA-256` fingerprint for explicit user confirmation before pinning it solely to that workspace origin.
- **Isolated Preview & Privacy Cover**: Supports native images, multi-page `PdfRenderer` PDF viewing, script-free/network-free HTML preview, scoped `FileProvider` export/share ([FilePreviewActivity.kt](app/src/main/java/org/tugantry/app/FilePreviewActivity.kt)), and recents privacy shielding.
- **Requirements**: Android 10 (API 29+) with Chromium 111+ Android System WebView.

## Local Verification & Signing

Prerequisites: JDK 17 and Android SDK (Platform 36, Build Tools 35.0.0).

```bash
export ANDROID_HOME="$HOME/Library/Android/sdk"
cd android
./gradlew --no-daemon testDebugUnitTest lintRelease assembleRelease
```

```bash
# Persistent organization signing key (for seamless in-place upgrades):
python3 android/scripts/create-signing-key.py
python3 android/scripts/build-release.py

# Or ad-hoc CI/testing signature (installable directly on Android devices):
python3 android/scripts/build-release.py --ad-hoc-ephemeral
```

Outputs are generated under `android/dist/`: `TuGantry-Android-<version>.apk`, `tugantry-android.apk`, `manifest.json`, `SHA256SUMS.txt`, and `index.html`.

## CI Publishing & Re-Signing

- **GitHub Actions Release ([release-android.yml](../.github/workflows/release-android.yml))**: Pushes `v*` or `android-v*` tags (or manual dispatch) run `testDebugUnitTest lintRelease assembleRelease`, publish the `ghcr.io/<owner>/tugantry-android-downloads` image, and upload APK + checksum assets to the GitHub Release.
- **Upgrade Signing Continuity**: When `ANDROID_KEYSTORE_P12_BASE64` and `ANDROID_KEYSTORE_PASSWORD` (and optional `ANDROID_KEY_ALIAS`) are unset, CI builds with `--ad-hoc-ephemeral` so released APKs are directly installable on devices, though upgrades across different ad-hoc keys require uninstalling the prior build first. For seamless in-place upgrades, configure a persistent `.p12` keystore secret or build & host your own `enable_android_downloads = true` image.
