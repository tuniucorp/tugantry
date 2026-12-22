import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { createServer } from "node:http";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { validateGcxArgs } from "../gcx-policy.mjs";

const execFileAsync = promisify(execFile);
const runtimeRoot = fileURLToPath(new URL("..", import.meta.url));
const proxyScript = join(runtimeRoot, "gcx-proxy.mjs");

test("gcx policy validates read/exec commands and blocks credential/config overrides", () => {
  assert.deepEqual(validateGcxArgs(["--version"]), { kind: "local", group: "version" });
  assert.deepEqual(validateGcxArgs(["config", "check"]), { kind: "execute", group: "config" });
  assert.deepEqual(validateGcxArgs(["api", "/api/search?type=dash-db&limit=100", "-o", "json"]), {
    kind: "execute",
    group: "api",
  });
  for (const bad of [
    [],
    ["login"],
    ["cloud", "login"],
    ["agent", "skills", "install"],
    ["config", "set", "server", "http://evil"],
    ["config", "view"],
    ["dashboards", "list", "--config=/tmp/cfg"],
    ["dashboards", "list", "-c", "/tmp/cfg"],
    ["dashboards", "list", "--server=http://evil"],
    ["dashboards", "list", "--token", "secret"],
    ["dashboards", "list", "--insecure-log-http-payload"],
    ["--constructor"],
  ]) {
    assert.throws(() => validateGcxArgs(bad));
  }
});

test("gcx proxy forwards argv with bearer auth and maps grafana_not_authorized", async () => {
  let receivedAuth = "";
  let receivedPrincipal = "";
  let receivedBody = null;
  let nextStatus = 200;
  let nextResponse = { exitCode: 0, stdout: "ok\n", stderr: "" };

  const server = createServer(async (req, res) => {
    receivedAuth = req.headers.authorization || "";
    receivedPrincipal = req.headers["x-tugantry-principal"] || "";
    const chunks = [];
    for await (const c of req) chunks.push(c);
    receivedBody = JSON.parse(Buffer.concat(chunks).toString("utf8"));
    res.writeHead(nextStatus, { "content-type": "application/json" });
    res.end(JSON.stringify(nextResponse));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const addr = server.address();
  const baseUrl = `http://127.0.0.1:${addr.port}/internal/v1/gcx/execute`;
  const env = {
    PATH: process.env.PATH || "",
    TUGANTRY_GCX_URL: baseUrl,
    TUGANTRY_GCX_PRINCIPAL: "alice",
    TUGANTRY_GCX_TOKEN: "gcx-runtime-token-at-least-32-chars",
  };

  try {
    const ok = await execFileAsync(process.execPath, [proxyScript, "alert", "rules", "list", "-o", "json"], { env });
    assert.equal(ok.stdout, "ok\n");
    assert.equal(receivedAuth, "Bearer gcx-runtime-token-at-least-32-chars");
    assert.equal(receivedPrincipal, "alice");
    assert.deepEqual(receivedBody, { argv: ["alert", "rules", "list", "-o", "json"] });

    nextStatus = 403;
    nextResponse = { error: "grafana_not_authorized" };
    await assert.rejects(
      () => execFileAsync(process.execPath, [proxyScript, "config", "check"], { env }),
      (err) => {
        assert.match(err.stderr, /grafana_not_authorized/);
        return true;
      },
    );
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
});
