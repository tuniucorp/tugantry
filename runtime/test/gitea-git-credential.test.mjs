import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, rm, realpath } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { execFileSync, spawn } from "node:child_process";
import { createServer } from "node:http";

const helper = fileURLToPath(new URL("../git-credential-tugantry.mjs", import.meta.url));
test("Git credential helper serves only the exact origin repository", async () => {
  const cwd = await realpath(await mkdtemp(join(tmpdir(), "tugantry-git-helper-")));
  let calls = 0;
  const server = createServer((req, res) => {
    calls++;
    let body = "";
    req.on("data", chunk => body += chunk);
    req.on("end", () => {
      assert.equal(JSON.parse(body).cwd, cwd);
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify({username:"tugantry", password:"test-read-ticket"}));
    });
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  try {
    execFileSync("git", ["init", "-q", cwd]);
    for (const originPath of ["internal/v1/gitea/git/noops/tugantry.git", "internal/v1/gitea/git/org/demo.git"]) {
      execFileSync("git", ["-C", cwd, "config", "remote.origin.url", `http://backend:8080/${originPath}`]);
      for (const [host, path, expected] of [["backend:8080", originPath, true], ["backend:8080", originPath+"-other", false], ["backend:8080", originPath.replace(/\/[^/]+\.git$/, "/other.git"), false], ["other:8080", originPath, false]]) {
        const before = calls;
        const child = spawn(process.execPath, [helper, "get"], {cwd, env:{...process.env, TUGANTRY_SCM_CREDENTIAL_BROKER_URL:`http://127.0.0.1:${server.address().port}/internal/v1/scm/credential`}});
        let output = "";
        child.stdout.on("data", data => output += data);
        child.stdin.end(`protocol=http\nhost=${host}\npath=${path}\n\n`);
        const code = await new Promise(resolve => child.on("close", resolve));
        assert.equal(code, 0);
        assert.equal(calls - before, expected ? 1 : 0);
        assert.equal(output, expected ? "username=tugantry\npassword=test-read-ticket\n\n" : "");
      }
    }
  } finally {
    await new Promise(resolve => server.close(resolve));
    await rm(cwd, {recursive:true, force:true});
  }
});
