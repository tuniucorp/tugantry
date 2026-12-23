import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import {
  buildMobileConnectUri,
  formatApkBytes,
  mobileSigningLabel,
  normalizeMobileSettings,
  validMobileDownloadInput,
} from "./mobile-client.mjs";

const page = fs.readFileSync(new URL("./page.tsx", import.meta.url), "utf8");
const panel = fs.readFileSync(new URL("./mobile-client-panel.tsx", import.meta.url), "utf8");

test("mobile client helpers format metadata and build deep links safely", () => {
  const settings = normalizeMobileSettings({
    enabled: true,
    configSource: "env",
    canConfigure: false,
    apkUrl: "/downloads/android/TuGantry-Android-0.2.0.apk",
    installPageUrl: "/downloads/android/",
    version: "0.2.0",
    minAndroidVersion: "10",
    sizeBytes: 4718592,
    signingMode: "ad_hoc_ci",
    serverUrl: "https://work.example.com/",
    ssoOrigin: "https://sso.example.com/",
  });
  assert.equal(settings.enabled, true);
  assert.equal(formatApkBytes(settings.sizeBytes), "4.5 MB");
  assert.equal(mobileSigningLabel(settings.signingMode), "开源临时签名");
  assert.equal(
    buildMobileConnectUri(settings.serverUrl, settings.ssoOrigin),
    "tugantry://connect?server=https%3A%2F%2Fwork.example.com&sso=https%3A%2F%2Fsso.example.com",
  );
  assert.equal(buildMobileConnectUri("http://127.0.0.1:3000"), "");
});

test("mobile admin download URL validation rejects unsafe schemes and traversal", () => {
  assert.equal(validMobileDownloadInput(""), true);
  assert.equal(validMobileDownloadInput("/downloads/android/tugantry-android.apk"), true);
  assert.equal(validMobileDownloadInput("https://github.com/tuniucorp/tugantry/releases/download/v0.2.0/TuGantry-Android-0.2.0.apk"), true);
  assert.equal(validMobileDownloadInput("/downloads/../../etc/passwd"), false);
  assert.equal(validMobileDownloadInput("http://evil.example.com/app.apk"), false);
  assert.equal(validMobileDownloadInput("javascript:alert(1)"), false);
});

test("settings page mounts mobile client card without HTML5 url restriction", () => {
  assert.match(page, /<MobileClientPanel request=\{authenticatedFetch\} \/>/);
  assert.match(panel, /\/api\/v1\/settings\/mobile/);
  assert.doesNotMatch(panel, /<input[^>]*type="url"/);
  assert.doesNotMatch(panel, /牛派|小牛|途牛/);
});
