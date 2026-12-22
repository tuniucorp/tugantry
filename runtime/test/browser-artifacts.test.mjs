import assert from "node:assert/strict";
import { mkdtemp, mkdir, writeFile, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { publishBrowserArtifacts } from "../browser-artifacts.mjs";
import { artifactEventsFromToolOutput } from "../artifact-event.mjs";

test("HTML conversion publishes both files with replayable protected links", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "browser-artifacts-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const project = join(root, "project"), cwd = join(root, "task");
  await mkdir(project); await mkdir(cwd);
  const files = ["test-html-to-pdf.html", "test-html-to-pdf.pdf"];
  const contents = ["<!doctype html><title>测试</title><p>Hello</p>", "%PDF-1.7\nfixture"];
  for (let i = 0; i < files.length; i++) await writeFile(join(cwd, files[i]), contents[i]);
  const options = { cwd, env: { ...process.env, TUGANTRY_PROJECT_ROOT: project, TUGANTRY_PROJECT_ID: "1".repeat(32), TUGANTRY_TASK_ID: "2".repeat(32) } };
  const artifacts = await publishBrowserArtifacts(files, options);
  assert.equal(artifacts.length, 2);
  for (let i = 0; i < files.length; i++) {
    assert.equal(artifacts[i].title, files[i]);
    assert.match(artifacts[i].url, new RegExp(`/generated/artifacts/${"2".repeat(32)}/test-html-to-pdf-[a-f0-9]{16}\\.(html|pdf)$`));
    const prefix = `/api/v1/files/files/${"1".repeat(32)}/`;
    assert.ok(artifacts[i].url.startsWith(prefix));
    assert.equal(await readFile(join(project, artifacts[i].url.slice(prefix.length)), "utf8"), contents[i]);
  }
  assert.equal(artifactEventsFromToolOutput(JSON.stringify({ artifacts })).length, 2);
  assert.deepEqual(await publishBrowserArtifacts(files, options), artifacts);
  const outside = join(root, "private.html");
  await writeFile(outside, "private");
  await assert.rejects(publishBrowserArtifacts([outside], options), /must belong to the current task or project/);
});
