#!/usr/bin/env node
import { execFileSync } from "node:child_process";

const action = process.argv[2] || "";
if (action !== "get") process.exit(0);

const fields = new Map();
for (const line of (await readStdin()).split(/\r?\n/u)) {
  const separator = line.indexOf("=");
  if (separator > 0) fields.set(line.slice(0, separator), line.slice(separator + 1));
}

let origin;
try { origin = new URL(gitConfig("remote.origin.url")); } catch { process.exit(0); }
if (!origin || fields.get("protocol") !== origin.protocol.slice(0, -1) || fields.get("host") !== origin.host) process.exit(0);
const requestedPath = String(fields.get("path") || "").replace(/^\/+|\/+$/gu, "");
const originPath = origin.pathname.replace(/^\/+|\/+$/gu, "");
if (!requestedPath || !originPath || requestedPath !== originPath) process.exit(0);

const response = await fetch(process.env.TUGANTRY_SCM_CREDENTIAL_BROKER_URL || "http://127.0.0.1:8787/internal/v1/scm/credential", {
  method: "POST",
  headers: { "content-type": "application/json" },
  body: JSON.stringify({ cwd: process.cwd() }),
  signal: AbortSignal.timeout(5000),
}).catch(() => null);
if (!response?.ok) process.exit(1);
const body = await response.json().catch(() => null);
if (!body?.username || !body?.password) process.exit(1);
process.stdout.write(`username=${body.username}\npassword=${body.password}\n\n`);

function gitConfig(name) {
  return execFileSync("git", ["config", "--get", name], { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] }).trim();
}

function readStdin() {
  return new Promise((resolve) => {
    let value = "";
    process.stdin.setEncoding("utf8");
    process.stdin.on("data", (chunk) => { if (value.length < 16 * 1024) value += chunk; });
    process.stdin.on("end", () => resolve(value));
  });
}
