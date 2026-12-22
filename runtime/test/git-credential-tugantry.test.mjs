import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import test from "node:test";

const run = promisify(execFile);

test("Git credential helper returns only the loopback broker ticket for the configured gateway", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-scm-helper-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await run("git", ["init", root]);
  await run("git", ["-C", root, "remote", "add", "origin", "http://gateway.test/internal/v1/gitea/git/noops/repository.git"]);
  const server = createServer(async (request, response) => {
    assert.equal(request.url, "/credential");
    assert.equal(request.method, "POST");
    response.setHeader("content-type", "application/json");
    response.end(JSON.stringify({ username: "tugantry", password: "short-read-ticket" }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  t.after(() => server.close());
  const { port } = server.address();
  const input = "protocol=http\nhost=gateway.test\npath=internal/v1/gitea/git/noops/repository.git\n\n";
  await new Promise((resolve, reject) => {
    const child = execFile(process.execPath, [new URL("../git-credential-tugantry.mjs", import.meta.url).pathname, "get"], {
      cwd: root, env: { ...process.env, TUGANTRY_SCM_CREDENTIAL_BROKER_URL: `http://127.0.0.1:${port}/credential` },
    }, (error, stdout) => {
      if (error) return reject(error);
      try { assert.equal(stdout, "username=tugantry\npassword=short-read-ticket\n\n"); resolve(); }
      catch (reason) { reject(reason); }
    });
    child.stdin.end(input);
  });
});

test("Git credential helper stays silent for a different host", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-scm-helper-"));
  try {
    await run("git", ["init", root]);
    await run("git", ["-C", root, "remote", "add", "origin", "http://gateway.test/internal/v1/gitea/git/noops/repository.git"]);
    const child = execFile(process.execPath, [new URL("../git-credential-tugantry.mjs", import.meta.url).pathname, "get"], { cwd: root });
    let stdout = "";
    child.stdout.setEncoding("utf8");
    child.stdout.on("data", (value) => { stdout += value; });
    child.stdin.end("protocol=http\nhost=attacker.test\npath=internal/v1/gitea/git/noops/repository.git\n\n");
    await new Promise((resolve) => child.once("close", resolve));
    assert.equal(stdout, "");
  } finally { await rm(root, { recursive: true, force: true }); }
});
