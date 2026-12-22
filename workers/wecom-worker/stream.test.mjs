import test from "node:test";
import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { createWeComStream } from "./stream.mjs";

class FakeClient extends EventEmitter {
  isConnected = false;
  sent = [];
  media = [];
  replies = [];
  connect() { this.isConnected = true; this.emit("connected"); this.emit("authenticated"); }
  disconnect() { this.isConnected = false; this.emit("disconnected", "closed"); }
  async sendMessage(chatID, body) { this.sent.push({ chatID, body }); return { errcode: 0 }; }
  async sendMediaMessage(chatID, mediaType, mediaID) { this.media.push({ chatID, mediaType, mediaID }); return { errcode: 0 }; }
  async replyStream(frame, streamID, content, finish) { this.replies.push({ frame, streamID, content, finish }); return { errcode: 0 }; }
}

class StalledAuthenticationClient extends EventEmitter {
  isConnected = false;
  connectCalls = 0;
  disconnectCalls = 0;
  connect() { this.connectCalls += 1; this.isConnected = true; this.emit("connected"); }
  disconnect() { this.disconnectCalls += 1; this.isConnected = false; this.emit("disconnected", "closed"); }
}

function fakeTimers() {
  const timers = [];
  return {
    timers,
    setTimeout(callback, delay) { const timer = { callback, delay, cleared: false }; timers.push(timer); return timer; },
    clearTimeout(timer) { timer.cleared = true; },
  };
}

test("maintains authenticated state and sends markdown through websocket", async () => {
  const client = new FakeClient();
  const stream = createWeComStream({ client });
  stream.connect();
  assert.deepEqual(stream.health(), { connected: true, authenticated: true, state: "authenticated", reconnectAttempt: 0 });
  await stream.sendMarkdown("user-1", "**完成**");
  assert.deepEqual(client.sent, [{ chatID: "user-1", body: { msgtype: "markdown", markdown: { content: "**完成**" } } }]);
});

test("sends files to the bound user through the authenticated websocket", async () => {
  const client = new FakeClient();
  const stream = createWeComStream({ client });
  stream.connect();
  await stream.sendFile("user-1", "media-1");
  assert.deepEqual(client.media, [{ chatID: "user-1", mediaType: "file", mediaID: "media-1" }]);
});

test("stores text message metadata and streams cumulative reply on original frame", async () => {
  const client = new FakeClient();
  const stream = createWeComStream({ client, now: () => 1000 });
  stream.connect();
  const frame = { headers: { req_id: "request-1" }, body: { msgid: "message-1", msgtype: "text", chattype: "single", from: { userid: "user-1" }, text: { content: "你好" } } };
  client.emit("message", frame);
  assert.deepEqual(stream.messages(), [{ sequence: 1, messageID: "message-1", senderUserID: "user-1", chatID: "user-1", chatType: "single", messageType: "text", text: "你好", receivedAt: 1000 }]);
  await stream.reply("message-1", "stream-1", "正在处理", false);
  await stream.reply("message-1", "stream-1", "处理完成", true);
  assert.equal(client.replies.length, 2);
  assert.equal(client.replies[0].frame, frame);
  assert.deepEqual(stream.messages(), []);
  await assert.rejects(stream.reply("message-1", "stream-1", "重复", true), /wecom_message_expired/);
});

test("delivers a sanitized inbound message to the backend callback", async () => {
  const client = new FakeClient();
  const delivered = [];
  const stream = createWeComStream({ client, now: () => 1000, onMessage: async (message) => delivered.push(message) });
  client.emit("message", { headers: { req_id: "request-1" }, body: { msgid: "message-1", msgtype: "voice", chattype: "single", chatid: "single-chat-session-1", from: { userid: "user-1" }, voice: { content: "查询进度" } } });
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(delivered.length, 1);
  assert.deepEqual(delivered[0], {
    messageID: "message-1",
    senderUserID: "user-1",
    chatID: "single-chat-session-1",
    chatType: "single",
    messageType: "voice",
    text: "查询进度",
  });
  assert.equal(Object.hasOwn(delivered[0], "sequence"), false);
  assert.equal(Object.hasOwn(delivered[0], "receivedAt"), false);
});

test("rejects unsupported inbound media and sending before authentication", async () => {
  const client = new FakeClient();
  const stream = createWeComStream({ client });
  client.emit("message", { headers: { req_id: "request-1" }, body: { msgid: "message-1", msgtype: "image", chattype: "single", from: { userid: "user-1" }, image: {} } });
  assert.deepEqual(stream.messages(), []);
  await assert.rejects(stream.sendMarkdown("user-1", "test"), /wecom_stream_unavailable/);
  await assert.rejects(stream.sendFile("user-1", "media-1"), /wecom_stream_unavailable/);
});

test("reconnects when websocket authentication does not complete within the deadline", () => {
  const client = new StalledAuthenticationClient();
  const timers = fakeTimers();
  const warnings = [];
  const stream = createWeComStream({
    client,
    authenticationTimeoutMs: 20_000,
    setTimeout: timers.setTimeout,
    clearTimeout: timers.clearTimeout,
    logger: { debug() {}, info() {}, warn(message) { warnings.push(message); }, error() {} },
  });

  stream.connect();
  assert.equal(client.connectCalls, 1);
  assert.equal(timers.timers[0].delay, 20_000);
  timers.timers[0].callback();

  assert.equal(client.disconnectCalls, 1);
  assert.equal(client.connectCalls, 2);
  assert.equal(stream.health().authenticated, false);
  assert.equal(timers.timers.length, 2);
  assert.deepEqual(warnings, ["wecom websocket authentication timed out; reconnecting"]);
});

test("cancels the authentication deadline after authentication or shutdown", () => {
  const client = new StalledAuthenticationClient();
  const timers = fakeTimers();
  const stream = createWeComStream({ client, setTimeout: timers.setTimeout, clearTimeout: timers.clearTimeout });

  stream.connect();
  const authenticatedTimer = timers.timers[0];
  client.emit("authenticated");
  assert.equal(authenticatedTimer.cleared, true);
  assert.equal(stream.health().authenticated, true);

  client.emit("connected");
  const shutdownTimer = timers.timers[1];
  stream.close();
  assert.equal(shutdownTimer.cleared, true);
  shutdownTimer.callback();
  assert.equal(client.connectCalls, 1);
});
