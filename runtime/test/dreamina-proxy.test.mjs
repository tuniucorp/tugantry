import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import test from "node:test";

const execFileAsync = promisify(execFile);
const proxy = new URL("../dreamina-proxy.mjs", import.meta.url);

test("Dreamina proxy exposes reviewed equals-form command help", async () => {
  const { stdout } = await execFileAsync(process.execPath, [proxy.pathname, "text2image", "-h"], {
    env: { PATH: process.env.PATH || "" },
  });
  assert.match(stdout, /dreamina text2image --prompt=<text>/);
  assert.match(stdout, /--ratio=<ratio>/);
  assert.match(stdout, /--tugantry-request-id=<UUID>/);
  assert.match(stdout, /All options must use --name=value syntax/);
  assert.doesNotMatch(stdout, /--download_dir/);
});

test("Dreamina proxy lists only platform-approved commands", async () => {
  const { stdout } = await execFileAsync(process.execPath, [proxy.pathname, "-h"], {
    env: { PATH: process.env.PATH || "" },
  });
  for (const command of ["user_credit", "list_task", "query_result", "text2image", "text2video"]) {
    assert.match(stdout, new RegExp(`dreamina ${command}`));
  }
  assert.doesNotMatch(stdout, /dreamina (?:login|logout|image2image)/);
});
