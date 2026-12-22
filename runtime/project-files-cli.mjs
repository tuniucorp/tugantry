#!/usr/bin/env node

import { basename } from "node:path";
import { publicationTitle, PublishFileError, publishProjectFile } from "./project-file-publisher.mjs";

const argv = process.argv.slice(2);

if (argv.includes("--version") || argv[0] === "version") {
  process.stdout.write("project-files version 1.0.0 (TuGantry Runtime artifact publisher)\n");
  process.exit(0);
}
if (!argv.length || argv.includes("--help") || argv.includes("-h")) {
  process.stdout.write("Usage: project-files publish FILE [--title TITLE]\n");
  process.exit(0);
}
if (argv[0] !== "publish") fail("unsupported project file operation");

const options = parseOptions(argv.slice(1));
const projectID = String(process.env.TUGANTRY_PROJECT_ID || "");
const taskID = String(process.env.TUGANTRY_TASK_ID || "");
const projectRootValue = String(process.env.TUGANTRY_PROJECT_ROOT || "");
if (!/^[a-f0-9]{32}$/u.test(projectID) || !/^[a-f0-9]{32}$/u.test(taskID) || !projectRootValue) fail("project file publishing is unavailable");

const input = { ...options, cwd: process.cwd(), projectID, taskID };
const port = process.env.TUGANTRY_FILE_PUBLISH_PORT;
try {
  let receipt;
  let registration;
  try {
    const taskRoot = port === undefined ? input.cwd : process.env.TUGANTRY_TASK_WORKDIR;
    receipt = await publishProjectFile({ projectID, taskID, projectRoot: projectRootValue, taskRoot }, input);
    const { title, downloadName } = receipt.artifacts[0];
    registration = { title, downloadName, projectPath: receipt.projectPath, sha256: receipt.sha256, size: receipt.size };
  } catch (error) {
    registration = { title: publicationTitle(options.title || basename(options.file)),
      error: error instanceof PublishFileError ? error.message : "无法读取或保存发布文件" };
  }
  if (port !== undefined) {
    if (!/^[1-9]\d{0,4}$/u.test(port) || Number(port) > 65535) throw new Error("invalid broker port");
    const response = await fetch(`http://127.0.0.1:${port}/internal/v1/project-files/publish`, {
      method: "POST", redirect: "error", signal: AbortSignal.timeout(60000),
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ projectID, taskID, ...registration, callID: process.env.TUGANTRY_FILE_CALL_ID || process.env.CODEX_TOOL_CALL_ID,
        runID: process.env.TUGANTRY_RUN_ID, threadID: process.env.CODEX_THREAD_ID }),
    });
    if (!response.ok) {
      const body = await response.json().catch(() => ({}));
      if (response.status === 422 && typeof body.error === "string") throw new PublishFileError(body.error);
      if (response.status === 403) throw new PublishFileError("文件发布未确认，当前命令未绑定活动任务");
      throw new Error("publication_not_confirmed");
    }
    receipt = await response.json();
  }
  if (registration.error) throw new PublishFileError(registration.error);
  process.stdout.write(JSON.stringify(receipt) + "\n");
} catch (error) {
  fail(error instanceof PublishFileError ? error.message : "文件发布未确认，可使用原文件重试");
}

function parseOptions(values) {
  const result = { file: "", title: "" };
  for (let index = 0; index < values.length; index += 1) {
    const value = values[index];
    if (value === "--title") {
      if (index + 1 >= values.length || result.title) fail("--title requires one value");
      result.title = values[++index];
      continue;
    }
    if (value.startsWith("-") || result.file) fail("publish requires exactly one file");
    result.file = value;
  }
  if (!result.file) fail("publish requires a file");
  return result;
}

function fail(message) {
  process.stderr.write(message + "\n");
  process.exit(2);
}
