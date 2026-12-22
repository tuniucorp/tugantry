import { resolve, sep } from "node:path";

const shortEscapes = new Set([8, 9, 10, 12, 13]);
// Bytes inside a JSON string, excluding its two structural quotes. Avoid
// allocating a second escaped copy of a potentially large file or data URL.
function encodedBytes(value) {
  let size = Buffer.byteLength(value);
  const escapes = /["\\\u0000-\u001f\ud800-\udfff]/gu;
  let match;
  while ((match = escapes.exec(value))) {
    const code = match[0].charCodeAt(0);
    if (code >= 0xd800) size += 3; // lone surrogate: 3 UTF-8 bytes -> six-byte JSON escape
    else if (code < 32 && !shortEscapes.has(code)) size += 5;
    else size += 1;
  }
  return size;
}

export function requestBodyBytes(body) {
  if (typeof body === "string") return Buffer.byteLength(body);
  if (ArrayBuffer.isView(body) || body instanceof ArrayBuffer) return body.byteLength;
}

function taskRead(call, roots) {
  if (call.name !== "read" || !roots.length) return false;
  if (typeof call.arguments?.path !== "string") return false;
  // Follow the read tool's @ prefix and Unicode space rules. Leave home and URI paths unattributed.
  const path = call.arguments.path.replace(/^@/, "").replace(/[\u00a0\u2000-\u200a\u202f\u205f\u3000]/g, " ");
  if (!path || path.startsWith("~") || path.startsWith("file://")) return false;
  const file = resolve(roots[0], path);
  return roots.some(root => file.startsWith(root + sep));
}

// The SDK sometimes appends a continuation hint or returns a notice instead
// of file data. Attribute only the identifiable file content of a successful read.
function fileText(text, result, args) {
  const original = result.content?.find(block => block.type === "text")?.text;
  if (!original || text !== original || result.content.some(block => block.type === "image")) return;
  if (text.startsWith("Read image file [image/")) return;
  const truncation = result.details?.truncation;
  if (truncation?.firstLineExceedsLimit) return "";
  if (truncation?.truncated) return typeof truncation.content === "string" && text.startsWith(truncation.content) ? truncation.content : undefined;
  if (Number.isInteger(args?.limit)) {
    const notice = /\n\n\[\d+ more lines in file\. Use offset=\d+ to continue\.\]$/.exec(text);
    if (notice) return text.slice(0, notice.index);
  }
  return text;
}

// All bookkeeping is session-local. Weak keys do not retain messages, images
// or file bodies once Pi drops them. The durable conversation order also lets
// a freshly loaded session recognize input preceding an assistant response.
export function createInputByteMeter(fileRoots = []) {
  const firstStep = new WeakMap();
  const seenMessages = new WeakSet();
  const historical = Symbol("from previous session");
  const roots = fileRoots.filter(Boolean).map(root => resolve(root));
  return function prepare(payload, context, step, source) {
    if (!Array.isArray(payload?.input) || !Array.isArray(context?.messages)) return;
    const messages = context.messages;
    const lastAssistant = messages.findLastIndex(m => m.role === "assistant");
    const confirmed = messages.findLastIndex(m => m.role === "assistant" && ["stop", "toolUse", "length"].includes(m.stopReason));
    const users = [], results = new Map(), reads = new Map();
    const observed = [], submitted = [];
    const bytes = { image_bytes: 0, image_count: 0, history_image_bytes: 0, file_text_bytes: 0, history_file_text_bytes: 0, unknown_source_bytes: 0 };
    for (const [index, msg] of messages.entries()) {
      if (msg.role === "assistant") {
        for (const call of msg.content || []) {
          if (call.type === "toolCall" && taskRead(call, roots)) reads.set(call.id.split("|")[0], call.arguments);
        }
        continue;
      }
      let age = "new";
      if (index < confirmed) age = "old";
      else if (index < lastAssistant) age = "unknown";
      if (msg.role === "user" && (typeof msg.content === "string" || msg.content?.length)) users.push({ msg, age });
      if (msg.role === "toolResult" && typeof msg.toolCallId === "string") results.set(msg.toolCallId.split("|")[0], { msg, age });
    }
    function ageOf(block, origin) {
      const first = firstStep.get(block);
      if (first !== undefined) return first === step ? "new" : "old";
      const age = seenMessages.has(origin.msg) ? "new" : origin.age;
      if (age !== "unknown") submitted.push([block, age === "old" ? historical : step]);
      return age;
    }
    const matchUsers = payload.input.filter(item => item?.role === "user").length === users.length;
    let userIndex = 0;
    for (const item of payload.input) {
      const user = item?.role === "user";
      const tool = item?.type === "function_call_output" || item?.type === "custom_tool_call_output";
      if (!user && !tool) continue;
      const origin = user ? (matchUsers ? users[userIndex++] : undefined) : results.get(item.call_id);
      const content = user ? item.content : item.output;
      const blocks = typeof content === "string" ? [{ type: "input_text", text: content }] : content;
      if (!Array.isArray(blocks)) continue;
      const images = Array.isArray(origin?.msg.content) ? origin.msg.content.filter(block => block.type === "image") : [];
      if (origin && origin.age !== "unknown" && (images.length || (tool && reads.has(item.call_id)))) observed.push(origin.msg);
      let imageIndex = 0;
      for (const block of blocks) {
        if (block.type === "input_image" && typeof block.image_url === "string" && block.image_url.startsWith("data:")) {
          const size = encodedBytes(block.image_url);
          bytes.image_bytes += size;
          bytes.image_count++;
          const image = images[imageIndex++];
          const prefix = image && "data:" + image.mimeType + ";base64,";
          if (!image || !block.image_url.startsWith(prefix) ||
              block.image_url.length !== prefix.length + image.data.length || !block.image_url.endsWith(image.data)) {
            bytes.unknown_source_bytes += size;
          } else {
            const age = ageOf(image, origin);
            if (age === "old") bytes.history_image_bytes += size;
            if (age === "unknown") bytes.unknown_source_bytes += size;
          }
        } else if (block.type === "input_text" && typeof block.text === "string") {
          if (user && source === "agent") continue;
          const args = tool && reads.get(item.call_id);
          const file = args && origin?.msg.toolName === "read" && !origin.msg.isError
            ? fileText(block.text, origin.msg, args) : undefined;
          const age = file === undefined ? "unknown" : ageOf(origin.msg, origin);
          if (age === "unknown") bytes.unknown_source_bytes += encodedBytes(block.text);
          else {
            const size = encodedBytes(file);
            bytes.file_text_bytes += size;
            if (age === "old") bytes.history_file_text_bytes += size;
          }
        }
      }
    }
    return { bytes, submitted() {
      for (const msg of observed) seenMessages.add(msg);
      for (const [block, first] of submitted) if (!firstStep.has(block)) firstStep.set(block, first);
      submitted.length = 0;
      observed.length = 0;
    } };
  };
}
