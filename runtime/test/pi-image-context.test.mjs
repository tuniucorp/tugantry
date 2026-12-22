import assert from "node:assert/strict";
import test from "node:test";
import { createHash } from "node:crypto";
import { mkdtemp, mkdir, readFile, readdir, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createSDKRuntime } from "../sdk-runtime.mjs";
import { createPiImageContext } from "../pi-image-context.mjs";
import { mapPiEvent } from "../event-map.mjs";
import { piImageContents, resolveTaskAttachments, storeTaskAttachment } from "../task-attachments.mjs";
import { successfulResponse, toolResponse } from "./helpers/responses-fixture.mjs";

const images = [
  "iVBORw0KGgoAAAANSUhEUgAAAAgAAAAICAIAAABLbSncAAAAEklEQVR4nGP8z4AdMOEQH6QSAM1BAQ/oQeJvAAAAAElFTkSuQmCC",
  "iVBORw0KGgoAAAANSUhEUgAAAAgAAAAICAIAAABLbSncAAAAE0lEQVR4nGNkaGDACpiwCw9WCQBqCACQJ5at+QAAAABJRU5ErkJggg==",
  "iVBORw0KGgoAAAANSUhEUgAAAAgAAAAICAIAAABLbSncAAAAFElEQVR4nGNkYPjPgA0wYRUdtBIAy0MBD1YkjLoAAAAASUVORK5CYII=",
].map(data => ({ type: "image", mimeType: "image/png", data }));
const digest = block => createHash("sha256").update(block.data, "base64").digest("hex");
const hashes = images.map(digest);
const refsIn = content => [...new Set(JSON.stringify(content).match(/img_[a-zA-Z0-9-]+_\d+_[a-f0-9]{24}/g) || [])];
const pixelHashes = payload => payload.input.flatMap(item => Array.isArray(item.content) ? item.content : Array.isArray(item.output) ? item.output : [])
  .filter(block => block.type === "input_image").map(block => digest({ data: block.image_url.split(",")[1] }));

async function fixture(t) {
  const root = await mkdtemp(join(tmpdir(), "pi-image-context-"));
  const options = { cwd: join(root, "task"), sessionDir: join(root, "pi"), agentDir: join(root, "agent"), uploadsDir: join(root, "uploads"),
    personalWorkspace: root, provider: "litellm", modelId: "deepseek-flash", modelAPIKey: "offline", taskID: "fixture",
    liteLLMBaseURL: "https://litellm.example/v1", liteLLMModels: ["deepseek-flash"] };
  await mkdir(options.uploadsDir);
  let runtime = await createSDKRuntime(options);
  t.after(async () => { runtime.dispose(); await rm(root, { recursive: true, force: true }); });
  const requests = [], responses = [];
  let sequence = 0;
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(String(url), "https://litellm.example/v1/responses");
    const payload = JSON.parse(init.body);
    requests.push(payload);
    return responses.shift()?.(payload) ?? successfulResponse("完成");
  });
  return { options, requests, responses, get runtime() { return runtime; },
    async restart() { runtime.dispose(); runtime = await createSDKRuntime(options); },
    async prompt(text, input = []) {
      const runId = (++sequence).toString(16).padStart(32, "0");
      runtime.setRequestContext({ taskId: options.taskID, runId });
      runtime.recordTurnStart(runId, text);
      let outcome;
      const off = runtime.session.subscribe(value => {
        const mapped = mapPiEvent(value, runtime.requestFailure);
        if (mapped?.event?.type === "error" || (!outcome && mapped?.event?.type === "done")) outcome = mapped.event;
      });
      try {
        const start = requests.length;
        await runtime.session.prompt(text, { images: input });
        assert.ok(outcome);
        assert.ok(runtime.recordTurnTerminal(runId, { ...outcome, terminal: true }));
        return requests.slice(start);
      } finally { off(); runtime.clearRequestContext(runId); }
    } };
}

test("cold SDK task sends zero, one or two old originals in order and preserves native versions and tool pairs", async t => {
  const f = await fixture(t);
  const uploads = [];
  for (const image of images) {
    const attachment = await storeTaskAttachment(f.options.uploadsDir, { ...image, name: "同名.png", width: 8, height: 8 });
    uploads.push(attachment.id);
  }
  const input = await piImageContents(f.options.uploadsDir, await resolveTaskAttachments(f.options.uploadsDir, uploads));
  const [first] = await f.prompt("保留这三版素材，第一张作为模板。", input);
  assert.deepEqual(pixelHashes(first), hashes);
  const refs = refsIn(first.input);
  assert.equal(refs.length, 3);
  await f.restart();
  f.responses.push(() => Response.json({ error: { message: "upstream-only-fixture-4891" } }, { status: 413 }));
  await f.prompt("测试失败原因");
  const [explain] = await f.prompt("这是什么意思？");
  assert.deepEqual(pixelHashes(explain), []);
  assert.match(JSON.stringify(explain.input), /上一轮已确认.*超过/);
  assert.equal(JSON.stringify(explain).includes("upstream-only-fixture-4891"), false);
  assert.deepEqual(refsIn(explain.input), refs);
  await assert.rejects(readdir(join(f.options.sessionDir, ".tugantry-image-snapshots-v1")), { code: "ENOENT" });

  const cases = [
    ["取消模板，独立核对第二张", [1]], ["对比第一张和第三张", [0, 2]],
    ["沿用第一张的版式，改第二张", [1, 0]], ["换用第三张的版式，改第二张", [1, 2]], ["取消参考，改第二张", [1]],
  ];
  for (const [k, [message, selection]] of cases.entries()) {
    f.responses.push(() => toolResponse("read_context_images", { refs: selection.map(i => refs[i]) }, "read" + k));
    const steps = await f.prompt(message);
    assert.deepEqual(steps.map(pixelHashes), [[], selection.map(i => hashes[i])]);
    const outputs = steps[1].input.filter(item => item.type === "function_call_output" && item.call_id === "call_read" + k);
    assert.equal(outputs.length, 1);
    assert.ok(steps[1].input.some(item => item.type === "function_call" && item.call_id === outputs[0].call_id));
  }

  const [current] = await f.prompt("这是什么意思？", [images[2]]);
  assert.deepEqual(pixelHashes(current), [hashes[2]]);
  assert.deepEqual(f.runtime.session.sessionManager.getBranch().find(e => e.message?.role === "user").message.content.filter(b => b.type === "image").map(digest), hashes);
  assert.equal((await readdir(f.options.uploadsDir)).length, 6);
});

test("owner bash processes exactly the selected originals and removes its private inputs after the command", async t => {
  const f = await fixture(t);
  const bashTool = request => request.tools.find(tool => tool.name === "bash");
  const [plain] = await f.prompt("普通文字");
  assert.equal(bashTool(plain).parameters.properties.imageRefs, undefined);
  const [seed] = await f.prompt("保留三张同名原图", images);
  const refs = refsIn(seed.input);
  assert.ok(bashTool(seed).parameters.properties.imageRefs);
  await f.restart();
  const command = `node -e 'const fs = require("node:fs"), crypto = require("node:crypto");
    const files = JSON.parse(process.env.TUGANTRY_IMAGE_FILES);
    fs.writeFileSync("selected.json", JSON.stringify(files.map(file => ({ file,
      mode: fs.statSync(file).mode & 511, hash: crypto.createHash("sha256").update(fs.readFileSync(file)).digest("hex") }))));'`;
  f.responses.push(() => toolResponse("bash", { command, imageRefs: [refs[1], refs[0]] }, "edit"));
  const edited = await f.prompt("把模板用于第二张，用程序完成");
  assert.deepEqual(edited.map(pixelHashes), [[], []]);
  const files = JSON.parse(await readFile(join(f.options.cwd, "selected.json"), "utf8"));
  assert.deepEqual(files.map(f => f.hash), [hashes[1], hashes[0]]);
  for (const entry of files) {
    assert.equal(entry.mode, 0o400);
    await assert.rejects(readFile(entry.file), { code: "ENOENT" });
  }
  f.responses.push(() => toolResponse("bash", { command: `node -e 'console.log(process.env.TUGANTRY_IMAGE_FILES === undefined ? "clean" : "leaked")'` }, "plain"));
  const next = await f.prompt("普通命令");
  const output = next.at(-1).input.find(item => item.type === "function_call_output" && item.call_id === "call_plain");
  assert.match(JSON.stringify(output), /clean/);
  assert.doesNotMatch(JSON.stringify(output), /leaked/);
});

test("a new tool image is sent immediately, then referenced after a successful response; interrupted grouped reads resume", async t => {
  const f = await fixture(t);
  await writeFile(join(f.options.cwd, "image.png"), Buffer.from(images[0].data, "base64"));
  f.responses.push(() => toolResponse("read", { path: "image.png" }));
  const steps = await f.prompt("核对文件");
  assert.deepEqual(steps.map(pixelHashes), [[], [hashes[0]]]);
  const ref = refsIn(steps[1])[0];
  assert.ok(ref);
  f.responses.push(() => toolResponse("read_context_images", { refs: [ref] }), () => Response.json({}, { status: 413 }));
  assert.deepEqual((await f.prompt("再次读取")).map(pixelHashes), [[], [hashes[0]]]);
  await f.restart();
  f.responses.push(() => toolResponse("read_context_images", { refs: [ref] }, "resume"));
  const resumed = await f.prompt("继续");
  assert.match(JSON.stringify(resumed[0].input), /尚未完成视觉核对/);
  assert.deepEqual(resumed.map(pixelHashes), [[], [hashes[0]]]);
  f.responses.push(() => toolResponse("read_context_images", { refs: [ref] }, "a"), () => toolResponse("read_context_images", { refs: [ref] }, "b"));
  const repeated = await f.prompt("核对原图");
  assert.deepEqual(repeated.map(pixelHashes), [[], [hashes[0]], []]);
  assert.match(JSON.stringify(repeated.at(-1)), /请用户圈选局部/);
  f.responses.push(() => toolResponse("list_context_images", {}));
  const listed = await f.prompt("列出图片");
  assert.deepEqual(refsIn(listed.at(-1)), [ref]);
});

test("versioned storage handles legacy blocks, corruption, branch changes and unavailable disk without changing native messages", async t => {
  const root = await mkdtemp(join(tmpdir(), "pi-versions-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const entries = images.map((b, i) => ({ type: "message", id: "user" + i, message: { role: "user", timestamp: i, content: [i ? b :
    { type: "image", source: { type: "base64", mediaType: b.mimeType, data: b.data } }] } }));
  let branch = entries;
  let auth = { runId: "run", taskId: "task", username: "owner" };
  const manager = { getBranch: () => branch, getLeafId: () => branch.at(-1).id };
  const ctx = createPiImageContext({ sessionDir: root, taskId: "task", ownerUsername: "owner", getManager: () => manager, getContext: () => auth });
  const [list, read] = ctx.tools;
  const catalog = async () => refsIn((await list.execute("list", {})).content);
  const refs = await catalog();
  const original = structuredClone(entries);
  const messages = [...entries.map(e => e.message), { role: "user", content: "下一步", timestamp: 4 }];
  const context = { messages, tools: ctx.tools, systemPrompt: "fixture" };
  const projected = await ctx.project(context);
  assert.equal(projected.messages.flatMap(m => m.content).filter(b => b.type === "image").length, 0);
  assert.deepEqual(entries, original);
  const directory = join(root, ".tugantry-image-snapshots-v1");
  await writeFile(join(directory, hashes[0]), Buffer.alloc(Buffer.from(images[0].data, "base64").length));
  const fetch = async ref => (await read.execute("r", { refs: [ref] })).content.find(b => b.type === "image");
  assert.deepEqual(await Promise.all([fetch(refs[0]), fetch(refs[0])]).then(result => result.map(digest)), [hashes[0], hashes[0]]);
  branch = entries.slice(0, 1);
  await assert.rejects(fetch(refs[1]), /当前有效分支/);
  const shouldNotRun = () => assert.fail("the command must not start");
  await assert.rejects(ctx.withBashImages([refs[1]], undefined, shouldNotRun), /当前有效分支/);
  assert.deepEqual(await catalog(), [refs[0]]);
  for (const invalid of ["../file", "https://example.invalid", refs[0] + "f"]) await assert.rejects(fetch(invalid), /当前有效分支/);
  auth = { ...auth, taskId: "other" };
  await assert.rejects(catalog(), /权限/);
  await assert.rejects(ctx.withBashImages([refs[0]], undefined, shouldNotRun), /权限/);
  auth = { ...auth, taskId: "task", username: "other" };
  await assert.rejects(fetch(refs[0]), /权限/);
  auth = { ...auth, username: "owner", runId: "" };
  await assert.rejects(fetch(refs[0]), /权限/);
  auth = { ...auth, runId: "next" };
  let temporaryFile;
  await assert.rejects(ctx.withBashImages([refs[0]], undefined, ([file]) => {
    temporaryFile = file;
    throw new Error("command failed");
  }), /command failed/);
  await assert.rejects(readFile(temporaryFile), { code: "ENOENT" });
  await assert.rejects(ctx.withBashImages([refs[0]], AbortSignal.abort(), shouldNotRun), { name: "AbortError" });
  await rm(directory, { recursive: true });
  await symlink(root, directory);
  const inline = await ctx.project(context);
  assert.deepEqual(inline.messages[0].content, [images[0]]);
  await assert.rejects(fetch(refs[0]), /请补充该图/);
  assert.equal((await readdir(root)).length, 1);
});

test("a bare continuation inspects receipts without repeating a successful or uncertain dispatch", async t => {
  const f = await fixture(t);
  const command = join(f.options.cwd, "tugantry-confirm");
  const ledger = join(f.options.cwd, "deliveries");
  await writeFile(command, '#!/bin/sh\nprintf "sent\\n" >> deliveries\nexit "$2"\n', { mode: 0o700 });
  for (const result of [0, 1]) {
    const send = () => toolResponse("bash", { command: command + " confirm " + result }, "send" + result);
    f.responses.push(send, () => Response.json({}, { status: 413 }));
    await f.prompt("执行本次已授权的合成动作", [images[0]]);
    const before = await readFile(ledger, "utf8");
    assert.equal(before.trim().split("\n").length, result + 1);
    await f.restart();
    // Deliberately ask for the unavailable action. The real SDK dispatcher must refuse it.
    f.responses.push(send);
    const follow = await f.prompt("继续");
    assert.ok(follow.every(payload => !payload.tools.some(tool => tool.name === "bash")));
    assert.match(JSON.stringify(follow[0].input), /这次继续只核对/);
    assert.equal(await readFile(ledger, "utf8"), before);
    assert.ok(f.runtime.session.getActiveToolNames().includes("bash"));
  }
});

test("two independent native adapters consume the same recovered pixels offline with no file uploads", async t => {
  const { streamSimple: responses } = await import("@earendil-works/pi-ai/api/openai-responses");
  const { streamSimple: anthropic } = await import("@earendil-works/pi-ai/api/anthropic-messages");
  const f = await fixture(t);
  const [upload] = await f.prompt("保存素材", [images[1]]);
  const ref = refsIn(upload.input)[0];
  f.runtime.setRequestContext({ taskId: "fixture", runId: "c".repeat(32) });
  const tool = f.runtime.session.agent.state.tools.find(t => t.name === "read_context_images");
  const result = await tool.execute("r", { refs: [ref] });
  const context = { messages: [{ role: "user", content: result.content, timestamp: Date.now() }] };
  for (const [api, provider, adapter] of [["openai-responses", "openai", responses], ["anthropic-messages", "anthropic", anthropic]]) {
    const requests = [];
    const model = { ...f.runtime.session.model, id: "adapter-fixture", api, provider, baseUrl: "https://adapter.invalid/v1", reasoning: false };
    await (await adapter(model, context, { apiKey: "offline", maxRetries: 0, fetch: async (url, init) => {
      requests.push({ path: new URL(url).pathname, body: JSON.parse(init.body) });
      return Response.json({ error: { message: "fixture_end" } }, { status: 400 });
    } })).result();
    assert.equal(requests.length, 1);
    const [{ path, body }] = requests;
    assert.match(path, /\/(responses|messages)$/);
    const checked = api === "openai-responses" ? pixelHashes(body) :
      body.messages.flatMap(m => m.content).filter(b => b.type === "image").map(b => digest({ data: b.source.data }));
    assert.deepEqual(checked, [hashes[1]]);
  }
});

test("compaction and branch summaries use the common sender and do not retry 413", async t => {
  const f = await fixture(t);
  await f.prompt("source fixture 素材 ".repeat(9000), [images[0]]);
  const target = f.runtime.session.sessionManager.getBranch().find(e => e.message?.role === "user").id;
  await f.prompt("recent fixture 后续 ".repeat(9000));
  f.runtime.setRequestContext({ taskId: "fixture", runId: "e".repeat(32) });
  const reject = () => Response.json({ error: { message: "retry later" } }, { status: 413, headers: { "x-should-retry": "true" } });
  for (const summarize of [() => f.runtime.session.compact(), () => f.runtime.session.navigateTree(target, { summarize: true })]) {
    const start = f.requests.length;
    f.responses.push(reject);
    await assert.rejects(summarize, /TUGANTRY_MODEL_REQUEST_TOO_LARGE/);
    assert.deepEqual(f.requests.slice(start).map(pixelHashes), [[]]);
  }
});

test("an edited branch cannot read the other version of a same-name image after a cold start", async t => {
  const f = await fixture(t);
  await f.prompt("第一轮票据", [images[0]]);
  const [second] = await f.prompt("另一版票据", [images[1]]);
  const oldRefs = refsIn(second.input);
  const manager = f.runtime.session.sessionManager;
  const replaced = manager.getBranch().filter(e => e.message?.role === "user")[1];
  await f.runtime.session.navigateTree(replaced.id, { summarize: false });
  await f.prompt("用这张替换", [images[2]]);
  await f.restart();
  f.responses.push(() => toolResponse("read_context_images", { refs: [oldRefs[1]] }));
  const rejected = await f.prompt("核验图片编号");
  assert.deepEqual(rejected.map(pixelHashes), [[], []]);
  assert.match(JSON.stringify(rejected.at(-1)), /不属于当前有效分支/);
  f.responses.push(() => toolResponse("read_context_images", { refs: [oldRefs[0]] }));
  const earlier = await f.prompt("继续第一轮的票据");
  assert.deepEqual(earlier.map(pixelHashes), [[], [hashes[0]]]);
});

test("a steer after an unread tool result keeps both pending images in the next inference", async t => {
  const root = await mkdtemp(join(tmpdir(), "pi-image-steer-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const branch = [
    { id: "original", message: { role: "user", content: [images[0]] } },
    { id: "step", message: { role: "assistant", stopReason: "toolUse", content: [] } },
    { id: "tool", message: { role: "toolResult", toolName: "read", toolCallId: "r", content: [images[1]] } },
    { id: "steer", message: { role: "user", content: [images[2]] } },
  ].map(entry => ({ type: "message", ...entry }));
  const manager = { getLeafId: () => "steer", getBranch: () => branch };
  const ctx = createPiImageContext({ sessionDir: root, getManager: () => manager, getContext: () => ({ taskId: "task", runId: "run", startLeaf: null }) });
  const projected = await ctx.project({ messages: branch.map(e => e.message), tools: ctx.tools });
  assert.deepEqual(projected.messages.flatMap(m => m.content).filter(b => b.type === "image").map(digest), [hashes[1], hashes[2]]);
});
