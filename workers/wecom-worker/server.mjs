#!/usr/bin/env node
import { spawn } from "node:child_process";
import { mkdir } from "node:fs/promises";
import {
  createWorkerHttpServer,
  fault,
  installShutdownHandlers,
  readJsonBody,
  sendJson,
  validatePrincipal,
} from "../worker-lib/http-server.mjs";
import { validateArgv } from "./policy.mjs";
import { createWeComStream } from "./stream.mjs";
import { createStreamReplyPublisher } from "./stream-reply.mjs";
import { initializeManualCredentials } from "./manual-auth.mjs";
import { createFileOperation, fileBudget, fileDiagnostics } from "./file-operation.mjs";
import { createFileDelivery } from "./file-delivery.mjs";
import { logExecutionFailure, safeErrorCode } from "./execution-failure.mjs";

const port = Number(process.env.PORT || 8805);
const workerToken = process.env.WECOM_WORKER_TOKEN || "";
const botID = process.env.WECOM_BOT_ID || "";
const botSecret = process.env.WECOM_BOT_SECRET || "";
const backendURL = String(process.env.WECOM_BACKEND_URL || "").replace(/\/$/u, "");
const executable = process.env.WECOM_EXECUTABLE || "/opt/tugantry/wecom/node_modules/.bin/wecom-cli";
const configDir = "/tmp/wecom/config";
const tmpDir = "/tmp/wecom/files";
const maxFileBytes = 20 * 1024 * 1024;
const maxEncodedFileBytes = Math.ceil(maxFileBytes / 3) * 4;
const maxExecuteRequestBytes = maxEncodedFileBytes + 64 * 1024;
let active = 0;
const children = new Set();
const fileOperations = new Set();

if (workerToken.length < 32) throw new Error("WECOM_WORKER_TOKEN must contain at least 32 characters");
if (!botID || !botSecret) throw new Error("WECOM_BOT_ID and WECOM_BOT_SECRET are required");
if (backendURL && !/^https?:\/\//u.test(backendURL)) throw new Error("WECOM_BACKEND_URL must be an HTTP(S) URL");
await mkdir(configDir, { recursive: true, mode: 0o700 });
await mkdir(tmpDir, { recursive: true, mode: 0o700 });
await initializeCredentials();
const stream = createWeComStream({ transport: process.env.WECOM_STREAM_TRANSPORT || "direct", gatewayURL: process.env.WECOM_STREAM_GATEWAY_URL, gatewayKey: process.env.WECOM_STREAM_GATEWAY_KEY, botID, botSecret, onMessage: backendURL ? deliverInboundMessage : null });
const fileDelivery = createFileDelivery({
  root: tmpDir,
  uploadFile: stream.uploadFile,
  sendFile: stream.sendFile,
  onCleanupFailure: () => fileDiagnostics()({ phase: "cleanup", outcome: "cleanup_failed" }),
});
stream.connect();

const readExecuteJson = (req, budgetMs) => readJsonBody(req, {
  maxBytes: maxExecuteRequestBytes,
  requirePlainObject: true,
  forbiddenKeys: ["environment"],
  invalidObjectCode: "invalid_request",
  budgetMs,
});

const server = createWorkerHttpServer({
  token: workerToken,
  unauthenticatedRoute: (req, res, target) => {
    if (req.method === "GET" && target.pathname === "/livez") {
      sendJson(res, 200, { ok: true });
      return true;
    }
    if (req.method === "GET" && (target.pathname === "/healthz" || target.pathname === "/readyz")) {
      const health = stream.health();
      sendJson(res, health.authenticated ? 200 : 503, { ok: health.authenticated, stream: health });
      return true;
    }
    return false;
  },
  onRequest: async (req, res, target) => {
    if (req.method === "GET" && target.pathname === "/v1/messages") {
      const after = Number(target.searchParams.get("after") || 0);
      if (!Number.isSafeInteger(after) || after < 0) return sendJson(res, 400, { error: "invalid_cursor" });
      const messages = stream.messages(after);
      return sendJson(res, 200, { messages, next: messages.at(-1)?.sequence || after });
    }
    if (req.method === "POST" && target.pathname === "/v1/messages/reply") {
      try {
        const input = await readExecuteJson(req);
        if (Object.keys(input).some((key) => !["messageID", "streamID", "content", "finish"].includes(key))) throw fault(400, "invalid_stream_reply");
        return sendJson(res, 200, await stream.reply(input.messageID, input.streamID, input.content, input.finish));
      } catch (error) { return sendJson(res, error.status || 500, { error: error.code || "execution_failed" }); }
    }
    if (req.method !== "POST" || target.pathname !== "/v1/execute") return sendJson(res, 404, { error: "not_found" });
    const declaredLength = Number(req.headers["content-length"] || 0);
    if (active >= 2 || declaredLength > 256 * 1024 && active >= 1) {
      logExecutionFailure(req, null, 429, "worker_busy", null);
      return sendJson(res, 429, { error: "worker_busy" });
    }
    active += 1;
    const startedAt = performance.now();
    let input, fileOperation;
    try {
      const budgetMs = fileBudget(req.headers["x-tugantry-wecom-budget-ms"]);
      input = await readExecuteJson(req, budgetMs);
      if (Array.isArray(input?.argv) && input.argv.slice(0, 2).join(" ") === "tugantry file") {
        fileOperation = createFileOperation({ req, res, startedAt, budgetMs, onMetric: fileDiagnostics(req) });
        fileOperations.add(fileOperation);
      }
      return sendJson(res, 200, await execute(input, req, fileOperation));
    } catch (error) {
      const status = error?.status || 500;
      const code = safeErrorCode(error?.code);
      logExecutionFailure(req, input, status, code, error);
      return sendJson(res, status, { error: code });
    }
    finally { active -= 1; fileOperation?.dispose(); fileOperations.delete(fileOperation); }
  },
});
server.listen(port, "0.0.0.0");

installShutdownHandlers(server, () => {
  for (const operation of fileOperations) operation.abort();
  stream.close();
  for (const child of children) child.kill("SIGTERM");
});

async function initializeCredentials() {
  const result = await initializeManualCredentials({
    executable,
    botID,
    botSecret,
    env: commandEnvironment(),
  });
  if (result.exitCode !== 0) throw new Error("wecom-cli authorization initialization failed");
}

async function execute(input, req, fileOperation) {
  validatePrincipal(input.principal);
  const argv = input.argv;
  if (Array.isArray(argv) && argv.length === 3 && argv.join(" ") === "tugantry file stage") {
    if (Object.keys(input).some((key) => !["principal", "argv", "file"].includes(key))) throw fault(400, "invalid_wecom_file");
    return { exitCode: 0, stdout: JSON.stringify(await fileDelivery.stage(input.file, fileOperation)), stderr: "" };
  }
  if (Array.isArray(argv) && argv.length === 5 && argv.slice(0, 3).join(" ") === "tugantry file send-staged" && argv[3] === "--json") {
    if (Object.keys(input).some((key) => !["principal", "argv", "file"].includes(key))) throw fault(400, "invalid_wecom_file");
    let payload;
    try { payload = JSON.parse(argv[4]); } catch { throw fault(400, "invalid_wecom_file"); }
    if (payload?.msg_type !== "file" || typeof payload?.target_id !== "string" || Object.keys(payload).some((key) => !["target_id", "msg_type"].includes(key))) throw fault(400, "invalid_wecom_file");
    if (!input.file || input.file.dataBase64 !== "" || typeof input.file.stageId !== "string") throw fault(400, "invalid_wecom_file");
    await fileDelivery.send({ stageId: input.file.stageId, targetId: payload.target_id, name: input.file.name, sha256: input.file.sha256 }, fileOperation);
    return { exitCode: 0, stdout: JSON.stringify({ success: true }), stderr: "" };
  }
  validateArgv(argv);
  if (argv.length === 5 && argv.slice(0, 3).join(" ") === "message aibot send" && argv[3] === "--json") {
    if (input.file != null) throw fault(400, "invalid_wecom_message");
    let payload;
    try { payload = JSON.parse(argv[4]); } catch { throw fault(400, "invalid_wecom_message"); }
    if (payload?.msg_type !== "markdown" || typeof payload?.markdown?.content !== "string" || Object.keys(payload).some((key) => !["chat_id", "msg_type", "markdown"].includes(key)) || Object.keys(payload.markdown).some((key) => key !== "content")) {
      throw fault(400, "invalid_wecom_message");
    }
    await stream.sendMarkdown(payload.chat_id, payload.markdown.content);
    return { exitCode: 0, stdout: JSON.stringify({ success: true }), stderr: "" };
  }
  if (input.file != null) throw fault(400, "invalid_request");
  return run(argv, req, 120_000);
}

async function deliverInboundMessage(message) {
	const controller = new AbortController();
	const timer = setTimeout(() => controller.abort(), 11 * 60 * 1000);
	const streamID = stream.generateStreamID();
	const publisher = createStreamReplyPublisher({
		reply: (content, finish) => stream.reply(message.messageID, streamID, content, finish),
	});
	let response;
	try {
		await publisher.start();
		response = await fetch(`${backendURL}/internal/v1/wecom/messages`, {
			method: "POST",
			headers: { authorization: `Bearer ${workerToken}`, "content-type": "application/json", accept: "application/x-ndjson" },
			body: JSON.stringify({ version: 1, message }),
			signal: controller.signal,
		});
		if (!response.ok) throw new Error(`backend_http_${response.status}`);
		if (!response.body) throw new Error("backend_response_body_missing");
		let buffer = ""; let last = ""; let finished = false;
		for await (const chunk of response.body) {
			buffer += Buffer.from(chunk).toString("utf8");
			for (;;) {
				const newline = buffer.indexOf("\n");
				if (newline < 0) break;
				const line = buffer.slice(0, newline).trim(); buffer = buffer.slice(newline + 1);
				if (!line) continue;
				let event;
				try { event = JSON.parse(line); } catch { throw new Error("invalid_backend_stream"); }
				if (event.version !== 1 || !["progress", "result"].includes(event.type) || typeof event.content !== "string") throw new Error("invalid_backend_stream");
				const content = event.content || (event.failed ? "本次任务执行失败，请稍后重试。" : last);
				if (event.type === "progress" && content && content !== last) {
					last = content;
					await publisher.progress(content);
				}
				if (event.type === "result") {
					last = content || last || "任务已完成。";
					await publisher.finish(last);
					finished = true;
				}
			}
		}
		if (!finished) throw new Error("incomplete_backend_stream");
	} catch (error) {
		console.error("WeCom inbound delivery failed", safeDeliveryFailure(error));
		try { await stream.reply(message.messageID, streamID, "暂时无法连接 TuGantry，请稍后重试。", true); } catch {}
	} finally {
		clearTimeout(timer);
	}
}

function safeDeliveryFailure(error) {
	if (error?.name === "AbortError") return "backend_timeout";
	const code = error instanceof Error ? error.message : "";
	if (/^backend_http_[1-5][0-9]{2}$/u.test(code)) return code;
	if (["backend_response_body_missing", "invalid_backend_stream", "incomplete_backend_stream"].includes(code)) return code;
	return "backend_request_failed";
}

function run(argv, req, timeout) {
  return new Promise((resolve, reject) => {
    const child = spawn(executable, argv, {
      cwd: tmpDir,
      shell: false,
      stdio: ["ignore", "pipe", "pipe"],
      env: commandEnvironment(),
    });
    children.add(child);
    const stdout = []; const stderr = []; let bytes = 0; let timedOut = false; let settled = false;
    const collect = (target) => (chunk) => { bytes += chunk.length; if (bytes > 8 * 1024 * 1024) child.kill("SIGKILL"); else target.push(chunk); };
    child.stdout.on("data", collect(stdout)); child.stderr.on("data", collect(stderr));
    const timer = setTimeout(() => { timedOut = true; child.kill("SIGKILL"); }, timeout);
    const disconnected = () => { if (!settled) child.kill("SIGTERM"); };
    req?.once("aborted", disconnected); req?.socket?.once("close", disconnected);
    child.once("error", reject);
    child.once("close", (code) => {
      settled = true; children.delete(child); clearTimeout(timer);
      req?.off("aborted", disconnected); req?.socket?.off("close", disconnected);
      if (timedOut) reject(fault(504, "execution_timeout"));
      else if (bytes > 8 * 1024 * 1024) reject(fault(413, "output_too_large"));
      else resolve({ exitCode: code ?? 1, stdout: redact(Buffer.concat(stdout).toString("utf8")), stderr: redact(Buffer.concat(stderr).toString("utf8")) });
    });
  });
}

function commandEnvironment() {
  return {
    PATH: "/usr/local/bin:/usr/bin:/bin",
    HOME: "/tmp/wecom-home",
    LANG: "C.UTF-8",
    WECOM_CLI_CONFIG_DIR: configDir,
    WECOM_CLI_TMP_DIR: tmpDir,
  };
}

function redact(value) { return value.replaceAll(botID, "[REDACTED]").replaceAll(botSecret, "[REDACTED]"); }
