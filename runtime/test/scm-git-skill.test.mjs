import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { SCMPRContinuation } from "../scm-pr-continuation.mjs";
import { SCMReviewChanged } from "../project-workspace.mjs";

const localSkillURL = new URL("../skills/scm-git/SKILL.md", import.meta.url);
const imageSkillURL = new URL("../../pi/skills/scm-git/SKILL.md", import.meta.url);
const skillURL = existsSync(localSkillURL) ? localSkillURL : imageSkillURL;
const skill = await readFile(skillURL, "utf8");
const cli = await readFile(new URL("../scm-cli.mjs", import.meta.url), "utf8");
const bridge = await readFile(new URL("../bridge.mjs", import.meta.url), "utf8");


test("Gitea skill keeps project pull and PR operations in the controlled broker", () => {
  assert.match(skill, /git fetch --no-tags origin/);
  assert.match(skill, /authoritative project branch/i);
  assert.match(skill, /explicitly confirms.*in a subsequent message/i);
  assert.match(skill, /scm create-pr/u);
  assert.match(skill, /PAT never enters the Runtime/i);
});

test("agent creation uses the diff-bound draft and consumes the preview only on a later turn", async () => {
  const { default: vm } = await import("node:vm");
  const worker = { principal: "owner", projectKey: "p1", legacyTaskID: "t", active: {runId:"first", signal: new AbortController().signal} };
  worker.scmContinuation = new SCMPRContinuation(undefined, () => vm.runInContext('scmAgentPreviews.delete("t")', ctx));
  worker.scmContinuation.start("first", worker.active.signal);
  let submissions = 0;
  const ctx = {
    AbortSignal,
    SCMReviewChanged,
    ownerWorkerForCWD: async () => worker,
    tenantFor: async () => ({navigation:{list:()=>[{key:"p1",repositoryProvider:"gitea"}]}}),
    giteaGatewayURL:"", scmRuntimeToken:"",
    taskAdminCall: async () => ({}),
    prepareSCMPullRequest: async (_w, _p, _a, draft, options) => {
      const content = await draft({diffKey:"tree"});
      options.onProgress({ diffKey: "tree", generation: "test-snapshot", readThrough: 20, totalBytes: 20 });
      return options.register({ ...content, pullRequestTitle: content.title, pullRequestDescription: content.description,
        changeKey: content.title === "第二份" ? "second-preview" : "preview" }, { diffKey: "tree", generation: "test-snapshot" });
    },
    submitSCMProject: async () => {submissions++; return {};},
  };
  const start = bridge.indexOf("const scmAgentPreviews =");
  vm.runInNewContext(bridge.slice(start,bridge.indexOf("async function weComAgentRequest", start)), ctx);
  const draft={action:"prepare-pr",title:"改进超时提示",description:"区分连接超时与权限错误。",diffKey:"tree"};
  await assert.rejects(ctx.scmAgentRequest({...draft,diffKey:"stale"}), /pr_preview_stale/);
  assert.equal(worker.scmContinuation.current.failed, true);
  worker.active.runId = "corrected";
  const preparation = worker.scmContinuation.start("corrected", worker.active.signal);
  const [first, competing] = await Promise.all([ctx.scmAgentRequest(draft), ctx.scmAgentRequest({ ...draft, title: "第二份" })]);
  assert.equal(first.description, draft.description);
  assert.equal(competing.state, "already_ready");
  assert.equal(competing.previewKey, "preview");
  assert.equal(competing.changeKey, undefined);
  const submit={...draft,action:"create-pr",changeKey:"preview",confirm:true};
  await assert.rejects(ctx.scmAgentRequest(submit), /requires_later_turn/);
  assert.equal(preparation.stage, "preview_ready");
  assert.equal(worker.scmContinuation.pending, false);
  assert.equal(submissions,0);
  worker.active.runId="second";
  worker.scmContinuation.start("second", worker.active.signal);
  await assert.rejects(ctx.scmAgentRequest({ ...submit, changeKey: "second-preview" }), /pr_preview_stale/);
  await ctx.scmAgentRequest(submit);
  await assert.rejects(ctx.scmAgentRequest(submit), /pr_preview_stale/);
  assert.equal(submissions,1);

  worker.active.runId = "third";
  worker.scmContinuation.start("third", worker.active.signal);
  await ctx.scmAgentRequest(draft);
  worker.active.runId = "fourth";
  const next = worker.scmContinuation.start("fourth", worker.active.signal);
  const progress = { diffKey: "tree", generation: "test-snapshot", readThrough: 8, totalBytes: 20, paged: true };
  worker.scmContinuation.progress(next, progress);
  await assert.rejects(ctx.scmAgentRequest(submit), /requires_later_turn/);
  worker.scmContinuation.progress(next, progress, "prepare-pr");
  worker.active.runId = "fifth";
  worker.scmContinuation.start("fifth", worker.active.signal);
  await assert.rejects(ctx.scmAgentRequest(submit), /pr_preview_stale/);
  assert.equal(submissions, 1);
});

test("paged reads use the active task identity and pass through cancellation", async () => {
  const { default: vm } = await import("node:vm");
  const turn = new AbortController(), request = new AbortController();
  const worker = { principal: "owner", projectKey: "p1", taskKey: "a12f", active: { signal: turn.signal } };
  let captured;
  const ctx = {
    AbortSignal,
    ownerWorkerForCWD: async () => worker,
    tenantFor: async () => ({ workspace: "/owner", navigation: { list: () => [{ key: "p1", repositoryProvider: "gitea" }] } }),
    taskAdminCall: async () => ({ username: "employee" }),
    giteaGatewayURL: "", scmRuntimeToken: "",
    readSCMPullRequestDiff: async (...args) => { captured = args; return { complete: true }; },
  };
  const start = bridge.indexOf("const scmAgentPreviews =");
  vm.runInNewContext(bridge.slice(start, bridge.indexOf("async function weComAgentRequest", start)), ctx);
  await ctx.scmAgentRequest({ action: "pr-diff", diffKey: "a".repeat(64), offset: 8192, principal: "other", taskKey: "b12f" }, request.signal);
  assert.equal(captured[0], "/owner");
  assert.equal(captured[2].principal, "owner");
  assert.equal(captured[2].taskKey, "a12f");
  assert.equal(captured[3].offset, 8192);
  assert.equal(captured[3].diffKey, "a".repeat(64));
  turn.abort();
  assert.equal(captured[2].signal.aborted, true);
});

test("agent Gitea broker resolves task authorization but operates on the project worktree", () => {
  assert.match(cli, /"status", "pull", "prepare-pr", "create-pr", "pr", "merge-pr"/u);
  assert.match(bridge, /route\.action !== "scmStatus" && await projectHasBusyWorker/u);
  assert.match(bridge, /body\.action === "pull"\) return pullSCMProject/u);
  assert.doesNotMatch(bridge, /prepareSCMPullRequest\([^\n]+worker\.cwd/u);
  assert.doesNotMatch(bridge, /submitSCMProject\([^\n]+worker\.cwd/u);
});

test("bot repository status reads do not require a browser username; mutations still do", async () => {
  const { default: vm } = await import("node:vm");
  const start = bridge.indexOf('    if (route.action.startsWith("scm")) {');
  const end = bridge.indexOf('      if (route.action === "scmImport"', start);
  const handler = bridge.slice(start, end) + '\n}';
  for (const [action, method, expected] of [["scmStatus", "GET", 200], ["scmImport", "POST", 400], ["scmPull", "POST", 400]]) {
    let read = false;
    const context = { route: { action }, req: { method, headers: {} }, res: {}, projectKey: "p1", tenant: { workspace: "/employee", principal: "owner" }, navigation: { list: () => [{ key: "p1" }] }, projectOwnerUsername: "", giteaGatewayURL: "", scmRuntimeToken: "", projectHasBusyWorker: async () => false, validDomainUsername: (value) => !!value, json: (_, status) => status, scmProjectStatus: async (workspace, key) => { assert.equal(workspace, "/employee"); assert.equal(key, "p1"); read = true; return { connected: true }; } };
    assert.equal(await vm.runInNewContext(`(async () => {${handler}})()`, context), expected);
    assert.equal(read, action === "scmStatus");
  }
});

// Exercise the dispatch itself: the model cannot select a repository URL or principal.
test("SCM merge broker forwards only bounded PR inputs under the owner task", async () => {
  const { default: vm } = await import("node:vm");
  const start = bridge.indexOf("async function scmAgentRequest(");
  const end = bridge.indexOf("async function weComAgentRequest", start);
  const calls = [];
  const worker = { principal: "owner", projectKey: "p1", active: { runId: "first", signal: new AbortController().signal } };
  const ctx = {
    ownerWorkerForCWD: async () => worker,
    tenantFor: async () => ({ navigation: { list: () => [{ key: "p1", repositoryProvider: "gitea" }] } }),
    taskAdminCall: async (...args) => { calls.push(args); return { pullRequest: { merged: true } }; },
  };
  vm.runInNewContext(bridge.slice(start, end), ctx);
  await ctx.scmAgentRequest({ action: "merge-pr", cwd: "/task", prNumber: 7, headSHA: "a".repeat(40), confirm: true, principal: "victim", repositoryURL: "https://evil.example" });
  assert.equal(calls.length, 1);
  assert.equal(calls[0][0], worker);
  assert.equal(calls[0][1], "scm_merge_pr");
  assert.deepEqual(JSON.parse(JSON.stringify(calls[0][2])), { prNumber: 7, headSHA: "a".repeat(40), confirmed: true });
});
