import assert from "node:assert/strict";
import { access, mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { constants } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawn } from "node:child_process";
import test from "node:test";

import { artifactEventsFromToolOutput } from "../artifact-event.mjs";

const cli = new URL("../project-files-cli.mjs", import.meta.url).pathname;
const projectID = "1".repeat(32);
const taskID = "2".repeat(32);

test("project-files publishes a task file as an idempotent protected artifact", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-project-files-"));
  const projectRoot = join(root, "project");
  const taskRoot = join(root, "task");
  await Promise.all([mkdir(projectRoot), mkdir(taskRoot)]);
  const source = join(taskRoot, "丽江行程.pdf");
  await writeFile(source, Buffer.from("%PDF-1.7\nTuGantry\n"));

  const first = await run(["publish", source, "--title", "丽江行程 PDF"], taskRoot, projectRoot);
  assert.equal(first.code, 0, first.stderr);
  const result = JSON.parse(first.stdout.trim());
  assert.match(result.projectPath, new RegExp(`^generated/artifacts/${taskID}/artifact--n-[a-f0-9]{16}-${result.sha256.slice(0, 16)}\\.pdf$`, "u"));
  assert.equal(result.artifacts[0].url, `/api/v1/files/files/${projectID}/${result.projectPath}`);
  assert.equal(result.artifacts[0].title, "丽江行程 PDF");
  assert.deepEqual(await readFile(join(projectRoot, ...result.projectPath.split("/"))), Buffer.from("%PDF-1.7\nTuGantry\n"));
  assert.deepEqual(artifactEventsFromToolOutput(first.stdout), [{
    type: "artifact",
    data: {
      version: 1,
      id: `${projectID}:${result.projectPath}`,
      kind: "file",
      url: result.artifacts[0].url,
      title: "丽江行程 PDF",
      downloadName: "丽江行程.pdf",
    },
  }]);

  const second = await run(["publish", source, "--title", "丽江行程 PDF"], taskRoot, projectRoot);
  assert.equal(second.code, 0, second.stderr);
  assert.equal(JSON.parse(second.stdout).projectPath, result.projectPath);

  // A new version of the same source stays in the task folder without overwriting history.
  await writeFile(source, "%PDF-1.7\nUpdated\n");
  const third = await run(["publish", source], taskRoot, projectRoot);
  assert.equal(third.code, 0, third.stderr);
  const updated = JSON.parse(third.stdout);
  assert.notEqual(updated.projectPath, result.projectPath);
  assert.equal(updated.projectPath.split("/").length, 4);
  assert.equal(updated.projectPath.slice(0, updated.projectPath.lastIndexOf("/")), result.projectPath.slice(0, result.projectPath.lastIndexOf("/")));
  assert.equal(await readFile(join(projectRoot, result.projectPath), "utf8"), "%PDF-1.7\nTuGantry\n");
  assert.equal(await readFile(join(projectRoot, updated.projectPath), "utf8"), "%PDF-1.7\nUpdated\n");
});

test("project-files rejects files outside the current task and project", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-project-files-outside-"));
  const projectRoot = join(root, "project");
  const taskRoot = join(root, "task");
  await Promise.all([mkdir(projectRoot), mkdir(taskRoot)]);
  const source = join(root, "outside.txt");
  await writeFile(source, "private");
  const result = await run(["publish", source], taskRoot, projectRoot);
  assert.equal(result.code, 2);
  assert.match(result.stderr, /must belong to the current task or project/u);
});

test("runtime images install the project-files publisher", async () => {
  for (const name of ["Dockerfile", "Dockerfile.local"]) {
    let source;
    try {
      source = await readFile(new URL(`../${name}`, import.meta.url), "utf8");
    } catch (error) {
      if (error?.code !== "ENOENT") throw error;
      await access("/usr/local/bin/project-files", constants.X_OK);
      return;
    }
    assert.match(source, /project-files-cli\.mjs/u);
    assert.match(source, /\/usr\/local\/bin\/project-files/u);
  }
});

function run(args, cwd, projectRoot) {
  return new Promise((resolve) => {
    const child = spawn(process.execPath, [cli, ...args], {
      cwd,
      env: { ...process.env, TUGANTRY_PROJECT_ID: projectID, TUGANTRY_TASK_ID: taskID, TUGANTRY_PROJECT_ROOT: projectRoot },
    });
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (chunk) => { stdout += chunk; });
    child.stderr.on("data", (chunk) => { stderr += chunk; });
    child.on("close", (code) => resolve({ code, stdout, stderr }));
  });
}
