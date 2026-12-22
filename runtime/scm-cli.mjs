#!/usr/bin/env node
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv = process.argv.slice(2);
if (argv.includes("--version") || argv[0] === "version") {
  process.stdout.write("scm version 1.0.0 (TuGantry controlled broker)\n");
  process.exit(0);
}
if (!argv.length || argv.includes("--help") || argv.includes("-h")) {
  process.stdout.write("Git operations: use git status/log/diff/fetch/merge/commit. History: git fetch --deepen=100 --no-tags origin develop; git fetch --unshallow --no-tags origin develop\n");
  process.stdout.write("PR review: scm inspect-pr --pr NUMBER\nscm prepare-approval --pr NUMBER --commit HEAD_SHA --base-commit BASE_SHA --description REVIEW\nscm approval-status --operation-id ID\n");
  process.stdout.write("Edit PR: scm prepare-edit-pr --pr NUMBER --title TITLE --description TEXT | edit-pr-status --operation-id ID\n");
  process.stdout.write("Usage: scm pr --pr NUMBER | merge-pr --pr NUMBER --head SHA --confirm | pr-diff [--purpose prepare-pr|inspect] [--diff-key KEY --offset BYTES] | prepare-pr [--diff-key KEY --title TITLE --description TEXT] | create-pr --change-key KEY --title TITLE --description TEXT --confirm\n       scm prepare-issue --title TITLE --description TEXT\n       scm issue-status --operation-id ID\nRead pr-diff pages until complete=true before drafting. After the user confirms in a later message: tugantry-confirm confirm --confirmation-key KEY\n");
  process.exit(0);
}
const action = argv[0];
if (!new Set(["prepare-edit-pr", "edit-pr-status", "pr-diff", "status", "pull", "prepare-pr", "create-pr", "pr", "merge-pr", "prepare-issue", "issue-status", "inspect-pr", "prepare-approval", "approval-status"]).has(action)) fail("unsupported SCM action; use standard git for repository and history operations");
const options = parseOptions(argv.slice(1));
if (options.purpose !== undefined && (action !== "pr-diff" || !["prepare-pr", "inspect"].includes(options.purpose))) fail("pr-diff purpose must be prepare-pr or inspect");
if (action === "pr-diff" && Object.keys(options).some(key => key !== "purpose")) {
  if (!/^[a-f0-9]{64}$/u.test(options.diffKey || "") || !/^(0|[1-9][0-9]*)$/u.test(options.offset || "") ||
      !Number.isSafeInteger(Number(options.offset)) || Object.keys(options).some(key => !["diffKey", "offset", "purpose"].includes(key))) fail("pr-diff requires --diff-key and a valid --offset from the previous page");
  options.offset = Number(options.offset);
}
if (!["prepare-pr", "pr-diff"].includes(action) && options.diffKey !== undefined) fail("invalid SCM option");
if (action !== "pr-diff" && options.offset !== undefined) fail("invalid SCM option");
if (action === "prepare-pr" && Object.keys(options).length && (!/^[a-f0-9]{64}$/u.test(options.diffKey || "") || typeof options.title !== "string" || typeof options.description !== "string" || Object.keys(options).some(k => !["diffKey","title","description"].includes(k)))) fail("draft preview requires --diff-key, --title and --description");
if (["prepare-edit-pr", "inspect-pr", "prepare-approval"].includes(action) && (!/^[1-9][0-9]{0,9}$/u.test(options.prNumber || "") || Number(options.prNumber) > 2147483647)) fail("a valid --pr number is required");
if (action === "inspect-pr" && Object.keys(options).some((key) => key !== "prNumber")) fail("inspect-pr accepts only --pr");
if (action === "prepare-approval" && (!/^[a-f0-9]{40}$/u.test(options.commit || "") || !/^[a-f0-9]{40}$/u.test(options.baseCommit || "") || !options.description?.trim() || Object.keys(options).some((key) => !["prNumber", "commit", "baseCommit", "description"].includes(key)))) fail("prepare-approval requires --pr, --commit, --base-commit and --description; confirm in a later message");
if (!["inspect-pr", "prepare-approval"].includes(action) && (options.commit || options.baseCommit)) fail("invalid SCM option");
if (action === "prepare-edit-pr" && (!options.title?.trim() || !options.description?.trim() || Object.keys(options).some(key => !["prNumber", "title", "description"].includes(key)))) fail("prepare-edit-pr requires only --pr, --title and --description");
if (action === "prepare-issue" && (!options.title?.trim() || !options.description?.trim() || Object.keys(options).some((key) => !["title", "description"].includes(key)))) fail("prepare-issue requires only --title and --description; use tugantry-confirm after user confirmation");
if (["edit-pr-status", "issue-status", "approval-status"].includes(action) && (!/^[a-f0-9]{32}$/u.test(options.operationId || "") || Object.keys(options).some((key) => key !== "operationId"))) fail("issue-status requires only --operation-id");
if (!["edit-pr-status", "issue-status", "approval-status"].includes(action) && options.operationId) fail("invalid SCM option");
if (action === "create-pr" && (!options.confirm || !options.changeKey || !options.title || !options.description)) {
  fail("create-pr requires --change-key, --title, --description and --confirm after explicit user confirmation");
}
if (["pr", "merge-pr"].includes(action)) {
  if (!/^[1-9][0-9]{0,8}$/.test(options.prNumber || "")) fail("pr requires a positive --pr number");
  options.prNumber = Number(options.prNumber);
}
if (action === "merge-pr" && (!options.confirm || !/^[a-f0-9]{40}$/.test(options.headSHA || ""))) fail("merge-pr requires --head SHA and --confirm after an explicit merge request");
const body = await postBridgeBroker(
  process.env.TUGANTRY_SCM_BROKER_URL || "http://127.0.0.1:8787/internal/v1/scm/agent",
  { cwd: process.cwd(), action, ...options, runId: process.env.TUGANTRY_RUN_ID, scriptCallId: process.env.TUGANTRY_SCM_CALL_ID },
  { timeoutMs: 120000, unavailableMessage: "TuGantry SCM broker is unavailable", failedLabel: "SCM" },
).catch((err) => fail(err.message));
process.stdout.write(JSON.stringify(body, null, 2) + "\n");

function parseOptions(values) {
  const result = {};
  for (let index = 0; index < values.length; index += 1) {
    const value = values[index];
    if (value === "--confirm") { result.confirm = true; continue; }
    const key = { "--pr": "prNumber", "--head": "headSHA", "--change-key": "changeKey", "--diff-key": "diffKey", "--offset": "offset", "--purpose": "purpose", "--title": "title", "--description": "description", "--operation-id": "operationId", "--commit": "commit", "--base-commit": "baseCommit" }[value];
    if (!key || index + 1 >= values.length || Object.hasOwn(result, key)) fail("invalid SCM option");
    result[key] = values[++index];
  }
  return result;
}

function fail(message) {
  const guidance = {
    scm_pr_title_invalid: "请修改标题后重新拟稿。标题须为非空单行，最多 120 个 UTF-8 字节。",
    scm_pr_description_invalid: "请修改说明后重新拟稿。说明不能为空、不能含空字符，最多 8000 个 UTF-8 字节。",
    scm_pr_file_limit: "本次超过 100 个变更文件，请按交付范围拆分改动后重新预览。",
    scm_pr_paths_unsupported: "变更路径含控制字符，请修正路径后重新预览。",
    scm_pr_diff_requires_reading: "差异超过单次摘要预算。执行 scm pr-diff --purpose prepare-pr，按 nextOffset 续读至 complete=true，再在当前任务拟稿并 prepare-pr。",
    scm_pr_diff_incomplete: "本轮缺少完整的分页正文。尚未读取首页时先执行 scm pr-diff --purpose prepare-pr。逐页直接返回完整 JSON，读到 complete=true 后再拟稿。",
    scm_pr_diff_expired: "差异快照已失效，请重新执行 scm pr-diff。",
    scm_pr_diff_read_failed: "差异读取或临时存储失败，请检查任务运行环境后重新执行 scm pr-diff。",
    scm_pr_diff_timeout: "差异读取超时，请在当前任务检查仓库状态后重新读取。",
    scm_pr_diff_cancelled: "本次差异读取已取消，可在当前任务重新读取。",
    scm_pr_preview_stale: "代码或预览内容已变化，请重新读取差异并展示完整预览，等待用户确认。",
    invalid_scm_diff_offset: "续读位置无效，请使用上一页的 diffKey 和 nextOffset，或重新执行 scm pr-diff。",
  };
  if (guidance[message]) message += ` ${guidance[message]}`;
  if (message === "scm_history_required") message += ": 历史不足，尚未合并或生成 PR 预览。按需执行 git fetch --deepen=100 --no-tags origin develop；确需完整历史时执行 git fetch --unshallow --no-tags origin develop，然后重新执行原操作。";
  process.stderr.write(message.replaceAll("gitea", "scm") + "\n"); process.exit(2);
}
