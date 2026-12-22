import { execFile as execFileCallback, spawn as spawnProcess } from "node:child_process";
import { existsSync } from "node:fs";
import { promisify } from "node:util";

const execFile = promisify(execFileCallback);
const maxOutput = 32768;
const maxBundle = 512 * 1024;

export class DingTalkAuthSnapshotError extends Error {
  constructor(code) {
    super(code);
    this.name = "DingTalkAuthSnapshotError";
    this.code = code;
  }
}

export class DingTalkDeviceAuth {
  constructor(provider, options = {}) {
    this.provider = provider;
    this.spawn = options.spawn || spawnProcess;
    this.execFile = options.execFile || execFile;
    this.marker = options.marker || "/home/tugantry/.tugantry-dws-restored";
    this.child = null;
    this.bundle = "";
    this.output = "";
    this.stdout = "";
    this.waiters = [];
    this.info = {};
    this.state = existsSync(this.marker) ? "authorized" : "not_authorized";
  }

  status(includeBundle = false) {
    return {
      state: this.state,
      verificationUri: this.info.verificationUri || "",
      userCode: this.info.userCode || "",
      expiresAt: this.info.expiresAt || "",
      corpName: this.info.corpName || "",
      userName: this.info.userName || "",
      error: this.info.error || "",
      ...(includeBundle && this.bundle ? { bundle: this.bundle } : {}),
    };
  }

  async refreshStatus(includeBundle = false) {
    if (this.child || this.bundle || !["authorized", "not_authorized"].includes(this.state)) {
      return this.status(includeBundle);
    }
    try {
      const result = await this.execFile("/usr/local/bin/dws", ["auth", "status", "--format", "json"], {
        env: process.env,
        maxBuffer: maxOutput,
      });
      const parsed = JSON.parse(String(result.stdout || "{}"));
      if (parsed.success === true && parsed.authenticated === true) {
        this.state = "authorized";
        this.info = {
          corpName: safeLabel(parsed.corp_name),
          userName: safeLabel(parsed.user_name),
        };
      } else {
        this.state = "not_authorized";
        this.info = {};
      }
    } catch {
      this.state = "not_authorized";
      this.info = {};
    }
    return this.status(includeBundle);
  }

  async snapshot() {
    if (this.child || ["starting", "pending"].includes(this.state)) {
      throw new DingTalkAuthSnapshotError("runtime_busy");
    }
    if (this.bundle) {
      if (!validBundle(this.bundle)) throw new DingTalkAuthSnapshotError("dingtalk_auth_snapshot_failed");
      return { state: "authorized", bundle: this.bundle };
    }
    try {
      const status = await this.execFile("/usr/local/bin/dws", ["auth", "status", "--format", "json"], {
        env: process.env,
        maxBuffer: maxOutput,
      });
      const parsed = JSON.parse(String(status.stdout || "{}"));
      if (parsed.success !== true) throw new Error("status_failed");
      if (parsed.authenticated !== true) {
        this.state = "not_authorized";
        this.info = {};
        return { state: "not_authorized" };
      }
      const bundle = await this.exportBundle();
      this.state = "authorized";
      this.info = {
        corpName: safeLabel(parsed.corp_name),
        userName: safeLabel(parsed.user_name),
      };
      return { state: "authorized", bundle };
    } catch (error) {
      if (error instanceof DingTalkAuthSnapshotError) throw error;
      throw new DingTalkAuthSnapshotError("dingtalk_auth_snapshot_failed");
    }
  }

  async start() {
    if (this.child) return this.waitForDeviceCode();
    this.state = "starting";
    this.info = {};
    this.bundle = "";
    this.output = "";
    this.stdout = "";
    const child = this.spawn("/usr/local/bin/dws", ["--format", "json", "--yes", "auth", "login", "--device", "--no-browser"], {
      env: process.env,
      stdio: ["ignore", "pipe", "pipe"],
    });
    this.child = child;
    child.stdout?.on("data", (chunk) => { this.stdout = appendBounded(this.stdout, chunk); });
    child.stderr?.on("data", (chunk) => {
      this.output = appendBounded(this.output, chunk);
      const parsed = parseDevicePrompt(this.output);
      if (parsed.verificationUri && parsed.userCode) {
        this.state = "pending";
        this.info = { ...this.info, ...parsed };
        this.resolveWaiters();
      }
    });
    child.once("error", (error) => this.finishFailure(error));
    child.once("close", (code) => { void this.finish(code); });
    return this.waitForDeviceCode();
  }

  acknowledge() {
    this.bundle = "";
    if (this.state === "persisting") this.state = "authorized";
    return this.status();
  }

  shutdown() { this.child?.kill("SIGTERM"); }

  waitForDeviceCode() {
    if (this.state !== "starting") return Promise.resolve(this.status());
    return new Promise((resolve) => {
      const timer = setTimeout(() => resolve(this.status()), 10000);
      this.waiters.push(() => { clearTimeout(timer); resolve(this.status()); });
    });
  }

  resolveWaiters() { for (const resolve of this.waiters.splice(0)) resolve(); }

  async finish(code) {
    this.child = null;
    if (code !== 0) return this.finishFailure(new Error("device_authorization_failed"));
    try {
      const result = JSON.parse(this.stdout || "{}");
      const bundle = await this.exportBundle();
      this.bundle = bundle;
      this.info = { corpName: safeLabel(result.corp_name), userName: safeLabel(result.user_name) };
      this.state = "persisting";
      this.resolveWaiters();
    } catch (error) { this.finishFailure(error); }
  }

  async exportBundle() {
    const exported = await this.execFile("/usr/local/bin/dws", ["auth", "export", "--base64"], {
      env: process.env,
      maxBuffer: maxBundle + 1024,
    });
    const bundle = String(exported.stdout || "").trim();
    if (!validBundle(bundle)) throw new Error("invalid_auth_bundle");
    return bundle;
  }

  finishFailure(error) {
    this.child = null;
    this.bundle = "";
    this.state = "failed";
    this.info = { error: safeError(error) };
    this.resolveWaiters();
  }
}

export function parseDevicePrompt(raw) {
  const text = stripANSI(String(raw || ""));
  let verificationUri = "";
  let userCode = "";
  for (const match of text.matchAll(/https:\/\/[^\s"'<>]+/g)) {
    try {
      const candidate = new URL(match[0].replace(/[),，。]+$/, ""));
      if (candidate.protocol !== "https:" || !(candidate.hostname === "dingtalk.com" || candidate.hostname.endsWith(".dingtalk.com"))) continue;
      const code = candidate.searchParams.get("user_code") || candidate.searchParams.get("userCode") || "";
      if (code) { verificationUri = candidate.toString(); userCode = code; break; }
      if (!verificationUri) verificationUri = candidate.toString();
    } catch {}
  }
  if (!userCode) userCode = text.match(/授权码\s*:\s*([A-Z0-9-]{4,32})/i)?.[1] || "";
  const seconds = Math.min(Number(text.match(/授权码将在\s*(\d+)\s*秒/)?.[1] || 900), 1800);
  return {
    verificationUri,
    userCode: userCode.slice(0, 32),
    expiresAt: verificationUri && userCode ? new Date(Date.now() + seconds * 1000).toISOString() : "",
  };
}

function appendBounded(current, chunk) { return (current + Buffer.from(chunk).toString("utf8")).slice(-maxOutput); }
function validBundle(value) {
  if (typeof value !== "string" || value.length === 0 || value.length > maxBundle || value.length % 4 !== 0) return false;
  if (!/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(value)) return false;
  try { return Buffer.from(value, "base64").toString("base64") === value; } catch { return false; }
}
function stripANSI(value) { return value.replace(/\x1b\[[0-?]*[ -/]*[@-~]/g, "").replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/g, ""); }
function safeLabel(value) { return typeof value === "string" ? value.replace(/[\u0000-\u001f\u007f]/g, "").slice(0, 120) : ""; }
function safeError(error) {
  const value = error instanceof Error ? error.message : "dingtalk_authorization_failed";
  return ["device_authorization_failed", "invalid_auth_bundle"].includes(value) ? value : "dingtalk_authorization_failed";
}
