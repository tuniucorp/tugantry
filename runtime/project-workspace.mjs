import { createHash, createHmac, randomBytes } from "node:crypto";
import { readFileSync } from "node:fs";
import { cp, lstat, mkdir, readlink, readdir, rename, rm, rmdir, symlink, writeFile } from "node:fs/promises";
import { spawn } from "node:child_process";
import { dirname, join, relative } from "node:path";

import { hasSensitivePullRequestFiles, pullRequestChangeKey } from "./scm-pull-request.mjs";
import { createDiffSnapshot, pullRequestPageBytes, readDiffPage, readModelDiff, validateDiffSnapshot } from "./scm-diff-snapshot.mjs";
import { log, validDomainUsername } from "./structured-log.mjs";
import { cleanArchivedTaskCaches } from "./archive-cache.mjs";
import { legacyTaskSpec, migrateLegacyTaskDirectory, resolveTaskHistorySpec, taskSpec } from "./task-directory.mjs";

// A restart invalidates pending previews; no signing key is stored in the workspace.
const previewSecret = randomBytes(32);
function previewKey(version, title, description) {
  return createHmac("sha256", previewSecret).update(JSON.stringify([version.scope, version.diffKey, title, description])).digest("hex");
}
const shortKeyPattern = /^[a-f0-9]{4}$/;
const publicIDPattern = /^[a-f0-9]{32}$/;
const workspaceOperations = new Map();
const scmDiffSnapshots = new Map();
const giteaPathPattern = /^([A-Za-z0-9][A-Za-z0-9._-]{0,127})\/([A-Za-z0-9][A-Za-z0-9._-]{0,127})\.git$/;
const branchPattern = /^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$/;
const employeeBranchPattern = /^feature\/[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/u;
const legacyProjectBranches = ["develop", "main"];

// The employee feature branch is the project authority. It may only come from a
// Backend-verified domain username, never from the browser or the project worktree.
export function employeeProjectBranch(domainUsername) {
  if (!validDomainUsername(domainUsername)) throw new Error("invalid_domain_username");
  return `feature/${String(domainUsername).toLowerCase()}`;
}

export function projectTaskSpec(workspace, projectKey, taskKey) {
  if (!shortKeyPattern.test(projectKey)) throw new Error("invalid_project_key");
  if (!shortKeyPattern.test(taskKey)) throw new Error("invalid_task_key");
  const projectRoot = join(workspace, "projects", projectKey);
  const stateRoot = join(workspace, ".tugantry", "projects", projectKey);
  return {
    projectRoot,
    stateRoot,
    repoGit: join(stateRoot, "repo.git"),
    cwd: join(stateRoot, "worktrees", taskKey),
    taskRoot: join(stateRoot, "tasks", taskKey),
    sessionDir: join(stateRoot, "tasks", taskKey, "pi"),
    codexDir: join(stateRoot, "tasks", taskKey, "codex"),
    uploadsDir: join(stateRoot, "tasks", taskKey, "uploads"),
  };
}

export function archivedProjectTaskSpec(workspace, projectKey, taskKey) {
  const spec = projectTaskSpec(workspace, projectKey, taskKey);
  const archiveRoot = join(spec.stateRoot, "archive", "tasks", taskKey);
  return { ...spec, archiveRoot, archiveCwd: join(archiveRoot, "worktree"), archiveTaskRoot: join(archiveRoot, "state") };
}

export async function ensureProjectTaskWorkspace(workspace, projectKey, taskKey, legacyTaskID, domainUsername) {
  const spec = projectTaskSpec(workspace, projectKey, taskKey);
  return serialize(`project:${spec.stateRoot}`, async () => {
    const projectBranch = await ensureProject(spec, domainUsername);
    const materialized = await isDirectory(spec.cwd) && await isDirectory(spec.sessionDir);
    const legacy = materialized ? taskSpec(workspace, taskKey) : await migrateLegacyTaskDirectory(workspace, taskKey, legacyTaskID);
    await mkdir(spec.taskRoot, { recursive: true });
    await moveDirectoryIfPresent(legacy.sessionDir, spec.sessionDir);
    await Promise.all([mkdir(spec.sessionDir, { recursive: true }), mkdir(spec.uploadsDir, { recursive: true })]);
    if (!(await isDirectory(spec.cwd))) {
      const migrationRoot = join(spec.stateRoot, "tmp", `migrate-${taskKey}`);
      if (await isDirectory(legacy.cwd)) {
        await mkdir(join(spec.stateRoot, "tmp"), { recursive: true });
        await rename(legacy.cwd, migrationRoot);
      }
      const branch = `task/${taskKey}`;
      const branchExists = (await git([`--git-dir=${spec.repoGit}`, "show-ref", "--verify", "--quiet", `refs/heads/${branch}`], { allowExit: [0, 1] })).code === 0;
      const args = [`--git-dir=${spec.repoGit}`, "worktree", "add"];
      if (!branchExists) args.push("-b", branch);
      args.push(spec.cwd, branchExists ? branch : projectBranch);
      await git(args);
      if (await isDirectory(migrationRoot)) {
        for (const name of await readdir(migrationRoot)) await cp(join(migrationRoot, name), join(spec.cwd, name), { recursive: true, errorOnExist: true, force: false });
        await rm(migrationRoot, { recursive: true });
      }
    }
    await removeIfEmpty(join(spec.taskRoot, "artifacts"));
    await removeIfEmpty(join(spec.stateRoot, "artifacts"));
    await removeIfEmpty(legacy.root);
    return spec;
  });
}

export function configuredGiteaOrigin(value = process.env.TUGANTRY_GITEA_URL || "") {
  const raw = String(value || "").trim().replace(/\/+$/u, "");
  if (!raw) return "";
  try {
    const parsed = new URL(raw);
    if (!["https:", "http:"].includes(parsed.protocol) || parsed.username || parsed.password || parsed.search || parsed.hash) return "";
    return raw;
  } catch { return ""; }
}

export function parseCodeRepositoryURL(value, configuredOrigin = configuredGiteaOrigin()) {
  let parsed;
  try { parsed = new URL(String(value || "")); } catch { throw new Error("invalid_code_repository"); }
  if (!["https:", "http:"].includes(parsed.protocol) || parsed.username || parsed.password || parsed.search || parsed.hash) {
    throw new Error("invalid_code_repository");
  }
  const base = configuredGiteaOrigin(configuredOrigin);
  if (base) {
    const expected = new URL(base);
    if (parsed.origin !== expected.origin) throw new Error("invalid_code_repository");
    const prefix = expected.pathname.replace(/\/+$/u, "");
    const rawPath = parsed.pathname.replace(/\/+$/u, "");
    if (prefix && !rawPath.startsWith(`${prefix}/`)) throw new Error("invalid_code_repository");
    const path = (prefix ? rawPath.slice(prefix.length) : rawPath).replace(/^\/+/u, "");
    if (!giteaPathPattern.test(path)) throw new Error("invalid_code_repository");
    return { provider: "gitea", origin: base, path };
  }
  if (parsed.protocol !== "https:") throw new Error("invalid_code_repository");
  const path = parsed.pathname.replace(/^\/+|\/+$/gu, "");
  if (!giteaPathPattern.test(path)) throw new Error("invalid_code_repository");
  return { provider: "gitea", origin: parsed.origin, path };
}

function validSCMBranch(value) {
  value = String(value || "");
  const components = value.split("/");
  if (!branchPattern.test(value) || value.includes("..") || value.includes("//") || value.endsWith(".") || value.endsWith("/") ||
      components.some((component) => component.startsWith(".") || component.endsWith(".lock"))) throw new Error("invalid_scm_branch");
  return value;
}

async function configuredProjectBranch(spec, domainUsername) {
  const configured = (await git(
    [`--git-dir=${spec.repoGit}`, "config", "--get", "tugantry.projectBranch"],
    { allowExit: [0, 1] },
  )).stdout.trim();
  if (!domainUsername) {
    // Read-only paths (status, reconciliation) keep the configured branch or the
    // legacy project worktree branch; a trusted identity is required to migrate.
    if (configured) return validSCMBranch(configured);
    const current = await projectWorktreeBranch(spec);
    return validSCMBranch(current || "main");
  }
  const desired = employeeProjectBranch(domainUsername);
  if (configured && configured !== desired) {
    if (employeeBranchPattern.test(configured)) throw new Error("project_default_branch_conflict");
    validSCMBranch(configured);
  }
  return desired;
}

async function projectWorktreeBranch(spec) {
  if (!(await isDirectory(spec.projectRoot))) return "";
  const current = (await git(["-C", spec.projectRoot, "branch", "--show-current"], { allowExit: [0, 1] })).stdout.trim();
  return current.startsWith("task/") ? "" : current;
}

async function projectBranchExists(spec, branch) {
  return (await git(
    [`--git-dir=${spec.repoGit}`, "show-ref", "--verify", "--quiet", `refs/heads/${branch}`],
    { allowExit: [0, 1] },
  )).code === 0;
}

// Migrate only the project worktree. Keep all legacy refs and never switch another
// task's worktree, even when its commit happens to match the project commit.
async function ensureProjectDefaultBranch(spec, domainUsername) {
  const projectBranch = await configuredProjectBranch(spec, domainUsername);
  if (!domainUsername) return projectBranch;
  const projectRootExists = await isDirectory(spec.projectRoot);
  const current = projectRootExists ? await projectWorktreeBranch(spec) : "";
  const desiredExists = await projectBranchExists(spec, projectBranch);
  if (projectRootExists && current !== projectBranch && !legacyProjectBranches.includes(current)) {
    throw new Error("project_default_branch_conflict");
  }
  if (!projectRootExists || current !== projectBranch) {
    // Refuse an occupied destination before changing any ref or configuration.
    const listing = (await git([`--git-dir=${spec.repoGit}`, "worktree", "list", "--porcelain", "-z"])).stdout;
    if (listing.split("\0").includes(`branch refs/heads/${projectBranch}`)) {
      throw new Error("project_default_branch_conflict");
    }
    let source = current;
    if (!source && !desiredExists) {
      const candidates = [];
      for (const branch of legacyProjectBranches) {
        if (await projectBranchExists(spec, branch)) candidates.push(branch);
      }
      if (!candidates.length) throw new Error("project_default_branch_unavailable");
      const revisions = await Promise.all(candidates.map(async (branch) =>
        (await git([`--git-dir=${spec.repoGit}`, "rev-parse", `refs/heads/${branch}`])).stdout.trim()));
      if (new Set(revisions).size !== 1) throw new Error("project_default_branch_conflict");
      source = candidates[0];
    }
    if (source && desiredExists) {
      const revisions = await Promise.all([source, projectBranch].map(async (branch) =>
        (await git([`--git-dir=${spec.repoGit}`, "rev-parse", `refs/heads/${branch}`])).stdout.trim()));
      if (revisions[0] !== revisions[1]) throw new Error("project_default_branch_conflict");
    }
    if (!desiredExists) {
      await git([`--git-dir=${spec.repoGit}`, "branch", projectBranch, `refs/heads/${source}`]);
    }
    if (projectRootExists) await git(["-C", spec.projectRoot, "switch", projectBranch]);
  }
  const currentConfig = (await git(
    [`--git-dir=${spec.repoGit}`, "config", "--get", "tugantry.projectBranch"],
    { allowExit: [0, 1] },
  )).stdout.trim();
  if (currentConfig !== projectBranch) {
    await git([`--git-dir=${spec.repoGit}`, "config", "tugantry.projectBranch", projectBranch]);
  }
  const desiredHead = `refs/heads/${projectBranch}`;
  const currentHead = (await git(
    [`--git-dir=${spec.repoGit}`, "symbolic-ref", "HEAD"],
    { allowExit: [0, 1, 128] },
  )).stdout.trim();
  if (currentHead !== desiredHead) {
    await git([`--git-dir=${spec.repoGit}`, "symbolic-ref", "HEAD", desiredHead]);
  }
  return projectBranch;
}

export function parseSCMDefaultBranch(output) {
  const match = /^ref: refs\/heads\/([^\t\r\n]+)\tHEAD$/mu.exec(String(output || ""));
  if (!match) throw new Error("scm_default_branch_unavailable");
  return validSCMBranch(match[1]);
}

export async function importSCMProject(workspace, projectKey, repositoryURL, auth) {
  const spec = projectTaskSpec(workspace, projectKey, "0000");
  const repository = parseCodeRepositoryURL(repositoryURL, auth?.giteaOrigin || configuredGiteaOrigin());
  const repositoryPath = repository.path;
  const projectBranch = employeeProjectBranch(auth?.username);
  return serialize(`project:${spec.stateRoot}`, async () => {
    if (await isDirectory(spec.stateRoot) || await isDirectory(spec.projectRoot)) throw new Error("project_already_initialized");
    await Promise.all([
      mkdir(join(spec.stateRoot, "worktrees"), { recursive: true }),
      mkdir(join(spec.stateRoot, "tasks"), { recursive: true }),
      mkdir(join(spec.stateRoot, "tmp"), { recursive: true }),
      mkdir(dirname(spec.projectRoot), { recursive: true }),
    ]);
    try {
      await git(["init", "--bare", `--initial-branch=${projectBranch}`, spec.repoGit]);
      const remote = codeGatewayRepository(auth, repositoryPath);
      await git([`--git-dir=${spec.repoGit}`, "remote", "add", "origin", remote]);
      await git([`--git-dir=${spec.repoGit}`, "config", "tugantry.scmPath", repositoryPath]);
      await git([`--git-dir=${spec.repoGit}`, "config", "tugantry.scmOrigin", repository.origin]);
      await git([`--git-dir=${spec.repoGit}`, "config", "tugantry.repositoryProvider", "gitea"]);
      await git([`--git-dir=${spec.repoGit}`, "config", "tugantry.giteaPath", repositoryPath]);
      const branch = "develop";
      await git([...scmGitAuth(auth), `--git-dir=${spec.repoGit}`, "ls-remote", "--exit-code", "origin", `refs/heads/${branch}`]);
      await git([`--git-dir=${spec.repoGit}`, "config", "tugantry.scmBranch", branch]);
      // New projects always start from the integration branch, never a remote personal branch.
      const initialBranch = branch;
      await git([...scmGitAuth(auth), `--git-dir=${spec.repoGit}`, "fetch", "--depth=1", "--no-tags", "origin", `+refs/heads/${initialBranch}:refs/remotes/origin/${initialBranch}`]);
      await git([`--git-dir=${spec.repoGit}`, "config", "tugantry.projectBranch", projectBranch]);
      await git([`--git-dir=${spec.repoGit}`, "update-ref", `refs/heads/${projectBranch}`, `refs/remotes/origin/${initialBranch}`]);
      await git([`--git-dir=${spec.repoGit}`, "symbolic-ref", "HEAD", `refs/heads/${projectBranch}`]);
      await git([`--git-dir=${spec.repoGit}`, "worktree", "add", spec.projectRoot, projectBranch]);
      const revision = (await git([`--git-dir=${spec.repoGit}`, "rev-parse", `refs/heads/${projectBranch}`])).stdout.trim();
      return { connected: true, provider: "gitea", repositoryURL: `${repository.origin}/${repositoryPath}`, branch, projectBranch, revision };
    } catch (error) {
      await rm(spec.projectRoot, { recursive: true, force: true });
      await rm(spec.stateRoot, { recursive: true, force: true });
      throw error;
    }
  });
}

export async function scmProjectStatus(workspace, projectKey, domainUsername) {
  const spec = projectTaskSpec(workspace, projectKey, "0000");
  if (!(await isDirectory(spec.repoGit))) return { connected: false };
  return serialize(`project:${spec.stateRoot}`, () => readSCMProjectStatus(spec, domainUsername));
}

async function scmConfig(spec, key, legacyKey) {
  const current = (await git([`--git-dir=${spec.repoGit}`, "config", "--get", `tugantry.${key}`], { allowExit: [0, 1] })).stdout.trim();
  return current || (legacyKey ? (await git([`--git-dir=${spec.repoGit}`, "config", "--get", `tugantry.${legacyKey}`], { allowExit: [0, 1] })).stdout.trim() : "");
}

async function readSCMProjectStatus(spec, domainUsername) {
  const path = await scmConfig(spec, "scmPath", "giteaPath");
  const branch = await scmConfig(spec, "scmBranch", "giteaBranch");
  const origin = configuredGiteaOrigin(await scmConfig(spec, "scmOrigin")) || configuredGiteaOrigin();
  const provider = (await git([`--git-dir=${spec.repoGit}`, "config", "--get", "tugantry.repositoryProvider"], { allowExit: [0, 1] })).stdout.trim() || "gitea";
  const validPath = provider === "gitea" && giteaPathPattern.test(path);
  if (!path || !validPath || !branch || !origin) return { connected: false };
  const projectBranch = await ensureProjectDefaultBranch(spec, domainUsername);
  const revisionResult = await git(
    [`--git-dir=${spec.repoGit}`, "rev-parse", "--verify", `refs/heads/${projectBranch}^{commit}`],
    { allowExit: [0, 1, 128] },
  );
  const revision = revisionResult.stdout.trim();
  if (revisionResult.code !== 0 || !/^[a-f0-9]{40}(?:[a-f0-9]{24})?$/u.test(revision)) throw new Error("scm_project_unavailable");
  return { connected: true, provider, repositoryURL: `${origin}/${path}`, branch, projectBranch, revision, shallow: await isShallowProject(spec) };
}

async function isShallowProject(spec) {
  return (await git([`--git-dir=${spec.repoGit}`, "rev-parse", "--is-shallow-repository"])).stdout.trim() === "true";
}

async function requireSCMMergeBase(spec, remoteRef, projectBranch) {
  const result = await git([`--git-dir=${spec.repoGit}`, "merge-base", remoteRef, `refs/heads/${projectBranch}`], { allowExit: [0, 1] });
  if (result.code !== 0 && await isShallowProject(spec)) throw new Error("scm_history_required");
}

// Reconcile every project, including old rows incorrectly marked as BBT2.
export async function reconcileProjectRepositories(workspace, navigation) {
  for (const project of [...navigation.list(), ...navigation.archivedProjects()]) {
    try {
      const status = await scmProjectStatus(workspace, project.key);
      if (status.connected) navigation.setProjectSCMConnected(project.id, true, status.provider);
    } catch {
      // One damaged repository must not prevent other projects from loading.
    }
  }
}

export async function configureSCMGitCredential(workspace, projectKey) {
  const spec = projectTaskSpec(workspace, projectKey, "0000");
  const status = await scmProjectStatus(workspace, projectKey);
  if (!status.connected) return false;
  await git([`--git-dir=${spec.repoGit}`, "config", "tugantry.scmBranch", "develop"]);
  await git([`--git-dir=${spec.repoGit}`, "config", "credential.helper", "tugantry"]);
  await git([`--git-dir=${spec.repoGit}`, "config", "credential.useHttpPath", "true"]);
  return true;
}

export async function pullSCMProject(workspace, projectKey, auth) {
  const spec = projectTaskSpec(workspace, projectKey, "0000");
  return serialize(`project:${spec.stateRoot}`, async () => {
    const status = await readSCMProjectStatus(spec, auth?.username);
    if (!status.connected) throw new Error("scm_project_not_connected");
    await git([...scmGitAuth(auth), `--git-dir=${spec.repoGit}`, "fetch", "--no-tags", "origin", `+refs/heads/${status.branch}:refs/remotes/origin/${status.branch}`]);
    await requireSCMMergeBase(spec, `refs/remotes/origin/${status.branch}`, status.projectBranch);
    const merge = await git(["-C", spec.projectRoot, "merge", "--no-edit", `refs/remotes/origin/${status.branch}`], { allowExit: [0, 1], env: gitIdentity() });
    if (merge.code !== 0) {
      await git(["-C", spec.projectRoot, "merge", "--abort"], { allowExit: [0, 1] });
      throw new Error("scm_pull_conflict");
    }
    return readSCMProjectStatus(spec, auth?.username);
  });
}

async function collectSCMPullRequestContext(workspace, projectKey, auth) {
  const spec = projectTaskSpec(workspace, projectKey, "0000");
  const sourceWorktree = spec.projectRoot;
  const status = await readSCMProjectStatus(spec, auth?.username);
  if (!status.connected) throw new Error("scm_project_not_connected");
  const remoteRef = `refs/remotes/origin/${status.branch}`;
  await git([...scmGitAuth(auth), `--git-dir=${spec.repoGit}`, "fetch", "--no-tags", "origin", `+refs/heads/${status.branch}:${remoteRef}`]);
  await requireSCMMergeBase(spec, remoteRef, status.projectBranch);
  const remoteIntegrated = await git(
    [`--git-dir=${spec.repoGit}`, "merge-base", "--is-ancestor", remoteRef, `refs/heads/${status.projectBranch}`],
    { allowExit: [0, 1] },
  );
  if (remoteIntegrated.code !== 0) throw new Error("scm_remote_update_required");
  await git(["-C", sourceWorktree, "add", "-A"]);
  const [remoteRevision, tree] = await Promise.all([
    git([`--git-dir=${spec.repoGit}`, "rev-parse", remoteRef]),
    git(["-C", sourceWorktree, "write-tree"]),
  ]);
  const revisions = [remoteRevision.stdout.trim(), tree.stdout.trim()];
  const comparedToRemote = await git(["-C", sourceWorktree, "diff", "--quiet", ...revisions], { allowExit: [0, 1] });
  const hasChanges = comparedToRemote.code !== 0;
  const version = {
    scope: JSON.stringify([diffScope(workspace, projectKey, auth), auth.principal, status.repositoryURL, status.projectBranch, status.branch]),
    diffKey: pullRequestChangeKey(status.branch, ...revisions),
  };
  const context = { spec, sourceWorktree, status, reviewedTree: revisions[1], revisions, version, hasChanges, sourceBranch: status.projectBranch };
  if (!hasChanges) return context;
  const entries = (await git(["-C", sourceWorktree, "diff", "--no-renames", "--name-status", "-z", ...revisions])).stdout.split("\0").slice(0, -1);
  if (entries.length > 200) throw new Error("scm_pr_file_limit");
  if (entries.some(p => /[\x00-\x1f\x7f]/u.test(p))) throw new Error("scm_pr_paths_unsupported");
  const nameStatus = entries.filter((_, i) => i % 2 === 0).map((kind, i) => kind + "\t" + entries[2*i+1]).join("\n");
  if (hasSensitivePullRequestFiles(nameStatus)) throw new Error("scm_sensitive_files_detected");
  return { ...context, nameStatus };
}

function diffScope(workspace, projectKey, auth) {
  return projectTaskSpec(workspace, projectKey, auth?.taskKey || "0000").taskRoot;
}

function sameReviewVersion(a, b) {
  return a.scope === b.scope && a.diffKey === b.diffKey;
}

// This error is produced only by a successful Git check of the same review
// scope, before any commit, push or PR creation. It stays inside the Runtime.
export class SCMReviewChanged extends Error {
  constructor(previous, context, phase) {
    super("scm_pr_preview_stale");
    this.previousBytes = previous.totalBytes ?? null;
    this.version = context.version;
    this.hasChanges = context.hasChanges;
    this.phase = phase;
  }
}

function checkReviewVersion(expected, context, phase) {
  if (!expected) return;
  if (expected.scope !== context.version.scope) throw new Error("scm_pr_preview_stale");
  if (expected.diffKey !== context.version.diffKey) throw new SCMReviewChanged(expected, context, phase);
}

async function capturePullRequestContext(workspace, projectKey, auth) {
  const spec = projectTaskSpec(workspace, projectKey, "0000");
  return serialize(`project:${spec.stateRoot}`, async () => {
    if (auth.signal?.aborted) throw new Error("scm_pr_diff_cancelled");
    const context = await collectSCMPullRequestContext(workspace, projectKey, auth);
    if (auth.signal?.aborted) throw new Error("scm_pr_diff_cancelled");
    return context;
  });
}

// Call under the task's diff lock. Git and the model run outside the project
// lock, against immutable object IDs captured in the short project operation.
async function snapshotForContext(scope, context, auth) {
  const previous = scmDiffSnapshots.get(scope);
  if (previous && sameReviewVersion(previous.context.version, context.version)) {
    await validateDiffSnapshot(previous.snapshot);
    return previous;
  }
  const started = Date.now();
  try {
    const snapshot = await createDiffSnapshot(join(scope, "scm-pr-diff"),
      [`--git-dir=${context.spec.repoGit}`, "diff", "--no-ext-diff", "--no-textconv", "--unified=3", ...context.revisions],
      gitEnvironment(), auth.signal);
    const entry = { owner: auth.principal, context, snapshot, generation: randomBytes(16).toString("hex") };
    scmDiffSnapshots.delete(scope);
    if (scmDiffSnapshots.size >= 512) scmDiffSnapshots.delete(scmDiffSnapshots.keys().next().value);
    scmDiffSnapshots.set(scope, entry);
    log("info", "scm_pr_diff_ready", { bytes: snapshot.bytes, raw_bytes: snapshot.rawBytes, duration_ms: Date.now() - started }, auth.correlation);
    return entry;
  } catch (error) {
    scmDiffSnapshots.delete(scope);
    log("warn", "scm_pr_diff_failed", { reason: error.message.startsWith("scm_pr_diff_") ? error.message : "storage_failed", duration_ms: Date.now() - started }, auth.correlation);
    if (error.message.startsWith("scm_pr_diff_")) throw error;
    throw new Error("scm_pr_diff_read_failed");
  }
}

async function validateReviewSnapshot(scope, review) {
  const entry = scmDiffSnapshots.get(scope);
  if (!entry || entry.generation !== review.generation || !sameReviewVersion(entry.context.version, review)) {
    throw new Error("scm_pr_diff_expired");
  }
  await validateDiffSnapshot(entry.snapshot);
}

function resetDiffCursor(snapshot) {
  snapshot.readThrough = 0;
  snapshot.lastPage = null;
  snapshot.readHash = createHash("sha256");
}

export async function readSCMPullRequestDiff(workspace, projectKey, auth, request = {}) {
  const scope = diffScope(workspace, projectKey, auth);
  return serialize(`scm-diff:${scope}`, async () => {
    if (request.restart && (!request.diffKey || request.offset !== 0 || !request.expectedGeneration)) throw new Error("invalid_scm_diff_offset");
    let entry;
    if (request.diffKey !== undefined) {
      if (!/^[a-f0-9]{64}$/u.test(request.diffKey) || !Number.isSafeInteger(request.offset)) throw new Error("invalid_scm_diff_offset");
      entry = scmDiffSnapshots.get(scope);
      if (!entry || entry.owner !== auth.principal || entry.context.version.diffKey !== request.diffKey) throw new Error("scm_pr_diff_expired");
    } else {
      if (request.offset !== undefined) throw new Error("invalid_scm_diff_offset");
      if (request.review?.generation) await validateReviewSnapshot(scope, request.review);
      const context = await capturePullRequestContext(workspace, projectKey, auth);
      checkReviewVersion(request.review, context, request.review?.generation ? "first_page" : "restart");
      if (!context.hasChanges) throw new Error("scm_no_changes");
      // A fresh request can recover a removed or damaged temporary snapshot.
      const previous = scmDiffSnapshots.get(scope);
      if (previous) await validateDiffSnapshot(previous.snapshot).catch(() => scmDiffSnapshots.delete(scope));
      entry = await snapshotForContext(scope, context, auth);
    }
    const context = entry.context;
    if (request.expectedGeneration !== undefined && request.expectedGeneration !== entry.generation) throw new Error("scm_pr_diff_expired");
    if (auth.signal?.aborted) throw new Error("scm_pr_diff_cancelled");
    const restarted = request.diffKey === undefined || request.restart === true;
    if (restarted) resetDiffCursor(entry.snapshot);
    try {
      const page = await readDiffPage(entry.snapshot, { diffKey: context.version.diffKey, sourceBranch: context.sourceBranch, targetBranch: context.status.branch }, request.offset ?? 0);
      if (auth.signal?.aborted) throw new Error("scm_pr_diff_cancelled");
      request.onProgress?.(diffProgress(entry), page, restarted);
      return page;
    } catch (error) {
      if (error.message === "scm_pr_diff_expired") scmDiffSnapshots.delete(scope);
      if (error.cursorMismatch) error.scmCursor = { diffKey: context.version.diffKey, generation: entry.generation };
      throw error;
    }
  });
}

function diffProgress(entry) {
  const { bytes, lastPage, readThrough } = entry.snapshot;
  const paged = bytes > pullRequestPageBytes || Boolean(lastPage && (lastPage.offset || !lastPage.complete));
  return { ...entry.context.version, generation: entry.generation, readThrough, totalBytes: bytes, paged };
}

export async function prepareSCMPullRequest(workspace, projectKey, auth, generatePullRequestContent, options = {}) {
  const spec = projectTaskSpec(workspace, projectKey, "0000");
  if (typeof generatePullRequestContent !== "function") throw new Error("scm_pr_generator_unavailable");
  const scope = diffScope(workspace, projectKey, auth);
  const prepared = await serialize(`scm-diff:${scope}`, async () => {
    if (options.draft && options.review && options.diffKey !== options.review.diffKey) throw new Error("scm_pr_preview_stale");
    if (options.review?.generation) await validateReviewSnapshot(scope, options.review);
    const context = await capturePullRequestContext(workspace, projectKey, auth);
    checkReviewVersion(options.review, context, "draft");
    if (!context.hasChanges) throw new Error("scm_no_changes");
    if (options.registered && (!options.draft || options.diffKey === context.version.diffKey)) {
      const entry = scmDiffSnapshots.get(scope);
      if (!entry || !sameReviewVersion(entry.context.version, context.version) || entry.generation !== options.registered.binding.generation) throw new Error("scm_pr_preview_stale");
      return { context, entry, registered: options.registered };
    }
    if (options.draft === true) {
      const entry = scmDiffSnapshots.get(scope);
      if (options.diffKey !== context.version.diffKey || !entry || !sameReviewVersion(entry.context.version, context.version)) {
        if (options.recoverPreparation && !options.review &&
            typeof options.diffKey === "string" && /^[a-f0-9]{64}$/u.test(options.diffKey) &&
            (!entry || entry.context.version.scope === context.version.scope)) {
          // Bind the current Git snapshot so recovery can start at page zero.
          const current = await snapshotForContext(scope, context, auth);
          if (auth.signal?.aborted) throw new Error("scm_pr_diff_cancelled");
          resetDiffCursor(current.snapshot);
          options.onProgress?.({ ...diffProgress(current), requirePageReceipt: true });
          throw new Error("scm_pr_diff_incomplete");
        }
        throw new Error("scm_pr_preview_stale");
      }
      if (options.expectedGeneration !== undefined && options.expectedGeneration !== entry.generation) throw new Error("scm_pr_diff_expired");
      await validateDiffSnapshot(entry.snapshot);
      options.onProgress?.(diffProgress(entry));
      if (entry.snapshot.readThrough !== entry.snapshot.bytes) throw new Error("scm_pr_diff_incomplete");
      return { context, entry };
    }
    const entry = await snapshotForContext(scope, context, auth);
    if (options.checkCurrentReview) options.onProgress?.(diffProgress(entry));
    let patch;
    try { patch = await readModelDiff(entry.snapshot); }
    catch (error) {
      if (error.message === "scm_pr_diff_requires_reading") options.onProgress?.(diffProgress(entry));
      throw error;
    }
    return { context, patch, entry };
  });
  const { context, patch } = prepared;
  const { status, nameStatus, version, sourceBranch } = context;
  let stat = "", commits = "";
  if (options.draft !== true && !prepared.registered) {
    [stat, commits] = await Promise.all([
      git([`--git-dir=${spec.repoGit}`, "diff", "--stat", ...context.revisions]).then(result => result.stdout),
      git([`--git-dir=${spec.repoGit}`, "log", "--format=%s", `${context.revisions[0]}..${status.revision}`], { allowExit: [0, 1] }).then(result => result.stdout),
    ]);
  }
  const generated = prepared.registered || await generatePullRequestContent({ diffKey: version.diffKey, projectKey, targetBranch: status.branch, stat, nameStatus, commits, patch, ...(auth?.principal ? { principal: auth.principal } : {}), signal: auth.signal });
  if (auth.signal?.aborted) throw new Error("scm_pr_diff_cancelled");
  const title = String(generated?.title || "").trim();
  const description = String(generated?.description || "").trim();
  if (!title || Buffer.byteLength(title) > 120 || /[\r\n\x00]/u.test(title))
    throw Object.assign(new Error("invalid_scm_pr_description"), { scmDraftField: "title" });
  if (!description || Buffer.byteLength(description) > 8000 || /\x00/u.test(description))
    throw Object.assign(new Error("invalid_scm_pr_description"), { scmDraftField: "description" });
  return serialize(`project:${spec.stateRoot}`, async () => {
    const current = await collectSCMPullRequestContext(workspace, projectKey, auth);
    if (auth.signal?.aborted) throw new Error("scm_pr_diff_cancelled");
    const review = diffProgress(prepared.entry);
    if (options.register) await validateReviewSnapshot(scope, review);
    if (!current.hasChanges && !options.recoverPreparation) throw new Error("scm_no_changes");
    checkReviewVersion(review, current, "register");
    const preview = { ...status, changeKey: previewKey(version, title, description), sourceBranch, targetBranch: status.branch, pullRequestTitle: title, pullRequestDescription: description };
    return options.register ? options.register(preview, review) : preview;
  });
}

export async function submitSCMProject(workspace, projectKey, confirmation, auth, { review, beforeWrite } = {}) {
  const spec = projectTaskSpec(workspace, projectKey, "0000");
  const title = String(confirmation?.title || "").trim();
  const description = String(confirmation?.description || "").trim();
  const confirmedChangeKey = String(confirmation?.changeKey || "").trim();
  if (!title || title.length > 120 || /[\r\n\x00]/u.test(title) || !description || description.length > 8000 || /\x00/u.test(description) || !/^[a-f0-9]{64}$/u.test(confirmedChangeKey)) throw new Error("invalid_scm_pr_confirmation");
  if (review && previewKey(review, title, description) !== confirmedChangeKey) throw new Error("scm_pr_preview_stale");
  return serialize(`project:${spec.stateRoot}`, async () => {
    const context = await collectSCMPullRequestContext(workspace, projectKey, auth);
    const { sourceWorktree, status, sourceBranch } = context;
    checkReviewVersion(review, context, "confirmation");
    if (!context.hasChanges) throw new Error("scm_no_changes");
    if (previewKey(context.version, title, description) !== confirmedChangeKey) throw new Error("scm_pr_preview_stale");
    const stagedFromHead = await git(["-C", sourceWorktree, "diff", "--cached", "--quiet", "HEAD"], { allowExit: [0, 1] });
    beforeWrite?.();
    if (stagedFromHead.code === 1) await git(["-C", sourceWorktree, "commit", "-m", title], { env: gitIdentity(auth) });
    const localRevision = (await git(["-C", sourceWorktree, "rev-parse", "HEAD"])).stdout.trim();
    const committedTree = (await git(["-C", sourceWorktree, "rev-parse", `${localRevision}^{tree}`])).stdout.trim();
    if (committedTree !== context.reviewedTree) throw new Error("scm_pr_preview_stale");
    const pushed = await git(
      [...scmGitAuth(auth), `--git-dir=${spec.repoGit}`, "push", "origin", `${localRevision}:refs/heads/${sourceBranch}`],
      { allowExit: [0, 1] },
    );
    if (pushed.code !== 0) throw new Error(pushed.stderr.includes("non-fast-forward") || pushed.stderr.includes("fetch first") ? "scm_personal_branch_conflict" : "scm_push_failed");
    return {
      ...(await readSCMProjectStatus(spec)), revision: localRevision, committed: stagedFromHead.code === 1,
      changeKey: confirmedChangeKey, sourceBranch, targetBranch: status.branch, pullRequestTitle: title, pullRequestDescription: description,
    };
  });
}

export async function resolveProjectTaskHistorySpec(workspace, projectKey, taskKey, legacyTaskID, domainUsername, { readOnly = false } = {}) {
  const spec = projectTaskSpec(workspace, projectKey, taskKey);
  if (await isDirectory(spec.taskRoot)) return spec;
  const compact = taskSpec(workspace, taskKey);
  const legacy = legacyTaskID ? legacyTaskSpec(workspace, legacyTaskID) : null;
  if (!(await isDirectory(compact.root)) && (!legacy || !(await isDirectory(legacy.root)))) {
    return spec;
  }
  if (readOnly) return resolveTaskHistorySpec(workspace, taskKey, legacyTaskID);
  return ensureProjectTaskWorkspace(workspace, projectKey, taskKey, legacyTaskID, domainUsername);
}

export async function ensureProjectFileAlias(workspace, projectKey, projectID, browserWorkspace = workspace, domainUsername) {
	if (!shortKeyPattern.test(projectKey)) throw new Error("invalid_project_key");
	if (!publicIDPattern.test(projectID)) throw new Error("invalid_project_id");
	const spec = projectTaskSpec(workspace, projectKey, "0000");
	return serialize(`project:${spec.stateRoot}`, async () => {
		const aliases = join(browserWorkspace, "projects", ".tugantry-browser");
		const alias = join(aliases, projectID);
		const target = relative(aliases, spec.projectRoot);
		if (await isDirectory(spec.projectRoot)) {
			try {
				const existing = await lstat(alias);
				if (existing.isSymbolicLink() && await readlink(alias) === target) {
					return alias;
				}
			} catch (error) {
				if (error?.code !== "ENOENT") throw error;
			}
		}
		await ensureProject(spec, domainUsername);
		await mkdir(aliases, { recursive: true });
		try {
			const info = await lstat(alias);
			if (!info.isSymbolicLink() || await readlink(alias) !== target) throw new Error("project_file_alias_conflict");
		} catch (error) {
			if (error?.code !== "ENOENT") throw error;
			await symlink(target, alias, "dir");
		}
		return alias;
	});
}

export async function archiveProjectTaskWorkspace(workspace, projectKey, taskKey, legacyTaskID, domainUsername) {
  const spec = archivedProjectTaskSpec(workspace, projectKey, taskKey);
  await ensureProjectTaskWorkspace(workspace, projectKey, taskKey, legacyTaskID, domainUsername);
  return serialize(`project:${spec.stateRoot}`, async () => {
    if (await isDirectory(spec.archiveRoot)) throw new Error("task_archive_conflict");
    await mkdir(spec.archiveRoot, { recursive: true });
    await git([`--git-dir=${spec.repoGit}`, "worktree", "move", spec.cwd, spec.archiveCwd]);
    try { await rename(spec.taskRoot, spec.archiveTaskRoot); }
    catch (error) {
      await git([`--git-dir=${spec.repoGit}`, "worktree", "move", spec.archiveCwd, spec.cwd]).catch(() => {});
      await removeIfEmpty(spec.archiveRoot);
      throw error;
    }
    // Worker unload and both archive moves have succeeded. Cleanup is best
    // effort and never touches employee-wide caches or persistent task state.
    const cleanup = await cleanArchivedTaskCaches(spec.archiveCwd, git).catch(() => ({removed: [], skipped: 0, failed: 1}));
    scmDiffSnapshots.delete(spec.taskRoot);
    await rm(join(spec.archiveTaskRoot, "scm-pr-diff"), { recursive: true, force: true }).catch(() => {});
    await writeFile(join(spec.archiveTaskRoot, "archive-cache-cleanup.json"), JSON.stringify(cleanup) + "\n", {flag: "wx", mode: 0o600}).catch(() => {});
    return spec;
  });
}

export async function restoreProjectTaskWorkspace(workspace, projectKey, taskKey, domainUsername) {
  const spec = archivedProjectTaskSpec(workspace, projectKey, taskKey);
  return serialize(`project:${spec.stateRoot}`, async () => {
    if (!(await isDirectory(spec.archiveCwd)) || !(await isDirectory(spec.archiveTaskRoot))) throw new Error("task_archive_not_found");
    await ensureProject(spec, domainUsername);
    if (await isDirectory(spec.cwd) || await isDirectory(spec.taskRoot)) throw new Error("task_restore_conflict");
    await git([`--git-dir=${spec.repoGit}`, "worktree", "move", spec.archiveCwd, spec.cwd]);
    try { await rename(spec.archiveTaskRoot, spec.taskRoot); }
    catch (error) {
      await git([`--git-dir=${spec.repoGit}`, "worktree", "move", spec.cwd, spec.archiveCwd]).catch(() => {});
      throw error;
    }
    await removeIfEmpty(spec.archiveRoot);
    await removeIfEmpty(join(spec.stateRoot, "archive", "tasks"));
    await removeIfEmpty(join(spec.stateRoot, "archive"));
    return spec;
  });
}

export async function deleteArchivedProjectTaskWorkspace(workspace, projectKey, taskKey) {
  const spec = archivedProjectTaskSpec(workspace, projectKey, taskKey);
  return serialize(`project:${spec.stateRoot}`, async () => {
    if (!(await isDirectory(spec.archiveRoot))) throw new Error("task_archive_not_found");
    if (await isDirectory(spec.archiveCwd) && await isDirectory(spec.repoGit)) {
      await git([`--git-dir=${spec.repoGit}`, "worktree", "remove", "--force", spec.archiveCwd]);
    }
    await rm(spec.archiveRoot, { recursive: true, force: true });
    if (await isDirectory(spec.repoGit)) {
      await git([`--git-dir=${spec.repoGit}`, "update-ref", "-d", `refs/heads/task/${taskKey}`], { allowExit: [0, 1, 128] });
      await git([`--git-dir=${spec.repoGit}`, "worktree", "prune"], { allowExit: [0, 1, 128] });
    }
    await removeIfEmpty(join(spec.stateRoot, "archive", "tasks"));
    await removeIfEmpty(join(spec.stateRoot, "archive"));
  });
}

export async function deleteArchivedProjectWorkspace(workspace, projectKey, projectID, browserWorkspace = workspace) {
  if (!shortKeyPattern.test(projectKey)) throw new Error("invalid_project_key");
  if (!publicIDPattern.test(projectID)) throw new Error("invalid_project_id");
  const spec = projectTaskSpec(workspace, projectKey, "0000");
  return serialize(`project:${spec.stateRoot}`, async () => {
    await rm(spec.projectRoot, { recursive: true, force: true });
    await rm(spec.stateRoot, { recursive: true, force: true });
    const aliases = join(browserWorkspace, "projects", ".tugantry-browser");
    await rm(join(aliases, projectID), { recursive: true, force: true });
    await removeIfEmpty(aliases);
  });
}

async function serialize(key, action) {
  const previous = workspaceOperations.get(key) || Promise.resolve();
  const current = previous.catch(() => {}).then(action);
  workspaceOperations.set(key, current);
  try { return await current; }
  finally { if (workspaceOperations.get(key) === current) workspaceOperations.delete(key); }
}

async function ensureProject(spec, domainUsername) {
  const repositoryExists = await isDirectory(spec.repoGit);
  const initialBranch = domainUsername
    ? employeeProjectBranch(domainUsername)
    : repositoryExists
      ? await configuredProjectBranch(spec)
      : "main";
  await Promise.all([
    mkdir(join(spec.stateRoot, "worktrees"), { recursive: true }),
    mkdir(join(spec.stateRoot, "tasks"), { recursive: true }),
    mkdir(join(spec.stateRoot, "tmp"), { recursive: true }),
  ]);
  if (!repositoryExists) {
    await git(["init", "--bare", `--initial-branch=${initialBranch}`, spec.repoGit]);
    const tree = (await git([`--git-dir=${spec.repoGit}`, "mktree"], { input: "" })).stdout.trim();
    const commit = (await git([`--git-dir=${spec.repoGit}`, "commit-tree", tree], { input: "Initialize TuGantry project\n", env: gitIdentity() })).stdout.trim();
    await git([`--git-dir=${spec.repoGit}`, "update-ref", `refs/heads/${initialBranch}`, commit]);
  }
  const projectBranch = await ensureProjectDefaultBranch(spec, domainUsername);
  if (!(await isDirectory(spec.projectRoot))) {
    await mkdir(dirname(spec.projectRoot), { recursive: true });
    await git([`--git-dir=${spec.repoGit}`, "worktree", "add", spec.projectRoot, projectBranch]);
  }
  return projectBranch;
}

async function moveDirectoryIfPresent(source, target) {
  if (!(await isDirectory(source))) return;
  if (await isDirectory(target)) {
    if ((await readdir(source)).length > 0) throw new Error("task_directory_conflict");
    return;
  }
  await mkdir(dirname(target), { recursive: true });
  await rename(source, target);
}

async function removeIfEmpty(path) {
  try { await rmdir(path); } catch (error) { if (error?.code !== "ENOENT" && error?.code !== "ENOTEMPTY") throw error; }
}

async function isDirectory(path) {
  try { return (await lstat(path)).isDirectory(); }
  catch (error) { if (error?.code === "ENOENT") return false; throw error; }
}

export function gitIdentity(auth = {}) {
  const path = process.env.TUGANTRY_GIT_AUTHOR_FILE;
  if (path) {
    try {
      const saved = JSON.parse(readFileSync(path, "utf8"));
      if (typeof saved.name !== "string" || !saved.name.trim() || saved.name.length > 128 || typeof saved.email !== "string" || saved.email.length > 254 || /[\x00-\x1f\x7f<>"\\]/u.test(saved.name + saved.email) || !/^[^@\s]+@[^@\s]+$/u.test(saved.email)) throw new Error("invalid_git_author");
      auth = { ...auth, displayName: saved.name, email: saved.email };
    } catch (error) { if (error?.code !== "ENOENT") throw new Error("git_author_unavailable"); }
  }
  const name = String(auth.displayName || auth.username || "TuGantry").slice(0, 128);
  const email = /^[^@\s]+@[^@\s]+$/u.test(String(auth.email || "")) ? auth.email : "tugantry@example.invalid";
  return { GIT_AUTHOR_NAME: name, GIT_AUTHOR_EMAIL: email, GIT_COMMITTER_NAME: name, GIT_COMMITTER_EMAIL: email };
}

function codeGatewayRepository(auth, repositoryPath) {
  const base = String(auth?.giteaGatewayURL || "").replace(/\/+$/u, "");
  if (!/^https?:\/\/[^/?#]+(?:\/[^?#]*)?$/u.test(base)) throw new Error("scm_gateway_unavailable");
  return `${base}/${repositoryPath}`;
}

function scmGitAuth(auth) {
  const token = String(auth?.token || "");
  const principal = String(auth?.principal || "");
  if (token.length < 32 || !principal || /[\r\n\x00]/u.test(token + principal)) throw new Error("scm_gateway_unavailable");
  return ["-c", `http.extraHeader=Authorization: Bearer ${token}`, "-c", `http.extraHeader=X-TuGantry-Principal: ${principal}`];
}

function git(args, options = {}) {
  return new Promise((resolve, reject) => {
    const hasInput = Object.hasOwn(options, "input");
    const child = spawn("git", args, { env: gitEnvironment(options.env), stdio: [hasInput ? "pipe" : "ignore", "pipe", "pipe"] });
    let stdout = "", stderr = "", stdoutTruncated = false;
    const maxStdout = Number.isSafeInteger(options.maxStdout) && options.maxStdout > 0 ? options.maxStdout : Number.POSITIVE_INFINITY;
    child.stdout.setEncoding("utf8"); child.stderr.setEncoding("utf8");
    child.stdout.on("data", (value) => {
      const remaining = maxStdout - stdout.length;
      if (remaining > 0) stdout += value.slice(0, remaining);
      if (value.length > remaining) { stdoutTruncated = true; child.stdout.destroy(); }
    });
    child.stderr.on("data", (value) => { if (stderr.length < 64 * 1024) stderr += value.slice(0, 64 * 1024 - stderr.length); });
    child.on("error", reject);
    child.on("close", (code) => {
      if (stdoutTruncated || (options.allowExit || [0]).includes(code)) resolve({ code, stdout, stderr, stdoutTruncated });
      else reject(new Error(`git_failed:${code}:${stderr.slice(0, 500)}`));
    });
    if (hasInput) {
      child.stdin.on("error", (error) => { if (error?.code !== "EPIPE") reject(error); });
      child.stdin.end(options.input);
    }
  });
}

function gitEnvironment(extra = {}) {
  const env = {};
  for (const name of ["PATH", "HOME", "LANG", "LC_ALL", "TZ", "TMPDIR"]) if (process.env[name]) env[name] = process.env[name];
  return { ...env, ...extra, GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_GLOBAL: "/dev/null", GIT_TERMINAL_PROMPT: "0" };
}
