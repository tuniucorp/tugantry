import assert from "node:assert/strict";
import { chmodSync, mkdirSync, mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { createWorkerServer } from "./server.mjs";

const TOKEN = "gcx-test-worker-token-with-at-least-32-chars";

function createFakeGcx(dir) {
  const bin = join(dir, "gcx-fake");
  writeFileSync(
    bin,
    `#!/usr/bin/env node
const fs = require("node:fs");
const path = require("node:path");
const marker = path.join(process.env.HOME || "/tmp", ".marker");
fs.writeFileSync(marker, process.env.GRAFANA_TOKEN || "");
if (process.argv[2] === "sleep") {
  setTimeout(() => {
    process.stdout.write(JSON.stringify({ argv: process.argv.slice(2) }));
    process.exit(0);
  }, Number(process.argv[3] || 100));
} else if (process.argv[2] === "echo-secret") {
  process.stdout.write("token=" + (process.env.GRAFANA_TOKEN || "") + "\\n");
  process.stderr.write("err=" + (process.env.GRAFANA_TOKEN || "") + "\\n");
} else {
  process.stdout.write(JSON.stringify({
    argv: process.argv.slice(2),
    server: process.env.GRAFANA_SERVER || "",
    hasToken: Boolean(process.env.GRAFANA_TOKEN),
    orgId: process.env.GRAFANA_ORG_ID || "",
    home: process.env.HOME || "",
  }));
}
`,
    "utf8",
  );
  chmodSync(bin, 0o755);
  return bin;
}

async function withWorker(opts, fn) {
  const dir = mkdtempSync(join(tmpdir(), "gcx-worker-test-"));
  const fakeBin = createFakeGcx(dir);
  const server = createWorkerServer({
    token: TOKEN,
    executable: fakeBin,
    ...opts,
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const addr = server.address();
  const baseUrl = `http://127.0.0.1:${addr.port}`;
  try {
    await fn(baseUrl);
  } finally {
    await new Promise((resolve) => server.close(resolve));
    rmSync(dir, { recursive: true, force: true });
  }
}

test("gcx worker enforces bearer auth, reports status, and requires grafana credentials", async () => {
  await withWorker({ defaultCredentials: {} }, async (baseUrl) => {
    const hz = await fetch(`${baseUrl}/healthz`);
    assert.equal(hz.status, 200);

    const unauth = await fetch(`${baseUrl}/v1/status`);
    assert.equal(unauth.status, 401);

    const st = await fetch(`${baseUrl}/v1/status`, {
      headers: { authorization: `Bearer ${TOKEN}` },
    });
    assert.equal(st.status, 200);
    assert.deepEqual(await st.json(), { ok: true, envConfigured: false });

    const missing = await fetch(`${baseUrl}/v1/execute`, {
      method: "POST",
      headers: { authorization: `Bearer ${TOKEN}`, "content-type": "application/json" },
      body: JSON.stringify({ principal: "alice", argv: ["config", "check"] }),
    });
    assert.equal(missing.status, 403);
    assert.deepEqual(await missing.json(), { error: "grafana_not_authorized" });
  });
});

test("gcx worker applies plugin credentials header, redacts tokens, and cleans ephemeral HOME", async () => {
  await withWorker(
    {
      defaultCredentials: {
        GRAFANA_SERVER: "https://default.grafana.example.com/",
        GRAFANA_TOKEN: "glsa_default_token_12345678",
      },
    },
    async (baseUrl) => {
      const st = await fetch(`${baseUrl}/v1/status`, {
        headers: { authorization: `Bearer ${TOKEN}` },
      });
      assert.deepEqual(await st.json(), { ok: true, envConfigured: true });

      const execRes = await fetch(`${baseUrl}/v1/execute`, {
        method: "POST",
        headers: {
          authorization: `Bearer ${TOKEN}`,
          "content-type": "application/json",
          "x-tugantry-plugin-credentials": JSON.stringify({
            server: "https://team.grafana.example.com/",
            token: "glsa_personal_secret_999999",
            orgId: "42",
          }),
        },
        body: JSON.stringify({
          principal: "alice",
          argv: ["alert", "rules", "list", "-o", "json"],
        }),
      });
      assert.equal(execRes.status, 200);
      const body = await execRes.json();
      assert.equal(body.exitCode, 0);
      const parsed = JSON.parse(body.stdout);
      assert.equal(parsed.server, "https://team.grafana.example.com");
      assert.equal(parsed.hasToken, true);
      assert.equal(parsed.orgId, "42");
      assert.match(parsed.home, /^\/tmp\/gcx-home-/);
      // Ephemeral HOME cleaned up after completion.
      const leftover = readdirSync("/tmp").filter((n) => parsed.home.endsWith(n));
      assert.equal(leftover.length, 0);

      // Token leaked to stdout/stderr is redacted.
      const leakRes = await fetch(`${baseUrl}/v1/execute`, {
        method: "POST",
        headers: {
          authorization: `Bearer ${TOKEN}`,
          "content-type": "application/json",
          "x-tugantry-plugin-credentials": JSON.stringify({
            server: "https://team.grafana.example.com",
            token: "glsa_secret_should_be_redacted",
          }),
        },
        body: JSON.stringify({ principal: "alice", argv: ["echo-secret"] }),
      });
      assert.equal(leakRes.status, 200);
      const leakBody = await leakRes.json();
      assert.equal(leakBody.stdout, "token=[REDACTED]\n");
      assert.equal(leakBody.stderr, "err=[REDACTED]\n");
    },
  );
});

test("gcx worker blocks forbidden commands, flags, metadata URLs, and enforces concurrency", async () => {
  await withWorker(
    {
      maxConcurrent: 1,
      defaultCredentials: {
        GRAFANA_SERVER: "https://grafana.example.com",
        GRAFANA_TOKEN: "glsa_default_token_12345678",
      },
    },
    async (baseUrl) => {
      for (const badArgv of [
        [],
        ["login"],
        ["agent", "skills", "install"],
        ["config", "set", "server", "http://evil.invalid"],
        ["config", "view"],
        ["dashboards", "list", "--server=http://evil.invalid"],
        ["dashboards", "list", "--token", "glsa_x"],
        ["dashboards", "list", "--config=/etc/passwd"],
        ["dashboards", "list", "-c", "/etc/passwd"],
        ["--version"],
      ]) {
        const res = await fetch(`${baseUrl}/v1/execute`, {
          method: "POST",
          headers: { authorization: `Bearer ${TOKEN}`, "content-type": "application/json" },
          body: JSON.stringify({ principal: "alice", argv: badArgv }),
        });
        assert.equal(res.status, 400, `expected 400 for ${JSON.stringify(badArgv)}`);
      }

      const imds = await fetch(`${baseUrl}/v1/execute`, {
        method: "POST",
        headers: {
          authorization: `Bearer ${TOKEN}`,
          "content-type": "application/json",
          "x-tugantry-plugin-credentials": JSON.stringify({
            server: "http://169.254.169.254",
            token: "glsa_secret_12345678",
          }),
        },
        body: JSON.stringify({ principal: "alice", argv: ["config", "check"] }),
      });
      assert.equal(imds.status, 403);

      const first = fetch(`${baseUrl}/v1/execute`, {
        method: "POST",
        headers: { authorization: `Bearer ${TOKEN}`, "content-type": "application/json" },
        body: JSON.stringify({ principal: "alice", argv: ["sleep", "200"] }),
      });
      await new Promise((r) => setTimeout(r, 30));
      const busy = await fetch(`${baseUrl}/v1/execute`, {
        method: "POST",
        headers: { authorization: `Bearer ${TOKEN}`, "content-type": "application/json" },
        body: JSON.stringify({ principal: "alice", argv: ["config", "check"] }),
      });
      assert.equal(busy.status, 429);
      const firstRes = await first;
      assert.equal(firstRes.status, 200);
    },
  );
});
