import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { createPiEventMapper, forwardMappedEvent } from "../event-map.mjs";
import { createSDKRuntime } from "../sdk-runtime.mjs";
import { TurnDiagnostics } from "../turn-diagnostics.mjs";

test("real Pi SDK failure events produce safe diagnostics and the existing public terminal", { timeout: 15000 }, async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-diagnostics-sdk-"));
  let runtime;
  t.after(async () => {
    runtime?.dispose();
    await rm(root, { recursive: true, force: true });
  });
  const privateText = "fixture-private-error-and-prompt";
  const fetch = t.mock.method(globalThis, "fetch", async input => {
    const url = typeof input === "string" ? input : input.url || String(input);
    assert.ok(url.startsWith("https://litellm.example/v1/"));
    return new Response(JSON.stringify({ error: { message: `Invalid API key ${privateText}`, type: "authentication_error" } }), {
      status: 401, headers: { "content-type": "application/json" },
    });
  });
  runtime = await createSDKRuntime({
    cwd: join(root, "task"), sessionDir: join(root, "sessions"), agentDir: join(root, "agent"),
    personalWorkspace: root, provider: "litellm", modelId: "deepseek-flash",
    modelAPIKey: "test-only-model-key", liteLLMBaseURL: "https://litellm.example/v1",
    liteLLMModels: ["deepseek-flash"],
  });
  const records = [];
  const diagnostics = new TurnDiagnostics((event, fields) => records.push({ event, ...fields }));
  const map = createPiEventMapper();
  const active = { terminal: null, send() {} };
  runtime.session.subscribe(event => {
    diagnostics.observePiEvent(event);
    for (const mapped of map(event)) forwardMappedEvent(active, mapped);
  });
  await runtime.session.prompt(privateText);
  assert.ok(fetch.mock.callCount() > 0);
  assert.deepEqual(active.terminal, { type: "error", data: { code: "pi_rejected" } });
  const fields = diagnostics.terminalFields({}, active.terminal);
  assert.equal(fields.pi_failure_source, "assistant_message");
  assert.equal(fields.pi_stop_reason, "error");
  assert.equal(fields.pi_error_category, "authentication_or_permission");
  assert.equal(fields.cancellation_source, "none");
  assert.equal(JSON.stringify({ records, fields }).includes(privateText), false);
});
