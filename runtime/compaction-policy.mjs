const SUMMARIZATION_SYSTEM_MARKER = "You are a context summarization assistant.";
const CONVERSATION_OPEN = "<conversation>\n";
const CONVERSATION_CLOSE = "\n</conversation>";

export const TUGANTRY_COMPACTION_HISTORY_FOCUS = [
  "TuGantry 业务与长期任务保真要求：",
  "1. 必须原样保留用户明确交代、口头补充或纠正过的业务口径、计算公式、分类归属、筛选/剔除条件和边界例外（即使尚未写入 Skill 或脚本也不得概括省略）；",
  "2. 必须原样保留用户要求的固定输出格式、表格列名/维度顺序、必填指标及明确禁止省略或简化的内容；",
  "3. 保留已确认使用的数据源/表名、Skill 名称、脚本/模板文件名、关键基准数值与已验证结论；",
  "4. 在增量更新 <previous-summary> 时，除非用户在最新对话中明确推翻，否则不得删减原有仍有效的业务口径、计算规则、输出格式要求和用户偏好；",
  "5. 对用户反复强调但尚未固化进 Skill 或脚本的长期口头规则，请在 Constraints & Preferences 中显式标注，便于后续严格遵守。",
].join("\n");

export const TUGANTRY_COMPACTION_TURN_PREFIX_FOCUS =
  "TuGantry 拆轮前缀保真要求：保留本轮前半段中用户明确提出或确认的业务口径、计算规则、固定指标/表格列要求及关键中间数值，确保后半段继续执行时输出不走样。";

function detectSummaryKind(text) {
  if (text.includes("## Constraints & Preferences")) return "history";
  if (text.includes("## Context for Suffix")) return "turn_prefix";
  return "";
}

export function augmentCompactionContext(context) {
  if (!context || typeof context !== "object") return context;
  if (typeof context.systemPrompt !== "string" || !context.systemPrompt.includes(SUMMARIZATION_SYSTEM_MARKER)) {
    return context;
  }
  if (!Array.isArray(context.messages) || context.messages.length !== 1) return context;
  const message = context.messages[0];
  if (message?.role !== "user" || !Array.isArray(message.content) || message.content.length === 0) return context;
  const first = message.content[0];
  if (first?.type !== "text" || typeof first.text !== "string") return context;
  if (!first.text.includes(CONVERSATION_OPEN) || !first.text.includes(CONVERSATION_CLOSE)) return context;

  const kind = detectSummaryKind(first.text);
  if (!kind) return context;
  const focus = kind === "history" ? TUGANTRY_COMPACTION_HISTORY_FOCUS : TUGANTRY_COMPACTION_TURN_PREFIX_FOCUS;
  if (first.text.includes(focus)) return context;

  const separator = first.text.includes("\n\nAdditional focus:") ? "\n\n" : "\n\nAdditional focus:\n";
  const nextFirst = { ...first, text: `${first.text}${separator}${focus}` };
  const nextContent = [nextFirst, ...message.content.slice(1)];
  return {
    ...context,
    messages: [{ ...message, content: nextContent }],
  };
}

// Wrap session.agent.streamFunction without overriding session_before_compact,
// keeping Pi's native fromHook=false file-op tracking and retry callbacks intact.
export function installCompactionPolicy(session) {
  const original = session.agent.streamFunction;
  let compacting = false;
  let disposed = false;
  const unsubscribe = session.subscribe((event) => {
    if (event?.type === "compaction_start") compacting = true;
    else if (event?.type === "compaction_end") compacting = false;
  });
  const wrapped = async (model, context, options = {}) => {
    const nextContext = !disposed && compacting ? augmentCompactionContext(context) : context;
    return original.call(session.agent, model, nextContext, options);
  };
  session.agent.streamFunction = wrapped;
  return {
    dispose() {
      disposed = true;
      compacting = false;
      unsubscribe();
      if (session.agent.streamFunction === wrapped) session.agent.streamFunction = original;
    },
  };
}
