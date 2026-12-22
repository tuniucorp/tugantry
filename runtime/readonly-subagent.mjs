import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { lstat, open, readdir, realpath, stat } from "node:fs/promises";
import { join, relative, resolve as resolvePath, sep } from "node:path";
import { promisify } from "node:util";
import { normalizeCodexReplayRequest } from "./litellm-responses-normalizer.mjs";

const execFileAsync = promisify(execFile);

const SKIPPED_DIRS = new Set([
  ".git",
  ".tugantry",
  "node_modules",
  ".next",
  "dist",
  "build",
  "target",
  "__pycache__",
  ".venv",
  "venv",
]);

const SENSITIVE_REL_PATH_PATTERNS = [
  /(?:^|\/)\.env(?:\.[^/]+)?$/iu,
  /\.(?:pem|key|p12|pfx|keystore)$/iu,
  /(?:^|\/)(?:\.git(?:\/|$)|\.tugantry(?:\/|$)|\.netrc$|\.npmrc$|id_rsa(?:\.pub)?$|id_ed25519(?:\.pub)?$|auth\.json$|credentials?\.json$|secrets?\.ya?ml$)/iu,
];

const ENV_SECRET_STRIP = /(?:_TOKEN|_SECRET|_PASSWORD|_API_KEY|_PRIVATE_KEY|_ACCESS_KEY)$/iu;
const ALLOWED_GIT_OPS = new Set(["status", "log", "diff", "show"]);

export function sanitizeReadonlyEnv(baseEnv = process.env) {
  const env = {};
  for (const [key, value] of Object.entries(baseEnv || {})) {
    if (typeof value !== "string") continue;
    if (ENV_SECRET_STRIP.test(key) || /^(?:BRIDGE_|TUGANTRY_|OPENAI_|MCP_)/iu.test(key)) continue;
    env[key] = value;
  }
  env.GIT_TERMINAL_PROMPT = "0";
  return env;
}

export function isSensitiveReadonlyPath(relPath = "") {
  const normalized = String(relPath || "").replace(/\\/gu, "/").replace(/^\.\//u, "");
  if (!normalized || normalized === ".") return false;
  return SENSITIVE_REL_PATH_PATTERNS.some((pattern) => pattern.test(normalized));
}

function isInsideRoot(rootReal, targetReal) {
  return targetReal === rootReal || targetReal.startsWith(rootReal.endsWith(sep) ? rootReal : rootReal + sep);
}

async function resolveConfinedPath(rootReal, inputPath = ".") {
  const raw = String(inputPath || ".").trim() || ".";
  if (raw.includes("\0")) throw new Error("invalid_readonly_path");
  const candidate = resolvePath(rootReal, raw);
  const resolved = await realpath(candidate);
  if (!isInsideRoot(rootReal, resolved)) {
    throw new Error("readonly_path_outside_workspace");
  }
  const rel = relative(rootReal, resolved).replace(/\\/gu, "/");
  if (isSensitiveReadonlyPath(rel)) {
    throw new Error("readonly_sensitive_path_blocked");
  }
  return { resolved, rel: rel || "." };
}

function globToRegex(glob) {
  const escaped = String(glob || "")
    .trim()
    .replace(/[.+^${}()|[\]\\]/gu, "\\$&")
    .replace(/\*\*/gu, ".*")
    .replace(/\*/gu, "[^/]*")
    .replace(/\?/gu, ".");
  return new RegExp(`(?:^|/)${escaped}$`, "iu");
}

function clampInt(value, fallback, min, max) {
  const numeric = Number(value);
  if (!Number.isFinite(numeric)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(numeric)));
}

function truncateText(text, maxBytes) {
  const buf = Buffer.from(String(text || ""), "utf8");
  if (buf.byteLength <= maxBytes) return { text: String(text || ""), truncated: false };
  return { text: buf.subarray(0, maxBytes).toString("utf8") + "\n...(truncated)...", truncated: true };
}

function assertSafeGitArg(value, label) {
  const text = String(value || "").trim();
  if (!text) return "";
  if (text.length > 256 || text.startsWith("-") || /[\r\n\0]/u.test(text) || text.split(/[\\/]/u).includes("..")) {
    throw new Error(`invalid_git_${label}`);
  }
  return text;
}

function redactDiffSensitiveSections(diffText) {
  const lines = String(diffText || "").split("\n");
  const out = [];
  let redactedCurrent = false;
  for (const line of lines) {
    if (line.startsWith("diff --git ")) {
      const paths = line.slice(11).split(/\s+/u).map((p) => p.replace(/^[ab]\//u, ""));
      redactedCurrent = paths.some((p) => isSensitiveReadonlyPath(p));
      if (redactedCurrent) {
        out.push(line, "[redacted sensitive file diff]");
        continue;
      }
    }
    if (!redactedCurrent) out.push(line);
  }
  return out.join("\n");
}

export function createReadonlyTools(baseRootReal, scopeDir = ".") {
  let effectiveRoot = baseRootReal;
  let normalizedBasePromise = null;

  async function ensureRoot() {
    if (!normalizedBasePromise) {
      normalizedBasePromise = realpath(resolvePath(String(baseRootReal)));
    }
    const normalizedBase = await normalizedBasePromise;
    if (scopeDir && scopeDir !== ".") {
      const confined = await resolveConfinedPath(normalizedBase, scopeDir);
      const info = await stat(confined.resolved);
      if (!info.isDirectory()) throw new Error("invalid_readonly_subagent_scope");
      effectiveRoot = confined.resolved;
    } else {
      effectiveRoot = normalizedBase;
    }
    return effectiveRoot;
  }

  async function walkFiles(dirReal, relBase, matcher, results, maxResults) {
    if (results.length >= maxResults) return;
    const entries = await readdir(dirReal, { withFileTypes: true }).catch(() => []);
    entries.sort((a, b) => a.name.localeCompare(b.name));
    for (const entry of entries) {
      if (results.length >= maxResults) return;
      const rel = relBase ? `${relBase}/${entry.name}` : entry.name;
      if (entry.isDirectory()) {
        if (SKIPPED_DIRS.has(entry.name) || isSensitiveReadonlyPath(rel)) continue;
        const full = join(dirReal, entry.name);
        const real = await realpath(full).catch(() => null);
        if (!real || !isInsideRoot(effectiveRoot, real)) continue;
        await walkFiles(real, rel, matcher, results, maxResults);
      } else if (entry.isFile()) {
        if (isSensitiveReadonlyPath(rel)) continue;
        if (!matcher || matcher.test(rel) || entry.name.toLowerCase().includes(matcher.rawPattern || "\u0000")) {
          results.push(rel);
        }
      } else if (entry.isSymbolicLink()) {
        const full = join(dirReal, entry.name);
        const linkStat = await lstat(full).catch(() => null);
        const real = linkStat ? await realpath(full).catch(() => null) : null;
        if (!real || !isInsideRoot(effectiveRoot, real)) continue;
        const targetInfo = await stat(real).catch(() => null);
        if (!targetInfo || !targetInfo.isFile() || isSensitiveReadonlyPath(rel)) continue;
        if (!matcher || matcher.test(rel)) results.push(rel);
      }
    }
  }

  return {
    validateScope: ensureRoot,
    definitions: [
      {
        type: "function",
        name: "list_files",
        description: "List files in the confined task workspace (skips .git, node_modules, and secret files). Returns relative file paths.",
        parameters: {
          type: "object",
          properties: {
            dir: { type: "string", description: "Relative subdirectory inside workspace (default '.')." },
            pattern: { type: "string", description: "Optional glob or substring filter, e.g. '*.go' or 'queue'." },
            maxResults: { type: "integer", description: "Max files to return (1..200, default 100)." },
          },
          additionalProperties: false,
        },
      },
      {
        type: "function",
        name: "search_code",
        description: "Read-only text or regex search across workspace files. Returns file:line matches bounded in size.",
        parameters: {
          type: "object",
          required: ["query"],
          properties: {
            query: { type: "string", description: "Search string or regex pattern (non-empty)." },
            path: { type: "string", description: "Optional relative file or subdirectory to search (default '.')." },
            glob: { type: "string", description: "Optional file glob filter, e.g. '*.ts' or '*.go'." },
            isRegex: { type: "boolean", description: "Treat query as regular expression (default false)." },
            caseSensitive: { type: "boolean", description: "Case-sensitive search (default true)." },
            maxMatches: { type: "integer", description: "Max matches (1..100, default 50)." },
          },
          additionalProperties: false,
        },
      },
      {
        type: "function",
        name: "read_file",
        description: "Read line-numbered UTF-8 text from a confined workspace file (max 300 lines per call, never binary or secret files).",
        parameters: {
          type: "object",
          required: ["path"],
          properties: {
            path: { type: "string", description: "Relative file path inside workspace." },
            startLine: { type: "integer", description: "1-based start line (default 1)." },
            endLine: { type: "integer", description: "1-based inclusive end line (default startLine + 199, max +299)." },
          },
          additionalProperties: false,
        },
      },
      {
        type: "function",
        name: "git_read",
        description: "Inspect read-only git repository metadata in the workspace (status, log, diff, show).",
        parameters: {
          type: "object",
          required: ["op"],
          properties: {
            op: { type: "string", enum: ["status", "log", "diff", "show"], description: "Read-only git operation." },
            ref: { type: "string", description: "Commit/branch ref or range (no leading dash), used for log/diff/show." },
            path: { type: "string", description: "Optional relative file path filter." },
            maxLines: { type: "integer", description: "Max output lines (1..250, default 150)." },
          },
          additionalProperties: false,
        },
      },
    ],

    async execute(name, args = {}) {
      const root = await ensureRoot();
      switch (name) {
        case "list_files": {
          const confined = await resolveConfinedPath(root, args.dir || ".");
          const targetInfo = await stat(confined.resolved);
          if (!targetInfo.isDirectory()) throw new Error("readonly_not_a_directory");
          const maxResults = clampInt(args.maxResults, 100, 1, 200);
          let matcher = null;
          if (args.pattern && String(args.pattern).trim()) {
            const rawPattern = String(args.pattern).trim();
            if (rawPattern.includes("*") || rawPattern.includes("?")) {
              matcher = globToRegex(rawPattern);
            } else {
              const lower = rawPattern.toLowerCase();
              matcher = { test: (rel) => rel.toLowerCase().includes(lower) };
            }
          }
          const files = [];
          await walkFiles(confined.resolved, confined.rel === "." ? "" : confined.rel, matcher, files, maxResults);
          return {
            dir: confined.rel,
            count: files.length,
            truncated: files.length >= maxResults,
            files,
          };
        }

        case "search_code": {
          const query = String(args.query || "");
          if (!query.trim() || query.length > 512) throw new Error("invalid_search_query");
          const confined = await resolveConfinedPath(root, args.path || ".");
          const maxMatches = clampInt(args.maxMatches, 50, 1, 100);
          const isRegex = args.isRegex === true;
          const caseSensitive = args.caseSensitive !== false;
          const glob = args.glob ? String(args.glob).trim() : "";

          // Try rg first with shell: false and symlink traversal disabled.
          try {
            const rgArgs = [
              "--line-number",
              "--no-heading",
              "--color=never",
              "--max-filesize=1M",
              "--glob=!.git/**",
              "--glob=!.tugantry/**",
              "--glob=!node_modules/**",
              "--glob=!.env*",
              "--glob=!*.pem",
              "--glob=!*.key",
              ...(isRegex ? [] : ["-F"]),
              ...(caseSensitive ? [] : ["-i"]),
              ...(glob ? [`--glob=${glob}`] : []),
              "--",
              query,
              confined.rel === "." ? "." : confined.rel,
            ];
            const { stdout } = await execFileAsync("rg", rgArgs, {
              cwd: root,
              env: sanitizeReadonlyEnv(process.env),
              timeout: 10_000,
              maxBuffer: 512 * 1024,
            });
            const rawLines = stdout.split(/\r?\n/u).filter(Boolean);
            const matches = [];
            for (const line of rawLines) {
              if (matches.length >= maxMatches) break;
              const match = line.match(/^([^:]+):(\d+):(.*)$/u);
              const filePart = match ? match[1] : "";
              if (filePart && isSensitiveReadonlyPath(filePart)) continue;
              matches.push(line.length > 300 ? `${line.slice(0, 300)}...` : line);
            }
            const joined = truncateText(matches.join("\n"), 16 * 1024);
            return {
              engine: "rg",
              matchesReturned: matches.length,
              truncated: rawLines.length > matches.length || joined.truncated,
              output: joined.text,
            };
          } catch (err) {
            if (err && err.code === 1) {
              return { engine: "rg", matchesReturned: 0, truncated: false, output: "" };
            }
            if (!err || err.code !== "ENOENT") {
              // Fallback only when rg binary is unavailable; regex error propagates cleanly.
              if (err?.code === 2) throw new Error("invalid_search_query");
            }
          }

          // Pure-JS bounded search fallback when rg is unavailable.
          const info = await stat(confined.resolved);
          const candidateFiles = [];
          if (info.isFile()) {
            candidateFiles.push(confined.rel);
          } else {
            const matcher = glob ? globToRegex(glob) : null;
            await walkFiles(confined.resolved, confined.rel === "." ? "" : confined.rel, matcher, candidateFiles, 300);
          }
          const needle = isRegex ? new RegExp(query, caseSensitive ? "u" : "iu") : (caseSensitive ? query : query.toLowerCase());
          const matches = [];
          for (const relPath of candidateFiles) {
            if (matches.length >= maxMatches) break;
            const full = join(root, relPath);
            const fstat = await stat(full).catch(() => null);
            if (!fstat || !fstat.isFile() || fstat.size > 1024 * 1024) continue;
            const handle = await open(full, "r").catch(() => null);
            if (!handle) continue;
            try {
              const buf = Buffer.alloc(fstat.size);
              await handle.read(buf, 0, fstat.size, 0);
              if (buf.includes(0)) continue;
              const lines = buf.toString("utf8").split(/\r?\n/u);
              for (let idx = 0; idx < lines.length && matches.length < maxMatches; idx += 1) {
                const lineText = lines[idx];
                const hit = typeof needle === "string"
                  ? (caseSensitive ? lineText.includes(needle) : lineText.toLowerCase().includes(needle))
                  : needle.test(lineText);
                if (hit) {
                  const clipped = lineText.length > 300 ? `${lineText.slice(0, 300)}...` : lineText;
                  matches.push(`${relPath}:${idx + 1}:${clipped}`);
                }
              }
            } finally {
              await handle.close().catch(() => {});
            }
          }
          const joined = truncateText(matches.join("\n"), 16 * 1024);
          return {
            engine: "js",
            matchesReturned: matches.length,
            truncated: joined.truncated,
            output: joined.text,
          };
        }

        case "read_file": {
          if (!args.path || typeof args.path !== "string") throw new Error("invalid_readonly_path");
          const confined = await resolveConfinedPath(root, args.path);
          const info = await stat(confined.resolved);
          if (!info.isFile()) throw new Error("readonly_not_a_file");
          if (info.size > 2 * 1024 * 1024) throw new Error("readonly_file_too_large");

          const handle = await open(confined.resolved, "r");
          let content;
          try {
            const buf = Buffer.alloc(info.size);
            await handle.read(buf, 0, info.size, 0);
            if (buf.subarray(0, 4096).includes(0)) throw new Error("readonly_binary_file_blocked");
            content = buf.toString("utf8");
          } finally {
            await handle.close();
          }

          const allLines = content.split(/\r?\n/u);
          const totalLines = allLines.length;
          const startLine = clampInt(args.startLine, 1, 1, Math.max(1, totalLines));
          const requestedEnd = args.endLine === undefined
            ? startLine + 199
            : clampInt(args.endLine, startLine + 199, startLine, startLine + 299);
          const endLine = Math.min(totalLines, requestedEnd, startLine + 299);
          const numbered = [];
          for (let i = startLine - 1; i < endLine; i += 1) {
            numbered.push(`${i + 1}: ${allLines[i]}`);
          }
          const clipped = truncateText(numbered.join("\n"), 24 * 1024);
          return {
            path: confined.rel,
            totalLines,
            startLine,
            endLine,
            truncated: endLine < totalLines || clipped.truncated,
            content: clipped.text,
          };
        }

        case "git_read": {
          const op = String(args.op || "").trim();
          if (!ALLOWED_GIT_OPS.has(op)) throw new Error("invalid_git_op");
          const maxLines = clampInt(args.maxLines, 150, 1, 250);
          const ref = args.ref ? assertSafeGitArg(args.ref, "ref") : "";
          const relPath = args.path ? assertSafeGitArg(args.path, "path") : "";
          if (relPath) {
            await resolveConfinedPath(root, relPath).catch((err) => {
              if (err?.message === "readonly_sensitive_path_blocked") throw err;
              if (isSensitiveReadonlyPath(relPath)) throw new Error("readonly_sensitive_path_blocked");
            });
          }

          const gitArgs = [];
          if (op === "status") {
            gitArgs.push("status", "--short", "--branch");
          } else if (op === "log") {
            gitArgs.push("log", `-n${Math.min(maxLines, 50)}`, "--oneline", "--decorate");
            if (ref) gitArgs.push(ref);
            if (relPath) gitArgs.push("--", relPath);
          } else if (op === "diff") {
            gitArgs.push("diff", "--no-ext-diff", "--no-textconv");
            if (ref) gitArgs.push(ref);
            if (relPath) gitArgs.push("--", relPath);
          } else if (op === "show") {
            if (!ref) throw new Error("git_show_requires_ref");
            gitArgs.push("show", "--no-ext-diff", "--no-textconv", "--stat", "--patch", ref);
            if (relPath) gitArgs.push("--", relPath);
          }

          let stdout = "";
          try {
            const res = await execFileAsync("git", gitArgs, {
              cwd: root,
              env: sanitizeReadonlyEnv(process.env),
              timeout: 10_000,
              maxBuffer: 512 * 1024,
            });
            stdout = res.stdout;
          } catch (err) {
            if (err?.code === 128) throw new Error("not_a_git_repository");
            throw new Error("git_read_failed");
          }
          const safeText = redactDiffSensitiveSections(stdout);
          const lines = safeText.split(/\r?\n/u);
          const sliced = lines.slice(0, maxLines).join("\n");
          const clipped = truncateText(sliced, 16 * 1024);
          return {
            op,
            linesReturned: Math.min(lines.length, maxLines),
            truncated: lines.length > maxLines || clipped.truncated,
            output: clipped.text,
          };
        }

        default:
          throw new Error(`unknown_readonly_tool:${name}`);
      }
    },
  };
}

function buildSubagentInstructions(role, scopeDir) {
  const scopeNote = scopeDir && scopeDir !== "." ? ` Focus only inside subdirectory "${scopeDir}".` : "";
  if (role === "review") {
    return [
      "You are TuGantry's constrained READ-ONLY Review Subagent running in an isolated context window.",
      "You have ZERO write access, ZERO shell access, and CANNOT invoke side-effecting integrations or further subagents.",
      `Inspect the task workspace directly via list_files, search_code, read_file, and git_read.${scopeNote}`,
      "Focus on correctness bugs, security/permission boundary gaps, missing error handling, edge cases, and unverified assumptions.",
      "Cite ONLY exact file paths, line numbers, symbol names, and command/diff outputs that you actually observed.",
      "Do NOT invent fixes you did not verify or make vague praise. End with a crisp, structured Markdown review summary.",
    ].join("\n");
  }
  return [
    "You are TuGantry's constrained READ-ONLY Explore Subagent running in an isolated context window.",
    "You have ZERO write access, ZERO shell access, and CANNOT invoke side-effecting integrations or further subagents.",
    `Search and inspect the task workspace using list_files, search_code, read_file, and git_read to answer the parent agent's question concisely.${scopeNote}`,
    "Cite ONLY exact file paths, line numbers, symbol names, and observed values you directly read.",
    "Stop calling tools once you have sufficient verified evidence and return a compact, structured Markdown findings summary.",
  ].join("\n");
}

function extractTextFromResponse(body) {
  const parts = [];
  for (const item of body?.output || []) {
    if (item?.type === "message" || Array.isArray(item?.content)) {
      for (const content of item?.content || []) {
        if ((content?.type === "output_text" || typeof content?.text === "string") && content.text) {
          parts.push(content.text);
        }
      }
    }
  }
  return parts.join("\n").trim();
}

function extractFunctionCalls(body) {
  const calls = [];
  for (const item of body?.output || []) {
    if (item?.type === "function_call" && typeof item.name === "string") {
      calls.push({
        call_id: String(item.call_id || item.id || `call_${randomBytes(6).toString("hex")}`),
        name: item.name,
        arguments: typeof item.arguments === "string" ? item.arguments : JSON.stringify(item.arguments || {}),
      });
    }
  }
  return calls;
}

async function parseResponsesHTTP(response) {
  const contentType = response.headers.get("content-type") || "";
  const raw = await response.text();
  if (!response.ok) {
    const err = new Error(`readonly_subagent_upstream_${response.status}`);
    err.detail = raw.slice(0, 300);
    throw err;
  }
  if (!contentType.includes("text/event-stream")) {
    return JSON.parse(raw);
  }
  // Parse SSE stream if upstream returned Responses SSE events.
  let completed = null;
  const outputItems = [];
  const textDeltas = [];
  for (const frame of raw.split(/\r?\n\r?\n/u)) {
    const dataLines = frame
      .split(/\r?\n/u)
      .filter((l) => l.startsWith("data:"))
      .map((l) => l.slice(5).trim());
    if (!dataLines.length) continue;
    const payloadStr = dataLines.join("\n");
    if (payloadStr === "[DONE]") break;
    let evt;
    try { evt = JSON.parse(payloadStr); } catch { continue; }
    if ((evt?.type === "response.completed" || evt?.type === "response.done") && evt.response) {
      completed = evt.response;
    } else if (evt?.type === "response.output_item.done" && evt.item) {
      outputItems.push(evt.item);
    } else if (evt?.type === "response.output_text.delta" && typeof evt.delta === "string") {
      textDeltas.push(evt.delta);
    }
  }
  if (Array.isArray(completed?.output) && completed.output.length > 0) return completed;
  if (outputItems.length > 0) return { ...(completed || {}), output: outputItems };
  if (textDeltas.length > 0) {
    return {
      ...(completed || {}),
      output: [{ type: "message", role: "assistant", content: [{ type: "output_text", text: textDeltas.join("") }] }],
    };
  }
  return completed || { output: [] };
}

function extractCitedFiles(text, touchedFiles) {
  const cited = new Set(touchedFiles);
  const matches = String(text || "").matchAll(/\b([A-Za-z0-9_.-]+(?:\/[A-Za-z0-9_.-]+)+(?::\d+)?)/gu);
  for (const m of matches) {
    const clean = m[1].split(":")[0];
    if (clean && cited.size < 40) cited.add(clean);
  }
  return [...cited];
}

export class ReadonlySubagentManager {
  constructor(options = {}) {
    this.baseURL = String(options.baseURL || "").replace(/\/$/u, "");
    this.apiKey = String(options.apiKey || "");
    this.models = Array.isArray(options.models) ? [...options.models] : [];
    this.defaultModel = options.defaultModel || "deepseek-flash";
    this.sendPrincipalHeader = options.sendPrincipalHeader === true;
    this.fetchImpl = options.fetchImpl || fetch;
    this.getHeaders = typeof options.getHeaders === "function" ? options.getHeaders : null;
    this.maxConcurrentPerTask = options.maxConcurrentPerTask ?? 2;
    this.maxConcurrentPerPod = options.maxConcurrentPerPod ?? 4;
    this.maxHistoryPerTask = options.maxHistoryPerTask ?? 20;
    this.defaultMaxSteps = options.defaultMaxSteps ?? 8;
    this.maxStepsCap = options.maxStepsCap ?? 14;
    this.maxToolCallsTotal = options.maxToolCallsTotal ?? 30;
    this.defaultTimeoutMs = options.defaultTimeoutMs ?? 90_000;
    this.maxTimeoutMs = options.maxTimeoutMs ?? 300_000;
    this.onEvent = typeof options.onEvent === "function" ? options.onEvent : null;
    this.onIdle = typeof options.onIdle === "function" ? options.onIdle : null;
    this.shuttingDown = false;
    /** @type {Map<string, Map<string, any>>} */
    this.scopes = new Map();
  }

  #scopeKey(principal, taskId) {
    return `${String(principal || "")}::${String(taskId || "")}`;
  }

  #getScope(principal, taskId) {
    const key = this.#scopeKey(principal, taskId);
    let runs = this.scopes.get(key);
    if (!runs) {
      runs = new Map();
      this.scopes.set(key, runs);
    }
    return runs;
  }

  runningCount() {
    let total = 0;
    for (const runs of this.scopes.values()) {
      for (const entry of runs.values()) {
        if (entry.status === "running") total += 1;
      }
    }
    return total;
  }

  runningCountForTask(principal, taskId) {
    const runs = this.scopes.get(this.#scopeKey(principal, taskId));
    if (!runs) return 0;
    let count = 0;
    for (const entry of runs.values()) {
      if (entry.status === "running") count += 1;
    }
    return count;
  }

  backgroundRunningCount() {
    let total = 0;
    for (const runs of this.scopes.values()) {
      for (const entry of runs.values()) {
        if (entry.background && entry.status === "running") total += 1;
      }
    }
    return total;
  }

  backgroundRunningCountForTask(principal, taskId) {
    const runs = this.scopes.get(this.#scopeKey(principal, taskId));
    if (!runs) return 0;
    let count = 0;
    for (const entry of runs.values()) {
      if (entry.background && entry.status === "running") count += 1;
    }
    return count;
  }

  configureModel({ baseURL, apiKey, models, defaultModel, sendPrincipalHeader } = {}) {
    if (typeof baseURL === "string") this.baseURL = String(baseURL).replace(/\/+$/u, "");
    if (typeof apiKey === "string") this.apiKey = apiKey;
    if (Array.isArray(models) && models.length > 0) this.models = models.filter(Boolean);
    if (typeof defaultModel === "string" && defaultModel.trim()) this.defaultModel = defaultModel.trim();
    if (typeof sendPrincipalHeader === "boolean") this.sendPrincipalHeader = sendPrincipalHeader;
  }

  selectModel(preferredModel = "") {
    if (!this.baseURL || !this.apiKey) {
      throw new Error("readonly_subagent_model_unavailable");
    }
    if (preferredModel && this.models.includes(preferredModel)) return preferredModel;
    if (this.models.includes(this.defaultModel)) return this.defaultModel;
    if (this.models.length > 0) return this.models[0];
    throw new Error("readonly_subagent_model_unavailable");
  }

  #pruneScope(runs) {
    if (runs.size <= this.maxHistoryPerTask) return;
    const finished = [...runs.values()]
      .filter((e) => e.status !== "running")
      .sort((a, b) => a.startedAtMs - b.startedAtMs);
    while (runs.size > this.maxHistoryPerTask && finished.length > 0) {
      runs.delete(finished.shift().id);
    }
  }

  async run({ principal, taskId, cwd, prompt, role = "explore", scope = ".", maxSteps, timeoutSeconds, background = false, preferredModel = "", signal }) {
    if (!principal || !taskId || !cwd) throw new Error("invalid_readonly_subagent_request");
    const cleanPrompt = String(prompt || "").trim();
    if (!cleanPrompt || cleanPrompt.length > 12000) throw new Error("invalid_readonly_subagent_request");
    const cleanRole = String(role || "explore").trim().toLowerCase();
    if (!["explore", "review"].includes(cleanRole)) throw new Error("invalid_readonly_subagent_role");
    const model = this.selectModel(preferredModel);

    const boundedSteps = clampInt(maxSteps, this.defaultMaxSteps, 2, this.maxStepsCap);
    const timeoutMs = timeoutSeconds !== undefined && timeoutSeconds !== null
      ? clampInt(Number(timeoutSeconds) * 1000, this.defaultTimeoutMs, 10_000, this.maxTimeoutMs)
      : (background ? 180_000 : this.defaultTimeoutMs);

    const rootReal = await realpath(resolvePath(String(cwd))).catch(() => {
      throw new Error("readonly_not_a_directory");
    });
    const tools = createReadonlyTools(rootReal, scope || ".");
    await tools.validateScope().catch((err) => {
      if (err?.message === "readonly_path_outside_workspace" || err?.message === "readonly_sensitive_path_blocked") {
        throw err;
      }
      throw new Error("invalid_readonly_subagent_scope");
    });
    const runs = this.#getScope(principal, taskId);
    if (this.runningCountForTask(principal, taskId) >= this.maxConcurrentPerTask || this.runningCount() >= this.maxConcurrentPerPod) {
      throw new Error("readonly_subagent_limit_reached");
    }

    const id = `sub_${randomBytes(6).toString("hex")}`;
    const controller = new AbortController();
    const entry = {
      id,
      principal,
      taskId,
      role: cleanRole,
      scope: String(scope || "."),
      prompt: cleanPrompt,
      promptPreview: cleanPrompt.replace(/\s+/gu, " ").slice(0, 200),
      model,
      background: background === true,
      status: "running",
      startedAtMs: Date.now(),
      startedAt: new Date().toISOString(),
      finishedAt: "",
      durationMs: 0,
      steps: 0,
      toolCalls: 0,
      exhausted: false,
      citedFiles: [],
      summary: "",
      errorCode: "",
      cancelledByUser: false,
      timedOut: false,
      controller,
    };
    runs.set(id, entry);
    this.#pruneScope(runs);

    const timeoutTimer = setTimeout(() => {
      entry.timedOut = true;
      controller.abort();
    }, timeoutMs);
    timeoutTimer.unref?.();

    const onParentAbort = () => controller.abort();
    if (!background && signal) {
      if (signal.aborted) controller.abort();
      else signal.addEventListener("abort", onParentAbort, { once: true });
    }

    const execLoop = async () => {
      const touchedFiles = new Set();
      const instructions = buildSubagentInstructions(cleanRole, scope);
      let input = [
        { type: "message", role: "user", content: [{ type: "input_text", text: cleanPrompt }] },
      ];
      let finalText = "";
      let exhausted = false;

      const callModel = async (includeTools) => {
        const rawBody = {
          model,
          instructions,
          input,
          ...(includeTools ? { tools: tools.definitions, tool_choice: "auto", parallel_tool_calls: true } : { tool_choice: "none" }),
          max_output_tokens: 2400,
        };
        const normalized = normalizeCodexReplayRequest(rawBody);
        const extraHeaders = this.getHeaders ? this.getHeaders({ principal, taskId }) : {};
        const resp = await this.fetchImpl(`${this.baseURL}/responses`, {
          method: "POST",
          headers: {
            Authorization: `Bearer ${this.apiKey}`,
            ...(this.sendPrincipalHeader && principal ? { "X-TuGantry-Principal": principal } : {}),
            "Content-Type": "application/json",
            Accept: "application/json",
            ...(extraHeaders && typeof extraHeaders === "object" ? extraHeaders : {}),
          },
          body: JSON.stringify(normalized),
          signal: controller.signal,
        });
        return parseResponsesHTTP(resp);
      };

      try {
        while (entry.steps < boundedSteps && entry.toolCalls < this.maxToolCallsTotal) {
          if (controller.signal.aborted) break;
          entry.steps += 1;
          const body = await callModel(true);
          const calls = extractFunctionCalls(body);
          const text = extractTextFromResponse(body);

          if (calls.length === 0) {
            finalText = text;
            break;
          }

          if (text) {
            input.push({ type: "message", role: "assistant", content: [{ type: "output_text", text }] });
          }
          for (const call of calls) {
            input.push({
              type: "function_call",
              call_id: call.call_id,
              name: call.name,
              arguments: call.arguments,
            });
          }

          for (const call of calls) {
            if (controller.signal.aborted) break;
            if (entry.toolCalls >= this.maxToolCallsTotal) {
              input.push({
                type: "function_call_output",
                call_id: call.call_id,
                output: JSON.stringify({ error: "readonly_subagent_tool_budget_reached" }),
              });
              continue;
            }
            entry.toolCalls += 1;
            let parsedArgs = {};
            try { parsedArgs = JSON.parse(call.arguments || "{}"); } catch {}
            let result;
            try {
              result = await tools.execute(call.name, parsedArgs);
              if (call.name === "read_file" && result?.path) touchedFiles.add(result.path);
            } catch (toolErr) {
              result = { error: toolErr?.message || "tool_failed" };
            }
            input.push({
              type: "function_call_output",
              call_id: call.call_id,
              output: JSON.stringify(result),
            });
          }
        }

        if (!finalText && !controller.signal.aborted) {
          exhausted = true;
          entry.steps += 1;
          input.push({
            type: "message",
            role: "user",
            content: [{ type: "input_text", text: "Step or tool budget reached. Without calling any more tools, summarize only the verified facts, exact file:line locations, and remaining gaps from the tool results above." }],
          });
          const closing = await callModel(false);
          finalText = extractTextFromResponse(closing) || "Subagent budget exhausted before producing a summary.";
        }

        if (controller.signal.aborted) {
          throw new Error(entry.timedOut ? "readonly_subagent_timed_out" : "readonly_subagent_cancelled");
        }

        const clipped = truncateText(finalText || "No findings reported.", 24 * 1024);
        entry.summary = clipped.text;
        entry.exhausted = exhausted;
        entry.citedFiles = extractCitedFiles(clipped.text, touchedFiles);
        entry.status = "completed";
      } catch (err) {
        if (entry.cancelledByUser) {
          entry.status = "cancelled";
          entry.errorCode = "readonly_subagent_cancelled";
        } else if (entry.timedOut || err?.message === "readonly_subagent_timed_out") {
          entry.status = "timed_out";
          entry.errorCode = "readonly_subagent_timed_out";
        } else {
          entry.status = "failed";
          entry.errorCode = err?.message?.startsWith("readonly_subagent_") ? err.message : "readonly_subagent_failed";
        }
      } finally {
        clearTimeout(timeoutTimer);
        if (!background && signal) signal.removeEventListener("abort", onParentAbort);
        entry.finishedAt = new Date().toISOString();
        entry.durationMs = Math.max(0, Date.now() - entry.startedAtMs);
        const remaining = this.backgroundRunningCountForTask(principal, taskId);
        if (entry.background && !entry.cancelledByUser && !this.shuttingDown && this.onEvent) {
          Promise.resolve().then(() => this.onEvent({
            principal: entry.principal,
            taskId: entry.taskId,
            backgroundTaskId: entry.id,
            backgroundEventKind: entry.timedOut ? "timed_out" : "exited",
            backgroundEventSeq: 1,
            backgroundLabel: `readonly-subagent:${entry.role}`,
            backgroundCommand: `readonly-subagent --role ${entry.role}: ${entry.promptPreview}`,
            backgroundStatus: entry.status,
            backgroundExitCode: entry.status === "completed" ? 0 : 1,
            backgroundDurationMs: entry.durationMs,
            backgroundOutputTail: entry.summary || entry.errorCode || "no output",
            backgroundRemaining: remaining,
          })).catch(() => {});
        } else if (entry.background && entry.cancelledByUser && remaining === 0 && this.onIdle && !this.shuttingDown) {
          Promise.resolve().then(() => this.onIdle({ principal: entry.principal, taskId: entry.taskId })).catch(() => {});
        }
      }
      return this.#detail(entry);
    };

    const runningPromise = execLoop();
    if (background) {
      void runningPromise;
      return { task: this.#summary(entry), timeoutSeconds: Math.round(timeoutMs / 1000) };
    }
    const finalResult = await runningPromise;
    if (entry.status !== "completed") {
      throw new Error(entry.errorCode || "readonly_subagent_failed");
    }
    return { task: finalResult };
  }

  list(principal, taskId) {
    const runs = this.#getScope(principal, taskId);
    return [...runs.values()]
      .sort((a, b) => (b.startedAtMs || 0) - (a.startedAtMs || 0))
      .map((entry) => this.#summary(entry));
  }

  status(principal, taskId, id) {
    const runs = this.#getScope(principal, taskId);
    const entry = runs.get(String(id || ""));
    if (!entry) throw new Error("readonly_subagent_not_found");
    return this.#detail(entry);
  }

  cancel(principal, taskId, id) {
    const runs = this.#getScope(principal, taskId);
    const entry = runs.get(String(id || ""));
    if (!entry) throw new Error("readonly_subagent_not_found");
    if (entry.status !== "running") {
      return { ok: true, id: entry.id, status: entry.status, alreadyStopped: true };
    }
    entry.cancelledByUser = true;
    entry.controller.abort();
    return { ok: true, id: entry.id, status: "cancelling" };
  }

  cancelAll() {
    this.shuttingDown = true;
    for (const runs of this.scopes.values()) {
      for (const entry of runs.values()) {
        if (entry.status === "running") {
          entry.cancelledByUser = true;
          entry.controller.abort();
        }
      }
    }
  }

  #summary(entry) {
    return {
      id: entry.id,
      role: entry.role,
      scope: entry.scope,
      model: entry.model,
      background: entry.background,
      status: entry.status,
      steps: entry.steps,
      toolCalls: entry.toolCalls,
      exhausted: entry.exhausted,
      startedAt: entry.startedAt,
      finishedAt: entry.finishedAt || undefined,
      durationMs: entry.status === "running" ? Math.max(0, Date.now() - entry.startedAtMs) : entry.durationMs,
      errorCode: entry.errorCode || undefined,
    };
  }

  #detail(entry) {
    return {
      ...this.#summary(entry),
      citedFiles: entry.citedFiles,
      summary: entry.summary || undefined,
    };
  }
}
