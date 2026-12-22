import { constants } from "node:fs";
import { lstat, mkdir, open } from "node:fs/promises";
import { randomUUID } from "node:crypto";
import { join } from "node:path";

const maxChatBytes = 10 * 1024 * 1024;
const usernamePattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const chatOperations = new Map();

export async function appendMemberChat(taskRoot, input) {
  return serialize(taskRoot, () => appendMemberChatRecord(taskRoot, input));
}

async function appendMemberChatRecord(taskRoot, input) {
  const actorUsername = String(input?.actorUsername || "").trim().toLowerCase();
  const message = String(input?.message || "").trim();
  if (!usernamePattern.test(actorUsername) || !message.startsWith("@") || message.length > 32000) throw new Error("invalid_member_chat");
  const record = {
    id: randomUUID().replaceAll("-", ""),
    kind: "chat",
    message,
    actorUsername,
    createdAt: new Date().toISOString(),
  };
  const encoded = `${JSON.stringify(record)}\n`;
  await mkdir(taskRoot, { recursive: true, mode: 0o700 });
  const path = join(taskRoot, "member-chat.jsonl");
  const currentSize = await regularFileSize(path);
  if (currentSize + Buffer.byteLength(encoded) > maxChatBytes) throw new Error("member_chat_full");
  const flags = constants.O_APPEND | constants.O_CREAT | constants.O_WRONLY | (constants.O_NOFOLLOW || 0);
  const handle = await open(path, flags, 0o600);
  try { await handle.writeFile(encoded, "utf8"); }
  finally { await handle.close(); }
  return record;
}

export async function readMemberChat(taskRoot) {
  const path = join(taskRoot, "member-chat.jsonl");
  let stat;
  try { stat = await lstat(path); }
  catch (error) { if (error?.code === "ENOENT") return []; throw error; }
  if (!stat.isFile() || stat.isSymbolicLink() || stat.size > maxChatBytes) throw new Error("invalid_member_chat_file");
  const handle = await open(path, constants.O_RDONLY | (constants.O_NOFOLLOW || 0));
  let source;
  try { source = await handle.readFile({ encoding: "utf8" }); }
  finally { await handle.close(); }
  return source.split("\n").filter(Boolean).flatMap((line, index, lines) => {
    try {
      const record = JSON.parse(line);
      return validRecord(record) ? [record] : [];
    } catch (error) {
      if (index === lines.length - 1) return [];
      throw error;
    }
  });
}

async function regularFileSize(path) {
  try {
    const stat = await lstat(path);
    if (!stat.isFile() || stat.isSymbolicLink() || stat.size > maxChatBytes) throw new Error("invalid_member_chat_file");
    return stat.size;
  } catch (error) {
    if (error?.code === "ENOENT") return 0;
    throw error;
  }
}

function validRecord(record) {
  return record?.kind === "chat" &&
    typeof record.id === "string" && /^[a-f0-9]{32}$/.test(record.id) &&
    usernamePattern.test(record.actorUsername || "") &&
    typeof record.message === "string" && record.message.startsWith("@") && record.message.length <= 32000 &&
    typeof record.createdAt === "string" && Number.isFinite(Date.parse(record.createdAt));
}

async function serialize(key, action) {
  const previous = chatOperations.get(key) || Promise.resolve();
  const current = previous.catch(() => {}).then(action);
  chatOperations.set(key, current);
  try { return await current; }
  finally { if (chatOperations.get(key) === current) chatOperations.delete(key); }
}
