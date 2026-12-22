import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync } from "node:fs";
import { access, readFile, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";
import { NavigationStore } from "../navigation-store.mjs";
import { ensureProjectTaskWorkspace } from "../project-workspace.mjs";
import { pullRequestChangeKey } from "../scm-pull-request.mjs";
import { principal, startSupervisor } from "./helpers/supervisor-fixture.mjs";

const webProjection = new URL("../../frontend/app/process-records.mjs", import.meta.url);
const applyProcessEvent = existsSync(webProjection) ? (await import(webProjection)).applyProcessEvent : null;
const git = args => execFileSync("git", args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
const hash = value => createHash("sha256").update(value).digest("hex");
const outputs = journal => journal.filter(event => event.type === "tool_end").flatMap(event => {
  try { return [JSON.parse(event.data.output)]; } catch { return []; }
});
const previews = journal => outputs(journal).filter(receipt => receipt.changeKey && receipt.pullRequestTitle);

async function fixture(t, scenario) {
  const runtime = await startSupervisor(t, "scm_restart_" + scenario, {
    TUGANTRY_TASK_ADMIN_URL: "http://scm-fixture.invalid/task-admin", TUGANTRY_SCM_TOKEN: "t".repeat(32),
  });
  const created = await runtime.api("/v1/navigation/projects", { method: "POST", body: { name: "SCM restart fixture", engine: "pi", modelId: "deepseek-flash" } });
  assert.equal(created.status, 201);
  const project = created.body, task = project.tasks[0];
  const spec = await ensureProjectTaskWorkspace(runtime.root, project.key, task.key, task.id, "runtime-test");
  const source = join(spec.projectRoot, "source.txt");
  const remote = join(runtime.root, "remote.git");
  const localGit = (...args) => git(["-C", spec.projectRoot, ...args]);
  const remoteGit = (...args) => git([`--git-dir=${remote}`, ...args]);
  git(["init", "--bare", "--initial-branch=develop", remote]);
  for (const [key, value] of [["scmOrigin", "https://gitea.example.test"], ["scmPath", "noops/fixture.git"], ["scmBranch", "develop"], ["repositoryProvider", "gitea"]]) {
    localGit("config", `tugantry.${key}`, value);
  }
  localGit("remote", "add", "origin", remote);
  localGit("push", "origin", "refs/heads/feature/runtime-test:refs/heads/develop");
  const navigation = await NavigationStore.open(runtime.root);
  navigation.setProjectSCMConnected(project.id, true, "gitea");
  navigation.close();
  await writeFile(join(runtime.root, "scm-broker-url"), `http://127.0.0.1:${runtime.port}/internal/v1/scm/agent`);
  const route = `/v1/projects/${project.key}/tasks/${task.key}`;
  const headers = { "x-tugantry-legacy-task-id": task.id };
  const start = async (runId, message) => {
    const reply = await runtime.api(route + "/turns", { method: "POST", headers, body: { principal, actor: principal, runId, traceId: runId, message } });
    assert.equal(reply.status, 202);
  };
  const events = async runId => {
    const reply = await runtime.api(`${route}/turns/${runId}/events`, { headers });
    assert.equal(reply.status, 200);
    assert.equal(reply.body.filter(event => event.terminal).length, 1);
    return reply.body;
  };
  const stagedDiff = () => localGit("diff", "--cached", "--no-ext-diff", "--no-textconv", "--unified=3", "HEAD");
  async function patchOfSize(size, flag) {
    const line = "固定样例 synthetic change\n";
    const body = line.repeat(Math.floor((size - 512) / (Buffer.byteLength(line) + 1)));
    const withPadding = padding => body + "x".repeat(padding) + flag + "\n";
    await writeFile(source, withPadding(0));
    localGit("add", "--", "source.txt");
    const content = withPadding(size - Buffer.byteLength(stagedDiff()));
    await writeFile(source, content);
    localGit("add", "--", "source.txt");
    const patch = stagedDiff();
    assert.equal(Buffer.byteLength(patch), size);
    return { content, patch };
  }
  const waitForStep = step => runtime.waitFor(() => access(join(runtime.root, "scm-change-" + step)).then(() => true, () => false));
  const release = step => writeFile(join(runtime.root, "scm-change-" + step + "-done"), "release");
  const createRequests = () => readFile(join(runtime.root, "scm-create-requests"), "utf8")
    .then(value => value.trim().split("\n").map(line => JSON.parse(line)), error => {
      if (error.code !== "ENOENT") throw error;
      return [];
    });
  const opening = "0".repeat(32);
  await start(opening, "先普通聊天，保留旧会话");
  assert.equal((await events(opening)).at(-1).type, "done");
  assert.equal(runtime.records().some(row => row.event === "scm_pr_continuation"), false);
  return { runtime, spec, source, localGit, remoteGit, route, headers, start, events, patchOfSize, waitForStep, release, createRequests };
}

function assertReviewed(journal, expectedPatch) {
  const pages = outputs(journal).filter(page => typeof page.patch === "string");
  const latest = pages.at(-1);
  assert.ok(latest?.complete);
  const reviewed = pages.filter(page => page.diffKey === latest.diffKey);
  let offset = 0;
  for (const page of reviewed) {
    assert.equal(page.offset, offset);
    offset += Buffer.byteLength(page.patch);
    assert.equal(page.nextOffset, offset);
  }
  assert.equal(offset, Buffer.byteLength(expectedPatch));
  assert.equal(hash(reviewed.map(page => page.patch).join("")), hash(expectedPatch));
  return { pages, reviewed };
}

const first = "a".repeat(32);
for (const scenario of ["script_retry", "script_retry_pause", "script_retry_changed", "script_retry_illegal", "script_retry_revoked", "script_retry_stale", "script_retry_cancelled", "script_retry_guidance"]) {
  test(`repeated script cursor rejection is bounded to its Bash invocation: ${scenario}`, { timeout: 30000 }, async t => {
    const f = await fixture(t, scenario);
    const initial = await f.patchOfSize(309033, "VERSION_FIXED");
    let expected = initial;
    const refs = f.remoteGit("show-ref"), head = f.localGit("rev-parse", "HEAD");
    await f.start(first, "准备 PR 预览");
    if (scenario === "script_retry_changed") {
      await f.waitForStep("script-before");
      expected = await f.patchOfSize(309033, "VERSION_NEW");
      await f.release("script-before");
    }
    if (["script_retry_cancelled", "script_retry_guidance"].includes(scenario)) {
      await f.waitForStep("script-native");
      const headers = { ...f.headers, "x-tugantry-run-id": first };
      if (scenario === "script_retry_cancelled") assert.equal((await f.runtime.api(f.route + "/abort", { method: "POST", headers })).status, 202);
      else assert.equal((await f.runtime.api(f.route + "/steer", { method: "POST", headers, body: {
        guidanceId: "d".repeat(32), message: "改成普通聊天，不再准备 PR",
      } })).status, 200);
      await f.release("script-native");
    }
    const journal = await f.events(first);
    const attempts = await readFile(join(f.runtime.root, "scm-script-attempts"), "utf8");
    assert.equal(attempts.trim().split("\n").length, 2);
    const pid = Number(await readFile(join(f.runtime.root, "scm-script-pid"), "utf8"));
    await f.runtime.waitFor(() => { try { process.kill(pid, 0); return false; } catch (error) { return error.code === "ESRCH"; } }, 3000);
    const stopped = f.runtime.records().filter(row => row.event === "scm_pr_script_stopped");
    assert.equal(stopped.length, 1);
    const summaries = outputs(journal).filter(row => row.metadataOnly);
    assert.equal(summaries.length, 2);
    assert.equal(stopped[0].served_bytes, summaries[1].nextOffset);
    const terminal = journal.at(-1);
    if (["script_retry", "script_retry_pause", "script_retry_changed"].includes(scenario)) {
      assert.equal(terminal.type, "done", JSON.stringify(terminal.data));
      const { pages, reviewed } = assertReviewed(journal, expected.patch);
      assert.equal(reviewed.length, 41);
      assert.equal(previews(journal).length, 1);
      assert.match(terminal.data.scmAnswer, scenario === "script_retry_changed"
        ? /^待提交内容已更新，已重新审阅。请确认新版 PR 预览。/u : /^PR 预览，等待你确认。/u);
      const hint = journal.filter(e => e.type === "tool_end" && e.data.output?.startsWith("读取脚本连续被拒绝"));
      assert.equal(hint.length, 1);
      const next = journal.slice(journal.indexOf(hint[0]) + 1).filter(e => e.type === "tool_start");
      assert.equal(next.filter(e => e.data.name === "scm_continue_pr_reading").length, scenario === "script_retry_changed" ? 82 : 41);
      assert.equal(next.filter(e => e.data.name === "scm_prepare_current_pr_preview").length, scenario === "script_retry_changed" ? 2 : 1);
      assert.equal(next.some(e => e.data.name === "bash"), false);
      const wakes = f.runtime.records().filter(row => row.event === "scm_pr_continuation");
      assert.equal(wakes.length, scenario === "script_retry_pause" ? 1 : 0);
      const changes = f.runtime.records().filter(row => row.event === "scm_pr_review_changed");
      assert.equal(changes.length, scenario === "script_retry_changed" ? 1 : 0);
      if (scenario === "script_retry_changed") {
        assert.match(terminal.data.scmAnswer, /确认新版/);
        assert.equal(changes[0].phase, "draft");
        const old = pages.filter(page => page.diffKey !== reviewed[0].diffKey);
        assert.equal(old.length, 41);
        assert.equal(hash(old.map(page => page.patch).join("")), hash(initial.patch));
      }
    } else {
      assert.equal(previews(journal).length, 0);
      if (scenario === "script_retry_guidance") assert.equal(terminal.type, "done");
      else assert.equal(terminal.type, "error");
      if (scenario === "script_retry_cancelled") assert.equal(terminal.data.code, "aborted");
      await assert.rejects(access(join(f.spec.cwd, "scm-script-must-not-run")), { code: "ENOENT" });
    }
    assert.equal(f.remoteGit("show-ref"), refs);
    assert.equal(f.localGit("rev-parse", "HEAD"), head);
    assert.deepEqual(await f.createRequests(), []);
  });
}

test("a stable 309033-byte diff still delivers in 41 pages without a corrective wakeup", { timeout: 45000 }, async t => {
  const f = await fixture(t, "stable");
  const expected = await f.patchOfSize(309033, "VERSION_FIXED");
  const refs = f.remoteGit("show-ref");
  await f.start(first, "准备 PR 预览");
  const journal = await f.events(first);
  assert.equal(journal.at(-1).type, "done");
  assert.equal(assertReviewed(journal, expected.patch).reviewed.length, 41);
  assert.equal(previews(journal).length, 1);
  assert.equal(f.runtime.records().some(row => ["scm_pr_continuation", "scm_pr_review_changed"].includes(row.event)), false);
  assert.equal(f.remoteGit("show-ref"), refs);
});

for (const scenario of ["preview_fallback_direct", "preview_fallback_pause", "preview_fallback_repeat"]) {
  test(`41 received pages survive a rejected legacy draft: ${scenario}`, { timeout: 45000 }, async t => {
    const f = await fixture(t, scenario);
    const expected = await f.patchOfSize(309033, "VERSION_FIXED");
    const refs = f.remoteGit("show-ref"), head = f.localGit("rev-parse", "HEAD");
    await f.start(first, "准备 PR 预览");
    const journal = await f.events(first);
    const terminal = journal.at(-1);
    assert.equal(assertReviewed(journal, expected.patch).reviewed.length, 41);
    const hints = journal.filter(e => e.type === "tool_end" && e.data.name === "bash" &&
      e.data.output?.startsWith("本次 Bash 拟稿命令未执行。"));
    assert.equal(hints.length, 1, JSON.stringify(terminal.data));
    assert.match(hints[0].data.output, /scm_prepare_current_pr_preview/);
    assert.equal(f.runtime.records().some(row => row.event === "scm_pr_review_changed"), false);
    const wakes = f.runtime.records().filter(row => row.event === "scm_pr_continuation");
    assert.equal(wakes.length, scenario === "preview_fallback_pause" ? 2 : 1);
    assert.ok(wakes.every(row => !row.restart_wakeup));
    if (scenario === "preview_fallback_pause") {
      assert.ok(wakes.every(row => row.read_bytes === 309033 && row.served_bytes === 309033));
    }
    if (scenario === "preview_fallback_repeat") {
      assert.equal(terminal.type, "error");
      assert.equal(previews(journal).length, 0);
      await assert.rejects(access(join(f.runtime.root, "scm-untrusted-draft")), { code: "ENOENT" });
    } else {
      assert.equal(terminal.type, "done", JSON.stringify(terminal.data));
      assert.equal(previews(journal).length, 1);
      assert.equal(journal.filter(e => e.type === "tool_start" && e.data.name === "scm_prepare_current_pr_preview").length, 1);
      assert.match(terminal.data.scmAnswer, /PR 预览，等待你确认/);
    }
    assert.equal(f.remoteGit("show-ref"), refs);
    assert.equal(f.localGit("rev-parse", "HEAD"), head);
    assert.deepEqual(await f.createRequests(), []);
  });
}

for (const scenario of ["preview_truncated_legacy", "preview_truncated_native", "preview_truncated_repeat"]) {
  test(`SDK refuses truncated drafting arguments after 41 pages: ${scenario}`, { timeout: 45000 }, async t => {
    const f = await fixture(t, scenario);
    const expected = await f.patchOfSize(309033, "VERSION_FIXED");
    const refs = f.remoteGit("show-ref"), head = f.localGit("rev-parse", "HEAD");
    await f.start(first, "准备 PR 预览");
    const journal = await f.events(first);
    assert.equal(assertReviewed(journal, expected.patch).reviewed.length, 41);
    const rejected = journal.filter(e => e.type === "tool_end" && /arguments may be truncated/.test(e.data.output));
    assert.equal(rejected.length, scenario === "preview_truncated_repeat" ? 2 : 1);
    assert.ok(rejected.every(e => e.data.state === "failed"));
    const wakes = f.runtime.records().filter(row => row.event === "scm_pr_continuation");
    assert.equal(wakes.length, 2);
    assert.ok(wakes.every(row => !row.restart_wakeup && row.read_bytes < 309033));
    const terminal = journal.at(-1);
    if (scenario === "preview_truncated_repeat") {
      assert.equal(terminal.type, "error");
      assert.equal(previews(journal).length, 0);
    } else {
      assert.equal(terminal.type, "done", JSON.stringify(terminal.data));
      assert.equal(previews(journal).length, 1);
      assert.equal(previews(journal)[0].pullRequestTitle, "审阅本轮改动");
      assert.match(terminal.data.scmAnswer, /PR 预览，等待你确认/);
    }
    assert.equal(f.remoteGit("show-ref"), refs);
    assert.equal(f.localGit("rev-parse", "HEAD"), head);
    assert.deepEqual(await f.createRequests(), []);
  });
}

test("a draft using the historical diff key before page zero can be retried after 41 real pages", { timeout: 45000 }, async t => {
  const f = await fixture(t, "initial_draft");
  const expected = await f.patchOfSize(309033, "VERSION_FIXED");
  const priorKey = pullRequestChangeKey("develop", f.remoteGit("rev-parse", "develop").trim(), f.localGit("write-tree").trim());
  await writeFile(join(f.runtime.root, "scm-historic-diff-key"), priorKey);
  const refs = f.remoteGit("show-ref");
  const head = f.localGit("rev-parse", "HEAD");

  await f.start(first, "准备 PR 预览");
  const journal = await f.events(first);
  const initialDraft = journal.find(event => event.type === "tool_end");
  assert.match(initialDraft.data.output, /scm_pr_diff_incomplete/);
  assert.match(initialDraft.data.output, /首页/);
  assert.equal(journal.at(-1).type, "done");
  const { reviewed } = assertReviewed(journal, expected.patch);
  assert.equal(reviewed.length, 41);
  assert.equal(reviewed[0].diffKey, priorKey);
  assert.equal(previews(journal).length, 1);
  assert.match(journal.at(-1).data.scmAnswer, /PR 预览，等待你确认/);
  assert.equal(f.runtime.records().some(row => ["scm_pr_continuation", "scm_pr_review_changed"].includes(row.event)), false);
  assert.equal(f.remoteGit("show-ref"), refs);
  assert.equal(f.localGit("rev-parse", "HEAD"), head);
  assert.deepEqual(await f.createRequests(), []);
});

for (const cachedVersion of ["none", "old", "current"]) {
  test(`stopping after the initial draft still resumes from page zero (cache: ${cachedVersion})`, { timeout: 45000 }, async t => {
    const f = await fixture(t, "initial_draft_pause");
    const diffKey = () => pullRequestChangeKey("develop", f.remoteGit("rev-parse", "develop").trim(), f.localGit("write-tree").trim());
    const stageCurrent = () => f.patchOfSize(2500, "VERSION_NEW");
    let historicKey, expected;
    if (cachedVersion === "none") {
      expected = await f.patchOfSize(309033, "VERSION_FIXED");
      historicKey = diffKey();
    } else {
      await f.patchOfSize(2500, "VERSION_OLD");
      historicKey = diffKey();
      if (cachedVersion === "current") expected = await stageCurrent();
      const inspection = "c".repeat(32);
      await f.start(inspection, "只查看旧差异首页");
      const inspected = await f.events(inspection);
      const [inspectedPage] = outputs(inspected);
      assert.equal(inspected.at(-1).type, "done");
      assert.equal(inspectedPage.diffKey, diffKey());
      assert.equal(inspectedPage.complete, true);
      assert.deepEqual(previews(inspected), []);
      expected ??= await stageCurrent();
      assert.notEqual(diffKey(), historicKey);
    }
    await writeFile(join(f.runtime.root, "scm-historic-diff-key"), historicKey);
    const refs = f.remoteGit("show-ref"), head = f.localGit("rev-parse", "HEAD");

    await f.start(first, "准备 PR 预览");
    const journal = await f.events(first);
    assert.match(journal.find(e => e.type === "tool_end").data.output, /scm_pr_diff_incomplete/);
    assert.equal(journal.at(-1).type, "done");
    const { reviewed } = assertReviewed(journal, expected.patch);
    assert.equal(reviewed.length, cachedVersion === "none" ? 41 : 1);
    assert.equal(reviewed[0].diffKey, diffKey());
    assert.equal(previews(journal).length, 1);
    assert.match(journal.at(-1).data.scmAnswer, /PR 预览，等待你确认/);
    const wakes = f.runtime.records().filter(row => row.event === "scm_pr_continuation");
    assert.equal(wakes.length, 1);
    assert.equal(wakes[0].restart_wakeup, false);
    assert.equal(wakes[0].read_bytes, 0);
    assert.equal(wakes[0].served_bytes, 0);
    assert.equal(f.runtime.records().some(row => row.event === "scm_pr_review_changed"), false);
    assert.equal(f.remoteGit("show-ref"), refs);
    assert.equal(f.localGit("rev-parse", "HEAD"), head);
    assert.deepEqual(await f.createRequests(), []);
  });
}

for (const scenario of ["wrapped_pipe", "wrapped_script", "wrapped_repeat"]) {
  test(`a rejected Bash wrapper after a Git change gets one native reading prompt: ${scenario}`, { timeout: 45000 }, async t => {
    const f = await fixture(t, scenario);
    const current = await f.patchOfSize(24000, "VERSION_NEW");
    await f.patchOfSize(24000, "VERSION_OLD");
    const refs = f.remoteGit("show-ref"), head = f.localGit("rev-parse", "HEAD");
    await f.start(first, "准备 PR 预览");
    await f.waitForStep("first");
    await writeFile(f.source, current.content);
    await f.release("first");

    const journal = await f.events(first);
    const terminal = journal.at(-1);
    const changes = f.runtime.records().filter(row => row.event === "scm_pr_review_changed");
    assert.deepEqual(changes.map(row => row.outcome), ["review_restarted"]);
    const guidance = journal.filter(e => e.type === "tool_end" && e.data.name === "bash" && e.data.output?.startsWith("本次 Bash 命令未执行。"));
    assert.equal(guidance.length, 1, JSON.stringify(terminal.data));
    assert.match(guidance[0].data.output, /scm_continue_pr_reading/);
    await assert.rejects(access(join(f.runtime.root, "scm-untrusted-script")), { code: "ENOENT" });
    assert.equal(f.remoteGit("show-ref"), refs);
    assert.equal(f.localGit("rev-parse", "HEAD"), head);
    assert.deepEqual(await f.createRequests(), []);

    const wakes = f.runtime.records().filter(row => row.event === "scm_pr_continuation");
    assert.equal(wakes.length, scenario === "wrapped_script" ? 1 : 0);
    if (scenario === "wrapped_repeat") {
      assert.equal(terminal.type, "error");
      assert.equal(previews(journal).length, 0);
      assert.equal(outputs(journal).filter(row => typeof row.patch === "string").length, 1);
      return;
    }
    assert.equal(terminal.type, "done", JSON.stringify(terminal.data));
    const { pages, reviewed } = assertReviewed(journal, current.patch);
    assert.equal(reviewed[0].offset, 0);
    assert.notEqual(pages[0].diffKey, reviewed[0].diffKey);
    assert.equal(previews(journal).length, 1);
    assert.match(terminal.data.scmAnswer, /确认新版/);
    if (scenario === "wrapped_script") assert.equal(wakes[0].restart_wakeup, true);
  });
}

for (const scenario of ["draft", "repeat", "first_page", "register", "cleared", "target_synced", "target_unsynced", "corrupt", "wrong_key", "revoked", "cancelled", "guidance"]) {
  test(`the Supervisor handles a change during PR preparation: ${scenario}`, { timeout: 45000 }, async t => {
    const f = await fixture(t, scenario);
    const productionSizes = ["draft", "repeat", "revoked"].includes(scenario);
    const current = await f.patchOfSize(productionSizes ? 72834 : 18000, "VERSION_NEW");
    const old = await f.patchOfSize(productionSizes ? 267959 : 18000, "VERSION_OLD");
    const initialHead = f.localGit("rev-parse", "HEAD");
    await f.start(first, "准备 PR 预览");
    const step = scenario === "register" ? "register" : "first";
    await f.waitForStep(step);
    if (scenario.startsWith("target_")) {
      const base = f.remoteGit("rev-parse", "develop").trim(), tree = f.remoteGit("rev-parse", "develop^{tree}").trim();
      const advanced = f.remoteGit("-c", "user.name=Remote Test", "-c", "user.email=remote@example.invalid", "commit-tree",
        tree, "-p", base, "-m", "advance develop without changing the tree").trim();
      f.remoteGit("update-ref", "refs/heads/develop", advanced, base);
      if (scenario === "target_synced") {
        f.localGit("fetch", "--no-tags", "origin", "develop");
        f.localGit("merge", "--ff-only", "FETCH_HEAD");
      }
    } else if (scenario === "cleared") {
      await rm(f.source);
    } else {
      await writeFile(f.source, current.content);
      if (scenario === "corrupt") await rm(join(f.spec.taskRoot, "scm-pr-diff", "snapshot.patch"));
    }
    const expectedHead = f.localGit("rev-parse", "HEAD"), remoteRefs = f.remoteGit("show-ref");
    await f.release(step);
    if (scenario === "repeat") {
      await f.waitForStep("second");
      await writeFile(f.source, current.content.replace("VERSION_NEW", "VERSION_END"));
      await f.release("second");
    }
    if (["cancelled", "guidance"].includes(scenario)) {
      await f.waitForStep("recovery");
      const headers = { ...f.headers, "x-tugantry-run-id": first };
      if (scenario === "cancelled") {
        assert.equal((await f.runtime.api(f.route + "/abort", { method: "POST", headers })).status, 202);
      } else {
        const reply = await f.runtime.api(f.route + "/steer", { method: "POST", headers, body: {
          guidanceId: "d".repeat(32), message: "改成普通聊天，不再准备 PR",
        } });
        assert.equal(reply.status, 200);
      }
      await f.release("recovery");
    }
    const journal = await f.events(first);
    const { type, data } = journal.at(-1);
    const changes = f.runtime.records().filter(row => row.event === "scm_pr_review_changed");
    const finished = f.runtime.records().filter(row => row.event === "scm_pr_review_restart_finished");
    assert.equal(f.localGit("rev-parse", "HEAD"), expectedHead);
    if (scenario !== "target_synced") assert.equal(expectedHead, initialHead);
    assert.equal(f.remoteGit("show-ref"), remoteRefs);
    assert.deepEqual(await f.createRequests(), []);

    if (["draft", "first_page", "register", "target_synced"].includes(scenario)) {
      assert.equal(type, "done", JSON.stringify(data));
      const expectedPatch = scenario === "target_synced" ? old.patch : current.patch;
      const { pages, reviewed } = assertReviewed(journal, expectedPatch);
      assert.equal(changes.length, 1);
      assert.equal(changes[0].phase, scenario === "target_synced" ? "first_page" : scenario);
      assert.equal(finished[0].outcome, "preview_ready");
      assert.equal(finished[0].old_bytes, Buffer.byteLength(old.patch));
      assert.equal(finished[0].new_bytes, Buffer.byteLength(expectedPatch));
      assert.equal(finished[0].restart_wakeup, scenario === "draft");
      assert.equal(previews(journal).length, 1);
      const [receipt] = previews(journal);
      assert.match(data.scmAnswer, /确认新版/);
      assert.ok(data.scmAnswer.includes(receipt.pullRequestDescription));
      assert.match(receipt.pullRequestDescription, scenario === "target_synced" ? /VERSION_OLD/u : /VERSION_NEW/u);
      if (scenario === "first_page" || scenario === "target_synced") {
        assert.equal(pages[0].totalBytes, reviewed[0].totalBytes);
        assert.notEqual(pages[0].diffKey, reviewed[0].diffKey);
      }
      if (scenario === "draft") {
        const [summary] = outputs(journal).filter(row => row.metadataOnly);
        assert.equal(summary.totalBytes, 267959);
        assert.equal(reviewed.length, 10);
        assert.ok(pages.every(row => row.diffKey !== summary.diffKey));
        const deliveries = [journal];
        for (const format of ["", "?limit=6&format=cursor-v3"]) {
          const history = await f.runtime.api(f.route + "/history" + format, { headers: f.headers });
          assert.equal(history.body.turns.length, 2);
          deliveries.push(history.body.turns.at(-1).events);
        }
        for (const events of deliveries) {
          assert.equal(events.at(-1).data.scmAnswer, data.scmAnswer);
          if (applyProcessEvent) {
            const [answer] = events.reduce((all, event) => applyProcessEvent(all, event), [{ id: "reply", role: "assistant", text: "" }]);
            assert.equal(answer.text, data.scmAnswer);
          }
        }
      }
      return;
    }

    assert.equal(previews(journal).length, 0);
    if (scenario === "repeat") {
      assert.deepEqual(changes.map(change => change.outcome), ["review_restarted", "changes_unstable"]);
      assert.equal(type, "error");
      assert.match(data.scmAnswer, /仍在变化/);
      assertReviewed(journal, current.patch);
    } else if (scenario === "cleared") {
      assert.equal(type, "done");
      assert.match(data.scmAnswer, /没有待提交的变更/);
      assert.equal(finished[0].new_bytes, 0);
    } else if (scenario === "cancelled") {
      assert.equal(data.code, "aborted");
      assert.equal(finished[0].outcome, "aborted");
    } else if (scenario === "guidance") {
      assert.equal(type, "done");
      assert.equal(data.scmAnswer, undefined);
      assert.equal(finished[0].outcome, "revoked");
    } else if (scenario === "revoked") {
      assert.equal(type, "error");
      assert.match(data.scmAnswer, /代码协作授权/);
      assert.equal(changes.length, 1);
      assert.equal(finished[0].new_bytes, null);
    } else {
      assert.equal(type, "error");
      assert.equal(changes.length, 0);
      assert.match(data.scmAnswer, {
        target_unsynced: /请同步/, corrupt: /差异快照已失效/, wrong_key: /预览标识已失效/,
      }[scenario]);
    }
  });
}

test("a confirmed old preview can only reread; another turn must confirm the new preview", { timeout: 45000 }, async t => {
  const f = await fixture(t, "confirm");
  const next = await f.patchOfSize(2500, "VERSION_NEW");
  await f.patchOfSize(2500, "VERSION_OLD");
  const originalHead = f.localGit("rev-parse", "HEAD"), remoteRefs = f.remoteGit("show-ref");
  await f.start(first, "准备 PR 预览");
  const [old] = previews(await f.events(first));
  assert.match(old.pullRequestDescription, /VERSION_OLD/);
  await writeFile(f.source, next.content);
  const confirmedOld = "b".repeat(32);
  await f.start(confirmedOld, "确认创建 PR");
  const reread = await f.events(confirmedOld);
  const [replacement] = previews(reread);
  assert.match(replacement.pullRequestDescription, /VERSION_NEW/);
  assert.notEqual(replacement.changeKey, old.changeKey);
  assertReviewed(reread, next.patch);
  assert.match(reread.at(-1).data.scmAnswer, /确认新版/);
  assert.equal(f.runtime.records().find(row => row.event === "scm_pr_review_changed")?.phase, "confirmation");
  assert.equal(f.localGit("rev-parse", "HEAD"), originalHead);
  assert.equal(f.remoteGit("show-ref"), remoteRefs);
  assert.deepEqual(await f.createRequests(), []);
  const stale = "c".repeat(32);
  await f.start(stale, "确认旧版 PR");
  assert.match((await f.events(stale)).find(event => event.type === "tool_end")?.data.output, /scm_pr_preview_stale/);
  assert.deepEqual(await f.createRequests(), []);
  const confirmedNew = "d".repeat(32);
  await f.start(confirmedNew, "确认新版 PR");
  assert.equal(outputs(await f.events(confirmedNew))[0].pullRequest.number, 1);
  assert.equal(f.remoteGit("show", "refs/heads/feature/runtime-test:source.txt"), next.content);
  const requests = await f.createRequests();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].changeKey, replacement.changeKey);
});

test("an unknown PR creation result does not restart review or replay the write", { timeout: 45000 }, async t => {
  const f = await fixture(t, "unknown");
  await f.patchOfSize(2000, "VERSION_OLD");
  await f.start(first, "准备 PR 预览");
  assert.equal(previews(await f.events(first)).length, 1);
  const confirmed = "b".repeat(32), retry = "c".repeat(32);
  await f.start(confirmed, "确认创建 PR");
  assert.match((await f.events(confirmed)).find(event => event.type === "tool_end")?.data.output, /scm_pr_result_unknown/);
  await f.start(retry, "再次确认新版 PR");
  assert.match((await f.events(retry)).find(event => event.type === "tool_end")?.data.output, /scm_pr_preview_stale/);
  assert.equal((await f.createRequests()).length, 1);
  assert.equal(f.runtime.records().some(row => row.event === "scm_pr_review_changed"), false);
});
