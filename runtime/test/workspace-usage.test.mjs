import assert from "node:assert/strict";
import { mkdtemp, mkdir, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { workspaceUsage } from "../workspace-usage.mjs";

test("workspace usage counts nested files without following symlinks", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-usage-"));
  const outside = await mkdtemp(join(tmpdir(), "tugantry-usage-outside-"));
  await mkdir(join(root, "projects", "demo"), { recursive: true });
  await writeFile(join(root, "projects", "demo", "inside.txt"), "inside");
  await writeFile(join(outside, "outside.txt"), "outside".repeat(10_000));
  await symlink(outside, join(root, "projects", "external"));

  const result = await workspaceUsage(root, 1024 * 1024);

  assert.equal(result.totalBytes, 1024 * 1024);
  assert.equal(result.developmentCacheBytes, 0);
  assert.ok(result.usedBytes > 0);
  assert.ok(result.usedBytes < 128 * 1024);
});

test("workspace usage reports only disposable Go caches as development cache", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-usage-dev-cache-"));
  await mkdir(join(root, ".tugantry", "dev", "go-build", "01"), { recursive: true });
  await mkdir(join(root, ".tugantry", "dev", "go", "pkg", "mod", "example.test"), { recursive: true });
  await mkdir(join(root, ".tugantry", "dev", "go", "bin"), { recursive: true });
  await writeFile(join(root, ".tugantry", "dev", "go-build", "01", "build.a"), "build");
  await writeFile(join(root, ".tugantry", "dev", "go", "pkg", "mod", "example.test", "module.go"), "module");
  await writeFile(join(root, ".tugantry", "dev", "go", "bin", "tool"), "tool");

  const result = await workspaceUsage(root);

  assert.ok(result.developmentCacheBytes > 0);
  assert.ok(result.usedBytes > result.developmentCacheBytes);
});

test("workspace usage rejects an invalid quota", async () => {
  await assert.rejects(() => workspaceUsage(tmpdir(), 0), /invalid_workspace_quota/);
});
