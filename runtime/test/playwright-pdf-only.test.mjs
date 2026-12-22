import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { createServer } from "node:http";
import { mkdtemp, mkdir, writeFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import test from "node:test";

const execute = promisify(execFile);
const proxy = fileURLToPath(new URL("../playwright-proxy.mjs", import.meta.url));

test("pdf-only is scoped to rendering and preserves other browser arguments", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "pdf-only-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const project = join(root, "project"), cwd = join(project, "task");
  await mkdir(cwd, { recursive: true });
  await writeFile(join(cwd, "source.html"), "<!doctype html><title>Fixture</title><p>Hello</p>");
  const requests = [];
  const server = createServer(async (request, response) => {
    let text = "";
    for await (const chunk of request) text += chunk;
    const body = JSON.parse(text);
    requests.push(body);
    response.setHeader("content-type", "application/json");
    response.end(JSON.stringify({ exitCode: 0, stdout: "", stderr: "",
      ...(body.artifact ? { artifactMediaType: "application/pdf", artifactBase64: Buffer.from("%PDF-1.7\nfixture").toString("base64") } : {}) }));
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => server.close(resolve)));
  const options = { cwd, env: { PATH: process.env.PATH,
    TUGANTRY_BROWSER_URL: `http://127.0.0.1:${server.address().port}`,
    TUGANTRY_BROWSER_PRINCIPAL: "fixture", TUGANTRY_BROWSER_TOKEN: "fixture",
    TUGANTRY_PROJECT_ROOT: project, TUGANTRY_PROJECT_ID: "a".repeat(32), TUGANTRY_TASK_ID: "b".repeat(32) } };

  await execute(process.execPath, [proxy, "fill", "e1", "--pdf-only"], options);
  assert.deepEqual(requests[0].argv, ["fill", "e1", "--pdf-only"]);
  // The real proxy deliberately restricts output to /workspace. Run this
  // subtest in the Runtime container with TMPDIR=/workspace; laptop tests
  // still exercise the argument regression without relaxing that boundary.
  await t.test("renders with the real workspace boundary", { skip: !root.startsWith("/workspace/") }, async () => {
  const normal = await execute(process.execPath, [proxy, "render-pdf", "source.html", "--filename=normal.pdf"], options);
  assert.equal(JSON.parse(normal.stdout).artifacts.length, 2, "normal rendering still publishes its HTML source");
  const selected = await execute(process.execPath, [proxy, "render-pdf", "source.html", "--filename=report-fixture.pdf", "--pdf-only"], options);
  const artifacts = JSON.parse(selected.stdout).artifacts;
  assert.equal(artifacts.length, 1);
  assert.equal(artifacts[0].title, "report-fixture.pdf");
  assert.match(artifacts[0].url, /\/report-fixture-[a-f0-9]{16}\.pdf$/);
  assert.deepEqual(requests[2].argv, ["render-pdf"]);
  const before = requests.length;
  await assert.rejects(execute(process.execPath, [proxy, "render-pdf", "source.html", "--filename=invalid.pdf", "--pdf-only", "--pdf-only"], options), /only supported once/);
  assert.equal(requests.length, before, "invalid flags fail before contacting the worker");
  });
});
