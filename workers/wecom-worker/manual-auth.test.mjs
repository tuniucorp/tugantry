import test from "node:test";
import assert from "node:assert/strict";
import { chmod, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { initializeManualCredentials } from "./manual-auth.mjs";

test("manual credential initialization supplies Bot ID and Secret through a pseudo-terminal", async () => {
  const directory = await mkdtemp(join(tmpdir(), "tugantry-wecom-auth-"));
  const executable = join(directory, "fake-wecom-cli");
  await writeFile(executable, "#!/bin/sh\nread bot_id\n[ -n \"$bot_id\" ] || read bot_id\nread secret\nbot_id=$(printf %s \"$bot_id\" | tr -d '\\r')\nsecret=$(printf %s \"$secret\" | tr -d '\\r')\ntest \"$bot_id\" = expected-bot && test \"$secret\" = expected-secret\n", { mode: 0o700 });
  await chmod(executable, 0o700);
  const result = await initializeManualCredentials({
    executable,
    botID: "expected-bot",
    botSecret: "expected-secret",
    env: { PATH: process.env.PATH || "/usr/bin:/bin" },
  });
  assert.equal(result.exitCode, 0);
  assert.equal(result.stdout.includes("expected-bot"), false);
  assert.equal(result.stdout.includes("expected-secret"), false);
});

test("manual credential initialization rejects control characters", async () => {
  await assert.rejects(() => initializeManualCredentials({ executable: "/bin/true", botID: "bad\nvalue", botSecret: "secret" }), /invalid WeCom credentials/);
});
