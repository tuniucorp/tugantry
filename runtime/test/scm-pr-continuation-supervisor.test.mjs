import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { access, readFile, readdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";
import { principal, startSupervisor } from "./helpers/supervisor-fixture.mjs";
import { NavigationStore } from "../navigation-store.mjs";
import { ensureProjectTaskWorkspace } from "../project-workspace.mjs";
import { createHash } from "node:crypto";
import { existsSync } from "node:fs";

// The employee image runs the same protocol assertions without packaging the web app.
const webProjection = new URL("../../frontend/app/process-records.mjs", import.meta.url);
const projectMessages = existsSync(webProjection) ? (await import(webProjection)).applyProcessEvent : null;

const previewCases = ["vat_offset", "restart_pause", "cached_summary", "title_correct", "body_correct", "native_correct", "legacy_correct", "double_same", "double_changed", "omitted_text", "file_limit", "no_changes"];
for (const scenario of ["scm_success", "scm_legacy", "scm_old_unmarked", "scm_legacy_tool_name", "scm_no_progress", "scm_permission", "scm_post_turn_error", "scm_cancel", "scm_guidance", ...previewCases.map(name => "scm_preview_" + name)]) {
  test(`real supervisor preserves one terminal, task identity and confirmation boundary: ${scenario}`, { timeout: 60000 }, async t => {
    const runtime = await startSupervisor(t, scenario, { TUGANTRY_TASK_ADMIN_URL: "http://scm-fixture.invalid/task-admin", TUGANTRY_SCM_TOKEN: "t".repeat(32) });
    const created = await runtime.api("/v1/navigation/projects", { method: "POST", body: { name: "SCM fixture", engine: "pi", modelId: "deepseek-flash" } });
    assert.equal(created.status, 201);
    const project = created.body, task = project.tasks[0];
    const spec = await ensureProjectTaskWorkspace(runtime.root, project.key, task.key, task.id, "runtime-test");
    const git = args => execFileSync("git", args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
    const remote = join(runtime.root, "remote.git");
    git(["init", "--bare", "--initial-branch=develop", remote]);
    for (const [key, value] of [["scmOrigin", "https://gitea.example.test"], ["scmPath", "noops/fixture.git"], ["scmBranch", "develop"], ["repositoryProvider", "gitea"]]) git([`--git-dir=${spec.repoGit}`, "config", `tugantry.${key}`, value]);
    git([`--git-dir=${spec.repoGit}`, "remote", "add", "origin", remote]);
    git([`--git-dir=${spec.repoGit}`, "push", "origin", "refs/heads/feature/runtime-test:refs/heads/develop"]);
    const navigation = await NavigationStore.open(runtime.root);
    navigation.setProjectSCMConnected(project.id, true, "gitea"); navigation.close();
    const previewCase = scenario.startsWith("scm_preview_") && scenario.slice("scm_preview_".length);
    if (previewCase === "file_limit") await Promise.all(Array.from({ length: 101 }, (_, i) => writeFile(join(spec.projectRoot, `source-${i}.txt`), "changed\n")));
    else if (previewCase !== "no_changes") await writeFile(join(spec.projectRoot, "source.txt"), "changed behavior\n".repeat(previewCase ? 3400 : 18500) + "FINAL_CHANGE\n");
    const remoteRefs = git([`--git-dir=${remote}`, "show-ref"]);
    await writeFile(join(runtime.root, "scm-broker-url"), `http://127.0.0.1:${runtime.port}/internal/v1/scm/agent`);
    const route = `/v1/projects/${project.key}/tasks/${task.key}`;
    const headers = { "x-tugantry-legacy-task-id": task.id };
    const start = (runId, message) => runtime.api(`${route}/turns`, { method: "POST", headers, body: { principal, actor: principal, message, runId, traceId: runId } });
    const events = runId => runtime.api(`${route}/turns/${runId}/events`, { headers });
    const first = "a".repeat(32), old = "b".repeat(32), after = "c".repeat(32);
    assert.equal((await start(old, "先普通聊天，保留旧会话")).status, 202);
    assert.equal((await events(old)).body.at(-1).type, "done");
    assert.equal((await start(first, "准备 PR 预览")).status, 202);
    if (["scm_cancel", "scm_guidance"].includes(scenario)) {
      await runtime.waitFor(() => access(join(runtime.root, "scm-recovery-waiting")).then(() => true, () => false));
      if (scenario === "scm_cancel") assert.equal((await runtime.api(`${route}/abort`, { method: "POST", headers: { ...headers, "x-tugantry-run-id": first } })).status, 202);
      else {
        const reply = await runtime.api(`${route}/steer`, { method: "POST", headers: { ...headers, "x-tugantry-run-id": first }, body: { guidanceId: "d".repeat(32), message: "改成普通聊天，不再准备 PR" } });
        assert.equal(reply.status, 200);
      }
      await writeFile(join(runtime.root, "scm-release"), "ready");
    }
    const journal = (await events(first)).body;
    const terminal = journal.at(-1);
    assert.equal(journal.filter(event => event.terminal).length, 1);
    if (previewCase) {
      const outputs = journal.filter(e => e.type === "tool_end").flatMap(e => {
        try { return [JSON.parse(e.data.output)]; } catch { return []; }
      });
      const receipts = outputs.filter(row => row.changeKey && row.pullRequestTitle);
      const pages = outputs.filter(row => typeof row.patch === "string");
      const wakes = runtime.records().filter(row => row.event === "scm_pr_continuation");
      const history = (await runtime.api(route + "/history", { headers })).body.turns.at(-1);
      const current = (await runtime.api(route + "/history?limit=6&format=cursor-v3", { headers })).body.turns.at(-1);
      const deliveries = [journal, history.events, current.events];
      const texts = deliveries.map(events => events.at(-1).data.scmAnswer);
      assert.equal(git([`--git-dir=${remote}`, "show-ref"]), remoteRefs);
      assert.equal(terminal.type, previewCase === "file_limit" ? "error" : "done");
      assert.equal(history.events.at(-1).type, terminal.type);
      assert.deepEqual(texts, [texts[0], texts[0], texts[0]]);
      if (projectMessages) for (const events of deliveries) {
        const [answer] = events.reduce((all, event) => projectMessages(all, event), [{ id: "reply", role: "assistant", text: "" }]);
        assert.equal(answer.text, texts[0]);
      }
      if (["file_limit", "no_changes"].includes(previewCase)) {
        assert.equal(receipts.length, 0);
        assert.equal(wakes.length, 0);
        assert.match(texts[0], previewCase === "file_limit" ? /100.*文件/ : /没有.*变更/);
      } else {
        assert.equal(receipts.length, 1);
        const { pullRequestTitle, pullRequestDescription, sourceBranch, targetBranch } = receipts[0];
        for (const field of [pullRequestTitle, pullRequestDescription, sourceBranch, targetBranch]) assert.ok(texts[0].includes(field));
        assert.equal(texts[0].split(pullRequestTitle).length, 2);
        assert.equal(pullRequestTitle, "审阅本轮改动");
        const lastStart = pages.findLastIndex(row => row.offset === 0), full = pages.slice(lastStart);
        assert.equal(full.at(-1).complete, true);
        let position = 0;
        const hash = createHash("sha256");
        for (const row of full) {
          assert.equal(row.offset, position);
          position += Buffer.byteLength(row.patch);
          assert.equal(row.nextOffset, position);
          hash.update(row.patch);
        }
        assert.equal(hash.digest("hex"), "ed15b71951f1e2abdf37fb1ce021e517977247eb4bd90f7dce61b8feea20caf5");
        const expectedWakes = previewCase === "restart_pause" ? 2 : ["native_correct", "legacy_correct"].includes(previewCase) ? 1 : 0;
        assert.equal(wakes.length, expectedWakes);
        assert.equal(pages.length, previewCase === "restart_pause" ? 11 : previewCase === "vat_offset" ? 18 : 9);
        if (["double_same", "double_changed", "vat_offset"].includes(previewCase)) assert.equal(outputs.filter(o => o.state === "already_ready").length, 1);
      }
      return;
    }
    if (["scm_no_progress", "scm_permission", "scm_post_turn_error"].includes(scenario)) assert.equal(terminal.data.code, "scm_pr_preparation_incomplete");
    else if (scenario === "scm_cancel") assert.equal(terminal.data.code, "aborted");
    else assert.equal(terminal.type, "done");
    const toolResults = journal.filter(event => event.type === "tool_end");
    if (scenario === "scm_permission") {
      const failure = toolResults.find(event => event.data.name === "scm_continue_pr_reading");
      assert.equal(failure?.data.state, "failed");
      assert.match(failure.data.output, /invalid_request/);
      assert.doesNotMatch(JSON.stringify(journal), /private-upstream-denial-detail/);
    }
    const pages = toolResults.flatMap(event => { try { const value = JSON.parse(event.data.output); return value.diffKey ? [value] : []; } catch { return []; } });
    assert.equal(pages[0].offset, 0);
    for (let i = 1; i < pages.length; i++) assert.equal(pages[i].offset, pages[i - 1].nextOffset);
    if (["scm_success", "scm_legacy", "scm_old_unmarked", "scm_legacy_tool_name"].includes(scenario)) {
      if (scenario === "scm_old_unmarked") {
        assert.equal(toolResults.filter(event => event.data.name === "bash").length, 7);
        assert.ok(toolResults.every(event => !event.data.summary?.includes("--purpose")));
      }
      assert.equal(pages.at(-1).complete, true);
      const previews = toolResults.filter(event => {
        if (scenario !== "scm_legacy_tool_name") return event.data.name === "scm_prepare_current_pr_preview";
        return event.data.name === "bash" && Boolean(JSON.parse(event.data.output).changeKey);
      });
      assert.equal(previews.length, 1);
      assert.equal(previews[0].data.state, "completed");
      if (scenario === "scm_legacy_tool_name") {
        const preview = JSON.parse(previews[0].data.output);
        assert.equal(preview.pullRequestTitle, "本轮验收");
        assert.equal(preview.pullRequestDescription, "已通过本轮逐页审阅");
        assert.equal(preview.targetBranch, "develop");
        assert.ok(pages.length > 14);
        assert.ok(toolResults.every(event => event.data.name === "bash" && event.data.state === "completed"));
        assert.ok(pages.every(page => Buffer.byteLength(page.patch) === page.nextOffset - page.offset));
      }
    } else { assert.equal(pages.length, 14); assert.equal(pages.at(-1).complete, false); }
    assert.equal(git([`--git-dir=${remote}`, "branch", "--list", "feature/runtime-test"]).trim(), "");
    const history = (await runtime.api(`${route}/history`, { headers })).body;
    assert.equal(history.turns.length, 2);
    assert.deepEqual(history.turns[1].events.at(-1), { type: terminal.type, data: { ...(terminal.type === "error" ? { code: terminal.data.code } : { reason: "complete" }), ...(terminal.data.scmAnswer ? { scmAnswer: terminal.data.scmAnswer } : {}) } });
    assert.equal((await start(after, "继续普通聊天")).status, 202);
    assert.equal((await events(after)).body.at(-1).type, "done");
    assert.equal((await runtime.api("/readyz")).body.active, 0);
    const files = (await readdir(spec.sessionDir)).filter(name => name.endsWith(".jsonl"));
    assert.equal(files.length, 1);
    const entries = (await readFile(join(spec.sessionDir, files[0]), "utf8")).trim().split("\n").map(line => JSON.parse(line));
    assert.equal(entries.filter(entry => entry.customType === "tugantry.turn_terminal" && entry.data.runId === first).length, 1);
    assert.doesNotMatch(runtime.output(), /UnhandledPromiseRejection|ReferenceError/);
  });
}
