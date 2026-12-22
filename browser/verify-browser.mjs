import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { constants } from "node:fs";
import { access, readFile } from "node:fs/promises";
import path from "node:path";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);
const expectedRevision = process.env.PLAYWRIGHT_CHROMIUM_REVISION;
const expectedVersion = process.env.PLAYWRIGHT_CHROMIUM_VERSION;
assert.match(expectedRevision ?? "", /^\d+$/, "PLAYWRIGHT_CHROMIUM_REVISION must be numeric");
assert.match(expectedVersion ?? "", /^\d+(?:\.\d+){3}$/, "PLAYWRIGHT_CHROMIUM_VERSION must be a Chromium version");

const browsersPath = process.env.PLAYWRIGHT_BROWSERS_PATH;
assert.ok(path.isAbsolute(browsersPath ?? ""), "PLAYWRIGHT_BROWSERS_PATH must be absolute");
const browsers = JSON.parse(await readFile(new URL("node_modules/playwright-core/browsers.json", import.meta.url), "utf8")).browsers;
const chromium = browsers.find((browser) => browser.name === "chromium-headless-shell");
assert.ok(chromium, "playwright-core does not declare chromium-headless-shell");
assert.equal(chromium.revision, expectedRevision, "Playwright image Chromium revision does not match playwright-core");
assert.equal(chromium.browserVersion, expectedVersion, "Playwright image Chromium version does not match playwright-core");

const revisionRoot = path.join(browsersPath, `chromium_headless_shell-${expectedRevision}`);
const candidates = [path.join(revisionRoot, "chrome-linux", "headless_shell"), path.join(revisionRoot, "chrome-headless-shell-linux64", "chrome-headless-shell")];
let executable;
for (const candidate of candidates) {
  try {
    await access(candidate, constants.R_OK | constants.X_OK);
    executable = candidate;
    break;
  } catch (error) {
    if (error?.code !== "ENOENT") throw error;
  }
}
assert.ok(executable, `Chromium headless shell revision ${expectedRevision} executable is missing`);
const { stdout } = await execFileAsync(executable, ["--version"]);
assert.match(stdout, new RegExp(`\\b${expectedVersion.replaceAll(".", "\\.")}\\b`), "Chromium executable version does not match playwright-core");
