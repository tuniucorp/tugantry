// Only upstream identity and model responses are replaced. The supervisor,
// authorization dispatch, CLI, Git snapshots, SDK and persisted journal are real.
import { AgentSession } from "@earendil-works/pi-coding-agent";
import { createAssistantMessageEventStream } from "@earendil-works/pi-ai";
import { access, appendFile, readFile, writeFile } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";
import { join } from "node:path";
import { previewScenario, restartScenario } from "./scm-preview-scenarios.mjs";

const scenario = process.env.TUGANTRY_TEST_SCENARIO;
const taskAdminURL = process.env.TUGANTRY_TASK_ADMIN_URL, principal = process.env.RESOURCE_KEY;
const modelResponsesURL = process.env.TUGANTRY_LITELLM_BASE_URL + "/responses";
const previousFetch = globalThis.fetch;
let identityRequests = 0;
const restart = scenario.startsWith("scm_restart_") ? scenario.slice("scm_restart_".length) : "";
async function pause(step, signal) {
  const marker = join(process.cwd(), "scm-change-" + step);
  await writeFile(marker, "ready");
  for (let attempts = 0; attempts < 1000 && !signal?.aborted; attempts++) {
    if (await access(marker + "-done").then(() => true, () => false)) return;
    await delay(10);
  }
  if (!signal?.aborted) throw new Error("fixture_change_timeout");
}

globalThis.fetch = async (input, init) => {
  if (restart === "register" && String(input) === modelResponsesURL) {
    await pause("register", init.signal);
    return Response.json({ output: [{ content: [{ type: "output_text", text: JSON.stringify({ title: "旧版摘要", description: "旧版说明" }) }] }] });
  }
  if (String(input) !== taskAdminURL) return previousFetch(input, init);
  const body = JSON.parse(init.body);
  if (body.principal !== principal || !/^[a-f0-9]{32}$/.test(body.runId)) throw new Error("unexpected_scm_identity_request");
  if (body.action === "gitea_create_pull_request" && ["confirm", "unknown"].includes(restart)) {
    await appendFile(join(process.cwd(), "scm-create-requests"), JSON.stringify(body.project) + "\n");
    if (restart === "unknown") return Response.json({ error: "gitea_pr_result_unknown" }, { status: 504 });
    return Response.json({ pullRequest: { number: 1 } });
  }
  if (body.action !== "gitea_context") throw new Error("unexpected_scm_identity_request");
  if (++identityRequests === 15 && scenario === "scm_permission") {
    return Response.json({ error: "private-upstream-denial-detail" }, { status: 403 });
  }
  if (restart === "revoked" && identityRequests === 3) return Response.json({ error: "gitea_not_authorized" }, { status: 403 });
  if (restart === "script_retry_revoked" && identityRequests >= 4) return Response.json({ error: "gitea_not_authorized" }, { status: 403 });
  return Response.json({ username: "runtime-test", displayName: "Runtime Fixture", email: "runtime-test@example.invalid" });
};
const quote = value => "'" + value.replaceAll("'", "'\\''") + "'";
const prompt = AgentSession.prototype.prompt;
AgentSession.prototype.prompt = async function (...args) {
  const url = (await readFile(join(process.cwd(), "scm-broker-url"), "utf8")).trim();
  const cli = `TUGANTRY_SCM_BROKER_URL=${quote(url)} ${quote(process.execPath)} ${quote(new URL("../../scm-cli.mjs", import.meta.url).pathname)}`;
  let requests = 0, paused = false;
  const historicDiffKey = restart.startsWith("initial_draft") && !args[0].includes("普通聊天") && !args[0].includes("查看旧差异")
    ? (await readFile(join(process.cwd(), "scm-historic-diff-key"), "utf8")).trim() : undefined;
  const scripted = restart ? restartScenario(restart, cli, quote, pause, historicDiffKey)
    : scenario.startsWith("scm_preview_") && previewScenario(scenario.slice("scm_preview_".length), cli, quote);
  this.agent.streamFunction = (model, context, options) => {
    const stream = createAssistantMessageEventStream();
    void (async () => {
      const names = context.tools.map(tool => tool.name);
      const safe = names.includes("scm_continue_pr_reading") || names.includes("scm_prepare_current_pr_preview");
      let stop = "stop", content;
      const lastUser = context.messages.findLast(message => message.role === "user");
      const ordinary = JSON.stringify(lastUser?.content).includes("普通聊天");
      if (safe && !paused && ["scm_cancel", "scm_guidance"].includes(scenario)) {
        paused = true;
        await writeFile(join(process.cwd(), "scm-recovery-waiting"), "ready");
        for (let i = 0; i < 1000 && !options.signal?.aborted; i++) {
          if (await access(join(process.cwd(), "scm-release")).then(() => true, () => false)) break;
          await delay(10);
        }
      }
      if (options.signal?.aborted) { stop = "aborted"; content = { type: "text", text: "" }; }
      else if (ordinary || requests > 90) content = { type: "text", text: "普通聊天完成" };
      else if (scripted) content = await scripted(context.messages, names, options.signal);
      else if (scenario === "scm_no_progress" && safe) content = { type: "text", text: "提前结束，没有进展" };
      else if (scenario === "scm_legacy_tool_name" && safe) {
        let command = "scm pr-diff";
        if (names.includes("scm_prepare_current_pr_preview")) {
          const last = context.messages.findLast(message => message.role === "toolResult");
          const { diffKey } = JSON.parse(last.content[0].text);
          command = `scm prepare-pr --diff-key ${diffKey} --title '本轮验收' --description '已通过本轮逐页审阅'`;
        }
        content = { type: "toolCall", id: `scm-${requests}`, name: "bash", arguments: { command } };
      }
      else if (names.includes("scm_continue_pr_reading")) content = { type: "toolCall", id: `scm-${requests}`, name: "scm_continue_pr_reading", arguments: {} };
      else if (names.includes("scm_prepare_current_pr_preview")) content = { type: "toolCall", id: `scm-${requests}`, name: "scm_prepare_current_pr_preview", arguments: { title: "修复完整阅读", description: "离线核对全部差异，等待后续确认。" } };
      else if (scenario === "scm_legacy") content = requests === 0 ? { type: "toolCall", id: "scm-legacy", name: "bash", arguments: { command: `${cli} prepare-pr` } } : { type: "text", text: "兼容摘要要求分页，提前结束" };
      else if (requests < (scenario === "scm_old_unmarked" ? 7 : 14)) {
        let lastPage;
        for (const message of context.messages) {
          if (message.role !== "toolResult") continue;
          try { const value = JSON.parse(message.content.map(part => part.text || "").join("")); if (value.diffKey) lastPage = value; } catch {}
        }
        const purpose = scenario === "scm_old_unmarked" ? "" : " --purpose prepare-pr";
        const command = `${cli} pr-diff${purpose}${lastPage ? ` --diff-key ${lastPage.diffKey} --offset ${lastPage.nextOffset}` : ""}`;
        content = { type: "toolCall", id: `scm-${requests}`, name: "bash", arguments: { command } };
      } else content = { type: "text", text: "本段结束" };
      if (content.stopReason === "length") { stop = "length"; content = content.content; }
      else if (content.type === "toolCall") stop = "toolUse";
      requests++;
      const message = { role: "assistant", api: model.api, provider: model.provider, model: model.id, content: [content], stopReason: stop, timestamp: Date.now(),
        usage: { input: 2843, output: 1377, cacheRead: 118272, cacheWrite: 0, totalTokens: 122492, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, total: 0 } } };
      stream.push({ type: "start", partial: message });
      if (content.type === "text" && content.text) stream.push({ type: "text_delta", contentIndex: 0, delta: content.text, partial: message });
      stream.push({ type: "done", reason: stop, message }); stream.end(message);
    })().catch(error => { stream.push({ type: "error", reason: "error", error: { role: "assistant", content: [], stopReason: "error", errorMessage: error.message } }); stream.end(); });
    return stream;
  };
  const result = await prompt.apply(this, args);
  if (scenario === "scm_post_turn_error" && !args[0].includes("普通聊天")) throw new Error("Cannot continue from message role: assistant");
  return result;
};
