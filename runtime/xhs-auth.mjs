import { spawn as spawnProcess } from "node:child_process";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

const maxLine = 256 * 1024;
const maxBundle = 64 * 1024;
const uuid = value => typeof value === "string" && /^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/.test(value);
const smsFault = (status, code) => Object.assign(new Error(code), { status, code });
const submissionSnapshot = value => ({ submissionId: value.submissionId, challengeId: value.challengeId, state: value.state });
const diagnosticCallback = callback => value => { try { callback?.(value); } catch {} };

const messageMask = "【已隐藏】";
const messagePrivate = String.raw`(?<![a-z])(?:token|cookie|authorization|bearer|session|password|secret|rid|otp|api\s*key|access\s*key)(?![a-z])|令牌|密钥|密码|会话标识|凭证|口令|签名`;
function safeSMSMessage(raw) {
  let text = raw.normalize("NFKC");
  text = [...text].filter(ch => /\s/u.test(ch) || !/\p{C}/u.test(ch)).join("").trim().replace(/\s+/gu, " ");
  text = text.replace(/[a-z]{1,12}:\/\/[^\s,;!?，。！？；]+|[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,253}|[a-z\u4e00-\u9fff][a-z0-9\u4e00-\u9fff-]{0,62}(?:\.[a-z0-9\u4e00-\u9fff-]{1,63}){1,8}/giu, messageMask);
  text = text.replace(/(?<![a-z])(cookie|authorization)(?![a-z])\s*[:=]\s*[^.!?。！？]*/giu, (_value, label) => label + messageMask);
  text = text.replace(new RegExp(`(${messagePrivate})(?:(?:${messageMask}|\\s*["']?\\s*[:=]\\s*["']?|\\s+)[^,;.!?，。！？；]*)?`, "giu"), (value, label) => value === label ? label : label + messageMask);
  text = text.replace(/[A-Za-z0-9_/@=\\%-]+/gu, value => /[0-9_/@=\\%]|[A-Za-z]{20,}/u.test(value) ? messageMask : value);
  return text.split(messageMask).map(part => part.replace(/[^\u4e00-\u9fffA-Za-z ,.!?;:()'"\-\[\]，。！？；：、（）]+/gu, messageMask)).join(messageMask).trim().replace(/\s+/gu, " ");
}

function smsDispatchExplanation(event) {
  if (!["init", "send"].includes(event.phase) || event.state !== "rejected" || event.upstreamMessageStatus === undefined) return {};
  const source = ["msg", "message"].includes(event.upstreamMessageSource) ? { upstreamMessageSource: event.upstreamMessageSource } : {};
  const reject = reason => ({ ...source, upstreamMessageStatus: "omitted", upstreamMessageStage: "node", upstreamMessageReason: reason, upstreamMessageOutputBytes: 0, upstreamMessageTruncated: false });
  const statuses = { recorded: ["complete"], redacted: ["normalized", "sensitive_redacted", "truncated"], missing: ["missing"], invalid: ["invalid_type"], omitted: ["input_limit", "no_readable_text"], unavailable: ["invalid_encoding", "extraction_error"] };
  const metadataPresent = event.upstreamMessageStage !== undefined || event.upstreamMessageReason !== undefined;
  const meta = metadataPresent ? { upstreamMessageStage: event.upstreamMessageStage, upstreamMessageReason: event.upstreamMessageReason, upstreamMessageOutputBytes: event.upstreamMessageOutputBytes, upstreamMessageTruncated: event.upstreamMessageTruncated } : {};
  if (metadataPresent && (meta.upstreamMessageStage !== "python" || !statuses[event.upstreamMessageStatus]?.includes?.(meta.upstreamMessageReason)
      || !Number.isInteger(meta.upstreamMessageOutputBytes) || meta.upstreamMessageOutputBytes < 0 || meta.upstreamMessageOutputBytes > 1024
      || typeof meta.upstreamMessageTruncated !== "boolean" || meta.upstreamMessageTruncated !== (meta.upstreamMessageReason === "truncated"))) return reject("invalid_contract");
  if (event.upstreamMessageInputBytes !== undefined) {
    if (!Number.isInteger(event.upstreamMessageInputBytes) || event.upstreamMessageInputBytes < 0 || event.upstreamMessageInputBytes > 65536) return reject("invalid_contract");
    meta.upstreamMessageInputBytes = event.upstreamMessageInputBytes;
  }
  if (["missing", "invalid", "omitted", "unavailable"].includes(event.upstreamMessageStatus)) {
    if (!metadataPresent) return reject("missing_metadata");
    if (meta.upstreamMessageOutputBytes !== 0 || event.upstreamMessage !== undefined) return reject("invalid_contract");
    return { ...source, upstreamMessageStatus: event.upstreamMessageStatus, ...meta };
  }
  const text = event.upstreamMessage;
  // Python 已逐段遮挡；Node 独立重算，拒绝时保留具体发生层与固定原因。
  if (!["recorded", "redacted"].includes(event.upstreamMessageStatus) || !source.upstreamMessageSource || typeof text !== "string" || !text || Buffer.byteLength(text, "utf8") > 1024) return reject("invalid_text");
  if (safeSMSMessage(text) !== text || !/[\u4e00-\u9fffA-Za-z]/u.test(text.replaceAll(messageMask, ""))) return reject("unsafe_text");
  if (metadataPresent && meta.upstreamMessageOutputBytes !== Buffer.byteLength(text, "utf8")) return reject("invalid_contract");
  return { ...source, upstreamMessageStatus: event.upstreamMessageStatus, upstreamMessage: text, ...meta };
}

function publicSMSDispatch(event, explanation) {
  const phase = event.phase;
  if (event.state === "accepted") return { phase, state: phase === "send" ? "accepted" : "pending" };
  if (event.state !== "rejected") return { phase, state: "unknown", reason: event.state === "network_error" ? "network_error" : event.state === "http_error" ? "http_error" : "response_unavailable" };
  const text = explanation.upstreamMessage;
  const result = { phase, state: "rejected", reason: event.upstreamCode === 40012 && text === "Exceeded today's SMS limit." ? "daily_limit" : "upstream_rejected", upstreamCode: event.upstreamCode };
  if (typeof text === "string") {
    let message = "";
    for (const part of text.match(/【已隐藏】|./gu) || []) {
      if (Buffer.byteLength(message + part, "utf8") > 240) break;
      message += part;
    }
    message = message.trim();
    if (/[\u4e00-\u9fffA-Za-z]/u.test(message.replaceAll(messageMask, "")) && safeSMSMessage(message) === message) result.message = message;
  }
  return result;
}

export class XiaohongshuQrAuth {
  constructor(options = {}) {
    this.spawn = options.spawn || spawnProcess;
    this.python = options.python || "/opt/tugantry/xiaohongshu-cli/.venv/bin/python";
    this.adapter = options.adapter || "/opt/tugantry/runtime/xhs-auth.py";
    this.cookiePath = options.cookiePath || join(homedir(), ".xiaohongshu-cli", "cookies.json");
    this.home = options.home || homedir();
    this.tempDir = options.tempDir || join(this.home, "tmp");
    this.camoufoxExecutable = options.camoufoxExecutable || process.env.CAMOUFOX_EXECUTABLE || "/opt/tugantry/xiaohongshu/camoufox/camoufox-bin";
    this.timeoutMs = options.timeoutMs ?? 270_000;
    this.observeVerification = options.observeVerification === true;
    this.allowSmsInput = this.observeVerification && options.allowSmsInput === true;
    this.smsChallenge = null;
    this.smsSubmissions = new Map();
    this.consumedSmsChallenges = new Set();
    this.lastSmsSubmission = null;
    this.lastVerificationView = null;
    this.viewSequence = 0;
    this.killGraceMs = options.killGraceMs ?? 5_000;
    this.onExit = options.onExit || (() => {});
    this.onTerminal = options.onTerminal || (() => {});
    this.onSMSDelivered = diagnosticCallback(options.onSMSDelivered);
    this.onSMSCheckStarted = diagnosticCallback(options.onSMSCheckStarted);
    this.onSMSChecked = diagnosticCallback(options.onSMSChecked);
    this.onSMSLoginCheckpoint = diagnosticCallback(options.onSMSLoginCheckpoint);
    this.onSMSDispatchStarted = diagnosticCallback(options.onSMSDispatchStarted);
    this.onSMSDispatched = diagnosticCallback(options.onSMSDispatched);
    this.smsDispatchRequestsSeen = { init: new Set(), send: new Set() };
    this.smsDispatchResultsSeen = { init: new Set(), send: new Set() };
    this.smsDispatch = null;
    this.latestSMSDispatch = null;
    this.smsRequestsSeen = new Set();
    this.smsChecksSeen = new Set();
    this.smsCheckpointsSeen = new Set();
    this.run = null;
    this.buffer = "";
    this.bundle = "";
    this.info = {};
    this.waiters = [];
    this.state = existsSync(this.cookiePath) ? "authorized" : "not_authorized";
  }

  get child() { return this.run?.child || null; }
  get running() { return this.run !== null; }
  closed() { return this.run?.finished || Promise.resolve(); }

  status(includeBundle = false) {
    return {
      state: this.state,
      qrImage: ["pending", "scanned"].includes(this.state) ? this.info.qrImage || "" : "",
      expiresAt: this.info.expiresAt || "",
      error: this.info.error || "",
      stage: this.info.stage || "",
      ...(this.smsDispatch ? { smsDispatch: { ...this.smsDispatch } } : {}),
      ...(includeBundle && this.info.diagnostics ? { diagnostics: this.info.diagnostics } : {}),
      ...(includeBundle && this.bundle ? { bundle: this.bundle } : {}),
    };
  }

  verificationObservation() {
    if (!this.running || this.state !== "confirming" || this.info.stage !== "awaiting_verification" || !(Date.parse(this.info.expiresAt) > Date.now())) {
      this.lastVerificationView = null;
      return { available: false, readOnly: true, ...(this.smsDispatch ? { smsDispatch: { ...this.smsDispatch } } : {}) };
    }
    const value = this.lastVerificationView;
    if (!value || Date.now() - value.receivedAt > 3000) {
      this.lastVerificationView = null;
      return { available: false, readOnly: true, ...(this.smsDispatch ? { smsDispatch: { ...this.smsDispatch } } : {}) };
    }
    const { receivedAt: _receivedAt, ...safe } = value;
    const challenge = this.smsChallenge;
    return { ...safe, ...(this.smsDispatch ? { smsDispatch: { ...this.smsDispatch } } : {}),
      ...(this.allowSmsInput && value.region === "sms" && challenge?.challengeId === value.challengeId && Date.now() - challenge.receivedAt <= 3000 ? {
        smsChallenge: { challengeId: challenge.challengeId, ready: this.smsDispatch?.state === "accepted" && challenge.ready && !this.consumedSmsChallenges.has(challenge.challengeId), submitted: challenge.submitted, retry: challenge.retry },
      } : {}),
      ...(this.lastSmsSubmission ? { submission: submissionSnapshot(this.lastSmsSubmission) } : {}),
    };
  }

  submitSMS(input) {
    if (!this.allowSmsInput || !uuid(input?.submissionId) || !uuid(input.challengeId) || typeof input.code !== "string" || !/^[0-9]{6}$/.test(input.code)) throw smsFault(400, "invalid_request");
    if (!this.running || this.state !== "confirming" || this.info.stage !== "awaiting_verification" || !(Date.parse(this.info.expiresAt) > Date.now())) throw smsFault(409, "verification_unavailable");
    const known = this.smsSubmissions.get(input.submissionId);
    if (known) {
      if (known.challengeId !== input.challengeId) throw smsFault(409, "verification_changed");
      return submissionSnapshot(known);
    }
    const current = this.verificationObservation().smsChallenge;
    if (!current?.ready || current.challengeId !== input.challengeId || !this.child?.stdin?.writable) throw smsFault(409, "verification_changed");
    if (this.smsSubmissions.size >= 64 || [...this.smsSubmissions.values()].some(value => value.state === "pending")) throw smsFault(429, "worker_busy");
    const value = { submissionId: input.submissionId, challengeId: input.challengeId, smsAttempt: this.smsSubmissions.size + 1, state: "pending", timer: null };
    // 同一组件代次只接纳一次。重复请求只回读回执，不再次向 stdin 交付输入。
    this.smsSubmissions.set(value.submissionId, value);
    this.consumedSmsChallenges.add(value.challengeId);
    this.lastSmsSubmission = value;
    value.timer = setTimeout(() => this.smsOutcome(value.submissionId, "unknown"), 4000);
    value.timer.unref?.();
    try {
      this.child.stdin.write(JSON.stringify({ type: "submit_sms", submissionId: value.submissionId, challengeId: value.challengeId, code: input.code }) + "\n", error => { if (error) this.smsOutcome(value.submissionId, "unknown"); });
    } catch { this.smsOutcome(value.submissionId, "unknown"); }
    input.code = "";
    return submissionSnapshot(value);
  }

  smsOutcome(submissionId, state) {
    const value = this.smsSubmissions.get(submissionId);
    if (!value || !["pending", "unknown"].includes(value.state) || value.state === state) return false;
    clearTimeout(value.timer);
    value.state = state;
    this.onSMSDelivered({ smsAttempt: value.smsAttempt, deliveryState: state });
    return true;
  }

  async start() {
    if (this.run || ["persisting", "authorized"].includes(this.state)) return this.waitForQr();
    this.state = "starting";
    this.info = {};
    this.bundle = "";
    this.buffer = "";
    this.lastVerificationView = null;
    this.viewSequence = 0;
    this.smsChallenge = null;
    this.smsDispatch = null;
    this.latestSMSDispatch = null;
    let finish;
    const run = { child: null, exited: false, stopping: false, force: false, processes: new Map(), finished: new Promise((resolve) => { finish = resolve; }), finish };
    this.run = run;
    let child;
    try {
      child = this.spawn(this.python, [this.adapter, ...(this.observeVerification ? ["--observe-verification"] : []), ...(this.allowSmsInput ? ["--allow-sms-input"] : [])], {
        env: authEnvironment(this.home, this.tempDir, this.camoufoxExecutable),
        detached: process.platform !== "win32",
        stdio: [this.allowSmsInput ? "pipe" : "ignore", "pipe", "pipe"],
      });
    } catch {
      this.fail("browser_launch_failed", "starting_browser");
      run.exited = true;
      this.checkExit(run);
      return this.status();
    }
    run.child = child;
    child.stdin?.on("error", () => { if (this.lastSmsSubmission) this.smsOutcome(this.lastSmsSubmission.submissionId, "unknown"); });
    captureProcesses(run);
    child.stdout?.on("data", (chunk) => { if (this.run === run && !run.exited) this.consume(chunk); });
    child.stderr?.on("data", () => {});
    child.once("error", () => {
      if (this.run !== run) return;
      run.exited = true;
      this.fail("browser_launch_failed", "starting_browser");
      this.checkExit(run);
    });
    child.once("close", (code) => {
      if (this.run !== run) return;
      run.exited = true;
      if (!["failed", "persisting", "authorized"].includes(this.state)) this.fail(code === 0 ? "upstream_response_invalid" : "upstream_api_error");
      this.checkExit(run);
    });
    run.timer = setTimeout(() => this.fail(this.info.stage === "awaiting_verification" ? "verification_required" : "qr_expired", this.info.stage || "waiting_for_scan", this.info.diagnostics), this.timeoutMs);
    run.timer.unref?.();
    run.poll = setInterval(() => this.checkExit(run), 100);
    run.poll.unref?.();
    return this.waitForQr();
  }

  consume(chunk) {
    if (["failed", "persisting", "authorized"].includes(this.state)) return;
    this.buffer += Buffer.from(chunk).toString("utf8");
    if (this.buffer.length > maxLine) return this.fail();
    for (;;) {
      const index = this.buffer.indexOf("\n");
      if (index < 0) break;
      const line = this.buffer.slice(0, index); this.buffer = this.buffer.slice(index + 1);
      this.consumeLine(line);
    }
  }

  consumeLine(line) {
    if (["failed", "persisting", "authorized"].includes(this.state)) return;
    let event;
    try { event = JSON.parse(line); } catch { return; }
    if (event?.type === "sms_challenge") {
      this.smsChallenge = null;
      if (!this.allowSmsInput || this.state !== "confirming" || this.info.stage !== "awaiting_verification") return;
      if (event.challenge === null) return;
      const value = event.challenge;
      if (!uuid(value?.challengeId) || !["ready", "submitted", "retry"].every(key => typeof value[key] === "boolean")) return;
      this.smsChallenge = { challengeId: value.challengeId, ready: value.ready, submitted: value.submitted, retry: value.retry, receivedAt: Date.now() };
    } else if (event?.type === "sms_result") {
      if (this.allowSmsInput && uuid(event.submissionId) && ["delivered", "rejected"].includes(event.state)) this.smsOutcome(event.submissionId, event.state);
    } else if (event?.type === "sms_dispatch_started") {
      if (!["init", "send"].includes(event.phase)) return;
      const requests = this.smsDispatchRequestsSeen[event.phase], results = this.smsDispatchResultsSeen[event.phase];
      if (!this.allowSmsInput || !Number.isInteger(event.requestAttempt) || event.requestAttempt !== requests.size + 1 || event.requestAttempt > 64 || results.has(0)) return;
      requests.add(event.requestAttempt);
      this.latestSMSDispatch = { phase: event.phase, requestAttempt: event.requestAttempt };
      this.smsDispatch = { phase: event.phase, state: "pending" };
      this.onSMSDispatchStarted({ phase: event.phase, requestAttempt: event.requestAttempt });
    } else if (event?.type === "sms_dispatch") {
      if (!["init", "send"].includes(event.phase)) return;
      const requests = this.smsDispatchRequestsSeen[event.phase], results = this.smsDispatchResultsSeen[event.phase];
      if (!this.allowSmsInput || !Number.isInteger(event.requestAttempt) || event.requestAttempt < 0 || event.requestAttempt > 64 || results.has(event.requestAttempt)) return;
      const missing = event.state === "no_request_observed";
      if (missing ? event.requestAttempt !== 0 || requests.size !== 0 || this.info.stage !== "awaiting_verification" : !requests.has(event.requestAttempt)) return;
      const http = event.httpStatus, code = event.upstreamCode;
      if (!["accepted", "rejected", "http_error", "unavailable", "network_error", "no_request_observed", "response_not_observed"].includes(event.state)) return;
      if (http !== undefined && (!Number.isInteger(http) || http < 100 || http > 599)) return;
      if (code !== undefined && (!Number.isInteger(code) || code < -(2 ** 31) || code >= 2 ** 31)) return;
      if (["accepted", "rejected"].includes(event.state) && (!(http >= 200 && http < 300) || !Number.isInteger(code) || (event.state === "accepted") !== (code === 0))) return;
      if (event.state === "http_error" && (!(http < 200 || http >= 300) || code !== undefined)) return;
      if (event.state === "unavailable" && (code !== undefined || (http !== undefined && !(http >= 200 && http < 300)))) return;
      if (["network_error", "no_request_observed", "response_not_observed"].includes(event.state) && (http !== undefined || code !== undefined)) return;
      if (["accepted", "rejected"].includes(event.state) ? typeof event.responseIdPresent !== "boolean" : event.responseIdPresent !== undefined) return;
      results.add(event.requestAttempt);
      const explanation = smsDispatchExplanation(event);
      if (this.latestSMSDispatch?.phase === event.phase && this.latestSMSDispatch.requestAttempt === event.requestAttempt || missing && !this.latestSMSDispatch) this.smsDispatch = publicSMSDispatch(event, explanation);
      this.onSMSDispatched({ phase: event.phase, requestAttempt: event.requestAttempt, smsDispatchState: event.state, ...(http !== undefined ? { httpStatus: http } : {}), ...(code !== undefined ? { upstreamCode: code } : {}), ...(event.responseIdPresent !== undefined ? { responseIdPresent: event.responseIdPresent } : {}), ...explanation });
    } else if (event?.type === "sms_check_started") {
      const value = this.smsDiagnosticSubmission(event.challengeId);
      if (!value || this.smsRequestsSeen.has(event.challengeId) || this.smsChecksSeen.has(event.challengeId)) return;
      this.smsRequestsSeen.add(event.challengeId);
      this.onSMSCheckStarted({ smsAttempt: value.smsAttempt });
    } else if (event?.type === "sms_check") {
      const value = this.smsDiagnosticSubmission(event.challengeId);
      if (!value || this.smsChecksSeen.has(event.challengeId) || !["passed", "rejected", "http_error", "unavailable", "network_error", "no_request_observed", "response_not_observed"].includes(event.state)) return;
      if (this.smsRequestsSeen.has(event.challengeId) !== (event.state !== "no_request_observed")) return;
      const http = event.httpStatus, code = event.upstreamCode;
      if (http !== undefined && (!Number.isInteger(http) || http < 100 || http > 599)) return;
      if (code !== undefined && (!Number.isInteger(code) || code < -(2 ** 31) || code >= 2 ** 31)) return;
      if (["passed", "rejected"].includes(event.state) && (!(http >= 200 && http < 300) || !Number.isInteger(code) || (event.state === "passed") !== (code === 0))) return;
      if (event.state === "http_error" && !(http < 200 || http >= 300)) return;
      if (["network_error", "no_request_observed", "response_not_observed"].includes(event.state) && (http !== undefined || code !== undefined)) return;
      this.smsChecksSeen.add(event.challengeId);
      this.onSMSChecked({ smsAttempt: value.smsAttempt, smsCheckState: event.state, ...(http !== undefined ? { httpStatus: http } : {}), ...(code !== undefined ? { upstreamCode: code } : {}) });
    } else if (event?.type === "sms_login_checkpoint") {
      const value = this.smsDiagnosticSubmission(event.challengeId);
      if (!value || this.smsCheckpointsSeen.has(event.challengeId)) return;
      const fields = {};
      for (const key of ["completionRequestObserved", "completionResponseObserved", "freshSessionObserved", "cookiesMatched"]) {
        if (typeof event[key] !== "boolean") return;
        fields[key] = event[key];
      }
      if ((fields.completionResponseObserved && !fields.completionRequestObserved) || (fields.cookiesMatched && !fields.freshSessionObserved)) return;
      this.smsCheckpointsSeen.add(event.challengeId);
      this.onSMSLoginCheckpoint({ smsAttempt: value.smsAttempt, ...fields });
    } else if (event?.type === "verification_view") {
      this.lastVerificationView = null;
      if (!this.observeVerification || this.state !== "confirming" || this.info.stage !== "awaiting_verification") return this.fail("upstream_response_invalid");
      if (event.available === false && ["view_unavailable", "image_too_large"].includes(event.reason)) return;
      const components = {};
      for (const key of ["visibleCaptchaRegions", "smsCodeCandidates", "visibleInputFields", "initCaptchaFrames", "inspectedFrames"]) {
        if (!Number.isInteger(event.components?.[key]) || event.components[key] < 0 || event.components[key] > 64) return this.fail("upstream_response_invalid");
        components[key] = event.components[key];
      }
      const sms = event.region === "sms";
      const validDimensions = sms ? this.allowSmsInput && uuid(event.challengeId) && Number.isInteger(event.width) && event.width >= 200 && event.width <= 641 && Number.isInteger(event.height) && event.height >= 150 && event.height <= 721 : event.region === undefined && event.width === 1280 && event.height === 960;
      if (event.available !== true || !Number.isSafeInteger(event.sequence) || event.sequence <= this.viewSequence || !validDimensions || typeof event.image !== "string" || event.image.length > 192 * 1024 || !/^data:image\/jpeg;base64,[A-Za-z0-9+/=]+$/.test(event.image)) return this.fail("upstream_response_invalid");
      this.viewSequence = event.sequence;
      this.lastVerificationView = { available: true, readOnly: true, sequence: event.sequence, width: event.width, height: event.height, image: event.image, components, ...(sms ? { region: "sms", challengeId: event.challengeId } : {}), receivedAt: Date.now() };
    } else if (event?.type === "qr" && validQrImage(event.image)) {
      this.state = "pending";
      this.info = { qrImage: event.image, expiresAt: safeExpiry(event.expiresAt) };
      this.resolveWaiters();
    } else if (event?.type === "scanned" && ["pending", "scanned"].includes(this.state)) {
      this.state = "scanned";
    } else if (event?.type === "confirmed" && ["pending", "scanned", "confirming"].includes(this.state) && this.info.stage !== "awaiting_verification") {
      this.state = "confirming";
      this.info = { expiresAt: this.info.expiresAt || "" };
    } else if (event?.type === "verification" && ["pending", "scanned", "confirming"].includes(this.state) && [461, 471].includes(event.diagnostics?.httpStatus) && event.diagnostics?.endpoint === "qrcode_status") {
      this.state = "confirming";
      this.info = { expiresAt: this.info.expiresAt || "", stage: "awaiting_verification", diagnostics: safeDiagnostics(event.diagnostics) };
    } else if (event?.type === "authorized" && validBundle(event.bundle)) {
      this.bundle = event.bundle;
      this.info = { stage: safeStage(event.stage), diagnostics: safeDiagnostics(event.diagnostics) };
      this.state = "persisting";
      this.notifyTerminal();
      this.resolveWaiters();
    } else if (event?.type === "failed") this.fail(safeFailure(event.error), safeStage(event.stage), safeDiagnostics(event.diagnostics));
    else if (["qr", "authorized"].includes(event?.type)) this.fail("upstream_response_invalid");
  }

  acknowledge() {
    this.bundle = "";
    if (this.state === "persisting") this.state = "authorized";
    return this.status();
  }

  shutdown() { this.fail("authorization_interrupted"); return this.closed(); }

  checkExit(run) {
    if (this.run !== run) return;
    captureProcesses(run);
    if (run.exited && run.processes.size && !run.stopping) this.stop(run);
    if (run.stopping) signalProcesses(run, run.force ? "SIGKILL" : "SIGTERM");
    if (!run.exited || run.processes.size) return;
    clearTimeout(run.timer);
    clearTimeout(run.killTimer);
    clearInterval(run.poll);
    this.run = null;
    this.resolveWaiters();
    // The Worker releases admission only after its own temporary-directory cleanup.
    Promise.resolve().then(() => this.onExit()).finally(run.finish).catch(() => {});
  }

  stop(run) {
    if (run.stopping) return;
    run.stopping = true;
    captureProcesses(run);
    signalProcesses(run, "SIGTERM");
    run.killTimer = setTimeout(() => {
      run.force = true;
      signalProcesses(run, "SIGKILL");
      this.checkExit(run);
    }, this.killGraceMs);
    run.killTimer.unref?.();
  }

  waitForQr() {
    if (this.state !== "starting") return Promise.resolve(this.status());
    return new Promise((resolve) => {
      const done = () => {
        clearTimeout(timer);
        this.waiters = this.waiters.filter((waiter) => waiter !== done);
        resolve(this.status());
      };
      const timer = setTimeout(done, 10000);
      this.waiters.push(done);
    });
  }

  smsDiagnosticSubmission(challengeId) {
    if (!this.allowSmsInput || !uuid(challengeId) || !this.consumedSmsChallenges.has(challengeId)) return null;
    return [...this.smsSubmissions.values()].find(value => value.challengeId === challengeId) || null;
  }

  resolveWaiters() { for (const resolve of this.waiters.splice(0)) resolve(); }

  notifyTerminal() {
    if (this.state !== "failed") this.smsDispatch = null;
    this.latestSMSDispatch = null;
    this.lastVerificationView = null;
    this.smsChallenge = null;
    for (const value of this.smsSubmissions.values()) clearTimeout(value.timer);
    this.smsSubmissions.clear();
    this.consumedSmsChallenges.clear();
    this.smsRequestsSeen.clear();
    this.smsChecksSeen.clear();
    this.smsCheckpointsSeen.clear();
    for (const phase of ["init", "send"]) {
      this.smsDispatchRequestsSeen[phase].clear();
      this.smsDispatchResultsSeen[phase].clear();
    }
    this.lastSmsSubmission = null;
    this.buffer = "";
    this.onTerminal({ state: this.state, error: this.info.error || "", stage: this.info.stage || "", ...(this.info.diagnostics ? { diagnostics: this.info.diagnostics } : {}) });
  }

  fail(reason = "upstream_api_error", stage = "", diagnostics) {
    if (!["failed", "persisting", "authorized"].includes(this.state)) {
      this.bundle = "";
      this.info = { error: safeFailure(reason), stage: safeStage(stage), ...(diagnostics ? { diagnostics } : {}) };
      this.state = "failed";
      this.notifyTerminal();
    }
    if (this.run) this.stop(this.run);
    this.resolveWaiters();
  }
}

function validQrImage(value) { return typeof value === "string" && value.length <= 192 * 1024 && /^data:image\/png;base64,[A-Za-z0-9+/=]+$/.test(value); }
function validBundle(value) {
  if (typeof value !== "string" || value.length > maxBundle || !/^[A-Za-z0-9+/=]+$/.test(value)) return false;
  try {
    const raw = Buffer.from(value, "base64");
    const cookies = JSON.parse(raw.toString("utf8"));
    return raw.toString("base64") === value && cookies && typeof cookies === "object" && !Array.isArray(cookies) && typeof cookies.a1 === "string" && cookies.a1.length > 0 && typeof cookies.web_session === "string" && cookies.web_session.length > 0;
  } catch { return false; }
}
function safeExpiry(value) { const time = Date.parse(value); return Number.isFinite(time) && time > Date.now() && time < Date.now() + 5 * 60 * 1000 ? new Date(time).toISOString() : ""; }
function safeFailure(value) { return ["browser_unavailable", "browser_launch_failed", "authorization_interrupted", "qr_expired", "status_poll_failed", "confirmation_missing_user", "session_completion_failed", "cookie_incomplete", "verification_required", "signature_verification_failed", "risk_controlled", "upstream_response_invalid", "upstream_api_error"].includes(value) ? value : "upstream_api_error"; }
function safeStage(value) { return ["starting", "checking_browser", "starting_browser", "waiting_for_scan", "scanned", "confirming_session", "awaiting_verification", "validating_cookies"].includes(value) ? value : ""; }
function safeDiagnostics(value) {
  if (!value || typeof value !== "object" || Array.isArray(value)) return undefined;
  const result = {};
  if (["qrcode_create", "qrcode_userinfo", "qrcode_status"].includes(value.endpoint)) result.endpoint = value.endpoint;
  if (Number.isInteger(value.httpStatus) && value.httpStatus >= 100 && value.httpStatus <= 599) result.httpStatus = value.httpStatus;
  if (Number.isInteger(value.upstreamCode) && Math.abs(value.upstreamCode) <= 999_999_999) result.upstreamCode = value.upstreamCode;
  if (["BrowserQrLoginUnavailable", "NeedVerifyError", "SignatureError", "IpBlockedError", "XhsApiError", "TimeoutError", "AuthFailure", "ValueError", "TypeError", "KeyError", "unknown"].includes(value.exceptionType)) result.exceptionType = value.exceptionType;
  for (const key of ["verificationSeen", "recoveredAfterVerification", "captchaSdkReady"]) if (typeof value[key] === "boolean") result[key] = value[key];
  for (const key of ["captchaCandidates", "visibleFrames"]) if (Number.isInteger(value[key]) && value[key] >= 0 && value[key] <= 64) result[key] = value[key];
  if (["login", "explore", "error", "verification", "other"].includes(value.pageKind)) result.pageKind = value.pageKind;
  return Object.keys(result).length ? result : undefined;
}

function authEnvironment(home, tempDir, camoufoxExecutable) {
  const env = {
    PATH: process.env.PATH || "/usr/local/bin:/usr/bin:/bin",
    HOME: home,
    TMPDIR: tempDir,
    XDG_CACHE_HOME: join(home, ".cache"),
    XDG_RUNTIME_DIR: join(home, "runtime"),
    CAMOUFOX_EXECUTABLE: camoufoxExecutable,
    LANG: process.env.LANG || "C.UTF-8",
    PYTHONUNBUFFERED: "1",
  };
  for (const name of ["HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy"]) {
    if (process.env[name]) env[name] = process.env[name];
  }
  return env;
}

function processInfo(pid) {
  try {
    const value = readFileSync(`/proc/${pid}/stat`, "utf8");
    const fields = value.slice(value.lastIndexOf(")") + 2).split(" ");
    return { pid, parent: Number(fields[1]), group: Number(fields[2]), state: fields[0], start: fields[19] };
  } catch { return null; }
}

// Track descendants before terminating Python: Playwright browsers can have their
// own process group. Start ticks prevent a recycled PID from targeting another CLI.
function captureProcesses(run) {
  if (process.platform !== "linux" || !run.child?.pid) return;
  const snapshot = new Map();
  try {
    for (const name of readdirSync("/proc")) {
      if (!/^\d+$/.test(name)) continue;
      const info = processInfo(Number(name));
      if (info && !["Z", "X"].includes(info.state)) snapshot.set(info.pid, info);
    }
  } catch { return; }
  for (const [pid, start] of run.processes) if (snapshot.get(pid)?.start !== start) run.processes.delete(pid);
  let changed;
  do {
    changed = false;
    for (const info of snapshot.values()) {
      if (run.processes.has(info.pid)) continue;
      if ((!run.exited && (info.pid === run.child.pid || info.group === run.child.pid)) || run.processes.has(info.parent)) {
        run.processes.set(info.pid, info.start);
        changed = true;
      }
    }
  } while (changed);
}

function signalProcesses(run, signal) {
  run.signaled ||= new Map();
  for (const [pid, start] of run.processes) {
    if (pid === run.child?.pid || run.signaled.get(`${pid}:${start}`) === signal) continue;
    if (processInfo(pid)?.start !== start) continue;
    try { process.kill(pid, signal); run.signaled.set(`${pid}:${start}`, signal); } catch {}
  }
  if (!run.exited && run.rootSignal !== signal) {
    run.rootSignal = signal;
    try { run.child?.kill(signal); } catch {}
  }
}
