import assert from "node:assert/strict";
import { mkdir, mkdtemp, symlink, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";

import { openProjectVideo, uploadProjectVideo } from "../video-library-import.mjs";

test("project video import accepts generated media and task worktree files", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-video-import-"));
  const project = join(root, "projects", "abcd");
  const task = join(root, ".tugantry", "projects", "abcd", "worktrees", "1234");
  const generated = join(project, "generated", "minimax", "operation-1", "clip.mp4");
  const taskVideo = join(task, "recording.webm");
  await Promise.all([mkdir(dirname(generated), { recursive: true }), mkdir(task, { recursive: true })]);
  await Promise.all([writeFile(generated, "video"), writeFile(taskVideo, "video")]);

  const first = await openProjectVideo({ projectRoot: project, taskCwd: task, requestedPath: generated });
  assert.equal(first.filename, "generated/minimax/operation-1/clip.mp4");
  assert.equal(first.mimeType, "video/mp4");
  await first.handle.close();

  const second = await openProjectVideo({ projectRoot: project, taskCwd: task, requestedPath: "recording.webm" });
  assert.equal(second.filename, "recording.webm");
  assert.equal(second.mimeType, "video/webm");
  await second.handle.close();
});

test("project video import rejects paths outside the current project and task", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-video-import-"));
  const project = join(root, "project");
  const task = join(root, "task");
  const outside = join(root, "outside.mp4");
  await Promise.all([mkdir(project), mkdir(task), writeFile(outside, "video")]);
  await assert.rejects(openProjectVideo({ projectRoot: project, taskCwd: task, requestedPath: outside }), /invalid_video_path/u);

  const escape = join(task, "escape.mp4");
  await symlink(outside, escape);
  await assert.rejects(openProjectVideo({ projectRoot: project, taskCwd: task, requestedPath: escape }), /invalid_video_path/u);
  await writeFile(join(task, "notes.txt"), "not video");
  await assert.rejects(openProjectVideo({ projectRoot: project, taskCwd: task, requestedPath: "notes.txt" }), /unsupported_video/u);
});

test("project video import streams the file with owner task and run binding", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-video-import-"));
  const project = join(root, "project");
  const task = join(root, "task");
  const file = join(project, "generated", "clip.mp4");
  await mkdir(dirname(file), { recursive: true });
  await mkdir(task);
  await writeFile(file, "video-body");
  const server = createServer(async (request, response) => {
    const body = [];
    for await (const chunk of request) body.push(chunk);
    assert.equal(request.url, "/internal/v1/video-library/import?filename=generated%2Fclip.mp4");
    assert.equal(request.headers.authorization, "Bearer runtime-token");
    assert.equal(request.headers["x-tugantry-principal"], "employee-a");
    assert.equal(request.headers["x-tugantry-task-id"], "1".repeat(32));
    assert.equal(request.headers["x-tugantry-run-id"], "2".repeat(32));
    assert.equal(Buffer.concat(body).toString(), "video-body");
    response.writeHead(202, { "content-type": "application/json" });
    response.end('{"id":"video-1","status":"queued"}');
  });
  await new Promise((resolveListen) => server.listen(0, "127.0.0.1", resolveListen));
  t.after(() => server.close());
  const source = await openProjectVideo({ projectRoot: project, taskCwd: task, requestedPath: file });
  const result = await uploadProjectVideo({
    taskAdminURL: `http://127.0.0.1:${server.address().port}/internal/v1/task-admin/execute`,
    taskAdminToken: "runtime-token",
    worker: { principal: "employee-a", legacyTaskID: "1".repeat(32), active: { runId: "2".repeat(32) } },
    source,
  });
  assert.deepEqual(result, { id: "video-1", status: "queued" });
});
