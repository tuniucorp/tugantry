import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Type } from "typebox";
import { defineTool } from "@earendil-works/pi-coding-agent";
import { createImageSnapshots, imageVersion, nativeImage } from "./pi-image-snapshots.mjs";
import { requestSizeDetails, validTurnTerminal } from "./session-history.mjs";
import { log } from "./structured-log.mjs";

const reader = "read_context_images";
const list = "list_context_images";
// Product dispatches with an external effect. A general shell command still
// relies on the usual owner policy and the operation's receipt/idempotency contract.
const managedDispatch = /\b(?:tugantry-confirm\s+confirm|(?:scm|gitea)\s+(?:create-pr|merge-pr)|dws\s+(?:im|mail)\s+[^;&|\n]*\bsend)\b/u;
const refPattern = /^img_([A-Za-z0-9-]{1,64})_(\d{1,5})_([a-f0-9]{24})$/;
const imageRefs = Type.Array(Type.String({ pattern: refPattern.source }), {
  minItems: 1, maxItems: 16, uniqueItems: true, description: "按本步使用顺序排列的当前任务图片编号。",
});
const editInstruction = "需要用程序拼图、裁切或比较像素时，给 bash 的 imageRefs 按所需顺序传入当前图片编号。Python 用 json.loads(os.environ['TUGANTRY_IMAGE_FILES']) 取得本次命令的只读输入文件。目标和坐标明确时用 Pillow 在同一次命令中处理、核验并交付结果。需要看画面再用 read_context_images。";
const note = text => ({ type: "text", text });
const toolsInstruction = "历史图片按当前任务的有效分支和出现顺序编号。需要看细节时，用 read_context_images 一次按顺序取齐本步需要同看的原图，包括目标和仍适用的参考版。先前的文字要求仍有效，以最近的更换或撤销为准。编号或版本有歧义时先列图，仍不确定就询问。纯文字可直接答。只修改用户指定的目标。继续未完成步骤时先核对已有产物和外部操作回执，结果未知的写入不可重放。";
const keyOf = m => JSON.stringify([m.role, m.timestamp, m.toolCallId]);
const nameOf = item => "图片" + item.ordinal + "（" + (item.role === "user" ? "上传" : "工具回图") + "）" + item.version.ref;

function lastTurn(branch, end) {
  const turn = branch.findLastIndex((e, i) => i < end && e.type === "message" && e.message?.role === "user");
  if (turn < 0) return;
  const entries = branch.slice(turn, end);
  const terminal = entries.findLast(e => e.type === "custom" && e.customType === "tugantry.turn_terminal" &&
    e.data?.turnId === branch[turn].id && validTurnTerminal(e.data))?.data;
  const lastAssistant = entries.findLast(e => e.type === "message" && e.message?.role === "assistant")?.message;
  if (terminal ? terminal.type !== "error" : !["aborted", "error", "toolUse"].includes(lastAssistant?.stopReason)) return;
  return { entries, terminal };
}

// A bare continuation after a managed dispatch can inspect receipts/files. A new
// explicit request gets the normal tool set again. Generic shell effects remain
// governed by the existing tool/confirmation contracts.
export function needsReceiptRecovery(branch, message) {
  if (typeof message !== "string" || !/^(继续(?:吧|处理)?|接着(?:做|处理)?|continue|resume)[。.!！\s]*$/iu.test(message.trim())) return false;
  return lastTurn(branch, branch.length)?.entries.some(e => e.message?.role === "assistant" && Array.isArray(e.message.content) && e.message.content.some(b =>
    b.type === "toolCall" && (b.name === "finalize_current_task_dingtalk_group_binding" ||
    (b.name === "bash" && managedDispatch.test(b.arguments?.command))))) === true;
}

export function createPiImageContext({ sessionDir, uploadsDir, taskId: boundTask, ownerUsername, getManager, getContext, bashParameters }) {
  const materialize = createImageSnapshots(sessionDir, uploadsDir);
  const versions = new WeakMap();
  let cached;
  function index() {
    const manager = getManager();
    const task = getContext().taskId;
    const leaf = manager.getLeafId();
    if (cached && cached.leaf === leaf && cached.task === task && cached.manager === manager) return cached;
    const branch = manager.getBranch();
    const items = [], slots = new Map(), messages = new Map(), possible = new Map();
    for (const entry of branch) {
      const m = entry.message;
      if (entry.type !== "message" || !["user", "toolResult"].includes(m?.role) || !Array.isArray(m.content)) continue;
      if (!m.content.some(b => nativeImage(b))) continue;
      const key = keyOf(m);
      if (!possible.has(key)) possible.set(key, []);
      possible.get(key).push(entry);
      messages.set(m, entry);
      if (m.toolName === reader) continue;
      for (const [slot, block] of m.content.entries()) {
        if (!nativeImage(block)) continue;
        const item = { ordinal: items.length + 1, role: m.role, get version() {
          let version = versions.get(block);
          if (!version || version.task !== task || version.entryId !== entry.id || version.slot !== slot) {
            version = { task, entryId: entry.id, slot, value: imageVersion(task, entry.id, slot, block) };
            versions.set(block, version);
          }
          return version.value;
        } };
        items.push(item);
        slots.set(entry.id + ":" + slot, item);
      }
    }
    cached = { manager, leaf, task, branch, items, slots, messages, possible };
    return cached;
  }

  function resolve(ix, ref) {
    const parsed = typeof ref === "string" && refPattern.exec(ref);
    if (!parsed) return;
    const item = ix.slots.get(parsed[1] + ":" + parsed[2]);
    if (item?.version?.ref === ref) return item;
  }
  function ownsTask(task) {
    if (!task || (ownerUsername && getContext().username !== ownerUsername)) return false;
    boundTask ||= task;
    return task === boundTask;
  }
  function authorized(runId, task, signal) {
    signal?.throwIfAborted();
    const current = getContext();
    if (!ownsTask(task) || !runId || current.runId !== runId || current.taskId !== task) throw new Error("当前任务无可用的原图回读权限。");
  }
  function locate(m, ix) {
    if (ix.messages.has(m)) return ix.messages.get(m);
    // Cold restore can normalize legacy base64 blocks into new objects. Never
    // match on filenames or prompt text. Ambiguous associations stay inline.
    const matches = ix.possible.get(keyOf(m))?.filter(e => e.message.content.length === m.content.length &&
      m.content.every((block, i) => {
        const img = nativeImage(block), other = nativeImage(e.message.content[i]);
        return img ? img.mimeType === other?.mimeType && img.data === other.data : !other;
      }));
    if (matches?.length === 1) return matches[0];
  }
  function repeated(ix, refs) {
    const latest = ix.branch.findLast(e => ["user", "toolResult"].includes(e.message?.role));
    return latest?.message?.toolName === reader &&
      JSON.stringify(latest.message.details?.tugantryImageRefs) === JSON.stringify(refs);
  }

  function select(refs) {
    if (!Array.isArray(refs) || !refs.length || refs.length > 16 || new Set(refs).size !== refs.length) throw new Error("请提供不同的任务图片编号。");
    const ix = index();
    const selected = refs.map(ref => resolve(ix, ref));
    if (selected.some(item => !item)) throw new Error("图片编号不属于当前有效分支，请重新列图。");
    return { ix, selected };
  }

  function recheck(ix, refs, runId, taskId, signal) {
    authorized(runId, taskId, signal);
    const current = index();
    if (current !== ix && !refs.every(ref => resolve(current, ref))) throw new Error("任务分支已变化，请重新列图。");
  }

  async function readVersion(item, format) {
    try { return await materialize(item.version, format); }
    catch { throw new Error("图片" + item.ordinal + " 的原版本无法核对。请补充该图或指定另一版本。"); }
  }

  async function withBashImages(refs, signal, execute) {
    const { runId, taskId } = getContext();
    authorized(runId, taskId, signal);
    const { ix, selected } = select(refs);
    const dir = await mkdtemp(join(tmpdir(), "tugantry-images-")).catch(() => {
      throw new Error("无法为本次命令准备临时图片。");
    });
    try {
      const files = [];
      for (const item of selected) {
        authorized(runId, taskId, signal);
        const bytes = await readVersion(item, "bytes");
        const file = join(dir, (files.length + 1) + "." + item.version.mimeType.slice("image/".length));
        try { await writeFile(file, bytes, { mode: 0o400, flag: "wx", signal }); }
        catch {
          signal?.throwIfAborted();
          throw new Error("本次命令的临时图片写入失败。");
        }
        files.push(file);
      }
      recheck(ix, refs, runId, taskId, signal);
      return await execute(files);
    } finally {
      // Cleanup must not turn a completed command or publication into a retry.
      await rm(dir, { recursive: true, force: true }).catch(() => log("warn", "pi_image_input_cleanup_failed", {}, { taskId, runId }));
    }
  }

  const tools = [
    defineTool({ name: list, label: "查看任务图片目录", description: "按当前分支出现顺序列出历史原图编号，页大小 20。从 1 开始。", parameters: Type.Object({
      start: Type.Optional(Type.Integer({ minimum: 1 })),
    }, { additionalProperties: false }),
    async execute(_id, { start = 1 }, signal) {
      const { runId, taskId } = getContext();
      authorized(runId, taskId, signal);
      if (!Number.isSafeInteger(start) || start < 1) throw new Error("图片起点无效。");
      const ix = index();
      const rows = ix.items.slice(start - 1, start + 19).map(item => item.version ? nameOf(item) : "图片" + item.ordinal + " 来源待核对");
      if (start + rows.length <= ix.items.length) rows.push("下一页从 " + (start + rows.length) + " 开始。");
      return { content: [note(rows.join("\n") || "本页没有图片。")], details: {} };
    } }),
    defineTool({ name: reader, label: "读取指定版本原图", description: "将本步要同时查看的目标和参考原图按所给编号和顺序一次取回。仅接受当前任务图片编号。", parameters: Type.Object({
      refs: imageRefs,
    }, { additionalProperties: false }),
    async execute(_id, { refs }, signal) {
      const { runId, taskId } = getContext();
      authorized(runId, taskId, signal);
      const { ix, selected } = select(refs);
      if (repeated(ix, refs)) return { content: [note("这些原图已在上一步共同提供。请依据已核实的信息作答，细节仍无法确认时请用户圈选局部。")], details: { tugantryImageRefs: [...refs], repeated: true } };
      const content = [];
      for (const item of selected) {
        content.push(note(nameOf(item)), await readVersion(item, "image"));
      }
      recheck(ix, refs, runId, taskId, signal);
      return { content, details: { tugantryImageRefs: [...refs] } };
    } }),
  ];

  async function project(context, signal) {
    const { runId, taskId } = getContext();
    if (!runId || !taskId) return context;
    authorized(runId, taskId, signal);
    const ix = index();
    if (!context.tools && ix.items.length) {
      // Pi supplies a serialized, text-only conversation to its summary calls.
      return { ...context, systemPrompt: context.systemPrompt + "\n摘要须保留目标图、仍有效和已替换的模板、原有编号或顺序，以及待核对的步骤和外部操作回执。" };
    }
    const startLeaf = getContext().startLeaf;
    const start = startLeaf ? ix.branch.findIndex(e => e.id === startLeaf) : -1;
    const boundTurn = startLeaf === null || start >= 0;
    const latestUser = ix.branch.findLastIndex(e => e.type === "message" && e.message?.role === "user");
    const failed = lastTurn(ix.branch, boundTurn ? start + 1 : latestUser);
    const notes = [];
    if (getContext().receiptRecovery) notes.push("这次继续只核对已有产物或操作回执。外部动作已发起，若结果无法核实请说明，不得重新执行。");
    if (failed) {
      const cause = requestSizeDetails(failed.terminal);
      if (cause) notes.push("上一轮已确认因本步请求内容超过大小上限而结束。原样重试无效。");
      else if (failed.terminal || failed.entries.some(e => e.message?.stopReason === "error")) notes.push("上一轮已中断。只根据已有回执和明确记录解释原因，不推断错误类别。");
    }
    const canRead = context.tools?.some(t => t.name === reader);
    if (!canRead || !ix.items.length) {
      const tools = !ix.items.length && canRead ? context.tools.filter(t => t.name !== reader && t.name !== list)
        .map(t => t.name === "bash" && bashParameters ? { ...t, parameters: bashParameters } : t) : context.tools;
      return notes.length || tools !== context.tools ? { ...context, tools, systemPrompt: [context.systemPrompt, ...notes].filter(Boolean).join("\n") } : context;
    }
    notes.push(toolsInstruction);
    if (context.tools.some(t => t.name === "bash")) notes.push(editInstruction);
    if (failed) {
      const delivered = failed.entries.findLastIndex(e => e.message?.role === "assistant" && ["stop", "toolUse"].includes(e.message.stopReason));
      const pending = new Set();
      for (const entry of failed.entries.slice(delivered + 1)) {
        const m = entry.message;
        if (!Array.isArray(m?.content)) continue;
        if (m.toolName === reader) {
          for (const ref of m.details?.tugantryImageRefs || []) if (resolve(ix, ref)) pending.add(ref);
        } else for (const [slot, block] of m.content.entries()) {
          const version = nativeImage(block) && ix.slots.get(entry.id + ":" + slot)?.version;
          if (version) pending.add(version.ref);
        }
      }
      if (pending.size) notes.push("上次中断前尚未完成视觉核对。当前步骤需要时按顺序取回这些原版本：" + [...pending].slice(0, 16).join("、") + "。");
    }
    const boundary = context.messages.findLastIndex(m => m.role === "user" || (m.role === "assistant" && ["stop", "toolUse"].includes(m.stopReason)));
    // A steer can arrive between a tool result and the next inference. Both
    // belong to this pending step until an assistant response accepts them.
    const lastDelivered = ix.branch.findLastIndex(e => e.message?.role === "assistant" && ["stop", "toolUse"].includes(e.message.stopReason));
    const pendingEntries = boundTurn ? new Set(ix.branch.slice(Math.max(start, lastDelivered) + 1)) : null;
    const messages = [];
    const checked = new Map();
    for (const [position, m] of context.messages.entries()) {
      if (!Array.isArray(m.content) || !m.content.some(b => nativeImage(b))) { messages.push(m); continue; }
      const entry = locate(m, ix);
      if (!entry) { messages.push(m); continue; }
      const content = [];
      let ordinal = 0;
      for (const [slot, block] of m.content.entries()) {
        const img = nativeImage(block);
        if (!img) { content.push(block); continue; }
        const readback = m.toolName === reader;
        const item = readback ? resolve(ix, entry.message.details?.tugantryImageRefs?.[ordinal++]) : ix.slots.get(entry.id + ":" + slot);
        if (!item?.version || (readback && (item.version.data !== img.data || item.version.mimeType !== img.mimeType))) { content.push(block); continue; }
        if (pendingEntries ? pendingEntries.has(entry) : position >= boundary) {
          if (!readback) content.push(note(nameOf(item)));
          content.push(img);
          continue;
        }
        try {
          if (!checked.has(item.version)) checked.set(item.version, materialize(item.version));
          await checked.get(item.version);
          if (!readback) content.push(note(nameOf(item)));
          // The tool result already contains its original reference label.
        } catch { content.push(img); }
      }
      messages.push({ ...m, content });
    }
    authorized(runId, taskId, signal);
    const current = index();
    if (current !== ix && !current.branch.some(e => e.id === ix.leaf)) throw new Error("任务分支已变化。");
    const last = context.messages.at(-1);
    const repeatedRead = last?.role === "toolResult" && last.toolName === reader && last.details?.repeated === true;
    return { ...context, messages, ...(repeatedRead ? { tools: [] } : {}), systemPrompt: [context.systemPrompt, ...notes].filter(Boolean).join("\n") };
  }
  return { tools, project, withBashImages, imageRefs };
}
