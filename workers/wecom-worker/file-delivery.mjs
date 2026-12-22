import { createHash, randomBytes } from "node:crypto";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";

import { createFileOperation, checkFileControl } from "./file-operation.mjs";

const maxFileBytes = 20 * 1024 * 1024;
const maxEncodedFileBytes = Math.ceil(maxFileBytes / 3) * 4;
const defaultTTL = 15 * 60 * 1000;
const maxStages = 100;

export function createFileDelivery({ root, uploadFile, sendFile, now = Date.now, stageTTL = defaultTTL, setTimer = setTimeout, clearTimer = clearTimeout, removeDirectory = rm, onCleanupFailure = () => {} } = {}) {
  if (!root || typeof uploadFile !== "function" || typeof sendFile !== "function") throw new Error("invalid_wecom_file_delivery_config");
  const stages = new Map();

  async function stage(value, control) {
    if (control) checkFileControl(control);
    expire();
    if (stages.size >= maxStages) throw fault(429, "wecom_file_stage_full");
    const file = decodeFilePayload(value);
    const stageID = randomBytes(16).toString("hex");
    const directory = join(root, stageID);
    const filePath = join(directory, file.name);
    await mkdir(directory, { recursive: false, mode: 0o700 });
    try {
      await writeFile(filePath, file.data, { flag: "wx", mode: 0o600, signal: control?.signal });
    } catch (error) {
      await cleanup(directory);
      throw error;
    }
    if (control) {
      try { checkFileControl(control); } catch (error) { await cleanup(directory); throw error; }
    }
    const staged = { stageID, directory, filePath, name: file.name, sha256: file.sha256, size: file.data.length, expiresAt: now() + stageTTL, timer: null };
    staged.timer = setTimer(() => discard(stageID, staged), stageTTL);
    staged.timer?.unref?.();
    stages.set(stageID, staged);
    return { stageId: stageID, fileName: file.name, sha256: file.sha256, size: file.data.length };
  }

  async function send(value, suppliedControl) {
    expire();
    const stageID = cleanStageID(value?.stageId);
    const targetID = cleanToken(value?.targetId, 256);
    const expectedName = cleanFileName(value?.name);
    const expectedSHA256 = typeof value?.sha256 === "string" && /^[a-f0-9]{64}$/u.test(value.sha256) ? value.sha256 : "";
    const staged = stages.get(stageID);
    if (!stageID || !targetID || !expectedName || !expectedSHA256 || !staged || staged.name !== expectedName || staged.sha256 !== expectedSHA256) throw fault(404, "wecom_file_stage_not_found");
    stages.delete(stageID);
    clearTimer(staged.timer);
    const control = suppliedControl || createFileOperation();
    try {
      let data;
      try {
        checkFileControl(control, 10_000);
        data = await readFile(staged.filePath, { signal: control.signal });
      } catch (error) { throw streamFault(502, "wecom_media_upload_failed", "media_upload", error); }
      if (data.length !== staged.size || createHash("sha256").update(data).digest("hex") !== staged.sha256) throw fault(400, "invalid_wecom_file");
      let uploaded;
      try {
        uploaded = await uploadFile(data, staged.name, { signal: control.signal, deadlineAt: control.deadlineAt - 10_000, onMetric: control.onMetric });
        checkFileControl(control, 10_000);
      } catch (error) {
        throw streamFault(502, "wecom_media_upload_failed", "media_upload", error);
      }
      const mediaID = cleanToken(uploaded?.media_id, 512);
      if (!mediaID || uploaded?.type !== "file") throw fault(502, "invalid_wecom_media_response");
      try {
        await sendFile(targetID, mediaID, { signal: control.signal, deadlineAt: control.deadlineAt - 5_000, onMetric: control.onMetric });
      } catch (error) {
        throw streamFault(502, "wecom_file_send_failed", "message_send", error);
      }
      return { success: true };
    } finally {
      await cleanup(staged.directory);
      if (!suppliedControl) control.dispose();
    }
  }

  function expire() {
    const timestamp = now();
    for (const [stageID, staged] of stages) {
      if (staged.expiresAt > timestamp) continue;
      stages.delete(stageID);
      clearTimer(staged.timer);
      void cleanup(staged.directory);
    }
  }

  function discard(stageID, staged) {
    if (stages.get(stageID) !== staged) return;
    stages.delete(stageID);
    void cleanup(staged.directory);
  }

  async function cleanup(directory) {
    let timer;
    try {
      await Promise.race([
        removeDirectory(directory, { recursive: true, force: true }),
        new Promise((_, reject) => { timer = setTimeout(() => reject(new Error("cleanup_timeout")), 2000); }),
      ]);
    } catch { try { onCleanupFailure(); } catch { /* Logging cannot change delivery outcome. */ } }
    finally { clearTimeout(timer); }
  }

  return { stage, send };
}

export function decodeFilePayload(value) {
  if (!value || Array.isArray(value) || typeof value !== "object" || Object.keys(value).some((key) => !["name", "sha256", "dataBase64", "stageId"].includes(key))) throw fault(400, "invalid_wecom_file");
  const name = cleanFileName(value.name);
  if (!name || typeof value.sha256 !== "string" || !/^[a-f0-9]{64}$/u.test(value.sha256) || typeof value.dataBase64 !== "string" || value.dataBase64.length > maxEncodedFileBytes || value.dataBase64.length % 4 !== 0 || !/^[A-Za-z0-9+/]*={0,2}$/u.test(value.dataBase64)) throw fault(400, "invalid_wecom_file");
  const data = Buffer.from(value.dataBase64, "base64");
  if (data.length < 1 || data.length > maxFileBytes || createHash("sha256").update(data).digest("hex") !== value.sha256) throw fault(400, "invalid_wecom_file");
  return { name, sha256: value.sha256, data };
}

function cleanStageID(value) { return typeof value === "string" && /^[a-f0-9]{32}$/u.test(value) ? value : ""; }
function cleanToken(value, limit) { return typeof value === "string" && value && value.length <= limit && !/[\u0000-\u001f\u007f]/u.test(value) ? value : ""; }
function cleanFileName(value) { return typeof value === "string" && value.trim() === value && value && Array.from(value).length <= 128 && !/[\u0000-\u001f\u007f/\\]/u.test(value) && ![".", ".."].includes(value) ? value : ""; }
function streamFault(status, code, phase, error) {
  const message = ["ack_timeout", "ack_rejected", "disconnected", "aborted", "budget_exhausted", "invalid_response", "queue_full"].includes(error?.kind) ? error.kind : "stream_failure";
  return Object.assign(fault(status, code), {
    streamFailure: {
      phase,
      errorCode: Number.isSafeInteger(error?.errcode) ? error.errcode : -1,
      message,
    },
  });
}
function fault(status, code) { return Object.assign(new Error(code), { status, code }); }
