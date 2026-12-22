const SHANGHAI_DATE_FORMAT = new Intl.DateTimeFormat("en-CA", {
  timeZone: "Asia/Shanghai",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
});
const SUMMARIZATION_SYSTEM_MARKER = "You are a context summarization assistant.";
const DATE_TAG_PREFIX = "[Current date in Asia/Shanghai: ";

export function formatShanghaiDate(value) {
  const date = value instanceof Date ? value : new Date(value);
  if (!Number.isFinite(date.getTime())) return "";
  return SHANGHAI_DATE_FORMAT.format(date);
}

function validTimestamp(value) {
  return typeof value === "number" && Number.isFinite(value) && value > 0;
}

function prependDateToUserMessage(message, dateText) {
  const tag = `${DATE_TAG_PREFIX}${dateText}]`;
  if (typeof message.content === "string") {
    if (message.content.startsWith(tag)) return message;
    return { ...message, content: message.content ? `${tag}\n${message.content}` : tag };
  }
  if (Array.isArray(message.content)) {
    const first = message.content[0];
    if (first?.type === "text" && typeof first.text === "string") {
      if (first.text.startsWith(tag)) return message;
      const nextFirst = { ...first, text: first.text ? `${tag}\n${first.text}` : tag };
      return { ...message, content: [nextFirst, ...message.content.slice(1)] };
    }
    return { ...message, content: [{ type: "text", text: tag }, ...message.content] };
  }
  return message;
}

export function projectStableDateContext(context, { now = () => Date.now(), memo = null } = {}) {
  if (!context || typeof context !== "object" || !Array.isArray(context.messages) || context.messages.length === 0) {
    return context;
  }
  if (typeof context.systemPrompt === "string" && context.systemPrompt.includes(SUMMARIZATION_SYSTEM_MARKER)) {
    return context;
  }

  let lastDate = "";
  let changed = false;
  let lastUserIndex = -1;
  const nextMessages = new Array(context.messages.length);

  for (let i = 0; i < context.messages.length; i++) {
    const msg = context.messages[i];
    if (msg?.role !== "user") {
      nextMessages[i] = msg;
      continue;
    }
    lastUserIndex = i;
    const msgDate = validTimestamp(msg.timestamp) ? formatShanghaiDate(msg.timestamp) : "";
    if (!msgDate || msgDate <= lastDate) {
      nextMessages[i] = msg;
      continue;
    }
    lastDate = msgDate;
    let projected = memo?.get(msg)?.date === msgDate ? memo.get(msg).projected : null;
    if (!projected) {
      projected = prependDateToUserMessage(msg, msgDate);
      if (memo && projected !== msg) memo.set(msg, { date: msgDate, projected });
    }
    if (projected !== msg) changed = true;
    nextMessages[i] = projected;
  }

  // Fallback only if zero user messages carried a valid timestamp.
  if (!lastDate && lastUserIndex >= 0) {
    const fallbackDate = formatShanghaiDate(now());
    if (fallbackDate) {
      const target = nextMessages[lastUserIndex];
      const projected = prependDateToUserMessage(target, fallbackDate);
      if (projected !== target) {
        nextMessages[lastUserIndex] = projected;
        changed = true;
      }
    }
  }

  return changed ? { ...context, messages: nextMessages } : context;
}

// Install AFTER modelDiagnostics and BEFORE imageContext so execution order is:
// compactionPolicy -> imageContext.project -> stableDateContext -> modelDiagnostics -> modelRequestLimit.
export function installStableDateContext(session, { now = () => Date.now() } = {}) {
  const original = session.agent.streamFunction;
  const memo = new WeakMap();
  let compacting = false;
  let disposed = false;
  const unsubscribe = session.subscribe((event) => {
    if (event?.type === "compaction_start") compacting = true;
    else if (event?.type === "compaction_end") compacting = false;
  });
  const wrapped = async (model, context, options = {}) => {
    const nextContext = !disposed && !compacting
      ? projectStableDateContext(context, { now, memo })
      : context;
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
