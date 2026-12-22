import { wecomGatewayOptions } from "./gateway.mjs";
import AiBot, { generateReqId } from "@wecom/aibot-node-sdk";

const maxInbox = 100;
const messageTTL = 10 * 60 * 1000;
export const DEFAULT_AUTHENTICATION_TIMEOUT_MS = 20_000;

export function createWeComStream(options = {}) {
  if (AiBot.WSClient.tugantryCompatibility !== "1.0.7-tugantry.2") throw new Error("wecom_sdk_patch_missing");
  const now = options.now || Date.now;
  const logger = options.logger || safeLogger;
  const setTimer = options.setTimeout || setTimeout;
  const clearTimer = options.clearTimeout || clearTimeout;
  const authenticationTimeoutMs = positiveTimeout(options.authenticationTimeoutMs, DEFAULT_AUTHENTICATION_TIMEOUT_MS);
  const onMessage = typeof options.onMessage === "function" ? options.onMessage : null;
  const gateway = wecomGatewayOptions(options);
  const client = options.client || new AiBot.WSClient({
    ...gateway,
    botId: options.botID,
    secret: options.botSecret,
    maxReconnectAttempts: -1,
    heartbeatInterval: 30_000,
    reconnectInterval: 1_000,
    // SDK upload logs include filenames and media IDs; use sanitized failure records instead.
    logger: { debug() {}, info() {}, warn() {}, error() {} },
  });
  let state = "connecting";
  let reconnectAttempt = 0;
  let connectionGeneration = 0;
  let sequence = 0;
  let authenticationTimer = null;
  let closed = false;
  const inbox = [];
  const frames = new Map();

  client.on("connected", () => { connectionGeneration++; state = "connected"; armAuthenticationTimeout(); });
  client.on("authenticated", () => { clearAuthenticationTimeout(); state = "authenticated"; reconnectAttempt = 0; });
  client.on("disconnected", () => { clearAuthenticationTimeout(); state = "disconnected"; });
  client.on("reconnecting", (attempt) => { clearAuthenticationTimeout(); state = "reconnecting"; reconnectAttempt = Number(attempt) || 0; });
  client.on("error", (error) => logger.error("wecom websocket error", error));
  client.on("message", (frame) => receive(frame));

  function connect() { closed = false; client.connect(); }
  function close() { closed = true; clearAuthenticationTimeout(); client.disconnect(); }
  function health() { return { connected: client.isConnected === true, authenticated: state === "authenticated", state, reconnectAttempt }; }

  function armAuthenticationTimeout() {
    clearAuthenticationTimeout();
    authenticationTimer = setTimer(() => {
      authenticationTimer = null;
      if (closed || state === "authenticated") return;
      state = "authentication_timeout";
      logger.warn("wecom websocket authentication timed out; reconnecting");
      client.disconnect();
      if (!closed) client.connect();
    }, authenticationTimeoutMs);
  }

  function clearAuthenticationTimeout() {
    if (authenticationTimer == null) return;
    clearTimer(authenticationTimer);
    authenticationTimer = null;
  }

  function receive(frame) {
    expire();
    const body = frame?.body;
    const messageID = cleanToken(body?.msgid, 256);
    const requestID = cleanToken(frame?.headers?.req_id, 512);
    const senderUserID = cleanToken(body?.from?.userid, 256);
    const chatType = body?.chattype === "group" ? "group" : body?.chattype === "single" ? "single" : "";
    const chatID = cleanToken(body?.chatid || (chatType === "single" ? senderUserID : ""), 256);
    const messageType = cleanToken(body?.msgtype, 32);
    if (!messageID || !requestID || !senderUserID || !chatID || !chatType || !messageType || frames.has(messageID)) return;
    const text = messageText(body);
    if (text == null) return;
    const receivedAt = now();
    const item = { sequence: ++sequence, messageID, senderUserID, chatID, chatType, messageType, text, receivedAt };
    frames.set(messageID, { frame, receivedAt });
    inbox.push(item);
    while (inbox.length > maxInbox) {
      const removed = inbox.shift();
      if (removed) frames.delete(removed.messageID);
    }
    if (onMessage && chatType === "single") Promise.resolve(onMessage(backendInboundMessage(item))).catch(() => logger.error("wecom inbound message delivery failed"));
  }

  function messages(after = 0) {
    expire();
    return inbox.filter((item) => item.sequence > after).map((item) => ({ ...item }));
  }

  async function reply(messageID, streamID, content, finish = false) {
    expire();
    const stored = frames.get(cleanToken(messageID, 256));
    if (!stored) throw fault(404, "wecom_message_expired");
    streamID = cleanToken(streamID, 256);
    if (!streamID || typeof content !== "string" || !content || Buffer.byteLength(content) > 20_480 || typeof finish !== "boolean") {
      throw fault(400, "invalid_stream_reply");
    }
    await client.replyStream(stored.frame, streamID, content, finish);
    if (finish) {
      frames.delete(messageID);
      const index = inbox.findIndex((item) => item.messageID === messageID);
      if (index >= 0) inbox.splice(index, 1);
    }
    return { success: true };
  }

  async function sendMarkdown(chatID, content) {
    chatID = cleanToken(chatID, 256);
    if (!chatID || typeof content !== "string" || !content || Buffer.byteLength(content) > 20_480) throw fault(400, "invalid_wecom_message");
    if (state !== "authenticated" || client.isConnected !== true) throw fault(503, "wecom_stream_unavailable");
    await client.sendMessage(chatID, { msgtype: "markdown", markdown: { content } });
    return { success: true };
  }

  async function uploadFile(data, name, requestControl = {}) {
    if (!Buffer.isBuffer(data) || data.length < 1 || data.length > 20 * 1024 * 1024 || typeof name !== "string" || !name || name.trim() !== name || Array.from(name).length > 128 || /[\u0000-\u001f\u007f/\\]/u.test(name) || [".", ".."].includes(name)) throw fault(400, "invalid_wecom_file");
    if (state !== "authenticated" || client.isConnected !== true) throw fault(503, "wecom_stream_unavailable");
    return client.uploadMedia(data, { type: "file", filename: name,
      requestControl: { deadlineAt: performance.now() + 40_000, ...requestControl, onMetric: connectionMetric(requestControl.onMetric, connectionGeneration), ackTimeoutMs: 40_000 } });
  }

  async function sendFile(targetID, mediaID, requestControl = {}) {
    targetID = cleanToken(targetID, 256);
    mediaID = cleanToken(mediaID, 512);
    if (!targetID || !mediaID) throw fault(400, "invalid_wecom_file");
    if (state !== "authenticated" || client.isConnected !== true) throw fault(503, "wecom_stream_unavailable");
    await client.sendMediaMessage(targetID, "file", mediaID, undefined,
      { deadlineAt: performance.now() + 5_000, ...requestControl, onMetric: connectionMetric(requestControl.onMetric, connectionGeneration), ackTimeoutMs: 5_000 });
    return { success: true };
  }

  function expire() {
    const cutoff = now() - messageTTL;
    for (const [id, stored] of frames) if (stored.receivedAt < cutoff) frames.delete(id);
    while (inbox.length && inbox[0].receivedAt < cutoff) inbox.shift();
  }

  return { connect, close, health, messages, reply, sendMarkdown, uploadFile, sendFile, generateStreamID: () => generateReqId("tugantry_stream") };
}

function messageText(body) {
  if (body.msgtype === "text") return cleanText(body.text?.content);
  if (body.msgtype === "voice") return cleanText(body.voice?.content);
  if (body.msgtype === "mixed" && Array.isArray(body.mixed?.msg_item)) {
    const text = body.mixed.msg_item.filter((item) => item?.msgtype === "text").map((item) => cleanText(item?.text?.content)).filter(Boolean).join("\n");
    return text || null;
  }
  return null;
}

function backendInboundMessage(item) {
  return {
    messageID: item.messageID,
    senderUserID: item.senderUserID,
    chatID: item.chatID,
    chatType: item.chatType,
    messageType: item.messageType,
    text: item.text,
  };
}

function cleanText(value) { return typeof value === "string" && value.trim() && Buffer.byteLength(value) <= 64 * 1024 ? value.trim() : null; }
function cleanToken(value, limit) { return typeof value === "string" && value && value.length <= limit && !/[\u0000-\u001f\u007f]/u.test(value) ? value : ""; }
function positiveTimeout(value, fallback) { return Number.isSafeInteger(value) && value > 0 ? value : fallback; }
function fault(status, code) { return Object.assign(new Error(code), { status, code }); }
const safeLogger = {
  debug() {},
  info(message) { console.info(message); },
  warn(message) { console.warn(message); },
  error(message) { console.error(message); },
};

function connectionMetric(onMetric, generation) {
  return event => onMetric?.({ ...event, connectionGeneration: generation });
}
