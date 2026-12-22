import { createHash } from "node:crypto";
import { readFileSync, writeFileSync, existsSync, rmSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

export const PATCH_VERSION = "1.0.7-tugantry.2";
const here = dirname(fileURLToPath(import.meta.url));
const hash = value => createHash("sha256").update(value).digest("hex");
const controlType = `interface TuGantryRequestControl {
    signal?: AbortSignal;
    /** Monotonic process-local timestamp from performance.now(). */
    deadlineAt: number;
    ackTimeoutMs?: number;
    onMetric?: (event: { phase: string; outcome: string; elapsedMs: number; errcode?: number; chunkIndex?: number; queueMs?: number; writeMs?: number; bufferedBytes?: number }) => void;
}\n`;

function replaceOnce(source, before, after) {
  if (source.split(before).length !== 2) throw new Error("SDK patch anchor mismatch");
  return source.replace(before, after);
}

function transform(file, source, helper) {
  const replace = (before, after) => { source = replaceOnce(source, before, after); };
  if (file.endsWith(".js")) {
    replace("sendReply(reqId, body, cmd = WsCmd.RESPONSE) {", "sendReply(reqId, body, cmd = WsCmd.RESPONSE, requestControl) {\n        if (requestControl) return tugantrySendReply(this, reqId, body, cmd, requestControl);");
    replace("const item = queue[0];", "const item = queue[0];\n        if (item.tugantryStart) { item.tugantryStart(); return; }");
    // Controlled rejection removes its own queue item. Snapshot the original
    // disconnect loop so that consecutive queued requests cannot be skipped.
    replace("for (const item of queue) {", "for (const item of [...queue]) {");
    replace("// 未知帧类型 —", "if (tugantryHandleLate(this, actualReqId, frame)) return;\n        // 未知帧类型 —");
    replace("send(frame) {", "send(frame, onWritten) {");
    replace("this.ws.send(data);", "this.ws.send(data, onWritten);");
    replace("async uploadMedia(fileBuffer, options) {", "async uploadMedia(fileBuffer, options) {\n        if (options.requestControl) return tugantryUploadMedia(this, fileBuffer, options);");
    replace("sendMessage(chatid, body) {", "sendMessage(chatid, body, requestControl) {");
    replace("this.wsManager.sendReply(reqId, fullBody, WsCmd.SEND_MSG)", "this.wsManager.sendReply(reqId, fullBody, WsCmd.SEND_MSG, requestControl)");
    replace("sendMediaMessage(chatid, mediaType, mediaId, videoOptions) {", "sendMediaMessage(chatid, mediaType, mediaId, videoOptions, requestControl) {");
    replace("return this.sendMessage(chatid, body);", "return this.sendMessage(chatid, body, requestControl);");
    source = source.replace(/^\/\/# sourceMappingURL=.*$/gmu, "");
    return `${source}\n${helper}\nWSClient.tugantryCompatibility = ${JSON.stringify(PATCH_VERSION)};\n`;
  }
  if (["dist/index.d.ts", "dist/types/api.d.ts"].includes(file)) {
    replace("interface UploadMediaOptions {", "interface UploadMediaOptions {\n    requestControl?: TuGantryRequestControl;");
    source += `\n${file === "dist/index.d.ts" ? "" : "export "}${controlType}`;
  }
  if (["dist/index.d.ts", "dist/client.d.ts"].includes(file)) {
    replace("class WSClient extends EventEmitter<WSClientEventMap> {", "class WSClient extends EventEmitter<WSClientEventMap> {\n    static readonly tugantryCompatibility: string;");
    replace("sendMessage(chatid: string, body: SendMsgBody):", "sendMessage(chatid: string, body: SendMsgBody, requestControl?: TuGantryRequestControl):");
    replace("sendMediaMessage(chatid: string, mediaType: WeComMediaType, mediaId: string, videoOptions?: {\n        title?: string;\n        description?: string;\n    }):", "sendMediaMessage(chatid: string, mediaType: WeComMediaType, mediaId: string, videoOptions?: {\n        title?: string;\n        description?: string;\n    }, requestControl?: TuGantryRequestControl):");
  }
  if (["dist/index.d.ts", "dist/ws.d.ts"].includes(file)) {
    replace("sendReply(reqId: string, body: any, cmd?: string):", "sendReply(reqId: string, body: any, cmd?: string, requestControl?: TuGantryRequestControl):");
    replace("send(frame: WsFrame): void;", "send(frame: WsFrame, onWritten?: (error?: Error) => void): void;");
  }
  if (file === "dist/index.d.ts") replace("export type { BaseMessage,", "export type { TuGantryRequestControl, BaseMessage,");
  if (["dist/client.d.ts", "dist/ws.d.ts"].includes(file)) source = `import type { TuGantryRequestControl } from './types';\n${source}`;
  if (file === "dist/types/index.d.ts") source += "\nexport type { TuGantryRequestControl } from './api';\n";
  return source.replace(/^\/\/# sourceMappingURL=.*$/gmu, "");
}

export function applySDKPatch(root = join(here, "node_modules/@wecom/aibot-node-sdk")) {
  const inputsText = readFileSync(join(here, "sdk-patch-inputs.json"), "utf8");
  const inputs = JSON.parse(inputsText);
  if (JSON.parse(readFileSync(join(root, "package.json"), "utf8")).version !== inputs.version) throw new Error("SDK version mismatch");
  const helper = readFileSync(join(here, "sdk-request-control.js"), "utf8");
  const patchHash = hash(readFileSync(fileURLToPath(import.meta.url)) + inputsText + helper);
  const receiptPath = join(root, "tugantry-patch.json");
  if (existsSync(receiptPath)) {
    const receipt = JSON.parse(readFileSync(receiptPath, "utf8"));
    if (receipt.version !== PATCH_VERSION || receipt.patchHash !== patchHash ||
        Object.keys(receipt.files).sort().join() !== Object.keys(inputs.files).sort().join()) throw new Error("SDK patch receipt mismatch; run npm ci");
    for (const [file, expected] of Object.entries(receipt.files)) if (hash(readFileSync(join(root, file))) !== expected) throw new Error("Patched SDK hash mismatch");
    return receipt;
  }
  const updates = new Map();
  for (const [file, expected] of Object.entries(inputs.files)) {
    const source = readFileSync(join(root, file), "utf8");
    if (hash(source) !== expected) throw new Error(`SDK input hash mismatch: ${file}`);
    updates.set(file, transform(file, source, helper));
  }
  // All input files and anchors are validated before touching the package.
  const receipt = { version: PATCH_VERSION, patchHash, files: {} };
  for (const [file, source] of updates) {
    writeFileSync(join(root, file), source);
    receipt.files[file] = hash(readFileSync(join(root, file)));
    rmSync(join(root, file + ".map"), { force: true });
  }
  writeFileSync(receiptPath, JSON.stringify(receipt, null, 2) + "\n");
  return receipt;
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  applySDKPatch(process.argv[2]);
  process.stdout.write(`WeCom SDK compatibility verified: ${PATCH_VERSION}\n`);
}
