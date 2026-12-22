import { artifactEventsFromToolOutput } from "./artifact-event.mjs";
import { buildCompactionEvent, compactedContextUsage, usageFromCodexTokenUsage } from "./context-usage.mjs";

const turnAbortedControlPattern = /^<turn_aborted>\r?\nThe user interrupted the previous turn on purpose\. Any running unified exec processes may still be running in the background\. If any tools\/commands were aborted, they may have partially executed\.\r?\n<\/turn_aborted>(?:\r?\n)*/;

export function normalizeCodexUserText(value) {
  if (typeof value !== "string") return "";
  // Codex may serialize localImage inputs as leading empty image tags in its
  // persisted user text. They are transport metadata, not another user prompt.
  // Restrict removal to platform upload paths; preserve quoted/user-authored XML.
  return value.replace(turnAbortedControlPattern, "").replace(
    /^(?:<image name=\[Image #\d+\] path="\/workspace\/\.tugantry\/projects\/[^/"\r\n]+\/tasks\/[^/"\r\n]+\/uploads\/(?:(?<attachment>[a-f0-9]{32})\.attachment\/\k<attachment>|[a-f0-9]{32})\.(?:jpg|png)">\s*<\/image>\s*)+/,
    "",
  );
}

function limited(value, max = 65536) {
  const text = typeof value === "string" ? value : "";
  return text.length > max ? { text: text.slice(0, max), truncated: true } : { text, truncated: false };
}

function tool(item) {
  if (!item || typeof item !== "object" || typeof item.id !== "string") return null;
  if (item.type === "commandExecution") return { id: item.id, name: "bash", summary: limited(item.command || "", 2048).text };
  if (item.type === "fileChange") {
    const paths = Array.isArray(item.changes) ? item.changes.map((change) => change?.path).filter((path) => typeof path === "string") : [];
    return { id: item.id, name: "apply_patch", summary: limited(paths.join(", "), 2048).text };
  }
  if (item.type === "mcpToolCall") return { id: item.id, name: `${item.server || "mcp"}/${item.tool || "tool"}`, summary: "" };
  if (item.type === "dynamicToolCall") return { id: item.id, name: item.namespace ? `${item.namespace}/${item.tool || "tool"}` : item.tool || "tool", summary: "" };
  if (item.type === "webSearch") return { id: item.id, name: "web_search", summary: limited(item.query || "", 2048).text };
  return null;
}

function toolOutput(item) {
  if (item?.type === "commandExecution") return item.aggregatedOutput || "";
  if (item?.type === "fileChange") return Array.isArray(item.changes)
    ? item.changes.map((change) => change?.path).filter(Boolean).join("\n") : "";
  if (item?.type === "mcpToolCall") {
    if (item.error) return typeof item.error === "string" ? item.error : JSON.stringify(item.error);
    if (item.result == null) return "";
    return typeof item.result === "string" ? item.result : JSON.stringify(item.result);
  }
  if (item?.type === "dynamicToolCall" && Array.isArray(item.contentItems)) {
    return item.contentItems.map((content) => content?.text).filter((text) => typeof text === "string").join("\n");
  }
  return "";
}

function failed(item) {
  return ["failed", "declined"].includes(item?.status) || item?.success === false || Boolean(item?.error);
}

function mostCompleteOutput(streamed, completed) {
  const live = typeof streamed === "string" ? streamed : "";
  const final = typeof completed === "string" ? completed : "";
  if (!live) return final;
  if (!final) return live;
  if (final.includes(live)) return final;
  if (live.includes(final)) return live;
  // The rollout and thread serializers can differ by a final line ending.
  if (final.trimEnd().includes(live.trimEnd())) return final;
  // A fast command can write before app-server publishes item/started. In
  // that case started.aggregatedOutput is the prefix and later deltas are the
  // suffix, while item/completed may contain only one side of that boundary.
  // The live accumulator is the only value that preserves their ordering.
  return live;
}

export class CodexEventMapper {
  constructor({ outputLimit = 65536, modelId = "", systemTokens = null } = {}) {
    this.outputLimit = outputLimit;
    this.modelId = modelId;
    this.systemTokens = systemTokens;
    this.lastContextWindow = null;
    this.compactedItems = new Set();
    this.compactionSeq = 0;
    this.sawItemCompaction = false;
    this.outputs = new Map();
    this.completedTools = new Map();
    this.reasoning = new Set();
    this.streamedMessages = new Set();
  }

  needsCompletionReadback() { return this.completedTools.size > 0; }

  matchesCompletionReadbackTurn(turn) {
    return (Array.isArray(turn?.items) ? turn.items : []).some((item) =>
      item?.type === "commandExecution" &&
      typeof item.id === "string" &&
      this.completedTools.has(item.id));
  }

  completionReadbackImproves(turn) {
    for (const item of Array.isArray(turn?.items) ? turn.items : []) {
      if (item?.type !== "commandExecution" || typeof item.id !== "string") continue;
      const previous = this.completedTools.get(item.id);
      if (!previous) continue;
      const value = limited(mostCompleteOutput(previous.output, toolOutput(item)));
      if (value.text !== previous.output || value.truncated !== previous.truncated) return true;
    }
    return false;
  }

  completionReadbackEvents(events) {
    const corrections = [];
    for (const event of Array.isArray(events) ? events : []) {
      if (event?.type !== "tool_end" || typeof event.data?.id !== "string") continue;
      const previous = this.completedTools.get(event.data.id);
      if (!previous) continue;
      const value = limited(mostCompleteOutput(previous.output, event.data.output));
      const state = event.data.state === "failed" ? "failed" : previous.state;
      if (state === previous.state && value.text === previous.output && value.truncated === previous.truncated) continue;
      const corrected = { ...previous, state, output: value.text, truncated: value.truncated };
      this.completedTools.set(event.data.id, corrected);
      corrections.push({ type: "tool_end", data: corrected });
      if (corrected.state !== "failed") corrections.push(...artifactEventsFromToolOutput(value.text, corrected.id));
    }
    return corrections;
  }

  rolloutCorrections(turns, turnID) {
    if (turns.has(turnID)) return this.completionReadbackEvents(turns.get(turnID));
    // Some providers return a different transport Turn ID. Only an unambiguous
    // command match can identify the relevant rollout in that case.
    const matches = [...turns.values()].filter(events =>
      events.some(event => event.type === "tool_end" && this.completedTools.has(event.data?.id)));
    return matches.length === 1 ? this.completionReadbackEvents(matches[0]) : [];
  }

  completionItems(turn) {
    const commands = (Array.isArray(turn?.items) ? turn.items : []).filter(item => item?.type === "commandExecution");
    return this.completionReadbackEvents(commands.map(item => ({
      type: "tool_end", data: { id: item.id, output: toolOutput(item), state: failed(item) ? "failed" : "completed" },
    })));
  }

  map(method, params = {}) {
    if (method === "turn/started") return [{ type: "status", data: { state: "running" } }];
    if (method === "thread/tokenUsage/updated") {
      const usage = usageFromCodexTokenUsage(params.tokenUsage, this.modelId, undefined, { systemTokens: this.systemTokens });
      if (usage) this.lastContextWindow = usage.contextWindow;
      return usage ? [{ type: "context_usage", data: usage }] : [];
    }
    if (method === "thread/compacted") {
      if (this.sawItemCompaction) {
        this.sawItemCompaction = false;
        return [];
      }
      this.compactionSeq += 1;
      const compacted = buildCompactionEvent({ id: `codex-compact-${this.compactionSeq}`, reason: "auto" });
      const usage = compactedContextUsage(this.modelId, {
        reportedContextWindow: this.lastContextWindow,
        engine: "codex",
        systemTokens: this.systemTokens,
        updatedAt: compacted.data.timestamp,
      });
      return usage ? [compacted, { type: "context_usage", data: usage }] : [compacted];
    }
    if (method === "item/agentMessage/delta" && typeof params.delta === "string") {
      if (typeof params.itemId === "string") this.streamedMessages.add(params.itemId);
      return [{ type: "text_delta", data: params.delta }];
    }
    if (["item/reasoning/textDelta", "item/reasoning/summaryTextDelta"].includes(method) && typeof params.delta === "string") {
      const events = [];
      if (!this.reasoning.has(params.itemId)) {
        this.reasoning.add(params.itemId);
        events.push({ type: "thinking_start", data: {} });
      }
      events.push({ type: "thinking_delta", data: params.delta });
      return events;
    }
    if (method === "item/commandExecution/outputDelta" && typeof params.itemId === "string" && typeof params.delta === "string") {
      const current = (this.outputs.get(params.itemId) || "") + params.delta;
      const value = limited(current);
      this.outputs.set(params.itemId, value.text);
      return [{ type: "tool_update", data: { id: params.itemId, name: "bash", summary: "", output: value.text, truncated: value.truncated } }];
    }
    if (method === "item/mcpToolCall/progress" && typeof params.itemId === "string") {
      const text = typeof params.message === "string" ? params.message : "";
      const value = limited(text);
      return [{ type: "tool_update", data: { id: params.itemId, name: "mcp", summary: "", output: value.text, truncated: value.truncated } }];
    }
    if (method === "item/started") {
      // Wait for the first actual delta. Some Responses-compatible deployments
      // emit an empty reasoning item, which must not create an empty UI card.
      if (params.item?.type === "reasoning") return [];
      if (params.item?.type === "contextCompaction") {
        return [{ type: "status", data: { state: "running", phase: "model_compacting", startedAt: new Date().toISOString() } }];
      }
      const info = tool(params.item);
      if (!info) return [];
      const events = [{ type: "tool_start", data: info }];
      const initialOutput = params.item?.type === "commandExecution" && typeof params.item.aggregatedOutput === "string"
        ? params.item.aggregatedOutput
        : "";
      if (initialOutput) {
        const value = limited(initialOutput);
        this.outputs.set(params.item.id, value.text);
        events.push({ type: "tool_update", data: { ...info, output: value.text, truncated: value.truncated } });
      }
      return events;
    }
    if (method === "item/completed") {
      if (params.item?.type === "contextCompaction") {
        const itemId = typeof params.item.id === "string" && params.item.id ? params.item.id : "";
        if (itemId && this.compactedItems.has(itemId)) return [];
        if (itemId) this.compactedItems.add(itemId);
        this.sawItemCompaction = true;
        this.compactionSeq += 1;
        const compacted = buildCompactionEvent({ id: itemId || `codex-compact-${this.compactionSeq}`, reason: "auto" });
        const usage = compactedContextUsage(this.modelId, {
          reportedContextWindow: this.lastContextWindow,
          engine: "codex",
          systemTokens: this.systemTokens,
          updatedAt: compacted.data.timestamp,
        });
        return usage ? [compacted, { type: "context_usage", data: usage }] : [compacted];
      }
      if (params.item?.type === "reasoning") {
        if (this.reasoning.delete(params.item.id)) return [{ type: "thinking_end", data: {} }];
        const text = [...(Array.isArray(params.item.summary) ? params.item.summary : []), ...(Array.isArray(params.item.content) ? params.item.content : [])].filter((value) => typeof value === "string").join("\n");
        return text ? [{ type: "thinking_start", data: {} }, { type: "thinking_delta", data: text }, { type: "thinking_end", data: {} }] : [];
      }
      if (params.item?.type === "agentMessage" && typeof params.item.id === "string") {
        const streamed = this.streamedMessages.delete(params.item.id);
        return !streamed && typeof params.item.text === "string" && params.item.text
          ? [{ type: "text_delta", data: params.item.text }]
          : [];
      }
      const info = tool(params.item);
      if (!info) return [];
      const value = limited(mostCompleteOutput(this.outputs.get(params.item.id), toolOutput(params.item)), this.outputLimit);
      this.outputs.delete(params.item.id);
      const isFailed = failed(params.item);
      const completed = { ...info, output: value.text, truncated: value.truncated, state: isFailed ? "failed" : "completed" };
      this.completedTools.set(params.item.id, completed);
      return [
        { type: "tool_end", data: completed },
        ...(isFailed ? [] : artifactEventsFromToolOutput(value.text, info.id)),
      ];
    }
    if (method === "turn/completed") {
      const status = params.turn?.status;
      // app-server can omit the first command-output chunk from both the live
      // delta stream and item/completed, while the completed Turn already has
      // the fully persisted item. Reconcile by tool ID before the terminal
      // event so the live journal and browser receive the same complete output
      // that later history replay would expose.
      const events = this.completionItems(params.turn);
      this.completedTools.clear();
      if (status === "completed") return [...events, { type: "done", data: { reason: "complete" } }];
      return [...events, { type: "error", data: { code: status === "interrupted" ? "aborted" : "codex_rejected" } }];
    }
    if (method === "error") return params.willRetry === true ? [] : [{ type: "error", data: { code: "codex_error" } }];
    return [];
  }
}

export function codexThreadHistory(thread) {
  const fallback = Number.isFinite(thread?.createdAt) ? new Date(thread.createdAt * 1000).toISOString() : new Date(0).toISOString();
  return (Array.isArray(thread?.turns) ? thread.turns : []).map((turn, turnIndex) => {
    const events = [];
    let message = "";
    let primaryUserSeen = false;
    for (const item of Array.isArray(turn.items) ? turn.items : []) {
      if (item?.type === "userMessage") {
        const text = normalizeCodexUserText((Array.isArray(item.content) ? item.content : []).map((content) => content?.text).filter((value) => typeof value === "string").join("\n"));
        if (!text) continue;
        if (!primaryUserSeen) {
          message = text;
          primaryUserSeen = true;
        } else if (text) {
          events.push({
            type: "user_guidance",
            data: {
              id: typeof item.id === "string" ? item.id : `${typeof turn?.id === "string" && turn.id ? turn.id : `turn-${turnIndex + 1}`}:guidance-${events.length + 1}`,
              message: text,
              createdAt: Number.isFinite(item.createdAt) ? new Date(item.createdAt * 1000).toISOString() : fallback,
            },
          });
        }
      } else if (item?.type === "reasoning") {
        const text = [...(Array.isArray(item.summary) ? item.summary : []), ...(Array.isArray(item.content) ? item.content : [])].join("\n");
        if (text) events.push({ type: "thinking_start", data: {} }, { type: "thinking_delta", data: text }, { type: "thinking_end", data: {} });
      } else if (item?.type === "agentMessage" && typeof item.text === "string" && item.text) {
        events.push({ type: "text_delta", data: item.text });
      } else if (item?.type === "contextCompaction") {
        events.push(buildCompactionEvent({
          id: typeof item.id === "string" && item.id ? item.id : `${typeof turn?.id === "string" && turn.id ? turn.id : `turn-${turnIndex + 1}`}:compact-${events.length + 1}`,
          reason: "auto",
          timestamp: Number.isFinite(item.createdAt) ? new Date(item.createdAt * 1000).toISOString() : fallback,
        }));
      } else {
        const info = tool(item);
        if (info) {
          const value = limited(toolOutput(item));
          const isFailed = failed(item);
          events.push({ type: "tool_start", data: info }, { type: "tool_end", data: { ...info, output: value.text, truncated: value.truncated, state: isFailed ? "failed" : "completed" } });
          if (!isFailed) events.push(...artifactEventsFromToolOutput(value.text, info.id));
        }
      }
    }
    // History may be read while the live Turn is still emitting events.
    if (turn.status !== "inProgress") {
      events.push(turn.status === "completed" ? { type: "done", data: { reason: "complete" } } : { type: "error", data: { code: turn.status === "interrupted" ? "aborted" : "codex_rejected" } });
    }
    const timestamp = Number.isFinite(turn.startedAt) ? new Date(turn.startedAt * 1000).toISOString() : fallback;
    return { id: turn.id, message, events, createdAt: timestamp };
  }).filter((turn) => turn.message || turn.events.length > 1);
}

// Keep the rollout timeline (including guidance and reasoning), but a rollout
// can lag thread/read for one command even when it has caught up for another.
export function reconcileRolloutArtifacts(recovered, threadEvents) {
  const completions = new Map(threadEvents.filter(e => e.type === "tool_end").map(e => [e.data.id, e]));
  const cards = new Map();
  for (const event of threadEvents) {
    if (event.type !== "artifact") continue;
    const id = event.data.toolCallId;
    if (!cards.has(id)) cards.set(id, []);
    cards.get(id).push(event);
  }
  const replaced = new Set();
  const events = [];
  for (const event of recovered) {
    if (event.type === "artifact" && replaced.has(event.data.toolCallId)) continue;
    const id = event.data?.id;
    const primary = event.type === "tool_end" && completions.get(id);
    if (primary) {
      const published = cards.get(id) || [];
      cards.delete(id);
      const threadIsMoreComplete = primary.data.output !== event.data.output &&
        mostCompleteOutput(event.data.output, primary.data.output) === primary.data.output;
      if (primary.data.state === "failed" || (event.data.state !== "failed" && published.length && threadIsMoreComplete)) {
        events.push(primary, ...published);
        replaced.add(id);
        continue;
      }
    }
    events.push(event);
  }
  // A rollout snapshot can end before the final command result is persisted.
  for (const [id, published] of cards) events.push(completions.get(id), ...published);
  const seenCompactions = new Set(events.filter(e => e.type === "context_compacted").map(e => e.data?.id));
  for (const event of threadEvents) {
    if (event.type === "context_compacted" && !seenCompactions.has(event.data?.id)) {
      events.push(event);
      seenCompactions.add(event.data?.id);
    }
  }
  return events;
}

// Public automation projection uses the employee mapper, with an explicit
// allowlist BEFORE mapping. Never pass raw RPC, reasoning, arguments or artifacts.
// Complete output is bounded before mapping and redacted by automationLog before
// chunking; never truncate an unredacted secret into an unrecognizable prefix.
export function codexPublicProcessEvent(item) {
  if (!item || !['agentMessage', 'commandExecution'].includes(item.type)) return null;
  if (item.type === 'agentMessage' && item.phase != null && !['commentary', 'final_answer'].includes(item.phase)) return null;
  // Codex uses null for a completed command with no stdout/stderr.
  let text = item.type === 'agentMessage' ? item.text : item.aggregatedOutput;
  if (item.type === 'commandExecution' && text == null && ['completed', 'failed'].includes(item.status) && Number.isInteger(item.exitCode) && item.exitCode >= 0 && item.exitCode <= 255) text = '';
  if (typeof text !== 'string' || Buffer.byteLength(text) > 256 * 1024) return { type: 'output_omitted' };
  const safeItem = { id: 'public-output', type: item.type };
  if (item.type === 'agentMessage') safeItem.text = text;
  else {
    const code = Number.isInteger(item.exitCode) && item.exitCode >= 0 && item.exitCode <= 255 ? item.exitCode : null;
    safeItem.aggregatedOutput = `退出码：${code ?? '未提供'}\n${text || '（无输出正文）'}`;
    if (Buffer.byteLength(safeItem.aggregatedOutput) > 256 * 1024) return { type: 'output_omitted' };
    safeItem.status = code !== null && code !== 0 ? 'failed' : 'completed';
  }
  const mapper = new CodexEventMapper({ outputLimit: 256 * 1024 });
  return mapper.map('item/completed', { item: safeItem }).find(event => event.type === 'text_delta' || event.type === 'tool_end') || null;
}
