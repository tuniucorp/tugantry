import test from "node:test";
import assert from "node:assert/strict";
import { chmod, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  assertWorkspaceWriteHeadroom,
  classifyStorageLevel,
  diskFullSystemCode,
  isDiskFullError,
  WorkspaceDiskFullError,
  workspaceStorageSummary,
} from "../workspace-storage.mjs";
import { workspaceUsage } from "../workspace-usage.mjs";
import { ensureProjectFileAlias, ensureProjectTaskWorkspace } from "../project-workspace.mjs";
import { NavigationStore } from "../navigation-store.mjs";
import { TurnRunRegistry } from "../turn-runs.mjs";

test("diskFullSystemCode and isDiskFullError classify ENOSPC, EDQUOT, SQLITE_FULL, and git disk full", () => {
  assert.equal(diskFullSystemCode(Object.assign(new Error("write failed"), { code: "ENOSPC" })), "ENOSPC");
  assert.equal(diskFullSystemCode(Object.assign(new Error("quota"), { code: "EDQUOT" })), "EDQUOT");
  assert.equal(diskFullSystemCode(Object.assign(new Error("database or disk is full"), { errcode: 13 })), "SQLITE_FULL");
  assert.equal(diskFullSystemCode(new Error("git_failed:128:error: unable to write new_config_file: No space left on device")), "GIT_DISK_FULL");
  assert.equal(diskFullSystemCode(new Error("wrapped", { cause: Object.assign(new Error("disk"), { code: "ENOSPC" }) })), "ENOSPC");
  assert.equal(diskFullSystemCode(new Error("permission denied")), "");

  assert.equal(isDiskFullError(new WorkspaceDiskFullError({ availableBytes: 0, requiredBytes: 64 })), true);
  assert.equal(isDiskFullError(new Error("git_failed:128:fatal: No space left on device")), true);
  assert.equal(isDiskFullError(new Error("invalid_request")), false);
});

test("workspaceStorageSummary uses authoritative statfs for dedicated PVC and reflects online expansion", async () => {
  // 10 GiB ext4 PVC completely full (bavail = 0)
  const fullSummary = await workspaceStorageSummary("/tmp", {
    totalBytes: 10 * 1024 ** 3,
    authoritativeFs: true,
    statfs: async () => ({
      bsize: 4096,
      blocks: 2_554_693, // ~9.75 GiB
      bfree: 4096,       // ~16 MiB reserved
      bavail: 0,
    }),
  });
  assert.equal(fullSummary.availableBytes, 0);
  assert.equal(fullSummary.level, "full");
  assert.equal(fullSummary.authoritativeFs, true);

  // Expanded to 20 GiB PVC: totalBytes grows automatically beyond 10 GiB
  const expandedSummary = await workspaceStorageSummary("/tmp", {
    totalBytes: 10 * 1024 ** 3,
    authoritativeFs: true,
    statfs: async () => ({
      bsize: 4096,
      blocks: 5_109_386, // ~19.49 GiB
      bfree: 2_554_693,
      bavail: 2_500_000, // ~9.54 GiB free
    }),
  });
  assert.ok(expandedSummary.totalBytes > 18 * 1024 ** 3);
  assert.equal(expandedSummary.level, "ok");

  // 85% warning vs 92% critical vs <=64MiB full
  assert.equal(classifyStorageLevel({ usedBytes: 850, availableBytes: 150, totalBytes: 1000, minFreeBytes: 50 }), "warning");
  assert.equal(classifyStorageLevel({ usedBytes: 920, availableBytes: 80, totalBytes: 1000, minFreeBytes: 50 }), "critical");
  assert.equal(classifyStorageLevel({ usedBytes: 950, availableBytes: 50, totalBytes: 1000, minFreeBytes: 50 }), "full");

  // Shared large host disk (e.g. 1 TiB dev laptop with 400 GiB host used, 600 GiB free) must not false-positive full.
  const hostDisk = await workspaceStorageSummary("/tmp", {
    totalBytes: 10 * 1024 ** 3,
    env: {},
    statfs: async () => ({
      bsize: 4096,
      blocks: 268_435_456, // 1 TiB
      bfree: 161_061_273,  // ~614 GiB
      bavail: 157_286_400, // 600 GiB
    }),
  });
  assert.equal(hostDisk.authoritativeFs, false);
  assert.equal(hostDisk.availableBytes, 10 * 1024 ** 3);
  assert.equal(hostDisk.level, "ok");
});

test("assertWorkspaceWriteHeadroom rejects when available bytes fall below safety reserve + extra bytes", async () => {
  await assert.rejects(
    () => assertWorkspaceWriteHeadroom("/tmp", 0, {
      totalBytes: 10 * 1024 ** 3,
      authoritativeFs: true,
      minFreeBytes: 64 * 1024 ** 2,
      statfs: async () => ({
        bsize: 4096,
        blocks: 2_554_693,
        bfree: 8192,
        bavail: 8192, // 32 MiB < 64 MiB reserve
      }),
    }),
    (error) => error instanceof WorkspaceDiskFullError && error.status === 507 && error.code === "workspace_disk_full",
  );

  // Enough for ordinary turn, not enough for a 50 MiB attachment
  const stats = async () => ({
    bsize: 4096,
    blocks: 2_554_693,
    bfree: 24_576,
    bavail: 24_576, // 96 MiB free
  });
  const ok = await assertWorkspaceWriteHeadroom("/tmp", 0, { totalBytes: 10 * 1024 ** 3, authoritativeFs: true, minFreeBytes: 64 * 1024 ** 2, statfs: stats });
  assert.equal(ok.level, "critical");
  await assert.rejects(
    () => assertWorkspaceWriteHeadroom("/tmp", 50 * 1024 ** 2, { totalBytes: 10 * 1024 ** 3, authoritativeFs: true, minFreeBytes: 64 * 1024 ** 2, statfs: stats }),
    (error) => error instanceof WorkspaceDiskFullError && error.status === 507,
  );
});

test("workspaceUsage reports per-project breakdown and separates personal skills", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-usage-breakdown-"));
  try {
    await mkdir(join(root, "projects", "aaaa"), { recursive: true });
    await mkdir(join(root, ".tugantry", "projects", "bbbb"), { recursive: true });
    await mkdir(join(root, ".agents", "skills", "my-skill"), { recursive: true });
    await writeFile(join(root, "projects", "aaaa", "report.bin"), Buffer.alloc(64 * 1024));
    await writeFile(join(root, ".tugantry", "projects", "bbbb", "archive.bin"), Buffer.alloc(128 * 1024));
    await writeFile(join(root, ".agents", "skills", "my-skill", "SKILL.md"), "---\nname: my-skill\ndescription: test\n---\n");

    const navigation = {
      list: () => [{ id: "1".repeat(32), key: "aaaa", name: "活跃报表项目" }],
      archivedProjects: () => [{ id: "2".repeat(32), key: "bbbb", name: "已归档大项目" }],
    };
    const usage = await workspaceUsage(root, 10 * 1024 * 1024, { navigation, authoritativeFs: false });
    assert.equal(usage.projects.length, 2);
    assert.equal(usage.projects[0].key, "bbbb");
    assert.equal(usage.projects[0].name, "已归档大项目");
    assert.equal(usage.projects[0].archived, true);
    assert.equal(usage.projects[1].key, "aaaa");
    assert.equal(usage.projects[1].name, "活跃报表项目");
    assert.equal(usage.projects[1].archived, false);
    assert.ok(usage.skillsBytes > 0);
    assert.equal(usage.scanTruncated, false);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("ensureProjectFileAlias and ensureProjectTaskWorkspace do not write git config when branch is already configured", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-readonly-git-"));
  const projectID = "a".repeat(32);
  let repoGit = "";
  try {
    const spec = await ensureProjectTaskWorkspace(root, "4da2", "cac0", "b".repeat(32), "zhouqinqin");
    repoGit = spec.repoGit;
    await ensureProjectFileAlias(root, "4da2", projectID, root, "zhouqinqin");

    // Lock bare repo directory read-only to simulate zero free blocks preventing git config.lock / HEAD.lock creation.
    await chmod(repoGit, 0o555);

    const alias = await ensureProjectFileAlias(root, "4da2", projectID, root, "zhouqinqin");
    assert.ok(alias.endsWith(projectID));

    const again = await ensureProjectTaskWorkspace(root, "4da2", "cac0", "b".repeat(32), "zhouqinqin");
    assert.equal(again.cwd, spec.cwd);
  } finally {
    if (repoGit) await chmod(repoGit, 0o755).catch(() => {});
    await rm(root, { recursive: true, force: true });
  }
});

test("NavigationStore.open succeeds without writing when schema_version 5 is already clean", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-nav-ro-"));
  const stateDir = join(root, ".tugantry", "state");
  try {
    const first = await NavigationStore.open(root);
    first.createProject("测试项目");
    first.close();

    // Open again cleanly; read-only verification ensures no exception and data remains intact.
    const second = await NavigationStore.open(root);
    assert.equal(second.list().length, 1);
    assert.equal(second.list()[0].name, "测试项目");
    second.close();
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("TurnRun locks terminal to workspace_disk_full on ENOSPC persistence failure instead of aborted", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-enospc-"));
  try {
    const registry = new TurnRunRegistry();
    const { run } = await registry.open(root, "1".repeat(32), "fp");
    const cancelledSources = [];
    run.cancel = (source) => { cancelledSources.push(source); };
    const enospc = Object.assign(new Error("ENOSPC: no space left on device"), { code: "ENOSPC" });
    run.pendingDiskQueue.push({ seq: 1, encoded: "{}\n" });
    run.persist = Promise.reject(enospc);
    run.queuePersistBatch();
    await run.persist;

    assert.equal(run.terminal?.type, "error");
    assert.equal(run.terminal?.data?.code, "workspace_disk_full");
    assert.deepEqual(cancelledSources, ["workspace_disk_full"]);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});
