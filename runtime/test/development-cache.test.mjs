import assert from "node:assert/strict";
import { access, chmod, mkdtemp, mkdir, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";

import { clearDevelopmentCaches, developmentCacheUsage } from "../development-cache.mjs";

async function createFile(path, contents) {
  await mkdir(dirname(path), { recursive: true });
  await writeFile(path, contents);
}

test("reports Go development caches without removing them", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-dev-cache-usage-"));
  const buildFile = join(workspace, ".tugantry", "dev", "go-build", "01", "build.a");
  const moduleFile = join(workspace, ".tugantry", "dev", "go", "pkg", "mod", "example.test", "module.go");
  await createFile(buildFile, "build cache");
  await createFile(moduleFile, "module cache");
  const usage = await developmentCacheUsage(workspace);

  assert.ok(usage.buildBytes > 0);
  assert.ok(usage.moduleBytes > 0);
  assert.equal(usage.totalBytes, usage.buildBytes + usage.moduleBytes);
  assert.equal(await access(buildFile), undefined);
  assert.equal(await access(moduleFile), undefined);
});

test("clears build and module caches while preserving installed Go tools", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-dev-cache-clear-"));
  const buildFile = join(workspace, ".tugantry", "dev", "go-build", "01", "build.a");
  const moduleFile = join(workspace, ".tugantry", "dev", "go", "pkg", "mod", "example.test", "module.go");
  const toolFile = join(workspace, ".tugantry", "dev", "go", "bin", "tool");
  await createFile(buildFile, "large build cache");
  await createFile(moduleFile, "x");
  await createFile(toolFile, "x");
  const result = await clearDevelopmentCaches(workspace);

  assert.equal(result.cleared, true);
  await assert.rejects(() => access(buildFile), { code: "ENOENT" });
  await assert.rejects(() => access(moduleFile), { code: "ENOENT" });
  assert.equal(await access(toolFile), undefined);
  assert.equal(result.after.totalBytes, 0);
});

test("clears read-only Go module cache directories", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-dev-cache-readonly-"));
  const moduleFile = join(workspace, ".tugantry", "dev", "go", "pkg", "mod", "example.test", "module.go");
  const toolFile = join(workspace, ".tugantry", "dev", "go", "bin", "tool");
  await createFile(moduleFile, "module cache");
  await createFile(toolFile, "installed tool");
  await chmod(dirname(moduleFile), 0o555);

  const result = await clearDevelopmentCaches(workspace);

  assert.equal(result.cleared, true);
  await assert.rejects(() => access(moduleFile), { code: "ENOENT" });
  assert.equal(await access(toolFile), undefined);
  assert.equal(result.after.totalBytes, 0);
});
