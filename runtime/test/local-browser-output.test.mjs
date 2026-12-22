import assert from "node:assert/strict";
import { mkdtemp, readFile, rm } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { createBashToolDefinition } from "@earendil-works/pi-coding-agent";
import { mapPiEvent } from "../event-map.mjs";

const quote = value => `'${value.replaceAll("'", "'\"'\"'")}'`;

test("Pi's real bash tool marks the 50 KiB boundary and preserves full browser JSON", async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-browser-output-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const fullOutputs = new Set();
  t.after(async () => { for (const path of fullOutputs) await rm(path, { force: true }); });
  let body, calls = 0;
  const broker = createServer((req, res) => {
    calls++; req.resume();
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify(body));
  });
  await new Promise(resolve => broker.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => broker.close(resolve)));
  const tool = createBashToolDefinition(root, {
    spawnHook: context => ({ ...context, env: { PATH: process.env.PATH, TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${broker.address().port}/internal/v1/integrations/local-browser/agent` } }),
  });
  const command = `${quote(process.execPath)} ${quote(new URL("../local-computer-cli.mjs", import.meta.url).pathname)} browser --json get text '#comments'`;
  for (const size of [49 * 1024, 50 * 1024, 50 * 1024 + 1, 60 * 1024, "评论".repeat(9000)]) {
    body = { operation: "dom_get", result: { success: true, data: { text: "" } } };
    const overhead = Buffer.byteLength(JSON.stringify(body) + "\n");
    body.result.data.text = typeof size === "number" ? "x".repeat(size - overhead) : size;
    const bytes = typeof size === "number" ? size : overhead + Buffer.byteLength(size);
    const full = JSON.stringify(body) + "\n";
    assert.equal(Buffer.byteLength(full), bytes);
    assert.ok(bytes < 64 * 1024);
    const result = await tool.execute(`browser-${bytes}`, { command, timeout: 10 });
    if (result.details?.fullOutputPath) fullOutputs.add(result.details.fullOutputPath);
    const text = result.content.find(item => item.type === "text").text;
    assert.doesNotMatch(text, /\uFFFD/);
    const mapped = mapPiEvent({ type: "tool_execution_end", toolCallId: `browser-${bytes}`, toolName: "bash", result, isError: false });
    if (bytes <= 50 * 1024) {
      assert.equal(result.details?.truncation, undefined);
      assert.deepEqual(JSON.parse(text), body);
      assert.equal(mapped.event.data.truncated, false);
    } else {
      assert.equal(result.details.truncation.truncated, true);
      // At exactly 50 KiB + the final newline, SDK 0.84.0 labels the
      // truncation "lines" even though the byte count caused it. Validate
      // the independent counts as well as the existing upstream label.
      assert.equal(result.details.truncation.truncatedBy, bytes === 50 * 1024 + 1 ? "lines" : "bytes");
      assert.equal(result.details.truncation.totalBytes, bytes);
      assert.ok(result.details.truncation.totalLines < 2000);
      assert.ok(result.details.truncation.outputBytes <= 50 * 1024);
      assert.equal(result.details.truncation.maxBytes, 50 * 1024);
      assert.match(text, /Full output:/);
      assert.equal(mapped.event.data.truncated, true);
      assert.equal(await readFile(result.details.fullOutputPath, "utf8"), full);
      assert.deepEqual(JSON.parse(await readFile(result.details.fullOutputPath, "utf8")), body);
      await rm(result.details.fullOutputPath);
    }
  }
  assert.equal(calls, 5);
  body = { error: "local_browser_output_too_large" };
  await assert.rejects(tool.execute("browser-failed", { command, timeout: 10 }), /local_browser_output_too_large/);
  assert.equal(calls, 6);
});

test("Pi retains complete default browser JSON when its unchanged display limits truncate a read", async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-browser-text-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const content = "评论".repeat(9500);
  const body = { operation: "dom_get", result: { success: true, data: { text: content } } };
  assert.ok(Buffer.byteLength(JSON.stringify(body)) < 64 * 1024);
  const broker = createServer((req, res) => { req.resume(); res.writeHead(200, {"content-type":"application/json"}); res.end(JSON.stringify(body)); });
  await new Promise(resolve => broker.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => broker.close(resolve)));
  const tool = createBashToolDefinition(root, {
    spawnHook: context => ({ ...context, env: { PATH: process.env.PATH, TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${broker.address().port}/internal/v1/integrations/local-browser/agent` } }),
  });
  const command = `${quote(process.execPath)} ${quote(new URL("../local-computer-cli.mjs", import.meta.url).pathname)} browser get text '#comments'`;
  const result = await tool.execute("browser-quoted", { command, timeout: 10 });
  assert.equal(result.details.truncation.truncated, true);
  assert.equal(result.details.truncation.maxBytes, 50 * 1024);
  const fullPath = result.details.fullOutputPath;
  t.after(() => rm(fullPath, { force: true }));
  assert.deepEqual(JSON.parse(await readFile(fullPath, "utf8")), body);
  assert.doesNotMatch(result.content[0].text, /\uFFFD/);
  assert.equal(mapPiEvent({ type: "tool_execution_end", toolCallId: "browser-quoted", toolName: "bash", result, isError: false }).event.data.truncated, true);
});
