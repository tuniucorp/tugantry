import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createSDKRuntime } from "../sdk-runtime.mjs";
import { estimatePiSystemTokens } from "../context-usage.mjs";
import { readTaskHistory } from "../session-history.mjs";

const runId = "a".repeat(32);
const terminal = code => ({ type: "error", data: { code, privateField: "must-not-persist" }, terminal: true });
const user = text => ({ role: "user", content: [{ type: "text", text }], timestamp: Date.now() });
const failure = { role: "assistant", content: [], stopReason: "error", errorMessage: "fixture private SDK error" };

async function fixture(t) {
  const root = await mkdtemp(join(tmpdir(), "tugantry-sdk-history-"));
  const network = t.mock.method(globalThis, "fetch", () => { throw new Error("network forbidden"); });
  const options = {
    cwd: join(root, "task"), sessionDir: join(root, "sessions"), agentDir: join(root, "agent"),
    personalWorkspace: root, provider: "litellm", modelId: "deepseek-flash",
    modelAPIKey: "history-fixture-key", liteLLMBaseURL: "https://litellm.example/v1",
    liteLLMModels: ["deepseek-flash"],
  };
  const runtimes = [];
  const create = async () => { const runtime = await createSDKRuntime(options); runtimes.push(runtime); return runtime; };
  t.after(async () => { for (const runtime of runtimes) runtime.dispose(); assert.equal(network.mock.callCount(), 0); await rm(root, { recursive: true, force: true }); });
  const runtime = await create();
  return { runtime, options, create, manager: runtime.session.sessionManager };
}

test("Pi persists the final Run outcome against the accepted native user entry", async t => {
  const f = await fixture(t);
  f.runtime.recordTurnStart(runId);
  const turnId = f.manager.appendMessage(user("cancel fixture"));
  f.manager.appendMessage({ ...failure, content: [{ type: "toolCall", id: "tool-1", name: "bash", arguments: { command: "fixture" } }], stopReason: "toolUse", errorMessage: undefined });
  f.manager.appendMessage({ role: "toolResult", toolCallId: "tool-1", toolName: "bash", content: [], isError: false, timestamp: Date.now() });
  f.manager.appendMessage(failure);
  const messagesBefore = structuredClone(f.runtime.session.messages);
  const contextBefore = structuredClone(f.manager.buildSessionContext());
  assert.equal(f.runtime.recordTurnTerminal(runId, terminal("aborted")), true);
  const outcome = f.manager.getBranch().at(-1);
  const systemTokens = estimatePiSystemTokens(f.runtime.session);
  assert.equal(Number.isSafeInteger(systemTokens) && systemTokens > 0, true);
  assert.equal(outcome.customType, "tugantry.turn_terminal");
  assert.deepEqual(outcome.data, { runId, turnId, type: "error", code: "aborted", systemTokens });
  assert.deepEqual(f.runtime.session.messages, messagesBefore);
  assert.deepEqual(f.manager.buildSessionContext(), contextBefore);
  assert.equal(JSON.stringify(outcome).includes("must-not-persist"), false);
  const source = await readFile(f.manager.getSessionFile(), "utf8");
  assert.match(source, /fixture private SDK error/);
  assert.equal((await readTaskHistory(f.options.sessionDir))[0].events.at(-1).data.code, "aborted");
  assert.equal(await readFile(f.manager.getSessionFile(), "utf8"), source);
  const restored = await f.create();
  assert.equal(restored.session.sessionManager.getBranch().at(-1).data.code, "aborted");
});

test("Pi terminal metadata rejects wrong Runs, duplicates and requests without an accepted user", async t => {
  const f = await fixture(t);
  f.runtime.recordTurnStart(runId);
  assert.equal(f.runtime.recordTurnTerminal(runId, terminal("aborted")), false);
  f.runtime.recordTurnStart(runId);
  const turnId = f.manager.appendMessage(user("first"));
  f.manager.appendMessage(failure);
  assert.equal(f.runtime.recordTurnTerminal("b".repeat(32), terminal("aborted")), false);
  assert.equal(f.runtime.recordTurnTerminal(runId, { type: "error", data: { code: "aborted" } }), false);
  assert.equal(f.runtime.recordTurnTerminal(runId, terminal("pi_rejected")), true);
  assert.equal(f.runtime.recordTurnTerminal(runId, terminal("aborted")), false);
  const systemTokens = estimatePiSystemTokens(f.runtime.session);
  assert.equal(Number.isSafeInteger(systemTokens) && systemTokens > 0, true);
  assert.deepEqual(f.manager.getBranch().at(-1).data, { runId, turnId, type: "error", code: "pi_rejected", systemTokens });
  f.runtime.recordTurnStart("b".repeat(32));
  const nextId = f.manager.appendMessage(user("second"));
  f.manager.appendMessage({ ...failure, stopReason: "stop", errorMessage: undefined });
  assert.equal(f.runtime.recordTurnTerminal("b".repeat(32), { type: "done", terminal: true }), true);
  assert.deepEqual(f.manager.getBranch().at(-1).data, { runId: "b".repeat(32), turnId: nextId, type: "done", systemTokens });
});

test("terminal metadata persistence failure preserves native history and the next Run", async t => {
  const f = await fixture(t);
  f.runtime.recordTurnStart(runId);
  f.manager.appendMessage(user("fixture"));
  f.manager.appendMessage(failure);
  const nativeLeaf = f.manager.getLeafId();
  const persist = f.manager._persist.bind(f.manager);
  const append = t.mock.method(f.manager, "_persist", entry => {
    if (entry.customType === "tugantry.turn_terminal") throw new Error("private disk failure");
    return persist(entry);
  });
  assert.equal(f.runtime.recordTurnTerminal(runId, terminal("aborted")), false);
  assert.equal(f.manager.getLeafId(), nativeLeaf);
  append.mock.restore();
  const [turn] = await readTaskHistory(f.options.sessionDir);
  assert.equal(turn.events.at(-1).data.code, "pi_rejected");
  assert.equal(turn.events.at(-1).data.historyOnly, true);
  f.runtime.recordTurnStart("b".repeat(32));
  f.manager.appendMessage(user("next after disk recovery"));
  f.manager.appendMessage({ ...failure, stopReason: "stop", errorMessage: undefined });
  assert.equal(f.runtime.recordTurnTerminal("b".repeat(32), { type: "done", terminal: true }), true);
  const recovered = await readTaskHistory(f.options.sessionDir);
  assert.equal(recovered.length, 2);
  assert.equal(recovered[0].events.at(-1).data.historyOnly, true);
  assert.equal(recovered[1].events.at(-1).type, "done");
});

test("a changed native branch cannot attach an outcome to another accepted input", async t => {
  const f = await fixture(t);
  const priorId = f.manager.appendMessage(user("prior"));
  f.manager.appendMessage(failure);
  f.runtime.recordTurnStart(runId);
  f.manager.branch(priorId);
  f.manager.appendMessage(user("another branch"));
  f.manager.appendMessage(failure);
  assert.equal(f.runtime.recordTurnTerminal(runId, terminal("aborted")), false);
  assert.equal(f.manager.getBranch().some(entry => entry.customType === "tugantry.turn_terminal"), false);
});
