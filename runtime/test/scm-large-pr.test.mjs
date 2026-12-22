import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { ensureProjectTaskWorkspace, prepareSCMPullRequest, readSCMPullRequestDiff, scmProjectStatus, SCMReviewChanged, submitSCMProject } from "../project-workspace.mjs";

async function fixture(t, content) {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-large-pr-"));
  t.after(() => rm(workspace, { recursive: true, force: true }));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "1".repeat(32), "tester");
  const git = args => execFileSync("git", args, { encoding: "utf8", maxBuffer: 16 * 1024 * 1024, stdio: ["ignore", "pipe", "pipe"] });
  const remote = join(workspace, "remote.git");
  git(["init", "--bare", "--initial-branch=develop", remote]);
  for (const [key, value] of [["scmOrigin", "https://gitea.example.test"], ["scmPath", "noops/fixture.git"], ["scmBranch", "develop"], ["repositoryProvider", "gitea"]]) {
    git([`--git-dir=${spec.repoGit}`, "config", `tugantry.${key}`, value]);
  }
  git([`--git-dir=${spec.repoGit}`, "remote", "add", "origin", remote]);
  git([`--git-dir=${spec.repoGit}`, "push", "origin", "refs/heads/feature/tester:refs/heads/develop"]);
  await writeFile(join(spec.projectRoot, "source.txt"), content);
  const auth = { token: "t".repeat(32), principal: "test-owner", username: "tester", displayName: "Test Owner", taskKey: "a12f" };
  return { workspace, spec, remote, git, auth };
}

async function readAll(data, first) {
  let page = first || await readSCMPullRequestDiff(data.workspace, "c024", data.auth);
  let patch = page.patch;
  while (!page.complete) {
    page = await readSCMPullRequestDiff(data.workspace, "c024", data.auth, { diffKey: page.diffKey, offset: page.nextOffset });
    assert.ok(Buffer.byteLength(JSON.stringify(page, null, 2) + "\n") <= 8192);
    patch += page.patch;
  }
  return { page, patch };
}

test("normal project flow reads >2 MiB, drafts, confirms and pushes the exact tree", async t => {
  const source = "changed text🙂\n".repeat(145000) + "LAST_BEHAVIOR_CHANGE\n";
  const data = await fixture(t, source);
  const first = await readSCMPullRequestDiff(data.workspace, "c024", data.auth);
  assert.ok(first.totalBytes > 2 * 1024 * 1024);
  assert.equal(first.complete, false);
  let drafts = 0;
  const draft = () => { drafts++; return { title: "修复大改动预览", description: "完整读取所有改动并核对末尾行为。" }; };
  await assert.rejects(prepareSCMPullRequest(data.workspace, "c024", data.auth, draft, { draft: true, diffKey: first.diffKey }), /pr_diff_incomplete/u);
  assert.equal(drafts, 0);
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", { ...data.auth, taskKey: "b12f" }, { diffKey: first.diffKey, offset: first.nextOffset }), /pr_diff_expired/u);
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", { ...data.auth, principal: "another-owner" }, { diffKey: first.diffKey, offset: first.nextOffset }), /pr_diff_expired/u);
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", data.auth, { diffKey: first.diffKey, offset: first.totalBytes }), /invalid_scm_diff_offset/u);
  assert.deepEqual(await readSCMPullRequestDiff(data.workspace, "c024", data.auth, { diffKey: first.diffKey, offset: 0 }), first);
  const read = await readAll(data, first);
  assert.match(read.patch, /LAST_BEHAVIOR_CHANGE/u);
  assert.equal(Buffer.byteLength(read.patch), first.totalBytes);
  const preview = await prepareSCMPullRequest(data.workspace, "c024", data.auth, draft, { draft: true, diffKey: first.diffKey });
  assert.equal(drafts, 1);
  assert.equal(data.git([`--git-dir=${data.remote}`, "branch", "--list", "feature/tester"]).trim(), "");
  const confirmation = { changeKey: preview.changeKey, title: preview.pullRequestTitle, description: preview.pullRequestDescription };
  await assert.rejects(submitSCMProject(data.workspace, "c024", { ...confirmation, description: "修改过的说明" }, data.auth), /pr_preview_stale/u);
  await submitSCMProject(data.workspace, "c024", confirmation, data.auth);
  assert.equal(data.git([`--git-dir=${data.remote}`, "show", "refs/heads/feature/tester:source.txt"]), source);
  assert.equal(data.git(["-C", data.spec.projectRoot, "status", "--porcelain"]).trim(), "");
});

test("model drafting releases the project lock and detects code changed while waiting", async t => {
  const data = await fixture(t, "x".repeat(100000) + "\nTAIL\n");
  let entered, finish;
  const enteredModel = new Promise(resolve => { entered = resolve; });
  const modelResult = new Promise(resolve => { finish = resolve; });
  const preparing = prepareSCMPullRequest(data.workspace, "c024", data.auth, async context => {
    assert.match(context.patch, /TAIL/u);
    entered();
    return modelResult;
  });
  const stale = assert.rejects(preparing, /pr_preview_stale/u);
  await enteredModel;
  let timer;
  try {
    const status = await Promise.race([
      scmProjectStatus(data.workspace, "c024", data.auth.username),
      new Promise((_, reject) => { timer = setTimeout(() => reject(new Error("project lock held during model request")), 1000); }),
    ]);
    assert.equal(status.projectBranch, "feature/tester");
    await writeFile(join(data.spec.projectRoot, "source.txt"), "changed while model was drafting\n");
  } finally {
    clearTimeout(timer);
    finish({ title: "旧版本说明", description: "旧版本改动说明。" });
  }
  await stale;
});

test("the compatibility model budget gives way to current-task drafting for larger diffs", async t => {
  const data = await fixture(t, "z".repeat(300000) + "\nEND\n");
  let called = false;
  await assert.rejects(prepareSCMPullRequest(data.workspace, "c024", data.auth, () => { called = true; }), /pr_diff_requires_reading/u);
  assert.equal(called, false);
  const { page } = await readAll(data);
  const preview = await prepareSCMPullRequest(data.workspace, "c024", data.auth,
    () => ({ title: "完成大改动", description: "当前任务阅读完整差异后拟稿。" }), { draft: true, diffKey: page.diffKey });
  assert.match(preview.changeKey, /^[a-f0-9]{64}$/u);
  await writeFile(join(data.spec.projectRoot, "source.txt"), "new version\n");
  await assert.rejects(submitSCMProject(data.workspace, "c024", { changeKey: preview.changeKey, title: preview.pullRequestTitle, description: preview.pullRequestDescription }, data.auth), /pr_preview_stale/u);
});

test("a lost snapshot rejects continuation and a fresh read recovers in the same task", async t => {
  const data = await fixture(t, "x".repeat(100000) + "\nRECOVERED_TAIL\n");
  let original, renewed;
  const first = await readSCMPullRequestDiff(data.workspace, "c024", data.auth, { onProgress: progress => { original = progress; } });
  assert.equal(original.readThrough, first.nextOffset);
  assert.equal(first.generation, undefined);
  await rm(join(data.spec.taskRoot, "scm-pr-diff", "snapshot.patch"));
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", data.auth, { diffKey: first.diffKey, offset: first.nextOffset }), /pr_diff_expired/u);
  const fresh = await readSCMPullRequestDiff(data.workspace, "c024", data.auth, { onProgress: progress => { renewed = progress; } });
  assert.notEqual(renewed.generation, original.generation);
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", data.auth, { diffKey: fresh.diffKey, offset: 0, restart: true }), /invalid_scm_diff_offset/u);
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", data.auth, { diffKey: fresh.diffKey, offset: 0, restart: true, expectedGeneration: original.generation }), /pr_diff_expired/u);
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", data.auth, { diffKey: fresh.diffKey, offset: fresh.nextOffset, expectedGeneration: original.generation }), /pr_diff_expired/u);
  const { page, patch } = await readAll(data, fresh);
  assert.equal(page.diffKey, first.diffKey);
  assert.match(patch, /RECOVERED_TAIL/u);
  const preview = await prepareSCMPullRequest(data.workspace, "c024", data.auth,
    () => ({ title: "恢复差异预览", description: "重新读取完整差异后可继续。" }), { draft: true, diffKey: page.diffKey });
  assert.match(preview.changeKey, /^[a-f0-9]{64}$/u);
});

test("moving remote develop after preview prevents confirmation from pushing stale code", async t => {
  const data = await fixture(t, "reviewed change\n");
  const { page } = await readAll(data);
  const preview = await prepareSCMPullRequest(data.workspace, "c024", data.auth,
    () => ({ title: "已检查的改动", description: "针对原 develop 完成检查。" }), { draft: true, diffKey: page.diffKey });
  const args = [`--git-dir=${data.remote}`];
  const parent = data.git([...args, "rev-parse", "develop"]).trim();
  const tree = data.git([...args, "rev-parse", "develop^{tree}"]).trim();
  const advanced = data.git([...args, "-c", "user.name=Remote Test", "-c", "user.email=remote@example.invalid", "commit-tree", tree, "-p", parent, "-m", "advance develop"]).trim();
  data.git([...args, "update-ref", "refs/heads/develop", advanced, parent]);
  await assert.rejects(submitSCMProject(data.workspace, "c024", {
    changeKey: preview.changeKey, title: preview.pullRequestTitle, description: preview.pullRequestDescription,
  }, data.auth), /remote_update_required/u);
  assert.equal(data.git([...args, "branch", "--list", "feature/tester"]).trim(), "");
});

test("a different task, owner or repository cannot be treated as a changed review", async t => {
  const data = await fixture(t, "first version\n");
  let review;
  await readSCMPullRequestDiff(data.workspace, "c024", data.auth, { onProgress: value => { review = value; } });
  await writeFile(join(data.spec.projectRoot, "source.txt"), "other version\n");
  const sameScope = readSCMPullRequestDiff(data.workspace, "c024", data.auth, { review });
  await assert.rejects(sameScope, error => error instanceof SCMReviewChanged && error.phase === "first_page");
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", { ...data.auth, taskKey: "b12f" }, { review }), /pr_diff_expired/u);
  const scopeMismatch = error => error.message === "scm_pr_preview_stale" && !(error instanceof SCMReviewChanged);
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", { ...data.auth, principal: "different-owner" }, { review }), scopeMismatch);
  data.git([`--git-dir=${data.spec.repoGit}`, "config", "tugantry.scmPath", "noops/different.git"]);
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", data.auth, { review }), scopeMismatch);
});

test("file count, sensitive paths and control characters remain separate refusal reasons", async t => {
  const data = await fixture(t, "changed\n");
  const files = Array.from({ length: 100 }, (_, index) => join(data.spec.projectRoot, `file-${index}.txt`));
  await Promise.all(files.map(path => writeFile(path, "changed\n")));
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", data.auth), /pr_file_limit/u);
  await rm(files.pop());
  assert.ok((await readSCMPullRequestDiff(data.workspace, "c024", data.auth)).totalBytes > 0);
  await Promise.all(files.map(path => rm(path)));
  const sensitive = join(data.spec.projectRoot, ".env");
  await writeFile(sensitive, "TEST_VALUE=fixture\n");
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", data.auth), /sensitive_files_detected/u);
  await rm(sensitive);
  await writeFile(join(data.spec.projectRoot, "invalid\nname.txt"), "changed\n");
  await assert.rejects(readSCMPullRequestDiff(data.workspace, "c024", data.auth), /pr_paths_unsupported/u);
});
