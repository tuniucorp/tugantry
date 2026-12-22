import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createServer } from "node:http";
import { mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { createAssistantMessageEventStream } from "@earendil-works/pi-ai";
import { createSDKRuntime } from "../sdk-runtime.mjs";
import { SCMPRContinuation, scmPreparationIncomplete } from "../scm-pr-continuation.mjs";
import { legacyPRArguments } from "../scm-pr-recovery-command.mjs";
import { ensureProjectTaskWorkspace, prepareSCMPullRequest, readSCMPullRequestDiff, SCMReviewChanged } from "../project-workspace.mjs";
import { createPiEventMapper, forwardMappedEvent } from "../event-map.mjs";
import { readTaskHistory } from "../session-history.mjs";

const runID = "a".repeat(32);
const readTool = "scm_continue_pr_reading", previewTool = "scm_prepare_current_pr_preview";
const quote = value => "'" + value.replaceAll("'", "'\\''") + "'";
const call = (name, args = {}) => ({ type: "toolCall", id: `call-${++call.ordinal}`, name, arguments: args });
call.ordinal = 0;
const text = value => ({ type: "text", text: value });
const draft = { title: "修复完整差异预览", description: "逐页核对全部修改，保留后续确认；当前为离线测试。" };

function modelResponse(model, content, stopReason = content.type === "toolCall" ? "toolUse" : "stop", usage = {}) {
  const message = { role: "assistant", api: model.api, provider: model.provider, model: model.id, content: [content], timestamp: Date.now(), stopReason,
    usage: { input: 2843, output: 1377, cacheRead: 118272, cacheWrite: 0, totalTokens: 122492, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 }, ...usage } };
  const stream = createAssistantMessageEventStream();
  stream.push({ type: "start", partial: message });
  stream.push({ type: "done", reason: stopReason, message });
  stream.end(message);
  return stream;
}

async function fixture(t, size = 309440, options = {}) {
  const root = await realpath(await mkdtemp(join(tmpdir(), "scm-continuation-sdk-")));
  const spec = await ensureProjectTaskWorkspace(root, "c024", "a12f", "1".repeat(32), "tester");
  const git = args => execFileSync("git", args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  const remote = join(root, "remote.git");
  git(["init", "--bare", "--initial-branch=develop", remote]);
  for (const [key, value] of [["scmOrigin", "https://gitea.example.test"], ["scmPath", "noops/fixture.git"], ["scmBranch", "develop"], ["repositoryProvider", "gitea"]]) git([`--git-dir=${spec.repoGit}`, "config", `tugantry.${key}`, value]);
  git([`--git-dir=${spec.repoGit}`, "remote", "add", "origin", remote]);
  git([`--git-dir=${spec.repoGit}`, "push", "origin", "refs/heads/feature/tester:refs/heads/develop"]);
  await writeFile(join(spec.projectRoot, "source.txt"), "🙂行为变化\n".repeat(Math.ceil(size / 18)) + "FINAL_CHANGE\n");
  const abort = new AbortController();
  const auth = { token: "t".repeat(32), principal: "fixture-owner", username: "tester", displayName: "Test Owner", taskKey: "a12f", signal: abort.signal };
  const state = { pages: [], previews: [], schemas: [], modelCalls: 0, phaseCalls: 0, runtime: null };
  let continuation;
  const request = async (body, signal, capability) => {
    const run = continuation.current;
    if (capability) continuation.authorize(capability, body.action);
    if (state.beforeRequest) await state.beforeRequest(body, capability);
    const scoped = { ...auth, signal: signal ? AbortSignal.any([signal, abort.signal]) : abort.signal };
    const restart = Boolean(capability && continuation.needsReread(capability));
    if (body.action === "prepare-pr" || body.purpose === "prepare-pr") continuation.beginPreparation(run);
    const review = run.purpose === "prepare-pr" ? run.snapshot || run.previewBinding || run.replacement?.version : undefined;
    const expectedGeneration = capability?.snapshot?.generation;
    const onProgress = (progress, page, restarted) => {
      continuation.progress(run, progress, body.action === "prepare-pr" ? "prepare-pr" : body.purpose, page, restarted);
      if (body.action === "prepare-pr" && continuation.needsReread(run)) throw new Error("scm_pr_diff_incomplete");
    };
    try {
      if (body.action === "pr-diff") {
        const page = await readSCMPullRequestDiff(root, "c024", scoped, { ...body, review, expectedGeneration, onProgress, restart });
        state.pages.push(page);
        return page;
      }
      assert.equal(body.action, "prepare-pr");
      return await prepareSCMPullRequest(root, "c024", scoped, () => body, {
        draft: true, diffKey: body.diffKey, review, expectedGeneration, onProgress, recoverPreparation: true,
        register: (preview, binding) => {
          const existing = continuation.previewReady(run, preview, binding);
          if (existing) return existing;
          state.previews.push(preview);
          return preview;
        },
      });
    } catch (error) {
      if (error instanceof SCMReviewChanged) return continuation.replaceReview(run, error);
      throw error;
    }
  };
  continuation = new SCMPRContinuation(request);
  const server = createServer(async (req, res) => {
    try {
      let raw = ""; for await (const chunk of req) raw += chunk;
      res.setHeader("content-type", "application/json");
      res.end(JSON.stringify(await request(JSON.parse(raw))));
    } catch (error) { res.statusCode = 400; res.end(JSON.stringify({ error: error.message })); }
  });
  await new Promise(resolve => server.listen(0, "127.0.0.1", resolve));
  const brokerURL = `http://127.0.0.1:${server.address().port}/internal/v1/scm/agent`;
  const cli = `${quote(process.execPath)} ${quote(new URL("../scm-cli.mjs", import.meta.url).pathname)}`;
  const command = args => `TUGANTRY_SCM_BROKER_URL=${quote(brokerURL)} ${cli} ${args}`;
  const initOptions = { cwd: spec.cwd, sessionDir: spec.sessionDir, agentDir: join(root, "agent"), personalWorkspace: root,
    provider: "litellm", modelId: "deepseek-flash", modelAPIKey: "offline-test-key", liteLLMBaseURL: "https://litellm.example/v1", liteLLMModels: ["deepseek-flash"], scmContinuation: continuation, ...options };
  const network = t.mock.method(globalThis, "fetch", () => { throw new Error("model network forbidden"); });
  const create = async () => { state.runtime = await createSDKRuntime(initOptions); return state.runtime; };
  await create();
  t.after(async () => {
    state.runtime?.dispose(); server.closeAllConnections(); await new Promise(resolve => server.close(resolve));
    assert.equal(network.mock.callCount(), 0); await rm(root, { recursive: true, force: true });
  });
  const active = { terminal: null, send() {} };
  const bind = () => { const map = createPiEventMapper(); state.runtime.session.subscribe(event => { for (const mapped of map(event)) forwardMappedEvent(active, mapped); }); };
  bind();
  const install = choose => {
    state.runtime.session.agent.streamFunction = (model, context, config) => {
      const names = (context.tools || []).map(tool => tool.name);
      state.schemas.push(names); state.modelCalls++;
      assert.ok(state.modelCalls <= 120, "unexpected fixture model loop");
      if (continuation.restricted) state.phaseCalls++;
      const item = choose({ names, context, config, model });
      return item?.[Symbol.asyncIterator] ? item : modelResponse(model, item);
    };
  };
  const normalPage = (purpose = true) => {
    const page = state.pages.at(-1);
    const option = purpose === "inspect" ? " --purpose inspect" : purpose ? " --purpose prepare-pr" : "";
    return call("bash", { command: command(`pr-diff${option}${page ? ` --diff-key ${page.diffKey} --offset ${page.nextOffset}` : ""}`) });
  };
  const safeStep = names => names.includes(readTool) ? call(readTool) : names.includes(previewTool) ? call(previewTool, draft) : text("预览已准备，请在随后消息确认。");
  const complete = () => continuation.complete({ terminal: () => active.terminal, clearDone: () => { if (active.terminal?.type === "done") active.terminal = null; } });
  const start = async (message = "请准备 PR 并给我预览。") => {
    continuation.start(runID, abort.signal, message); state.runtime.setRequestContext({ runId: runID }); state.runtime.recordTurnStart(runID);
    await state.runtime.session.prompt(message);
  };
  return { root, spec, auth, abort, state, continuation, active, create, bind, install, normalPage, safeStep, complete, start, request,
    remoteHasPush: () => git([`--git-dir=${remote}`, "branch", "--list", "feature/tester"]).trim() !== "" };
}

test("only a verified change replaces an earlier small unpaged preview", () => {
  const controller = new SCMPRContinuation();
  const run = controller.start(runID, new AbortController().signal);
  controller.beginPreparation(run);
  controller.previewReady(run, { changeKey: "small", pullRequestTitle: "旧标题", pullRequestDescription: "小差异", sourceBranch: "feature/tester", targetBranch: "develop" }, { diffKey: "old", generation: "first" });
  const replacement = { scope: "test-scope", diffKey: "new-diff" };
  controller.replaceReview(run, { version: replacement, phase: "first_page", hasChanges: true });
  controller.progress(run, { ...replacement, generation: "later", readThrough: 16, totalBytes: 16, paged: false },
    "prepare-pr", { offset: 0, complete: true }, true);
  assert.equal(run.stage, "reading");
  assert.equal(run.review.through, 0);
  assert.equal(run.preview, null);
  assert.equal(controller.pending, true);
  controller.finish();
});

test("a late tool result cannot fill the first page of a new pass or a different Run", () => {
  const control = new SCMPRContinuation();
  const progress = { diffKey: "same", generation: "one", readThrough: 3, totalBytes: 6, paged: true };
  const page = { diffKey: "same", offset: 0, nextOffset: 3, totalBytes: 6, complete: false, patch: "123" };
  const begin = toolCallId => control.observe({ type: "tool_execution_start", toolCallId, toolName: "bash" });
  const end = toolCallId => control.observe({ type: "tool_execution_end", toolCallId, toolName: "bash", result: { content: [{ type: "text", text: JSON.stringify(page) }] } });
  const run = control.start(runID, new AbortController().signal);
  begin("old");
  control.progress(run, progress, "prepare-pr", page, true);
  begin("overlap");
  control.progress(run, progress, "prepare-pr", page, true);
  end("old"); end("overlap");
  assert.equal(run.review.through, 0);
  const next = control.start("b".repeat(32), new AbortController().signal);
  begin("new");
  control.progress(next, progress, "prepare-pr", page, true);
  end("old");
  assert.equal(next.review.through, 0);
  end("new");
  assert.equal(next.review.through, 3);
  begin("old-version");
  const replacement = { scope: "test-scope", diffKey: "new" };
  control.replaceReview(next, { version: replacement, phase: "first_page", hasChanges: true });
  begin("new-version");
  const newPage = { ...page, diffKey: replacement.diffKey };
  control.progress(next, { ...progress, ...replacement, generation: "two" }, "prepare-pr", newPage, true);
  end("old-version");
  assert.equal(next.review.through, 0);
  control.observe({ type: "tool_execution_end", toolCallId: "new-version", toolName: "bash", result: { content: [{ type: "text", text: JSON.stringify(newPage) }] } });
  assert.equal(next.review.through, 3);
});

test("a failed compaction ends preparation and a cancelled prepared preview loses confirmation eligibility", async () => {
  let invalidated = 0;
  const control = new SCMPRContinuation(undefined, () => { invalidated++; });
  const abort = new AbortController();
  let run = control.start(runID, abort.signal);
  control.progress(run, { diffKey: "one", generation: "one", readThrough: 8, totalBytes: 16, paged: true }, "prepare-pr");
  control.observe({ type: "compaction_end", errorMessage: "model failed" });
  await assert.rejects(control.recover({ terminal: () => ({ type: "done" }) }), new RegExp(scmPreparationIncomplete));
  assert.equal(run.attempts, 0);
  run = control.start("b".repeat(32), abort.signal);
  control.beginPreparation(run);
  control.previewReady(run, { changeKey: "new", pullRequestTitle: "标题", pullRequestDescription: "说明", sourceBranch: "feature/tester", targetBranch: "develop" });
  const before = invalidated;
  abort.abort();
  assert.ok(invalidated > before);
  await assert.rejects(control.complete({ terminal: () => ({ type: "done" }) }), { name: "AbortError" });
  assert.match(control.terminalAnswer({ type: "error", data: { code: "aborted" } }), /已取消/);
});

test("context usage prefers the native total, counts cached tokens in its fallback and handles missing usage", () => {
  const controller = new SCMPRContinuation();
  const run = controller.start(runID, new AbortController().signal);
  for (const [usage, expected] of [
    [{ totalTokens: 57 }, 57],
    [{ input: 10, output: 2, cacheRead: 30, cacheWrite: 1 }, 43],
    [{ input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, null],
    [{ input: 10 }, null],
  ]) {
    controller.observe({ type: "message_end", message: { role: "assistant", stopReason: "stop", usage } });
    assert.equal(run.usage, expected);
  }
  controller.finish();
});

for (const [stopAfter, explicit] of [[14, true], [7, false]]) {
  test(`restored Pi session resumes after page ${stopAfter} and returns one current preview (explicit purpose = ${explicit})`,
    { timeout: 30000 }, t => verifyRestoredSession(t, stopAfter, explicit));
}

async function verifyRestoredSession(t, stopAfter, explicit) {
  const f = await fixture(t);
  f.install(() => text("历史回答：误认为 64K 是上限。"));
  await f.state.runtime.session.prompt("old conversation");
  const id = f.state.runtime.session.sessionId;
  f.state.runtime.dispose(); await f.create(); f.bind();
  assert.equal(f.state.runtime.session.sessionId, id);
  const before = f.state.runtime.session.getActiveToolNames();
  f.install(({ names }) => f.continuation.restricted ? f.safeStep(names) : f.state.pages.length < stopAfter ? f.normalPage(explicit) : text("提前收尾，沿用上一轮预览"));
  await f.start();
  assert.equal(f.state.pages.length, stopAfter);
  assert.equal(f.state.pages.at(-1).complete, false);
  await f.complete();
  assert.equal(f.state.previews.length, 1);
  assert.equal(f.state.pages.at(-1).complete, true);
  assert.equal(f.state.pages.at(-1).nextOffset, f.state.pages[0].totalBytes);
  for (let i = 0; i < f.state.pages.length; i++) {
    const page = f.state.pages[i];
    assert.equal(page.offset, i ? f.state.pages[i - 1].nextOffset : 0);
    assert.ok(Buffer.byteLength(JSON.stringify(page, null, 2) + "\n") <= 8192);
  }
  assert.match(f.state.pages.map(page => page.patch).join(""), /FINAL_CHANGE/);
  assert.equal(f.remoteHasPush(), false);
  assert.deepEqual(f.state.runtime.session.getActiveToolNames(), before);
  const branch = f.state.runtime.session.sessionManager.getBranch();
  assert.equal(branch.filter(entry => entry.type === "message" && entry.message.role === "user").length, 2);
  const controls = branch.filter(entry => entry.type === "custom_message");
  assert.equal(controls.length, 1); assert.equal(controls[0].display, false);
  assert.match(controls[0].content, /"recentContextTokens":122492/);
  assert.match(controls[0].content, /"configuredContextWindow":256000/);
  assert.deepEqual(controls[0].details, { runId: runID, attempt: 1 });
  const safeSchemas = f.state.schemas.filter(names => names.includes(readTool) || names.includes(previewTool));
  assert.ok(safeSchemas.length > 1);
  assert.deepEqual(new Set(safeSchemas[0]), new Set(explicit ? [readTool, "bash"] : [readTool, "scm_finish_diff_inspection", "bash"]));
  assert.ok(safeSchemas.slice(1).every(names => names.length === 2 && names.includes("bash") && (names.includes(readTool) || names.includes(previewTool))));
  assert.equal(f.state.runtime.recordTurnTerminal(runID, { ...f.active.terminal, terminal: true }), true);
  const history = await readTaskHistory(f.spec.sessionDir);
  assert.equal(history.length, 2);
  assert.equal(history.at(-1).events.filter(event => ["done", "error"].includes(event.type)).length, 1);
  assert.equal(history.at(-1).events.at(-1).type, "done");
}

test("legacy partial inspection can finish at the requested page without reading or drafting", { timeout: 15000 }, async t => {
  const f = await fixture(t, 90000);
  const finish = "scm_finish_diff_inspection";
  f.install(({ names }) => names.includes(finish) ? call(finish, { scope: "只看第一页" }) : !f.state.pages.length ? f.normalPage(false) : text("仅查看第一页，已完成"));
  await f.start("只看第一页，不要拟稿。"); await f.complete();
  assert.equal(f.continuation.current.stage, "inspected");
  assert.equal(f.state.pages.length, 1);
  assert.deepEqual(f.state.previews, []);
  assert.equal(f.remoteHasPush(), false);
});

test("script-only pages cannot generate a draft; the same snapshot is reread one page per Pi result", { timeout: 30000 }, async t => {
  const f = await fixture(t, 100000);
  f.install(() => text("旧任务开始"));
  await f.start();
  let page = await f.request({ action: "pr-diff" });
  while (!page.complete) page = await f.request({ action: "pr-diff", diffKey: page.diffKey, offset: page.nextOffset });
  f.continuation.observe({ type: "tool_execution_end", toolName: "bash", result: { content: [{ type: "text", text: "read all pages" }] } });
  await assert.rejects(f.request({ action: "prepare-pr", diffKey: page.diffKey, ...draft }), /scm_pr_diff_incomplete/);
  assert.equal(f.state.previews.length, 0);
  const silentPages = f.state.pages.length;
  f.install(({ names }) => f.safeStep(names));
  await f.complete();
  const delivered = f.state.pages.slice(silentPages);
  assert.deepEqual(delivered, f.state.pages.slice(0, silentPages));
  assert.equal(f.continuation.current.review.through, page.totalBytes);
  assert.equal(f.state.previews.length, 1);
  assert.equal(f.remoteHasPush(), false);
});

test("a restored Pi using historical bash syntax rereads scripted pages and prepares one fresh preview", { timeout: 30000 }, async t => {
  const f = await fixture(t, 309033);
  f.install(() => text("记录旧会话背景"));
  await f.start();
  f.state.runtime.dispose();
  await f.create(); f.bind();
  f.install(() => text("上次脚本已读取全部分页"));
  await f.start("请重新审阅当前项目相对 develop 的改动并准备新的 PR 预览。");
  let page = await f.request({ action: "pr-diff" });
  while (!page.complete) page = await f.request({ action: "pr-diff", diffKey: page.diffKey, offset: page.nextOffset });
  await assert.rejects(f.request({ action: "prepare-pr", diffKey: page.diffKey, ...draft }), /scm_pr_diff_incomplete/);
  const served = f.state.pages.length;
  const originalBash = f.state.runtime.session.agent.state.tools.find(tool => tool.name === "bash");
  let oldRead;
  f.install(({ names }) => {
    if (names.includes(readTool)) {
      oldRead ??= f.state.runtime.session.agent.state.tools.find(tool => tool.name === "bash");
      const offset = f.continuation.current.review.through;
      return call("bash", { command: offset ? `cd ${quote(f.spec.cwd)} && scm pr-diff --diff-key ${quote(page.diffKey)} --offset ${offset}` : "scm pr-diff" });
    }
    if (names.includes(previewTool)) return call("bash", { command: `scm prepare-pr --title ${quote(draft.title)} --description ${quote(draft.description)} --diff-key ${page.diffKey}` });
    return text("本轮预览已准备。");
  });
  await f.complete();
  assert.deepEqual(f.state.pages.slice(served), f.state.pages.slice(0, served));
  assert.equal(f.continuation.current.review.through, page.totalBytes);
  assert.equal(f.state.previews.length, 1);
  assert.equal(f.active.terminal.type, "done");
  assert.notEqual(oldRead.execute, originalBash.execute);
  assert.equal(f.state.runtime.session.agent.state.tools.find(tool => tool.name === "bash"), originalBash);
  await assert.rejects(oldRead.execute("stale", { command: "scm pr-diff" }), new RegExp(scmPreparationIncomplete));
  assert.equal(f.remoteHasPush(), false);
});

test("restricted historical commands accept only literal arguments for the bound operation, directory, snapshot and offset", () => {
  const diffKey = "a".repeat(64), cwd = "/tasks/current";
  const read = { action: "pr-diff", diffKey, cwd, offset: 71 };
  const preview = { ...read, action: "prepare-pr" };
  assert.deepEqual(legacyPRArguments(`cd ${quote(cwd)} && gitea pr-diff --purpose prepare-pr --offset 71 --diff-key '${diffKey}'`, read), {});
  const description = "One's change\n第二行含有 Markdown 和字面分号 ;";
  assert.deepEqual(legacyPRArguments(`scm prepare-pr --diff-key ${diffKey} --description ${quote(description)} --title "新预览"`, preview), { title: "新预览", description });
  for (const command of ["pwd", "scm prepare-pr", "cd /another-task && scm pr-diff", "scm pr-diff | cat", "scm pr-diff && pwd",
    "scm pr-diff\npwd", "scm pr-diff --purpose inspect", "scm pr-diff --offset 71", "scm pr-diff --confirm",
    `scm pr-diff --diff-key ${diffKey} --offset 70`, `scm pr-diff --diff-key ${"b".repeat(64)} --offset 71`]) {
    assert.throws(() => legacyPRArguments(command, read), new RegExp(scmPreparationIncomplete), command);
  }
  for (const command of ["scm pr-diff", "scm create-pr", "scm prepare-pr --title T --description D",
    `scm prepare-pr --diff-key ${diffKey} --title T --title U --description D`,
    `scm prepare-pr --diff-key ${diffKey} --title T --description "$VALUE"`]) {
    assert.throws(() => legacyPRArguments(command, preview), new RegExp(scmPreparationIncomplete), command);
  }
});

test("a new draft cannot use an earlier run's complete multipage cursor", { timeout: 15000 }, async t => {
  const f = await fixture(t, 90000);
  f.install(({ names }) => f.continuation.restricted ? f.safeStep(names) : f.state.pages.length ? text("暂停") : f.normalPage());
  await f.start(); await f.complete();
  const page = f.state.pages.at(-1);
  assert.equal(page.complete, true);
  f.continuation.start("c".repeat(32), f.abort.signal, "请重新逐页审阅并拟稿");
  await assert.rejects(f.request({ action: "prepare-pr", diffKey: page.diffKey, ...draft }), /scm_pr_diff_incomplete/);
  assert.equal(f.continuation.current.review.through, 0);
  assert.equal(f.state.previews.length, 1);
});

test("a request to prepare cannot exit with a viewing limit quoted from old history", { timeout: 15000 }, async t => {
  const f = await fixture(t, 90000);
  f.install(({ names }) => names.includes("scm_finish_diff_inspection") ? call("scm_finish_diff_inspection", { scope: "只看第一页" }) :
    f.state.pages.length ? text("上轮的预览") : f.normalPage(false));
  await f.start("请根据当前差异准备 PR");
  await assert.rejects(f.complete(), new RegExp(scmPreparationIncomplete));
  assert.equal(f.state.previews.length, 0);
});

test("explicit partial inspection of a large diff has no corrective model calls", { timeout: 15000 }, async t => {
  const f = await fixture(t, 90000);
  f.install(() => f.state.pages.length < 2 ? f.normalPage("inspect") : text("看完前两页"));
  await f.start("只看前两页"); await f.complete();
  assert.equal(f.state.pages.length, 2);
  assert.equal(f.state.phaseCalls, 0);
  assert.equal(f.state.previews.length, 0);
});

for (const mode of ["legacy", "native", "repeat"]) {
  test(`only one SDK-truncated preview batch can be reissued: ${mode}`, { timeout: 15000 }, async t => {
    const f = await fixture(t, 100000);
    let refusals = 0, reissued = false;
    f.install(({ names, model, config }) => {
      if (config.signal?.aborted) return modelResponse(model, text(""), "aborted");
      if (!f.continuation.restricted) return f.state.pages.length ? text("提前收尾") : f.normalPage();
      if (names.includes(previewTool)) {
        if (!refusals || mode === "repeat") {
          refusals++;
          return modelResponse(model, mode === "legacy"
            ? call("bash", { command: "scm prepare-pr --title '被截断的标题' --description '不完整'" })
            : call(previewTool, { title: "被截断的标题", description: "不完整" }), "length");
        }
        assert.deepEqual(names, [previewTool]);
        assert.equal(f.state.previews.length, 0, "truncated arguments must not reach the preview executor");
        reissued = true;
      }
      return f.safeStep(names);
    });
    await f.start();
    if (mode === "repeat") await assert.rejects(f.complete(), new RegExp(scmPreparationIncomplete));
    else await f.complete();
    assert.equal(refusals, mode === "repeat" ? 2 : 1);
    assert.equal(reissued, mode !== "repeat");
    assert.equal(f.state.previews.length, mode === "repeat" ? 0 : 1);
    if (reissued) assert.equal(f.state.previews[0].pullRequestTitle, draft.title);
    assert.equal(f.continuation.current.attempts, 1);
    assert.equal(f.remoteHasPush(), false);
  });
}

for (const mode of ["no-progress", "twice", "illegal-bash", "tool-failure", "model-error", "length", "read-truncated", "cancel-before", "cancel-during"]) {
  test(`bounded continuation: ${mode}`, { timeout: 15000 }, async t => {
    const f = await fixture(t, 100000);
    const before = f.state.runtime.session.getActiveToolNames();
    let wakeup = 0, reads = 0, truncatedReads = 0, rejectedCommand;
    f.state.runtime.session.subscribe(event => {
      if (event.type === "message_start" && event.message?.customType === "tugantry.scm_pr_continuation") { wakeup++; reads = 0; }
      if (event.type === "tool_execution_end" && event.toolName === "bash" && event.isError) rejectedCommand ??= event.result;
    });
    f.install(({ names, model, config }) => {
      if (!f.continuation.restricted) return f.state.pages.length ? (mode === "length" ? modelResponse(model, text("cut off"), "length") : text("early")) : f.normalPage();
      if (mode === "no-progress") return text("still stopped");
      if (mode === "illegal-bash") return call("bash", { command: "pwd" });
      if (mode === "model-error") return modelResponse(model, text("real upstream failure"), "error");
      if (mode === "read-truncated") {
        if (config.signal?.aborted) return modelResponse(model, text(""), "aborted");
        truncatedReads++;
        return modelResponse(model, call(readTool), "length");
      }
      if (mode === "twice" && reads++ > 0) return text("stop again");
      return f.safeStep(names);
    });
    await f.start();
    if (mode === "cancel-before") f.abort.abort();
    if (["tool-failure", "cancel-during"].includes(mode)) f.state.beforeRequest = async () => {
      if (mode === "tool-failure") throw new Error("fixture_snapshot_expired");
      f.abort.abort(); void f.state.runtime.session.abort();
    };
    if (mode.startsWith("cancel")) await assert.rejects(f.complete(), { name: "AbortError" });
    else if (mode === "model-error") await f.complete();
    else await assert.rejects(f.complete(), new RegExp(scmPreparationIncomplete));
    assert.equal(f.state.previews.length, 0);
    if (mode === "model-error") assert.equal(f.active.terminal.data.code, "pi_rejected");
    if (mode === "illegal-bash") {
      assert.match(rejectedCommand?.content[0].text, new RegExp(scmPreparationIncomplete));
    }
    assert.equal(f.remoteHasPush(), false);
    assert.ok(wakeup <= 2);
    if (mode === "read-truncated") assert.equal(truncatedReads, 1);
    assert.equal(wakeup, mode === "twice" ? 2 : ["length", "cancel-before"].includes(mode) ? 0 : 1);
    assert.deepEqual(f.state.runtime.session.getActiveToolNames(), before);
  });
}

for (const mode of ["partial-only", "ordinary", "already-ready", "disabled"]) {
  test(`normal behavior is unchanged: ${mode}`, { timeout: 15000 }, async t => {
    const f = await fixture(t, 2000, mode === "disabled" ? { disabledSkills: ["scm-git"] } : {});
    f.install(() => mode === "ordinary" || mode === "disabled" ? text("ordinary answer") : !f.state.pages.length ? f.normalPage(mode !== "partial-only") : text("done"));
    await f.start();
    if (mode === "already-ready") {
      await f.request({ action: "prepare-pr", diffKey: f.state.pages[0].diffKey, ...draft });
      await f.request({ action: "pr-diff", diffKey: f.state.pages[0].diffKey, offset: 0 });
    }
    await f.complete();
    assert.equal(f.state.phaseCalls, 0);
    assert.equal(f.continuation.current.attempts, 0);
  });
}

test("actual user guidance revokes recovery at the tool boundary and restores normal tools for the new request", { timeout: 15000 }, async t => {
  const f = await fixture(t, 100000);
  const before = f.state.runtime.session.getActiveToolNames();
  let guidanceSent = false, newRequestSchema;
  f.install(({ names, context }) => {
    if (context.messages.some(message => message.role === "user" && JSON.stringify(message.content).includes("改为普通聊天"))) { newRequestSchema = names; return text("好的，普通聊天。"); }
    return f.continuation.restricted ? f.safeStep(names) : !f.state.pages.length ? f.normalPage() : text("early");
  });
  await f.start();
  f.state.runtime.session.subscribe(event => {
    if (guidanceSent || event.type !== "tool_execution_end" || event.toolName !== readTool) return;
    guidanceSent = true;
    void f.state.runtime.session.steer("改为普通聊天");
    f.continuation.guidanceQueued();
  });
  await f.complete();
  assert.equal(guidanceSent, true);
  assert.deepEqual(newRequestSchema, before);
  assert.equal(f.state.pages.length, 2);
  assert.equal(f.state.previews.length, 0);
  assert.deepEqual(f.state.runtime.session.getActiveToolNames(), before);
});

test("guidance queued in the idle gap is consumed once without another PR recovery or fake user message", { timeout: 15000 }, async t => {
  const f = await fixture(t, 100000);
  f.install(() => f.state.pages.length ? text("early") : f.normalPage());
  await f.start();
  const before = f.state.runtime.session.getActiveToolNames();
  await f.state.runtime.session.steer("改为普通聊天");
  f.continuation.guidanceQueued();
  f.install(({ names }) => { assert.deepEqual(names, before); return text("改为普通聊天完成"); });
  await f.complete();
  assert.equal(f.state.previews.length, 0);
  assert.equal(f.state.pages.length, 1);
  assert.equal(f.state.runtime.session.getSteeringMessages().length, 0);
  const branch = f.state.runtime.session.sessionManager.getBranch();
  assert.equal(branch.filter(entry => entry.type === "message" && entry.message.role === "user").length, 2);
  assert.equal(branch.filter(entry => entry.customType === "tugantry.scm_pr_continuation").length, 0);
});

test("a second corrective wakeup can finish after measurable progress in the first", { timeout: 15000 }, async t => {
  const f = await fixture(t, 100000);
  let calls = 0;
  f.install(({ names }) => {
    if (!f.continuation.restricted) return f.state.pages.length ? text("early") : f.normalPage();
    if (f.continuation.current.attempts === 1 && calls++ > 0) return text("early again");
    return f.safeStep(names);
  });
  await f.start(); await f.complete();
  assert.equal(f.continuation.current.attempts, 2);
  assert.equal(f.state.previews.length, 1);
  assert.equal(f.state.pages.at(-1).complete, true);
});

test("guidance accepted at agent_end survives the pinned SDK post-turn continuation error", { timeout: 15000 }, async t => {
  const f = await fixture(t, 100000);
  f.install(() => f.state.pages.length ? text("early") : f.normalPage());
  await f.start();
  const normalTools = f.state.runtime.session.getActiveToolNames();
  let guided = false, answered = false;
  f.state.runtime.session.subscribe(event => {
    if (event.type === "agent_end" && f.continuation.restricted && !guided) {
      guided = true;
      void f.state.runtime.session.steer("改为普通聊天");
      f.continuation.guidanceQueued();
    }
  });
  f.install(({ names, context }) => {
    if (context.messages.some(message => message.role === "user" && JSON.stringify(message.content).includes("改为普通聊天"))) {
      answered = true; assert.deepEqual(names, normalTools);
    }
    return text("本段回复");
  });
  await f.complete();
  assert.equal(guided, true); assert.equal(answered, true);
  assert.equal(f.state.runtime.session.getSteeringMessages().length, 0);
  assert.equal(f.state.pages.length, 1);
  assert.equal(f.state.previews.length, 0);
});

test("automatic SDK compaction preserves the registered snapshot and does not reuse pre-compaction usage", { timeout: 20000 }, async t => {
  const f = await fixture(t);
  const compactions = [];
  f.state.runtime.session.subscribe(event => { if (event.type.startsWith("compaction_")) compactions.push(event); });
  f.install(() => text("旧任务背景已记录。"));
  for (let i = 0; i < 2; i++) await f.state.runtime.session.prompt(`旧任务背景 ${i}：` + "fixture background ".repeat(6000));
  let highUsageSent = false;
  f.install(({ names, model }) => {
    if (f.state.runtime.session.isCompacting) return text("已阅读部分 PR 差异，仍需沿平台位置继续阅读并生成预览。");
    if (f.continuation.restricted) return f.safeStep(names);
    if (f.state.pages.length < 14) return f.normalPage();
    if (!highUsageSent) { highUsageSent = true; return modelResponse(model, text("early before compaction"), "stop", { input: 221000, cacheRead: 0, totalTokens: 222377 }); }
    return text("early");
  });
  await f.start();
  assert.ok(f.state.runtime.session.sessionManager.getBranch().some(entry => entry.type === "compaction"), JSON.stringify({ compactions, highUsageSent, usage: f.state.runtime.session.getContextUsage(), settings: f.state.runtime.session.settingsManager.getCompactionSettings(), messages: f.state.runtime.session.messages.length, last: f.state.runtime.session.messages.at(-1)?.usage }));
  assert.equal(f.continuation.current.usage, null);
  await f.complete();
  assert.equal(f.state.previews.length, 1);
  const control = f.state.runtime.session.sessionManager.getBranch().find(entry => entry.customType === "tugantry.scm_pr_continuation");
  assert.match(control.content, /"recentContextTokens":null/);
  assert.equal(f.state.runtime.session.autoCompactionEnabled, true);
});

test("cancelling between the ready preview and its final answer cannot run any external operation", { timeout: 15000 }, async t => {
  const f = await fixture(t, 2000);
  f.install(({ names }) => f.continuation.restricted ? f.safeStep(names) : f.state.pages.length ? text("early") : f.normalPage());
  await f.start();
  f.state.runtime.session.subscribe(event => {
    if (event.type === "tool_execution_end" && event.toolName === previewTool) { f.abort.abort(); void f.state.runtime.session.abort(); }
  });
  await assert.rejects(f.complete(), { name: "AbortError" });
  assert.equal(f.state.previews.length, 1);
  assert.equal(f.remoteHasPush(), false);
  assert.ok(f.state.runtime.session.getActiveToolNames().includes("bash"));
});

test("changing source while a frozen diff is being resumed discards it and prepares the new one-page diff", { timeout: 15000 }, async t => {
  const f = await fixture(t, 100000);
  f.install(({ names }) => f.continuation.restricted ? f.safeStep(names) : f.state.pages.length ? text("early") : f.normalPage());
  await f.start();
  await writeFile(join(f.spec.projectRoot, "source.txt"), "new source after review began\n");
  await f.complete();
  const latest = f.state.pages.at(-1);
  assert.equal(latest.offset, 0);
  assert.equal(latest.complete, true);
  assert.match(latest.patch, /new source after review began/);
  assert.notEqual(latest.diffKey, f.state.pages[0].diffKey);
  assert.equal(f.state.previews.length, 1);
  assert.equal(f.continuation.current.replacement.phase, "draft");
  assert.equal(f.remoteHasPush(), false);
});

test("a changed ready preview is replaced only after the new snapshot is complete in the same Run", { timeout: 15000 }, async t => {
  const f = await fixture(t, 2000);
  f.install(({ names }) => f.continuation.restricted ? f.safeStep(names) : f.state.pages.length ? text("early") : f.normalPage());
  await f.start();
  await f.request({ action: "prepare-pr", diffKey: f.state.pages[0].diffKey, ...draft });
  await writeFile(join(f.spec.projectRoot, "source.txt"), "changed again\n".repeat(10000));
  assert.equal((await f.request({ action: "pr-diff", purpose: "prepare-pr" })).state, "review_restarted");
  assert.equal(f.continuation.pending, true);
  assert.equal(f.continuation.current.preview, null);
  await f.complete();
  assert.equal(f.state.previews.length, 2);
  assert.notEqual(f.state.previews[0].changeKey, f.state.previews[1].changeKey);
  assert.equal(f.state.pages.at(-1).complete, true);
  assert.equal(f.continuation.current.attempts, 0);
  assert.equal(f.continuation.current.replacementWakeUsed, true);
});

for (const completeReplacement of [true, false]) {
  test(`a replacement gets one wakeup after two existing continuations (complete = ${completeReplacement})`, { timeout: 15000 }, async t => {
    const f = await fixture(t, 10000);
    f.state.beforeRequest = async (body, capability) => {
      if (capability?.attempts === 2 && !capability.replacement && body.action === "prepare-pr") {
        await writeFile(join(f.spec.projectRoot, "source.txt"), "replacement after two wakes\n");
      }
    };
    f.install(({ names }) => {
      const run = f.continuation.current;
      if (!f.continuation.restricted) return f.state.pages.length ? text("stop after the first page") : f.normalPage();
      if (run.replacement && (!run.replacementWakeUsed || !completeReplacement)) return text("stop after the change");
      if (run.attempts === 1 && f.state.pages.at(-1)?.complete) return text("stop before drafting");
      return f.safeStep(names);
    });
    await f.start();
    if (completeReplacement) await f.complete();
    else await assert.rejects(f.complete(), new RegExp(scmPreparationIncomplete));
    const run = f.continuation.current;
    assert.equal(run.attempts, 2);
    assert.equal(run.replacementWakeUsed, true);
    const messages = f.state.runtime.session.sessionManager.getBranch();
    assert.deepEqual(messages.filter(e => e.customType === "tugantry.scm_pr_continuation").map(e => e.details.attempt), [1, 2, 3]);
    assert.equal(f.state.previews.length, Number(completeReplacement));
    assert.equal(f.remoteHasPush(), false);
  });
}
