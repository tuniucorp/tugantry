import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import test from "node:test";

const token = "01234567890123456789012345678901";

test("qichacha worker keeps the API key server-side and permits only reviewed read tools", async () => {
  const port = 26000 + Math.floor(Math.random() * 1000);
  const child = spawn("node", [new URL("./server.mjs", import.meta.url).pathname], {
    env: { ...process.env, PORT: String(port), QICHACHA_WORKER_TOKEN: token, QICHACHA_API_KEY: "platform-secret", QICHACHA_EXECUTABLE: new URL("./test-fixture-cli.mjs", import.meta.url).pathname },
    stdio: ["ignore", "ignore", "pipe"],
  });
  try {
    await ready(port);
    assert.equal((await fetch(`http://127.0.0.1:${port}/v1/execute`, { method: "POST", body: "{}" })).status, 401);
    const response = await execute(port, { principal: "employee", argv: ["company", "get_company_registration_info", "企查查科技股份有限公司", "--json"] });
    assert.equal(response.status, 200);
    const result = await response.json();
    assert.equal(result.exitCode, 0);
    assert.doesNotMatch(JSON.stringify(result), /platform-secret/);
    assert.match(result.stdout, /Bearer \[REDACTED\]/);
    assert.equal((await execute(port, { principal: "employee", argv: ["tender", "search_tenders", "智慧工地", "--json"] })).status, 200);
    assert.equal((await execute(port, { principal: "employee", argv: ["history", "get_historical_shareholders", "某公司", "--json"] })).status, 400);
    assert.equal((await execute(port, { principal: "employee", argv: ["company", "new_unreviewed_tool", "某公司", "--json"] })).status, 400);
    assert.equal((await execute(port, { principal: "employee", argv: ["init", "--authorization", "Bearer stolen", "--json"] })).status, 400);
    assert.equal((await execute(port, { principal: "employee", argv: ["document", "parse_document", "--file_url", "https://example.com/x", "--json"] })).status, 400);
    assert.equal((await execute(port, { principal: "employee", argv: ["company", "get_company_registration_info", "某公司"] })).status, 400);
    assert.equal((await execute(port, { principal: "employee", argv: ["company", "get_company_registration_info", "某公司", "--json"], environment: { QICHACHA_API_KEY: "attacker" } })).status, 400);
  } finally {
    child.kill("SIGTERM");
  }
});

test("qichacha worker normalizes a newline-terminated worker token", async () => {
  const port = 27000 + Math.floor(Math.random() * 1000);
  const normalizedToken = "q".repeat(32);
  const child = spawn("node", [new URL("./server.mjs", import.meta.url).pathname], {
    env: {
      ...process.env,
      PORT: String(port),
      QICHACHA_WORKER_TOKEN: `${normalizedToken}\n`,
      QICHACHA_API_KEY: "platform-secret",
      QICHACHA_EXECUTABLE: new URL("./test-fixture-cli.mjs", import.meta.url).pathname,
    },
    stdio: ["ignore", "ignore", "pipe"],
  });
  try {
    await ready(port);
    const response = await fetch(`http://127.0.0.1:${port}/v1/execute`, {
      method: "POST",
      headers: { authorization: `Bearer ${normalizedToken}`, "content-type": "application/json" },
      body: JSON.stringify({ principal: "employee", argv: ["company", "get_company_registration_info", "某公司", "--json"] }),
    });
    assert.equal(response.status, 200);
    assert.equal((await response.json()).exitCode, 0);
  } finally {
    child.kill("SIGTERM");
  }
});

function execute(port, body) {
  return fetch(`http://127.0.0.1:${port}/v1/execute`, { method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "application/json" }, body: JSON.stringify(body) });
}
async function ready(port) {
  for (let index = 0; index < 80; index += 1) {
    try { if ((await fetch(`http://127.0.0.1:${port}/healthz`)).ok) return; } catch {}
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  throw new Error("worker did not start");
}
