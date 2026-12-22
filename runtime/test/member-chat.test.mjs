import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { appendMemberChat, readMemberChat } from "../member-chat.mjs";

test("persists member chat outside the Agent session", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-member-chat-"));
  try {
    const saved = await appendMemberChat(root, { actorUsername: "Alice", message: "@所有人 请确认" });
    assert.equal(saved.kind, "chat");
    assert.equal(saved.actorUsername, "alice");
    assert.deepEqual(await readMemberChat(root), [saved]);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("rejects messages that are not explicit member chat", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-member-chat-invalid-"));
  try {
    await assert.rejects(() => appendMemberChat(root, { actorUsername: "alice", message: "交给 Agent" }), /invalid_member_chat/);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});
