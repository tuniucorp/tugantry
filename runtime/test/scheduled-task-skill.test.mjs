import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);

test("scheduled task skill uses the credentialless Backend broker and conversational confirmation", async () => {
  const skill = await readFile(new URL("../skills/scheduled-task/SKILL.md", import.meta.url), "utf8")
    .catch(() => readFile("/opt/tugantry/pi/skills/scheduled-task/SKILL.md", "utf8"));
  const cli = await readFile(new URL("../scheduled-task-cli.mjs", import.meta.url), "utf8");
  assert.match(skill, /persisted and scheduled by the TuGantry Backend/u);
  assert.match(skill, /--at 'YYYY-MM-DD HH:MM'/u);
  assert.match(skill, /one-time/iu);
  assert.match(skill, /scheduled_run_at_in_past/u);
  assert.match(skill, /plain chat reply.*ask the user directly whether to proceed/u);
  assert.match(skill, /next message.*tugantry-confirm confirm/u);
  assert.match(skill, /queued FIFO while the task is busy/u);
  assert.match(skill, /retains only the latest unstarted occurrence per recurring schedule/u);
  assert.match(cli, /internal\/v1\/integrations\/scheduled-task\/agent/u);
  assert.doesNotMatch(cli, /TOKEN|Authorization/u);
  for (const name of ["Dockerfile", "Dockerfile.local"]) {
    const dockerfile = await readFile(new URL(`../${name}`, import.meta.url), "utf8")
      .catch((error) => error?.code === "ENOENT" ? null : Promise.reject(error));
    if (dockerfile === null) continue;
    assert.match(dockerfile, /scheduled-task-cli\.mjs/u);
    assert.match(dockerfile, /skills\/scheduled-task\/SKILL\.md/u);
  }
});

test("scheduled-task CLI enforces mutually exclusive --cron and --at and forwards runAt", async () => {
  const cliPath = fileURLToPath(new URL("../scheduled-task-cli.mjs", import.meta.url));
  for (const args of [
    ["create", "--name", "冲突", "--cron", "0 9 * * *", "--at", "2027-01-07 09:00", "--prompt", "hi"],
    ["create", "--name", "缺失", "--prompt", "hi"],
  ]) {
    await assert.rejects(
      execFileAsync(process.execPath, [cliPath, ...args]),
      (error) => error.code === 2 && /exactly one of --cron or --at/.test(error.stderr),
    );
  }

  let received = null;
  const server = createServer((req, res) => {
    const chunks = [];
    req.on("data", (chunk) => chunks.push(chunk));
    req.on("end", () => {
      received = JSON.parse(Buffer.concat(chunks).toString("utf8"));
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ ok: true, confirmationKey: "abc" }));
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  try {
    const { stdout } = await execFileAsync(
      process.execPath,
      [cliPath, "create", "--name", "一次性核对", "--at", "2027-01-07 09:00", "--prompt", "核对出票"],
      { env: { ...process.env, TUGANTRY_SCHEDULED_TASK_BROKER_URL: `http://127.0.0.1:${port}/internal/v1/integrations/scheduled-task/agent` } },
    );
    assert.equal(received?.action, "create");
    assert.equal(received?.runAt, "2027-01-07 09:00");
    assert.equal(received?.cron, undefined);
    assert.match(stdout, /"ok": true/);
  } finally {
    server.close();
  }
});
