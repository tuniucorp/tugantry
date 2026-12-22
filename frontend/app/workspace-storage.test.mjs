import test from "node:test";
import assert from "node:assert/strict";
import {
  normalizeWorkspaceStorageSummary,
  shouldShowStorageBanner,
  workspaceDiskFullMessage,
  workspaceStorageBannerText,
} from "./workspace-storage.mjs";
import { isWorkspaceDiskFullCode, taskRunTerminalErrorMessage } from "./active-run-recovery.mjs";
import { attachmentFailureMessage, isAttachmentFailureReason } from "./composer-attachments.mjs";

test("workspaceDiskFullMessage distinguishes owner and collaborator", () => {
  const owner = workspaceDiskFullMessage({ shared: false });
  const collaborator = workspaceDiskFullMessage({ shared: true });
  assert.match(owner, /个人存储空间已满/);
  assert.match(owner, /Skills/);
  assert.match(collaborator, /任务所有者/);
  assert.equal(taskRunTerminalErrorMessage("workspace_disk_full", null, { shared: false }), owner);
  assert.equal(taskRunTerminalErrorMessage("workspace_disk_full", null, { shared: true }), collaborator);
  assert.equal(isWorkspaceDiskFullCode("workspace_disk_full"), true);
  assert.equal(isWorkspaceDiskFullCode("runtime_error"), false);
});

test("attachment failure helpers recognize workspace_disk_full", () => {
  assert.equal(isAttachmentFailureReason("workspace_disk_full"), true);
  assert.match(attachmentFailureMessage("workspace_disk_full"), /个人存储空间已满/);
});

test("storage banner visibility and dismissal rules", () => {
  assert.equal(normalizeWorkspaceStorageSummary({ available: false, state: "idle" }), null);

  const ok = normalizeWorkspaceStorageSummary({ available: true, usedBytes: 4e9, availableBytes: 6e9, totalBytes: 10e9, level: "ok" });
  assert.equal(shouldShowStorageBanner(ok, ""), false);

  const warn = normalizeWorkspaceStorageSummary({ available: true, usedBytes: 8.2e9, availableBytes: 1.8e9, totalBytes: 10e9, level: "warning" });
  assert.equal(shouldShowStorageBanner(warn, ""), true);
  assert.equal(shouldShowStorageBanner(warn, "warning"), false);
  assert.match(workspaceStorageBannerText(warn), /82%/);

  const critical = normalizeWorkspaceStorageSummary({ available: true, usedBytes: 9.3e9, availableBytes: 0.7e9, totalBytes: 10e9, level: "critical" });
  assert.equal(shouldShowStorageBanner(critical, "warning"), true);
  assert.match(workspaceStorageBannerText(critical), /即将用尽/);

  const full = normalizeWorkspaceStorageSummary({ available: true, usedBytes: 9.75e9, availableBytes: 0, totalBytes: 9.75e9, level: "full" });
  assert.equal(shouldShowStorageBanner(full, "warning"), true);
  assert.match(workspaceStorageBannerText(full), /已满/);
  assert.match(workspaceStorageBannerText(full), /Skills/);
});
