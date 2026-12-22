import assert from "node:assert/strict";
import test from "node:test";
import { createInputByteMeter, requestBodyBytes } from "../model-input-bytes.mjs";

const size = text => Buffer.byteLength(JSON.stringify(text)) - 2;
const image = { type: "image", mimeType: "image/png", data: "YQ==" };
const url = "data:image/png;base64," + image.data;
const user = { role: "user", content: [image] };
const imageItem = { role: "user", content: [{ type: "input_image", image_url: url }] };
const answer = stopReason => ({ role: "assistant", stopReason, content: [] });

test("history survives session reload, but a failed or unsent step is insufficient evidence", () => {
  const measure = createInputByteMeter();
  const input = { input: [imageItem] };
  const original = { messages: [user] };
  measure(input, original, "prepared-only", "agent");
  assert.equal(measure(input, original, "first-send", "agent").bytes.history_image_bytes, 0);
  measure(input, original, "first-send", "agent").submitted();
  assert.equal(measure(input, original, "first-send", "agent").bytes.history_image_bytes, 0);
  assert.equal(measure(input, original, "later-step", "agent").bytes.history_image_bytes, size(url));
  const cold = createInputByteMeter();
  assert.equal(cold(input, { messages: [user, answer("stop")] }, "new-run", "agent").bytes.history_image_bytes, size(url));
  assert.equal(cold(input, { messages: [user, answer("error")] }, "new-run", "agent").bytes.unknown_source_bytes, size(url));
  assert.equal(cold(input, { messages: [user, user] }, "new-run", "agent").bytes.unknown_source_bytes, size(url));
  assert.equal(cold({ input: [imageItem, { role: "user", content: "flattened summary" }] }, original, "compact", "compaction").bytes.unknown_source_bytes, size(url) + size("flattened summary"));
  assert.equal(cold({}, original, "unknown", "agent"), undefined);
});

test("only matched successful workspace reads contribute escaped file content", () => {
  const cwd = "/workspace/task", text = '文本"\\\n\t\u0001😀\ud800';
  const hint = "\n\n[2 more lines in file. Use offset=2 to continue.]";
  function read(path, { sent = text, content = sent, details, isError = false, limit, callID = "abc" } = {}) {
    const call = { type: "toolCall", name: "read", arguments: { path, limit }, id: "abc|fc_01" };
    const result = { role: "toolResult", toolName: "read", toolCallId: "abc|fc_01", content: [{ type: "text", text: content }], details, isError };
    const context = { messages: [{ ...answer("toolUse"), content: [call] }, result] };
    const payload = { input: [{ type: "function_call_output", call_id: callID, output: sent }] };
    return createInputByteMeter([cwd, "/workspace/uploads"])(payload, context, "step", "agent").bytes;
  }
  assert.equal(read("@/workspace/uploads/f").file_text_bytes, size(text));
  assert.equal(read("f", { sent: text + hint, limit: 1 }).file_text_bytes, size(text));
  assert.equal(read("f", { sent: text + hint, details: { truncation: { truncated: true, content: text } } }).file_text_bytes, size(text));
  assert.equal(read("f", { sent: "too large", details: { truncation: { firstLineExceedsLimit: true } } }).file_text_bytes, 0);
  for (const bytes of [read("@/opt/platform/rules"), read("../task-other/f"), read("file:///opt/platform/rules"),
    read("f", { isError: true }), read("f", { content: "different" }), read("f", { callID: "unmatched" })]) {
    assert.equal(bytes.file_text_bytes, 0);
    assert.equal(bytes.unknown_source_bytes, size(text));
  }
});

test("two images in a message have independent submission history", () => {
  const second = { ...image, data: "Yg==" };
  const both = { role: "user", content: [image, second] };
  const complete = { role: "user", content: [...imageItem.content, { type: "input_image", image_url: "data:image/png;base64,Yg==" }] };
  const measure = createInputByteMeter();
  measure({ input: [imageItem] }, { messages: [both] }, "first", "agent").submitted();
  const later = measure({ input: [complete] }, { messages: [both, answer("stop")] }, "second", "agent");
  assert.equal(later.bytes.history_image_bytes, size(url));
  later.submitted();
  assert.equal(measure({ input: [complete] }, { messages: [both] }, "third", "agent").bytes.history_image_bytes, 2 * size(url));
});

test("sizing reads only in-memory byte lengths", () => {
  assert.equal(requestBodyBytes("中文"), 6);
  assert.equal(requestBodyBytes(new DataView(new ArrayBuffer(16), 4, 7)), 7);
  assert.equal(requestBodyBytes(new ArrayBuffer(9)), 9);
  const stream = new ReadableStream();
  assert.equal(requestBodyBytes(stream), undefined);
  assert.equal(stream.locked, false);
});
