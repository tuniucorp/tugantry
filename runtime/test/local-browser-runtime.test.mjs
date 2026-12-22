import assert from "node:assert/strict";
import { createReadToolDefinition } from "@earendil-works/pi-coding-agent";
import { spawn } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { join } from "node:path";
import test from "node:test";
import { projectTaskSpec } from "../project-workspace.mjs";
import { storeTaskAttachment } from "../task-attachments.mjs";
import { principal, startSupervisor } from "./helpers/supervisor-fixture.mjs";

function browserCLI(cwd, port, args = ["get", "text", "#comments"]) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [new URL("../local-computer-cli.mjs", import.meta.url).pathname, "browser", ...args], {
      cwd, env: { PATH: process.env.PATH, TUGANTRY_LOCAL_BROWSER_BROKER_URL: `http://127.0.0.1:${port}/internal/v1/integrations/local-browser/agent` },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let stdout = "", stderr = "";
    child.stdout.on("data", value => { stdout += value; });
    child.stderr.on("data", value => { stderr += value; });
    child.once("error", reject);
    child.once("close", code => resolve({ code, stdout, stderr }));
  });
}

test("browser errors cross the running Supervisor and CLI with task binding and no retries", { timeout: 60000 }, async t => {
  const received = [];
  let reply = { status: 200, body: { operation: "dom_get", result: { success: true, data: { text: "原样评论\n附件说明" } } } };
  const token = "browser-test-backend-only-token";
  const backend = createServer(async (req, res) => {
    let raw = "";
    for await (const chunk of req) raw += chunk;
    received.push({ headers: req.headers, body: JSON.parse(raw) });
    if (reply.disconnect === "headers") { req.socket.destroy(); return; }
    if (reply.disconnect === "body") {
      res.writeHead(200, { "content-type": "application/json", "content-length": "1000" });
      res.flushHeaders();
      res.write('{"operation":', () => setImmediate(() => res.destroy()));
      return;
    }
    res.writeHead(reply.status, { "content-type": "application/json" });
    res.end(typeof reply.body === "string" ? reply.body : JSON.stringify(reply.body));
  });
  await new Promise(resolve => backend.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise(resolve => backend.close(resolve)));
  const runtime = await startSupervisor(t, "browser_bridge", {
    TUGANTRY_TASK_ADMIN_URL: `http://127.0.0.1:${backend.address().port}/internal/v1/task-admin/execute`,
    TUGANTRY_TASK_ADMIN_TOKEN: token,
  });
  const project = await runtime.api("/v1/navigation/projects", { method: "POST", body: { name: "Browser fixture", engine: "pi", modelId: "deepseek-flash" } });
  assert.equal(project.status, 201);
  const task = await runtime.api(`/v1/navigation/projects/${project.body.id}/tasks`, { method: "POST", body: { name: "Browser errors", engine: "pi", modelId: "deepseek-flash" } });
  assert.equal(task.status, 201);
  const route = `/v1/projects/${project.body.key}/tasks/${task.body.key}`;
  const runId = "a".repeat(32);
  const started = await runtime.api(`${route}/turns`, { method: "POST", body: { principal, actor: principal, message: "controlled fixture", runId, traceId: runId } });
  assert.equal(started.status, 202);
  await runtime.waitFor(() => existsSync(join(runtime.root, "browser-model-ready")));
  const cwd = projectTaskSpec(runtime.root, project.body.key, task.body.key).cwd;
  const success = await browserCLI(cwd, runtime.port);
  assert.equal(success.code, 0, success.stderr);
  assert.equal(JSON.parse(success.stdout).result.data.text, "原样评论\n附件说明");
  assert.equal(received[0].headers.authorization, `Bearer ${token}`);
  assert.equal(received[0].headers["x-trace-id"], runId);
  assert.equal(received[0].body.principal, principal);
  assert.equal(received[0].body.taskId, task.body.id);
  assert.equal(received[0].body.runId, runId);
  assert.equal(received[0].body.action, "local_browser");
  assert.equal(received[0].body.browserOperation, "dom_get");
  assert.equal(received[0].body.browserSelector, "#comments");

  reply = { status: 200, body: { operation: "click_option", result: { success: true, data: { clicked: true } } } };
  const option = await browserCLI(cwd, runtime.port, ["click-option", "@e2", ".row", "候选 1"]);
  assert.equal(option.code, 0, option.stderr);
  const optionRequest = received.at(-1).body;
  assert.equal(optionRequest.taskId, task.body.id);
  assert.equal(optionRequest.browserOperation, "click_option");
  assert.equal(optionRequest.browserSelector, "@e2");
  assert.equal(optionRequest.browserRowSelector, ".row");
  assert.equal(optionRequest.browserText, "候选 1");

  const doc = "a".repeat(64);
  reply = { status: 200, body: { operation: "set_option_state", result: { success: true, data: { clicked: true, changed: true, before: "unchecked", after: "checked", stateVerified: true, panelClosedAfterClick: false, checkedCount: 1, checkedLabels: ["收团款"], checkedTruncated: false, frameDocument: doc } } } };
  const stateCmd = await browserCLI(cwd, runtime.port, [
    "set-option-state", ".combo-p", ".tree-node", "收团款",
    "--state", "checked", "--target", ".tree-checkbox",
    "--checked-css", ".tree-checkbox1", "--unchecked-css", ".tree-checkbox0",
    "--ancestor", "收款类型", "--frame-ref", "@e12", "--frame-document", doc,
  ]);
  assert.equal(stateCmd.code, 0, stateCmd.stderr);
  const stateRequest = received.at(-1).body;
  assert.equal(stateRequest.browserOperation, "set_option_state");
  assert.equal(stateRequest.browserTargetSelector, ".tree-checkbox");
  assert.equal(stateRequest.browserDesiredState, "checked");
  assert.equal(stateRequest.browserCheckedSelector, ".tree-checkbox1");
  assert.equal(stateRequest.browserUncheckedSelector, ".tree-checkbox0");
  assert.deepEqual(stateRequest.browserAncestors, ["收款类型"]);
  assert.equal(stateRequest.browserFrameRef, "@e12");
  assert.equal(stateRequest.browserFrameDocument, doc);

  reply = { status: 200, body: { operation: "dom_get", result: { success: true, data: { visible_text: "可见基准837" } } } };
  const visible = await browserCLI(cwd, runtime.port, ["get", "visible-text", "@e3"]);
  assert.equal(visible.code, 0, visible.stderr);
  assert.equal(JSON.parse(visible.stdout).result.data.visible_text, "可见基准837");
  assert.equal(received.at(-1).body.browserProperty, "visible_text");
  assert.equal(received.at(-1).body.taskId, task.body.id);
  assert.equal(received.at(-1).body.runId, runId);

  const spec = projectTaskSpec(runtime.root, project.body.key, task.body.key);
  const image = await storeTaskAttachment(spec.uploadsDir, { name: "browser.png", mimeType: "image/png", width: 1, height: 1, data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=" });
  const imageURL = `/api/v1/tasks/${task.body.id}/attachments/${image.id}`;
  reply = { status: 200, body: { operation: "screenshot", result: { attachment: { ...image, url: imageURL } }, artifacts: [{ version: 1, kind: "image", url: imageURL }] } };
  const screenshot = await browserCLI(cwd, runtime.port, ["screenshot"]);
  assert.equal(screenshot.code, 0, screenshot.stderr);
  const captured = JSON.parse(screenshot.stdout);
  assert.equal(captured.result.imagePath, join(spec.uploadsDir, `${image.id}.png`));
  assert.ok(existsSync(captured.result.imagePath));
  assert.deepEqual(captured.artifacts, reply.body.artifacts);
  // The actual fixed SDK Read tool must produce image content, not a path/card.
  const readTool = createReadToolDefinition(cwd);
  const readImage = await readTool.execute("browser-image", { path: captured.result.imagePath }, undefined, undefined, { model: { input: ["text", "image"] } });
  const pixels = readImage.content.find(item => item.type === "image");
  assert.equal(pixels?.mimeType, "image/png");
  assert.deepEqual(Buffer.from(pixels.data, "base64").subarray(0, 8), Buffer.from([137,80,78,71,13,10,26,10]));
  const noVision = await readTool.execute("browser-no-vision", { path: captured.result.imagePath }, undefined, undefined, { model: { input: ["text"] } });
  assert.match(noVision.content.find(item => item.type === "text").text, /does not support images/);

  reply.body.result.imagePath = "/synthetic/other-task/private.png";
  const tamperedPath = await browserCLI(cwd, runtime.port, ["screenshot"]);
  assert.equal(tamperedPath.code, 0, tamperedPath.stderr);
  assert.equal(JSON.parse(tamperedPath.stdout).result.imagePath, captured.result.imagePath);
  const metadataPath = join(spec.uploadsDir, `${image.id}.json`);
  const currentMetadata = await readFile(metadataPath, "utf8");
  const legacyMetadata = JSON.parse(currentMetadata);
  delete legacyMetadata.sha256;
  await writeFile(metadataPath, JSON.stringify(legacyMetadata));
  assert.equal((await browserCLI(cwd, runtime.port, ["screenshot"])).code, 0);
  await writeFile(metadataPath, currentMetadata);
  const originalBytes = await readFile(captured.result.imagePath);
  const changedBytes = Buffer.from(originalBytes);
  changedBytes[changedBytes.length - 1] ^= 1;
  await writeFile(captured.result.imagePath, changedBytes);
  const replacedFile = await browserCLI(cwd, runtime.port, ["screenshot"]);
  assert.equal(replacedFile.code, 2);
  assert.match(replacedFile.stderr, /^local_browser_screenshot_invalid/);
  await writeFile(captured.result.imagePath, originalBytes);

  const otherTask = await runtime.api(`/v1/navigation/projects/${project.body.id}/tasks`, { method: "POST", body: { name: "Other image owner", engine: "pi", modelId: "deepseek-flash" } });
  assert.equal(otherTask.status, 201);
  const otherSpec = projectTaskSpec(runtime.root, project.body.key, otherTask.body.key);
  await mkdir(otherSpec.uploadsDir, { recursive: true });
  const otherImage = await storeTaskAttachment(otherSpec.uploadsDir, { name: "other.png", mimeType: "image/png", width: 1, height: 1, data: originalBytes.toString("base64") });
  reply.body.result.attachment.id = otherImage.id;
  reply.body.result.imagePath = join(otherSpec.uploadsDir, `${otherImage.id}.png`);
  const crossTask = await browserCLI(cwd, runtime.port, ["screenshot"]);
  assert.equal(crossTask.code, 2);
  assert.match(crossTask.stderr, /^local_browser_screenshot_invalid/);
  assert.doesNotMatch(crossTask.stderr, new RegExp(otherTask.body.key));
  const textAttachment = await storeTaskAttachment(spec.uploadsDir, { name: "not-image.txt", mimeType: "text/plain", width: 0, height: 0, data: Buffer.from("not a PNG").toString("base64") });
  reply.body.result.attachment.id = textAttachment.id;
  const wrongFormat = await browserCLI(cwd, runtime.port, ["screenshot"]);
  assert.equal(wrongFormat.code, 2);
  assert.match(wrongFormat.stderr, /^local_browser_screenshot_invalid/);
  reply.body.result.attachment.id = "f".repeat(32);
  const absentImage = await browserCLI(cwd, runtime.port, ["screenshot"]);
  assert.equal(absentImage.code, 2);
  assert.match(absentImage.stderr, /^local_browser_screenshot_invalid/);

  for (const [code, status] of [
    ["local_browser_operation_unsupported", 422], ["local_browser_element_not_found", 422], ["local_browser_selector_invalid", 422],
    ["local_browser_element_not_visible", 422], ["local_browser_element_covered", 422],
    ["local_browser_frame_changed", 409], ["local_browser_option_state_unverifiable", 422], ["local_browser_option_state_not_updated", 422],
    ["local_browser_output_too_large", 502], ["local_browser_timeout", 504],
    ["local_browser_busy", 429], ["local_browser_transport_failed", 502],
    ["local_browser_authorization_failed", 502], ["local_browser_invalid_response", 502],
    ["local_browser_screenshot_invalid", 502], ["local_browser_command_failed", 502],
  ]) {
    reply = { status, body: { error: code } };
    const before = received.length;
    const failure = await browserCLI(cwd, runtime.port, ["click", "#synthetic-submit"]);
    assert.equal(failure.code, 2);
    assert.equal(failure.stdout, "");
    assert.equal(failure.stderr, code + "\n");
    assert.equal(received.length, before + 1);
  }
  for (const [body, code] of [
    ["not-json", "local_browser_invalid_response"], ["null", "local_browser_invalid_response"],
    [{}, "local_browser_invalid_response"], [{ error: "synthetic-private-page" }, "local_browser_command_failed"],
  ]) {
    reply = { status: 200, body };
    const failure = await browserCLI(cwd, runtime.port);
    assert.equal(failure.code, 2);
    assert.equal(failure.stderr, code + "\n");
    assert.doesNotMatch(failure.stderr, /synthetic-private-page|TypeError|SyntaxError/);
  }
  const before = received.length;
  for (const disconnect of ["headers", "body"]) {
    reply = { disconnect };
    const previousCalls = received.length;
    const failure = await browserCLI(cwd, runtime.port, ["click", "#synthetic-submit"]);
    assert.equal(failure.code, 2);
    assert.equal(failure.stdout, "");
    assert.match(failure.stderr, /^local_browser_transport_failed/);
    assert.equal(received.length, previousCalls + 1);
  }
  const afterDisconnects = received.length;
  const outside = await browserCLI(runtime.root, runtime.port);
  assert.equal(outside.code, 2);
  assert.match(outside.stderr, /scm_task_context_unavailable/);
  assert.equal(received.length, afterDisconnects);
  assert.equal(afterDisconnects, before + 2);
  await writeFile(join(runtime.root, "release-model"), "ready");
  const events = await runtime.api(`${route}/turns/${runId}/events`);
  assert.equal(events.body.at(-1).type, "done");
  assert.doesNotMatch(runtime.output(), new RegExp(`${token}|synthetic-private-page`));
  assert.deepEqual(await runtime.stop(), { code: 0, signal: null });
});
