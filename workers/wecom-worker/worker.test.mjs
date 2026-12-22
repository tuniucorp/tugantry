import test from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { validateArgv } from "./policy.mjs";

test("worker keeps static reads and only the reviewed confirmed send operations", () => {
  assert.deepEqual(validateArgv(["contact", "users", "search", "--json", "{}"]), ["contact", "users", "search", "--json", "{}"]);
  assert.deepEqual(validateArgv(["meeting", "original", "get", "--json", "{}"]), ["meeting", "original", "get", "--json", "{}"]);
  assert.deepEqual(validateArgv(["message", "aibot", "send", "--json", '{"chat_id":"c","msg_type":"markdown","markdown":{"content":"hello"}}']), ["message", "aibot", "send", "--json", '{"chat_id":"c","msg_type":"markdown","markdown":{"content":"hello"}}']);
  assert.throws(() => validateArgv(["message", "aibot", "send-file", "--json", '{"chat_id":"c","msg_type":"file"}']), /command_not_enabled/);
  assert.throws(() => validateArgv(["todo", "create", "--json", "{}"]), /command_not_enabled/);
  assert.throws(() => validateArgv(["doc", "search", "--output", "/tmp/result"]), /unsupported_option/);
});

test("worker image packages every local server module", async () => {
  const [dockerfile, server] = await Promise.all([
    readFile(new URL("./Dockerfile", import.meta.url), "utf8"),
    readFile(new URL("./server.mjs", import.meta.url), "utf8"),
  ]);
  const localModules = [...server.matchAll(/from\s+["']\.\/(.+?\.mjs)["']/gu)].map((match) => match[1]);
  assert.ok(localModules.length > 0);
  for (const moduleName of localModules) {
    assert.match(dockerfile, new RegExp(`wecom-worker/${moduleName.replaceAll(".", "\\.")}(?:\\s|$)`, "u"));
  }
});
