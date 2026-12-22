import test from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { spawn } from "node:child_process";

function run(args, url, command) {
  return new Promise((resolve) => {
    const env = { ...process.env };
    delete env.TUGANTRY_SCM_BROKER_URL;
    delete env.TUGANTRY_GITEA_BROKER_URL;
    env[command === "scm" ? "TUGANTRY_SCM_BROKER_URL" : "TUGANTRY_GITEA_BROKER_URL"] = url;
    const child = spawn(process.execPath, [new URL("../" + command + "-cli.mjs", import.meta.url).pathname, ...args], { env });
    let stdout = "", stderr = "";
    child.stdout.on("data", (chunk) => { stdout += chunk; });
    child.stderr.on("data", (chunk) => { stderr += chunk; });
    child.on("close", (code) => resolve({ code, stdout, stderr }));
  });
}

for (const command of ["scm", "gitea"]) test(command + " Issue CLI prepares and queries without credentials or execution bypass", async () => {
  const runCLI = (args, url) => run(args, url, command);
  const requests = [];
  const server = createServer(async (req, res) => {
    let raw = ""; for await (const chunk of req) raw += chunk;
    requests.push(JSON.parse(raw));
    assert.equal(req.headers.authorization, undefined);
    res.setHeader("Content-Type", "application/json");
    res.end(JSON.stringify({ operation: { status: "pending", confirmationKey: "b".repeat(32) } }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    const url = `http://127.0.0.1:${server.address().port}`;
    const prepared = await runCLI(["prepare-issue", "--title", "错误报告", "--description", "## 描述\n复现步骤"], url);
    assert.equal(prepared.code, 0, prepared.stderr);
    assert.equal(requests[0].action, "prepare-issue");
    assert.equal(requests[0].description, "## 描述\n复现步骤");
    assert.match(prepared.stdout, /confirmationKey/u);
    assert.doesNotMatch(prepared.stdout, /confirmationUrl/u);
    const status = await runCLI(["issue-status", "--operation-id", "a".repeat(32)], url);
    assert.equal(status.code, 0);
    assert.equal(requests[1].operationId, "a".repeat(32));
    assert.equal((await runCLI(["inspect-pr", "--pr", "76"], url)).code, 0);
    assert.equal((await runCLI(["prepare-approval", "--pr", "76", "--commit", "1".repeat(40), "--base-commit", "2".repeat(40), "--description", "审查说明"], url)).code, 0);
    assert.equal(requests[3].action, "prepare-approval");
    assert.equal(requests[2].prNumber, "76");
    assert.equal(requests[3].prNumber, "76");
    assert.equal(requests[3].pr, undefined);
    assert.equal(requests[3].commit, "1".repeat(40));
    assert.equal((await runCLI(["approval-status", "--operation-id", "a".repeat(32)], url)).code, 0);
    assert.equal((await runCLI(["prepare-edit-pr","--pr","76","--title","新标题","--description","替换正文"],url)).code,0);
    assert.equal((await runCLI(["edit-pr-status","--operation-id","b".repeat(32)],url)).code,0);
    for (const args of [
      ["prepare-edit-pr","--pr","76","--title","新标题","--description","正文","--confirm"],
      ["prepare-edit-pr","--pr","../76","--title","新标题","--description","正文"],
      ["create-issue", "--confirm"],
      ["approve-pr", "--confirm"],
      ["inspect-pr", "--pr", "../76"],
      ["inspect-pr", "--pr", "76", "--confirm"],
      ["prepare-approval", "--pr", "76", "--commit", "1".repeat(40), "--description", "审查说明"],
      ["prepare-issue", "--title", "标题", "--description", "正文", "--confirm"],
      ["prepare-issue", "--title", "标题", "--description", "正文", "--repository", "other/repo"],
      ["prepare-issue", "--title", "标题"],
      ["issue-status", "--operation-id", "../foreign"],
      ["prepare-issue", "--title", "标题", "--title", "重复", "--description", "正文"],
    ]) assert.equal((await runCLI(args, url)).code, 2);
    assert.equal(requests.length, 7);
  } finally { await new Promise((resolve) => server.close(resolve)); }
});
