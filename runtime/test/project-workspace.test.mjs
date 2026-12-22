import assert from "node:assert/strict";
import { execFile, execFileSync, spawn } from "node:child_process";
import { access, mkdtemp, mkdir, readFile, realpath, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { promisify } from "node:util";
const execGit = promisify(execFile);

import { archiveProjectTaskWorkspace, archivedProjectTaskSpec, scmProjectStatus, deleteArchivedProjectTaskWorkspace, deleteArchivedProjectWorkspace, employeeProjectBranch, ensureProjectFileAlias, ensureProjectTaskWorkspace, importSCMProject, parseSCMDefaultBranch, parseCodeRepositoryURL, prepareSCMPullRequest, readSCMPullRequestDiff, projectTaskSpec, pullSCMProject, resolveProjectTaskHistorySpec, restoreProjectTaskWorkspace, submitSCMProject } from "../project-workspace.mjs";

test("accepts only configured Gitea code repository origins", () => {
  const origin = "https://gitea.example.test";
  assert.deepEqual(parseCodeRepositoryURL("https://gitea.example.test/example-org/sample-app.git", origin), { provider: "gitea", origin, path: "example-org/sample-app.git" });
  assert.deepEqual(parseCodeRepositoryURL("http://gitea.example.test/example-org/sample-app.git", "http://gitea.example.test"), { provider: "gitea", origin: "http://gitea.example.test", path: "example-org/sample-app.git" });
  for (const value of ["http://gitea.example.test/example-org/repo.git", "https://evil.example/example-org/repo.git", "https://gitea.example.test/example-org/repo.git?token=x", "https://user:token@gitea.example.test/example-org/repo.git"]) assert.throws(() => parseCodeRepositoryURL(value, origin), /invalid_code_repository/);
});

test("uses and validates the SCM repository default branch", () => {
  assert.equal(parseSCMDefaultBranch("ref: refs/heads/main\tHEAD\n012345\tHEAD\n"), "main");
  assert.equal(parseSCMDefaultBranch("ref: refs/heads/release/2026.07\tHEAD\n012345\tHEAD\n"), "release/2026.07");
  for (const output of ["", "012345\tHEAD\n", "ref: refs/tags/v1\tHEAD\n", "ref: refs/heads/feature//bbt\tHEAD\n"]) {
    assert.throws(() => parseSCMDefaultBranch(output), /scm_default_branch_unavailable|invalid_scm_branch/);
  }
});

test("creates a public project id alias without exposing the internal key", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-project-files-"));
  const projectID = "0123456789abcdef0123456789abcdef";
  const alias = await ensureProjectFileAlias(workspace, "c024", projectID);
  assert.equal(alias, join(workspace, "projects", ".tugantry-browser", projectID));
  assert.equal(await realpath(alias), await realpath(join(workspace, "projects", "c024")));
  await ensureProjectFileAlias(workspace, "c024", projectID);
  await assert.rejects(() => ensureProjectFileAlias(workspace, "c024", "../escape"), /invalid_project_id/);
});

test("secondary local tenant projects remain visible through the shared File Browser root", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-project-files-root-"));
  const tenantWorkspace = join(workspace, ".tugantry", "local-users", "bob", "workspace");
  const projectID = "fedcba9876543210fedcba9876543210";
  const alias = await ensureProjectFileAlias(tenantWorkspace, "b024", projectID, workspace);
  assert.equal(alias, join(workspace, "projects", ".tugantry-browser", projectID));
  assert.equal(await realpath(alias), await realpath(join(tenantWorkspace, "projects", "b024")));
});

test("empty task history does not initialize a Git project or worktree", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-empty-task-history-"));
  const spec = await resolveProjectTaskHistorySpec(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  assert.deepEqual(spec, projectTaskSpec(workspace, "c024", "a12f"));
  await assert.rejects(() => access(spec.projectRoot), { code: "ENOENT" });
  await assert.rejects(() => access(spec.repoGit), { code: "ENOENT" });
  await assert.rejects(() => access(spec.cwd), { code: "ENOENT" });
  await assert.rejects(() => access(spec.taskRoot), { code: "ENOENT" });
});

test("task history migrates existing legacy state before reading it", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-legacy-task-history-"));
  const legacyID = "0123456789abcdef0123456789abcdef";
  const legacyRoot = join(workspace, ".tugantry", "tasks", legacyID);
  await mkdir(join(legacyRoot, "pi"), { recursive: true });
  await writeFile(join(legacyRoot, "pi", "session.jsonl"), "history\n");
  const spec = await resolveProjectTaskHistorySpec(workspace, "c024", "a12f", legacyID);
  assert.equal(await readFile(join(spec.sessionDir, "session.jsonl"), "utf8"), "history\n");
});

test("creates a visible main worktree and hidden task state", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-project-"));
  const legacyRoot = join(workspace, ".tugantry", "tasks", "a12f");
  await mkdir(join(legacyRoot, "work"), { recursive: true });
  await mkdir(join(legacyRoot, "pi"), { recursive: true });
  await writeFile(join(legacyRoot, "work", "notes.md"), "task content\n");
  await writeFile(join(legacyRoot, "pi", "session.jsonl"), "history\n");

  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  assert.deepEqual(spec, projectTaskSpec(workspace, "c024", "a12f"));
  assert.equal(execFileSync("git", ["-C", spec.projectRoot, "branch", "--show-current"], { encoding: "utf8" }).trim(), "main");
  assert.equal(execFileSync("git", ["-C", spec.cwd, "branch", "--show-current"], { encoding: "utf8" }).trim(), "task/a12f");
  assert.equal(await readFile(join(spec.cwd, "notes.md"), "utf8"), "task content\n");
  assert.equal(await readFile(join(spec.sessionDir, "session.jsonl"), "utf8"), "history\n");
  await assert.rejects(() => access(join(spec.taskRoot, "artifacts")), { code: "ENOENT" });
  await assert.rejects(() => access(join(spec.stateRoot, "artifacts")), { code: "ENOENT" });
  await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
});

test("reads SCM status from the configured employee project branch", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-project-status-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmOrigin", "https://gitea.example.test"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmPath", "example-org/sample-app.git"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmBranch", "develop"]);
  execFileSync("git", ["-C", spec.projectRoot, "branch", "-m", "feature/alice"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.projectBranch", "feature/alice"]);

  const status = await scmProjectStatus(workspace, "c024");
  assert.equal(status.connected, true);
  assert.equal(status.branch, "develop");
  assert.equal(status.projectBranch, "feature/alice");
  assert.equal(status.revision, execFileSync("git", ["-C", spec.projectRoot, "rev-parse", "HEAD"], { encoding: "utf8" }).trim());
});

test("creates a new task from the configured project branch when main no longer exists", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-project-task-branch-"));
  const first = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  execFileSync("git", ["-C", first.projectRoot, "branch", "-m", "feature/alice"]);
  execFileSync("git", ["--git-dir", first.repoGit, "config", "tugantry.projectBranch", "feature/alice"]);
  await writeFile(join(first.projectRoot, "project-branch.txt"), "configured branch\n");
  execFileSync("git", ["-C", first.projectRoot, "add", "project-branch.txt"]);
  execFileSync("git", ["-C", first.projectRoot, "-c", "user.name=TuGantry", "-c", "user.email=tugantry@example.invalid", "commit", "-m", "Update configured project branch"]);

  assert.throws(() => execFileSync("git", [`--git-dir=${first.repoGit}`, "show-ref", "--verify", "refs/heads/main"], { stdio: "ignore" }));
  const second = await ensureProjectTaskWorkspace(workspace, "c024", "b34d", "fedcba9876543210fedcba9876543210");
  assert.equal(execFileSync("git", ["-C", second.cwd, "branch", "--show-current"], { encoding: "utf8" }).trim(), "task/b34d");
  assert.equal(await readFile(join(second.cwd, "project-branch.txt"), "utf8"), "configured branch\n");
  assert.equal(
    execFileSync("git", ["-C", second.cwd, "rev-parse", "HEAD"], { encoding: "utf8" }).trim(),
    execFileSync("git", [`--git-dir=${first.repoGit}`, "rev-parse", "refs/heads/feature/alice"], { encoding: "utf8" }).trim(),
  );
});

test("keeps main as the SCM project branch fallback", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-legacy-project-status-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmOrigin", "https://gitea.example.test"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmPath", "example-org/sample-app.git"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmBranch", "develop"]);

  const status = await scmProjectStatus(workspace, "c024");
  assert.equal(status.projectBranch, "main");
  assert.equal(status.revision, execFileSync("git", ["-C", spec.projectRoot, "rev-parse", "HEAD"], { encoding: "utf8" }).trim());
});

test("accepts only domain usernames as the employee project branch", () => {
  assert.equal(employeeProjectBranch("Alice"), "feature/alice");
  for (const value of ["", " ", "-alice", "al ice", "a".repeat(65), "feature/alice", "../alice"]) {
    assert.throws(() => employeeProjectBranch(value), /invalid_domain_username/);
  }
});

test("creates a new project on the employee feature branch", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-employee-project-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef", "Alice");
  assert.equal(execFileSync("git", ["-C", spec.projectRoot, "branch", "--show-current"], { encoding: "utf8" }).trim(), "feature/alice");
  assert.equal(execFileSync("git", ["-C", spec.cwd, "branch", "--show-current"], { encoding: "utf8" }).trim(), "task/a12f");
  assert.equal(execFileSync("git", ["--git-dir", spec.repoGit, "config", "--get", "tugantry.projectBranch"], { encoding: "utf8" }).trim(), "feature/alice");
});

test("migrates a legacy main project once a trusted identity is available", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-employee-migration-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmOrigin", "https://gitea.example.test"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmPath", "example-org/sample-app.git"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmBranch", "develop"]);
  await writeFile(join(spec.projectRoot, "uncommitted.md"), "work in progress\n");

  const status = await scmProjectStatus(workspace, "c024", "alice");
  assert.equal(status.projectBranch, "feature/alice");
  assert.equal(status.revision, execFileSync("git", ["-C", spec.projectRoot, "rev-parse", "HEAD"], { encoding: "utf8" }).trim());
  assert.equal(execFileSync("git", ["-C", spec.projectRoot, "branch", "--show-current"], { encoding: "utf8" }).trim(), "feature/alice");
  assert.equal(execFileSync("git", ["-C", spec.cwd, "branch", "--show-current"], { encoding: "utf8" }).trim(), "task/a12f");
  assert.equal(execFileSync("git", ["--git-dir", spec.repoGit, "config", "--get", "tugantry.projectBranch"], { encoding: "utf8" }).trim(), "feature/alice");
  assert.equal(await readFile(join(spec.projectRoot, "uncommitted.md"), "utf8"), "work in progress\n");
  assert.ok(execFileSync("git", [`--git-dir=${spec.repoGit}`, "show-ref", "--verify", "refs/heads/main"], { encoding: "utf8" }));
  assert.equal((await scmProjectStatus(workspace, "c024", "alice")).projectBranch, "feature/alice");
});

test("refuses to take over a project branch owned by another employee", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-employee-conflict-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmOrigin", "https://gitea.example.test"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmPath", "example-org/sample-app.git"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmBranch", "develop"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.projectBranch", "feature/other"]);

  await assert.rejects(() => scmProjectStatus(workspace, "c024", "alice"), /project_default_branch_conflict/);
  assert.equal(execFileSync("git", ["-C", spec.projectRoot, "branch", "--show-current"], { encoding: "utf8" }).trim(), "main");
});

test("fails safely when the employee branch already holds different content", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-employee-diverged-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmOrigin", "https://gitea.example.test"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmPath", "example-org/sample-app.git"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmBranch", "develop"]);
  execFileSync("git", ["-C", spec.projectRoot, "branch", "feature/alice"]);
  await writeFile(join(spec.projectRoot, "other.md"), "other content\n");
  execFileSync("git", ["-C", spec.projectRoot, "add", "other.md"]);
  execFileSync("git", ["-C", spec.projectRoot, "-c", "user.name=TuGantry", "-c", "user.email=tugantry@example.invalid", "commit", "-m", "Other employee work"]);

  await assert.rejects(() => scmProjectStatus(workspace, "c024", "alice"), /project_default_branch_conflict/);
  assert.equal(execFileSync("git", ["-C", spec.projectRoot, "branch", "--show-current"], { encoding: "utf8" }).trim(), "main");
});

test("imports from develop even when a remote employee branch has additional commits", async () => {
  const remoteRoot = await mkdtemp(join(tmpdir(), "tugantry-import-remote-"));
  const remote = join(remoteRoot, "example-org", "sample-app.git");
  await mkdir(dirname(remote), { recursive: true });
  execFileSync("git", ["init", "--bare", "--initial-branch=develop", remote]);
  execFileSync("git", ["--git-dir", remote, "config", "http.receivepack", "true"]);
  const seed = await mkdtemp(join(tmpdir(), "tugantry-import-seed-"));
  execFileSync("git", ["init", "--initial-branch=develop", seed]);
  await writeFile(join(seed, "develop.md"), "develop\n");
  execFileSync("git", ["-C", seed, "add", "develop.md"]);
  execFileSync("git", ["-C", seed, "-c", "user.name=TuGantry", "-c", "user.email=tugantry@example.invalid", "commit", "-m", "Develop commit"]);
  for (let i = 0; i < 4; i++) execFileSync("git", ["-C", seed, "-c", "user.name=TuGantry", "-c", "user.email=tugantry@example.invalid", "commit", "--allow-empty", "-m", `History ${i}`]);
  execFileSync("git", ["-C", seed, "push", remote, "HEAD:refs/heads/develop"]);
  execFileSync("git", ["--git-dir", remote, "update-server-info"]);

  const server = createServer(async (req, res) => {
    const url = new URL(req.url, "http://git.local");
    const child = spawn("git", ["http-backend"], { env: {
      ...process.env, GIT_PROJECT_ROOT: remoteRoot, GIT_HTTP_EXPORT_ALL: "1",
      PATH_INFO: url.pathname, QUERY_STRING: url.search.slice(1), REQUEST_METHOD: req.method,
      CONTENT_TYPE: req.headers["content-type"] || "", CONTENT_LENGTH: req.headers["content-length"] || "",
    } });
    const chunks = [];
    child.stdout.on("data", (chunk) => chunks.push(chunk));
    child.stderr.resume();
    child.on("close", () => {
      const output = Buffer.concat(chunks), split = output.indexOf("\r\n\r\n");
      if (split < 0) { res.writeHead(500); res.end(); return; }
      for (const line of output.subarray(0, split).toString().split("\r\n")) {
        const colon = line.indexOf(":");
        if (line.startsWith("Status:")) res.statusCode = Number(line.slice(colon + 1).trim().split(" ")[0]);
        else res.setHeader(line.slice(0, colon), line.slice(colon + 1).trim());
      }
      res.end(output.subarray(split + 4));
    });
    req.pipe(child.stdin);
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const url = "https://gitea.example.test/example-org/sample-app.git";
  const auth = {
    giteaOrigin: "https://gitea.example.test",
    giteaGatewayURL: `http://127.0.0.1:${server.address().port}`, token: "t".repeat(32), principal: "p".repeat(16),
    username: "Alice", displayName: "Tester", email: "tester@example.invalid",
  };
  try {
    // Without a remote employee branch the project starts from develop.
    const firstWorkspace = await mkdtemp(join(tmpdir(), "tugantry-import-workspace-"));
    const fromDevelop = await importSCMProject(firstWorkspace, "c024", url, auth);
    assert.equal(fromDevelop.provider, "gitea");
    assert.equal(fromDevelop.branch, "develop");
    assert.equal(fromDevelop.projectBranch, "feature/alice");
    const firstSpec = projectTaskSpec(firstWorkspace, "c024", "0000");
    for (const [key, expected] of [["scmPath", "example-org/sample-app.git"], ["scmBranch", "develop"]]) {
      assert.equal(execFileSync("git", [`--git-dir=${firstSpec.repoGit}`, "config", "--get", `tugantry.${key}`], { encoding: "utf8" }).trim(), expected);
    }
    execFileSync("git", [`--git-dir=${firstSpec.repoGit}`, "config", "tugantry.giteaBranch", "legacy"]);
    assert.equal((await scmProjectStatus(firstWorkspace, "c024")).branch, "develop");
    assert.equal(execFileSync("git", ["-C", firstSpec.projectRoot, "branch", "--show-current"], { encoding: "utf8" }).trim(), "feature/alice");
    assert.equal(await readFile(join(firstSpec.projectRoot, "develop.md"), "utf8"), "develop\n");
    const count = () => Number(execFileSync("git", ["-C", firstSpec.projectRoot, "rev-list", "--count", "HEAD"], { encoding: "utf8" }).trim());
    assert.equal(count(), 1);
    assert.equal((await scmProjectStatus(firstWorkspace, "c024")).shallow, true);
    await writeFile(join(firstSpec.projectRoot, "uncommitted.txt"), "preserve me");
    await execGit("git", ["-C", firstSpec.projectRoot, "fetch", "--deepen=2", "--no-tags", "origin", "develop"]);
    assert.equal(count(), 3);
    await execGit("git", ["-C", firstSpec.projectRoot, "fetch", "--unshallow", "--no-tags", "origin", "develop"]);
    assert.equal((await scmProjectStatus(firstWorkspace, "c024")).shallow, false);
    assert.equal(count(), 5);
    await execGit("git", ["-C", firstSpec.projectRoot, "fetch", "--no-tags", "origin", "develop"]);
    assert.equal(count(), 5);
    assert.equal(await readFile(join(firstSpec.projectRoot, "uncommitted.txt"), "utf8"), "preserve me");
    assert.throws(() => execFileSync("git", [`--git-dir=${firstSpec.repoGit}`, "show-ref", "--verify", "refs/heads/main"], { stdio: "ignore" }));

    execFileSync("git", ["-C", seed, "switch", "-c", "feature/alice"]);
    await writeFile(join(seed, "personal.md"), "personal\n");
    execFileSync("git", ["-C", seed, "add", "personal.md"]);
    execFileSync("git", ["-C", seed, "-c", "user.name=TuGantry", "-c", "user.email=tugantry@example.invalid", "commit", "-m", "Personal commit"]);
    execFileSync("git", ["-C", seed, "push", remote, "HEAD:refs/heads/feature/alice"]);
    execFileSync("git", ["--git-dir", remote, "update-server-info"]);

    // A remote employee branch must neither seed this project nor be modified.
    const workspace = await mkdtemp(join(tmpdir(), "tugantry-import-workspace-"));
    const imported = await importSCMProject(workspace, "c024", url, auth);
    assert.equal(imported.provider, "gitea");
    assert.equal(imported.branch, "develop");
    assert.equal(imported.projectBranch, "feature/alice");
    const spec = projectTaskSpec(workspace, "c024", "0000");
    assert.equal(execFileSync("git", ["-C", spec.projectRoot, "branch", "--show-current"], { encoding: "utf8" }).trim(), "feature/alice");
    assert.equal(await readFile(join(spec.projectRoot, "develop.md"), "utf8"), "develop\n");
    await assert.rejects(() => access(join(spec.projectRoot, "personal.md")), { code: "ENOENT" });
    assert.equal(imported.revision, execFileSync("git", [`--git-dir=${spec.repoGit}`, "rev-parse", "refs/remotes/origin/develop"], { encoding: "utf8" }).trim());
    assert.notEqual(imported.revision, execFileSync("git", [`--git-dir=${remote}`, "rev-parse", "refs/heads/feature/alice"], { encoding: "utf8" }).trim());
    assert.equal(execFileSync("git", [`--git-dir=${spec.repoGit}`, "config", "--get", "tugantry.projectBranch"], { encoding: "utf8" }).trim(), "feature/alice");
    assert.throws(() => execFileSync("git", [`--git-dir=${spec.repoGit}`, "show-ref", "--verify", "refs/heads/main"], { stdio: "ignore" }));

    const task = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
    const taskHead = execFileSync("git", ["-C", task.cwd, "rev-parse", "HEAD"], { encoding: "utf8" }).trim();
    execFileSync("git", ["-C", seed, "push", remote, "HEAD:refs/heads/develop"]);
    assert.equal((await pullSCMProject(workspace, "c024", auth)).shallow, true);
    assert.equal(await readFile(join(spec.projectRoot, "personal.md"), "utf8"), "personal\n");
    await writeFile(join(spec.projectRoot, "change.md"), "shallow PR change\n");
    const evidence = await readSCMPullRequestDiff(workspace, "c024", auth);
    assert.match(evidence.patch, /\+shallow PR change/);
    assert.equal(evidence.changeKey, undefined);
    const preview = await prepareSCMPullRequest(workspace, "c024", auth, async (context) => {
      assert.equal(context.diffKey, evidence.diffKey);
      assert.match(context.nameStatus, /change.md/);
      return { title: "Shallow change", description: "A change from a shallow repository" };
    });
    for (const overrides of [{title:"Another title"}, {description:"Another body"}, {changeKey:evidence.diffKey}]) {
      await assert.rejects(submitSCMProject(workspace, "c024", {changeKey:preview.changeKey,title:preview.pullRequestTitle,description:preview.pullRequestDescription,...overrides},auth), /pr_preview_stale/);
    }
    const submitted = await submitSCMProject(workspace, "c024", { changeKey: preview.changeKey, title: preview.pullRequestTitle, description: preview.pullRequestDescription }, auth);
    assert.equal(submitted.shallow, true);
    assert.equal(execFileSync("git", ["--git-dir", remote, "rev-parse", "refs/heads/feature/alice"], { encoding: "utf8" }).trim(), submitted.revision);
    // Rewritten develop points behind the shallow boundary: not a merge conflict.
    const root = execFileSync("git", ["-C", seed, "rev-list", "--max-parents=0", "HEAD"], { encoding: "utf8" }).trim();
    execFileSync("git", ["--git-dir", remote, "update-ref", "refs/heads/develop", root]);
    const headBefore = execFileSync("git", ["-C", spec.projectRoot, "rev-parse", "HEAD"], { encoding: "utf8" }).trim();
    await assert.rejects(() => pullSCMProject(workspace, "c024", auth), /scm_history_required/);
    await assert.rejects(() => prepareSCMPullRequest(workspace, "c024", auth, async () => { throw new Error("must not generate preview"); }), /scm_history_required/);
    assert.equal(execFileSync("git", ["-C", spec.projectRoot, "rev-parse", "HEAD"], { encoding: "utf8" }).trim(), headBefore);
    await execGit("git", ["-C", task.cwd, "fetch", "--unshallow", "--no-tags", "origin", "develop"]);
    assert.equal((await pullSCMProject(workspace, "c024", auth)).shallow, false);
    assert.equal(execFileSync("git", ["-C", task.cwd, "rev-parse", "HEAD"], { encoding: "utf8" }).trim(), taskHead);
    assert.equal(execFileSync("git", ["-C", task.cwd, "rev-list", "--count", "HEAD"], { encoding: "utf8" }).trim(), "5");

    // Import is owner-bound: a missing verified identity can never pick a branch.
    const withoutIdentity = await mkdtemp(join(tmpdir(), "tugantry-import-identityless-"));
    await assert.rejects(() => importSCMProject(withoutIdentity, "c024", url, { ...auth, username: "" }), /invalid_domain_username/);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
});

test("switches to an existing employee branch at the same revision", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-employee-same-revision-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmOrigin", "https://gitea.example.test"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmPath", "example-org/sample-app.git"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmBranch", "develop"]);
  execFileSync("git", ["-C", spec.projectRoot, "branch", "feature/alice"]);

  const status = await scmProjectStatus(workspace, "c024", "alice");
  assert.equal(status.projectBranch, "feature/alice");
  assert.equal(execFileSync("git", ["-C", spec.projectRoot, "branch", "--show-current"], { encoding: "utf8" }).trim(), "feature/alice");
  assert.ok(execFileSync("git", [`--git-dir=${spec.repoGit}`, "show-ref", "--verify", "refs/heads/main"], { encoding: "utf8" }));
});

test("gitea flow pulls and prepares from the project branch instead of a stale task worktree", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-agent-scm-project-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  execFileSync("git", ["-C", spec.projectRoot, "branch", "-m", "feature/alice"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.projectBranch", "feature/alice"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmOrigin", "https://gitea.example.test"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmPath", "example-org/sample-app.git"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.scmBranch", "develop"]);
  execFileSync("git", ["--git-dir", spec.repoGit, "config", "tugantry.repositoryProvider", "gitea"]);
  await mkdir(join(spec.projectRoot, "frontend"), { recursive: true });
  await writeFile(join(spec.projectRoot, "frontend", "app.css"), "body { color: green; }\n");
  execFileSync("git", ["-C", spec.projectRoot, "add", "frontend/app.css"]);
  execFileSync("git", ["-C", spec.projectRoot, "-c", "user.name=TuGantry", "-c", "user.email=tugantry@example.invalid", "commit", "-m", "Add frontend style"]);

  const remote = join(await mkdtemp(join(tmpdir(), "tugantry-agent-scm-remote-")), "repository.git");
  execFileSync("git", ["init", "--bare", "--initial-branch=develop", remote]);
  execFileSync("git", ["--git-dir", spec.repoGit, "remote", "add", "origin", remote]);
  execFileSync("git", ["--git-dir", spec.repoGit, "push", "origin", "refs/heads/task/a12f:refs/heads/develop"]);
  const upstream = await mkdtemp(join(tmpdir(), "tugantry-agent-scm-upstream-"));
  execFileSync("git", ["clone", "--branch", "develop", remote, upstream]);
  await mkdir(join(upstream, "runtime"), { recursive: true });
  await writeFile(join(upstream, "runtime", "git-credential-tugantry.mjs"), "export const helper = true;\n");
  execFileSync("git", ["-C", upstream, "add", "runtime/git-credential-tugantry.mjs"]);
  execFileSync("git", ["-C", upstream, "-c", "user.name=Upstream", "-c", "user.email=upstream@example.invalid", "commit", "-m", "Add credential helper"]);
  execFileSync("git", ["-C", upstream, "push", "origin", "develop"]);

  const auth = { token: "t".repeat(32), principal: "employee-resource", username: "alice", displayName: "Tester" };
  const generate = async (context) => {
    assert.match(context.nameStatus, /frontend\/app\.css/u);
    assert.doesNotMatch(context.nameStatus, /git-credential-tugantry/u);
    return { title: "Add frontend style", description: "## Summary\n\nUpdate the project style." };
  };
  await assert.rejects(
    () => prepareSCMPullRequest(workspace, "c024", auth, generate, spec.cwd),
    /scm_remote_update_required/,
  );
  const pulled = await pullSCMProject(workspace, "c024", auth);
  assert.equal(pulled.projectBranch, "feature/alice");
  const prepared = await prepareSCMPullRequest(workspace, "c024", auth, generate, spec.cwd);
  assert.equal(new URL(prepared.repositoryURL).hostname, "gitea.example.test");
  assert.equal(prepared.sourceBranch, "feature/alice");
  assert.equal(prepared.targetBranch, "develop");
  const evidence = await readSCMPullRequestDiff(workspace, "c024", auth);
  assert.match(evidence.patch, /\+body \{ color: green;/);
  for (const overrides of [{title:"Different title"}, {description:"Different body"}, {changeKey:evidence.diffKey}]) {
    await assert.rejects(submitSCMProject(workspace, "c024", {changeKey:prepared.changeKey,title:prepared.pullRequestTitle,description:prepared.pullRequestDescription,...overrides},auth), /pr_preview_stale/);
  }
  const submitted = await submitSCMProject(workspace, "c024", {
    changeKey: prepared.changeKey,
    title: prepared.pullRequestTitle,
    description: prepared.pullRequestDescription,
  }, auth, spec.cwd);
  assert.equal(submitted.sourceBranch, "feature/alice");
  assert.equal(
    execFileSync("git", ["--git-dir", remote, "rev-parse", "refs/heads/feature/alice"], { encoding: "utf8" }).trim(),
    execFileSync("git", ["--git-dir", spec.repoGit, "rev-parse", "refs/heads/feature/alice"], { encoding: "utf8" }).trim(),
  );
  assert.equal(execFileSync("git", ["-C", spec.cwd, "branch", "--show-current"], { encoding: "utf8" }).trim(), "task/a12f");
});

test("serializes concurrent first access to one project", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-project-race-"));
  const [first, second] = await Promise.all([
    ensureProjectTaskWorkspace(workspace, "d931", "001a", "11111111111111111111111111111111"),
    ensureProjectTaskWorkspace(workspace, "d931", "002b", "22222222222222222222222222222222"),
  ]);
  assert.equal(execFileSync("git", ["-C", first.projectRoot, "branch", "--show-current"], { encoding: "utf8" }).trim(), "main");
  assert.equal(execFileSync("git", ["-C", first.cwd, "branch", "--show-current"], { encoding: "utf8" }).trim(), "task/001a");
  assert.equal(execFileSync("git", ["-C", second.cwd, "branch", "--show-current"], { encoding: "utf8" }).trim(), "task/002b");
});

test("archives and restores task worktree and persistent state", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-project-archive-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  await writeFile(join(spec.cwd, "notes.md"), "task content\n");
  await writeFile(join(spec.sessionDir, "session.jsonl"), "history\n");

  const archived = await archiveProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  assert.deepEqual(archived, archivedProjectTaskSpec(workspace, "c024", "a12f"));
  await assert.rejects(() => access(spec.cwd), { code: "ENOENT" });
  await assert.rejects(() => access(spec.taskRoot), { code: "ENOENT" });
  assert.equal(await readFile(join(archived.archiveCwd, "notes.md"), "utf8"), "task content\n");
  assert.equal(await readFile(join(archived.archiveTaskRoot, "pi", "session.jsonl"), "utf8"), "history\n");

  await restoreProjectTaskWorkspace(workspace, "c024", "a12f");
  assert.equal(await readFile(join(spec.cwd, "notes.md"), "utf8"), "task content\n");
  assert.equal(await readFile(join(spec.sessionDir, "session.jsonl"), "utf8"), "history\n");
  assert.equal(execFileSync("git", ["-C", spec.cwd, "branch", "--show-current"], { encoding: "utf8" }).trim(), "task/a12f");
  await assert.rejects(() => access(archived.archiveRoot), { code: "ENOENT" });
});

test("permanently deletes archived task files and git branch", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-project-archive-delete-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  const archived = await archiveProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");

  await deleteArchivedProjectTaskWorkspace(workspace, "c024", "a12f");

  await assert.rejects(() => access(archived.archiveRoot), { code: "ENOENT" });
  assert.throws(() => execFileSync("git", [`--git-dir=${spec.repoGit}`, "show-ref", "--verify", "refs/heads/task/a12f"], { stdio: "ignore" }));
  await assert.rejects(() => deleteArchivedProjectTaskWorkspace(workspace, "c024", "a12f"), /task_archive_not_found/);
});

test("permanently deletes archived project roots and file browser alias", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-project-delete-"));
  const projectID = "3".repeat(32);
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f", "0123456789abcdef0123456789abcdef");
  const alias = await ensureProjectFileAlias(workspace, "c024", projectID);

  await deleteArchivedProjectWorkspace(workspace, "c024", projectID);

  await assert.rejects(() => access(spec.projectRoot), { code: "ENOENT" });
  await assert.rejects(() => access(spec.stateRoot), { code: "ENOENT" });
  await assert.rejects(() => access(alias), { code: "ENOENT" });
});

test("startup restores Gitea provider and repairs mislabeled active and archived projects", async () => {
  const { NavigationStore } = await import("../navigation-store.mjs");
  const { reconcileProjectRepositories } = await import("../project-workspace.mjs");
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-provider-recovery-"));
  const store = await NavigationStore.open(workspace);
  const projects = [];
  for (const name of ["gitea-active", "gitea-archived"]) {
    const project = store.createProject(name);
    const task = store.createTask(project.id, "task");
    const spec = await ensureProjectTaskWorkspace(workspace, project.key, task.key, task.id);
    for (const [key, value] of Object.entries({ repositoryProvider: "gitea", scmOrigin: "https://gitea.example.test", scmPath: "example-org/sample-app.git", scmBranch: "develop" })) {
      execFileSync("git", ["--git-dir", spec.repoGit, "config", `tugantry.${key}`, value]);
    }
    store.setProjectSCMConnected(project.id, false);
    projects.push(project);
  }
  store.archiveProject(projects[1].id);
  store.createProject("plain project");
  for (let restart = 0; restart < 2; restart++) {
    await reconcileProjectRepositories(workspace, store);
    const all = [...store.list(), ...store.archivedProjects()];
    for (const project of projects) {
      const row = all.find((item) => item.id === project.id);
      assert.equal(row.repositoryProvider, "gitea");
      assert.equal(row.hasBBT2Repository, false);
    }
    assert.equal(all.find((item) => item.name === "plain project").hasBBT2Repository, false);
    assert.equal(all.find((item) => item.name === "plain project").repositoryProvider, "");
  }
  store.close();
});

for (const archived of [false, true]) test(`migration preserves ${archived ? 'archived' : 'active'} task branch and files`, async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-preserve-branch-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f");
  const git = (...args) => execFileSync("git", args, { encoding: "utf8" }).trim();
  git("-C", spec.cwd, "switch", "-c", "develop");
  await writeFile(join(spec.cwd, "draft.md"), "task draft\n");
  const revision = git("-C", spec.cwd, "rev-parse", "HEAD");
  let cwd = spec.cwd;
  if (archived) {
    await archiveProjectTaskWorkspace(workspace, "c024", "a12f");
    cwd = archivedProjectTaskSpec(workspace, "c024", "a12f").archiveCwd;
  }
  await writeFile(join(spec.projectRoot, "staged.md"), "project staged\n");
  git("-C", spec.projectRoot, "add", "staged.md");
  const index = git("-C", spec.projectRoot, "write-tree");
  await ensureProjectTaskWorkspace(workspace, "c024", "b234", undefined, "alice");
  await ensureProjectTaskWorkspace(workspace, "c024", "b234", undefined, "alice");
  assert.equal(git("-C", cwd, "branch", "--show-current"), "develop");
  assert.equal(git("-C", cwd, "rev-parse", "HEAD"), revision);
  assert.equal(await readFile(join(cwd, "draft.md"), "utf8"), "task draft\n");
  assert.equal(git("-C", spec.projectRoot, "write-tree"), index);
  assert.equal(git("-C", spec.projectRoot, "branch", "--show-current"), "feature/alice");
});

test("an occupied employee branch fails without switching the other task", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-occupied-branch-"));
  const spec = await ensureProjectTaskWorkspace(workspace, "c024", "a12f");
  const git = (...args) => execFileSync("git", args, { encoding: "utf8" }).trim();
  git("-C", spec.cwd, "switch", "-c", "feature/alice");
  const before = git(`--git-dir=${spec.repoGit}`, "show-ref");
  await assert.rejects(() => ensureProjectTaskWorkspace(workspace, "c024", "b234", undefined, "alice"), /project_default_branch_conflict/);
  assert.equal(git(`--git-dir=${spec.repoGit}`, "show-ref"), before);
  assert.equal(git("-C", spec.cwd, "branch", "--show-current"), "feature/alice");
  assert.equal(git("-C", spec.projectRoot, "branch", "--show-current"), "main");
  assert.throws(() => git(`--git-dir=${spec.repoGit}`, "config", "--get", "tugantry.projectBranch"));
});
