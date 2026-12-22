import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readdir, readlink, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { Readable } from "node:stream";
import test from "node:test";
import { readModelRequest, MAX_MODEL_REQUEST_BYTES } from "../model-request-body.mjs";

const digest = value => createHash("sha256").update(value).digest("hex");
async function roundtrip(source, chunkSize = 65536, normalize = value => value) {
  const input = Buffer.from(source);
  async function* chunks() { for (let offset = 0; offset < input.length; offset += chunkSize) yield input.subarray(offset, offset + chunkSize); }
  const request = await readModelRequest(Readable.from(chunks()));
  try {
    const body = request.serialize(normalize(request.body));
    if (typeof body === "string") return body;
    const output = [];
    for await (const chunk of body) output.push(Buffer.from(chunk));
    return Buffer.concat(output).toString();
  } finally { await request.close(); }
}

test("large native images survive streaming without entering the parsed control object", async () => {
  const url = "data:image/png;base64," + "QUJD".repeat(2 * 1024 * 1024);
  const original = { model: "test-model", input: [{ role: "user", content: [{ type: "input_image", image_url: url }] }] };
  const output = await roundtrip(JSON.stringify(original), 65471, body => {
    assert.ok(JSON.stringify(body).length < 500);
    return body;
  });
  assert.equal(digest(output), digest(JSON.stringify(original)));
});

test("JSON boundaries, escapes, unicode, keys and image-like text preserve their values", async () => {
  const body = { model: "test-model", input: [
    { type: "input_image", image_url: "data:image/jpeg;base64,QUJD/+/=" },
    { type: "input_text", text: '中文 🐂 \\" data:image/png;base64,not-an-image\n' },
  ], arbitrary: [null, true, false, 1.2e-5, "data:image/unknown;plain", "data:image/png;base64,", { "a\\\"b": "\\uABCD" }] };
  for (const size of [1, 2, 7, 23, 32, 65536]) assert.deepEqual(JSON.parse(await roundtrip(JSON.stringify(body), size)), body);
  assert.deepEqual(JSON.parse(await roundtrip('{"x":"data:image/png;base64,Q\\/JD\\u002b=="}', 1)), { x: "data:image/png;base64,Q/JD+==" });
});

test("malformed image strings cannot hide invalid JSON from validation", async () => {
  for (const source of ['{"x":"data:image/png;base64,a\nb"}', '{"x":"data:image/png;base64,\\x"}', '{"x":"data:image/png;base64,\\u12xx"}', '{"x":"data:image/png;base64,abc', '{"x":"data:image/png;base64,abc",}', '{"x":"data:image/png;base64,abc"} false']) {
    await assert.rejects(() => roundtrip(source, 1));
  }
});

test("non-image control data retains its original 4 MiB bound", async () => {
  await assert.rejects(() => roundtrip(JSON.stringify({ model: "x", input: "a".repeat(4 * 1024 * 1024) })), /request_too_large/);
});

test("the complete model request has a finite disk and transport bound", async () => {
  async function* chunks() {
    yield Buffer.from('{"model":"x","image":"data:image/png;base64,');
    const chunk = Buffer.alloc(65536, "A");
    for (let i = 0; i <= MAX_MODEL_REQUEST_BYTES / chunk.length; i++) yield chunk;
    yield Buffer.from('"}');
  }
  await assert.rejects(() => readModelRequest(Readable.from(chunks())), /request_too_large/);
});

test("interrupted uploads close anonymous spools and preserve the original error", async () => {
  const names = async () => (await readdir(tmpdir())).filter(name => name.startsWith("tugantry-model-body-"));
  const before = await names();
  async function* chunks() {
    yield Buffer.from('{"x":"data:image/png;base64,' + "A".repeat(65536));
    throw new Error("synthetic_disconnect");
  }
  await assert.rejects(() => readModelRequest(Readable.from(chunks())), /synthetic_disconnect/);
  assert.deepEqual(await names(), before);
});

test("Linux image spools are private, unlinked and closed after cancellation", { skip: process.platform !== "linux" }, async () => {
  const spoolDescriptors = async () => {
    const paths = await Promise.all((await readdir("/proc/self/fd")).map(async fd => {
      const path = `/proc/self/fd/${fd}`;
      const target = await readlink(path).catch(() => "");
      return target.includes("tugantry-model-body-") ? { path, target } : null;
    }));
    return paths.filter(Boolean);
  };
  const before = await spoolDescriptors();
  const request = await readModelRequest(Readable.from([Buffer.from(JSON.stringify({ image: "data:image/png;base64," + "A".repeat(65536) }))]));
  const opened = (await spoolDescriptors()).filter(entry => !before.some(previous => previous.path === entry.path));
  assert.equal(opened.length, 1);
  assert.match(opened[0].target, /\(deleted\)$/);
  assert.equal((await stat(opened[0].path)).mode & 0o777, 0o600);
  const output = request.serialize(request.body);
  output.on("error", () => {});
  output.destroy(new Error("synthetic_cancel"));
  await request.close();
  assert.deepEqual(await spoolDescriptors(), before);
});
