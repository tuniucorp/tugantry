import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

const runtimeRoot = new URL("../", import.meta.url);

test("employee Runtime exposes only the constrained remote Playwright proxy", async (t) => {
  try {
    await access(new URL("Dockerfile", runtimeRoot));
  } catch (error) {
    if (error?.code === "ENOENT") return t.skip("source packaging assertions run before the image source is discarded");
    throw error;
  }
  const [proxy, skill, dockerfile, localDockerfile, worker, workerConfig, browserDockerfile] = await Promise.all([
    readFile(new URL("playwright-proxy.mjs", runtimeRoot), "utf8"),
    readFile(new URL("skills/playwright-cli/SKILL.md", runtimeRoot), "utf8"),
    readFile(new URL("Dockerfile", runtimeRoot), "utf8"),
    readFile(new URL("Dockerfile.local", runtimeRoot), "utf8"),
    readFile(new URL("../browser/worker.mjs", runtimeRoot), "utf8"),
    readFile(new URL("../browser/cli.config.json", runtimeRoot), "utf8").then(JSON.parse),
    readFile(new URL("../browser/Dockerfile", runtimeRoot), "utf8"),
  ]);

  for (const source of [dockerfile, localDockerfile]) {
    assert.match(source, /playwright-proxy\.mjs/);
    assert.doesNotMatch(source, /FROM[^\n]*playwright|runtime\/playwright\/package|verify-browser\.mjs/);
    assert.match(source, /test ! -e \/usr\/local\/lib\/node_modules\/@playwright/);
    assert.match(source, /test ! -e \/usr\/local\/lib\/node_modules\/playwright/);
    assert.match(source, /test ! -e \/usr\/local\/lib\/node_modules\/playwright-core/);
    assert.match(source, /test ! -e \/ms-playwright/);
  }
  assert.match(proxy, /TUGANTRY_BROWSER_URL/);
  assert.match(proxy, /TUGANTRY_BROWSER_TOKEN/);
  assert.match(proxy, /writeFile\(output, content, \{ flag: "wx", mode: 0o600 \}\)/);
  assert.match(proxy, /pdf output must use a \.pdf filename/);
  assert.match(proxy, /Browser PDF is invalid/);
  assert.match(proxy, /render-pdf requires exactly one task-local \.html input/);
  assert.match(proxy, /documentBase64/);
  assert.match(skill, /ephemeral isolated Browser Pod/);
  assert.match(skill, /internal corporate networks.*blocked by default/);
  assert.match(worker, /allowedCommands/);
  assert.match(worker, /"screenshot", "pdf"/);
  assert.match(worker, /application\/pdf/);
  assert.match(worker, /context\.route\("\*\*\/\*"/);
  assert.match(worker, /page\.pdf\(\{ printBackground: true, preferCSSPageSize: true/);
  assert.match(worker, /@page \{ size: A4; margin: 18mm; \}/);
  assert.match(worker, /document\.head \|\| document\.documentElement\)\.prepend\(style\)/);
  assert.match(skill, /defaults to A4 paper size with 18 mm margins/);
  assert.match(worker, /--no-sandbox/);
  assert.doesNotMatch(worker, /shell:\s*true/);
  assert.equal(workerConfig.browser.browserName, "chromium");
  assert.equal(workerConfig.browser.launchOptions.chromiumSandbox, false);
  assert.equal(workerConfig.allowUnrestrictedFileAccess, false);
  assert.match(browserDockerfile, /fonts-wqy-microhei/);
  assert.match(browserDockerfile, /fonts-dejavu-core/);
  assert.match(browserDockerfile, /prepare-oss-fonts\.mjs/);
  assert.match(browserDockerfile, /fc-cache -f/);
  assert.doesNotMatch(browserDockerfile, /fonts\.sha256/);
  assert.doesNotMatch(browserDockerfile, /harbor\.infra\.tuniu\.org/);
});

test("built Runtime contains the proxy and Skill but no local Chromium tree", async (t) => {
  try {
    await access("/opt/tugantry/runtime/playwright-proxy.mjs");
  } catch (error) {
    if (error?.code === "ENOENT") return t.skip("built-image assertions run while assembling the Runtime image");
    throw error;
  }
  await access("/usr/local/bin/playwright-cli");
  await access("/opt/tugantry/pi/skills/playwright-cli");
  await assert.rejects(access("/ms-playwright"));
});
