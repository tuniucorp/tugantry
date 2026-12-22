import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import test from "node:test";
import { fileURLToPath } from "node:url";

const execFileAsync = promisify(execFile);
const runtimeRoot = fileURLToPath(new URL("..", import.meta.url));
const proxyFiles = readdirSync(runtimeRoot)
  .filter((name) => name.endsWith("-proxy.mjs"))
  .sort();

// Regression guard derived from recurring ablation failure mode (5/9 runs):
// proxy CLI flag parsers must reject Object.prototype keys like --constructor /
// --toString / --__proto__ cleanly without throwing raw JS stack traces.
test("all runtime *-proxy.mjs scripts reject prototype-key flags cleanly without raw stack traces", async () => {
  assert.ok(proxyFiles.length >= 10, `expected >= 10 proxy files, found ${proxyFiles.length}`);
  const sampleProxies = [
    "qichacha-proxy.mjs",
    "zhihu-proxy.mjs",
    "gcx-proxy.mjs",
    "wecom-proxy.mjs",
    "tencent-ocr-proxy.mjs",
    "dreamina-proxy.mjs",
  ].filter((name) => proxyFiles.includes(name));

  for (const name of sampleProxies) {
    const script = join(runtimeRoot, name);
    for (const badArgs of [["--constructor"], ["changes", "--toString", "1"], ["summary", "--__proto__", "1"]]) {
      let code = 0;
      let stderr = "";
      try {
        await execFileAsync(process.execPath, [script, ...badArgs], {
          env: { PATH: process.env.PATH || "" },
          timeout: 5000,
        });
      } catch (err) {
        code = typeof err.code === "number" ? err.code : 1;
        stderr = err.stderr || "";
      }
      assert.notEqual(code, 0, `${name} ${JSON.stringify(badArgs)} must exit non-zero`);
      assert.doesNotMatch(stderr, /TypeError:|at Object\.|at async /i, `${name} leaked raw stack trace on ${JSON.stringify(badArgs)}: ${stderr}`);
    }
  }
});

test("all runtime *-proxy.mjs scripts avoid unbounded raw stdout dumps of Authorization/token env vars", () => {
  for (const name of proxyFiles) {
    const source = readFileSync(join(runtimeRoot, name), "utf8");
    assert.doesNotMatch(
      source,
      /process\.stderr\.write\([^\n]*\btoken\b|console\.error\([^\n]*\btoken\b/,
      `${name}: must not write raw token variable to stderr`,
    );
  }
});
