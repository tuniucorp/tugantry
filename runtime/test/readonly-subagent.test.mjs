import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { existsSync, mkdtempSync, mkdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import {
  ReadonlySubagentManager,
  createReadonlyTools,
  isSensitiveReadonlyPath,
  sanitizeReadonlyEnv,
} from "../readonly-subagent.mjs";

const execFileAsync = promisify(execFile);
const cliPath = fileURLToPath(new URL("../readonly-subagent-cli.mjs", import.meta.url));
const runtimeRoot = fileURLToPath(new URL("..", import.meta.url));
const repoRoot = fileURLToPath(new URL("../..", import.meta.url));

function makeTempDir(t) {
  const dir = mkdtempSync(join(tmpdir(), "tugantry-readonly-subagent-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

function waitFor(predicate, timeoutMs = 4000, intervalMs = 20) {
  return new Promise((resolve, reject) => {
    const start = Date.now();
    const check = () => {
      if (predicate()) return resolve();
      if (Date.now() - start > timeoutMs) return reject(new Error("waitFor timed out"));
      setTimeout(check, intervalMs);
    };
    check();
  });
}

test("sanitizeReadonlyEnv strips tokens, platform vars, and secrets while keeping locale and PATH", () => {
  const clean = sanitizeReadonlyEnv({
    PATH: "/usr/bin:/bin",
    HOME: "/home/node",
    LANG: "en_US.UTF-8",
    BRIDGE_TOKEN: "secret-bridge",
    TUGANTRY_LITELLM_API_KEY: "secret-litellm",
    TUGANTRY_TASK_ADMIN_TOKEN: "secret-admin",
    OPENAI_API_KEY: "sk-secret",
    MCP_TOKEN: "secret-mcp",
    GRAFANA_API_KEY: "secret-grafana",
    SERVICE_SECRET: "secret-service",
    CUSTOM_ACCESS_KEY: "secret-custom",
  });
  assert.equal(clean.PATH, "/usr/bin:/bin");
  assert.equal(clean.HOME, "/home/node");
  assert.equal(clean.LANG, "en_US.UTF-8");
  assert.equal(clean.GIT_TERMINAL_PROMPT, "0");
  for (const key of [
    "BRIDGE_TOKEN",
    "TUGANTRY_LITELLM_API_KEY",
    "TUGANTRY_TASK_ADMIN_TOKEN",
    "OPENAI_API_KEY",
    "MCP_TOKEN",
    "GRAFANA_API_KEY",
    "SERVICE_SECRET",
    "CUSTOM_ACCESS_KEY",
  ]) {
    assert.equal(clean[key], undefined);
  }
});

test("isSensitiveReadonlyPath flags credentials, keys, and internal directories", () => {
  for (const sensitive of [
    ".env",
    ".env.production",
    "config/.env.local",
    "keys/server.pem",
    "certs/dev.key",
    "tls/bundle.p12",
    ".git/config",
    ".tugantry/state.json",
    "home/.netrc",
    "web/.npmrc",
    "deploy/secrets.yaml",
    "creds/credentials.json",
    "id_ed25519",
  ]) {
    assert.equal(isSensitiveReadonlyPath(sensitive), true, sensitive);
  }
  for (const allowed of [
    "backend/internal/httpapi/server.go",
    "runtime/readonly-subagent.mjs",
    "docs/env.example",
    "package.json",
  ]) {
    assert.equal(isSensitiveReadonlyPath(allowed), false, allowed);
  }
});

test("createReadonlyTools confines reads/listings/searches, blocks secrets and symlinks, and redacts git diffs", async (t) => {
  const workspace = makeTempDir(t);
  const outside = makeTempDir(t);
  writeFileSync(join(outside, "escape.txt"), "OUTSIDE_SECRET_LINE\n");
  mkdirSync(join(workspace, "src"), { recursive: true });
  mkdirSync(join(workspace, ".tugantry"), { recursive: true });
  writeFileSync(join(workspace, "src/app.js"), "export function greet() {\n  return 'hello';\n}\n");
  writeFileSync(join(workspace, "src/bin.dat"), Buffer.from([0, 1, 2, 3]));
  writeFileSync(join(workspace, ".env"), "TOP_SECRET=do_not_read\n");
  writeFileSync(join(workspace, ".tugantry/secret.json"), "{\"token\":\"secret\"}\n");
  symlinkSync(join(outside, "escape.txt"), join(workspace, "src/escape-link.txt"));

  await execFileAsync("git", ["init"], { cwd: workspace });
  await execFileAsync("git", ["config", "user.email", "test@example.com"], { cwd: workspace });
  await execFileAsync("git", ["config", "user.name", "Tester"], { cwd: workspace });
  await execFileAsync("git", ["add", "src/app.js"], { cwd: workspace });
  await execFileAsync("git", ["commit", "-m", "init"], { cwd: workspace });
  await execFileAsync("git", ["add", "-f", ".env"], { cwd: workspace });
  await execFileAsync("git", ["commit", "-m", "add env"], { cwd: workspace });
  writeFileSync(join(workspace, "src/app.js"), "export function greet() {\n  return 'world';\n}\n");
  writeFileSync(join(workspace, ".env"), "TOP_SECRET=changed_secret\n");

  const tools = createReadonlyTools(workspace, ".");
  assert.deepEqual(
    tools.definitions.map((d) => d.name),
    ["list_files", "search_code", "read_file", "git_read"],
  );

  const listed = await tools.execute("list_files", { dir: "." });
  assert.equal(listed.files.includes("src/app.js"), true);
  assert.equal(listed.files.includes(".env"), false);
  assert.equal(listed.files.includes(".tugantry/secret.json"), false);
  assert.equal(listed.files.includes("src/escape-link.txt"), false);

  const searchRes = await tools.execute("search_code", { query: "world" });
  assert.equal(searchRes.matchesReturned >= 1, true);
  assert.match(searchRes.output, /src\/app\.js:2:/);

  const secretSearch = await tools.execute("search_code", { query: "changed_secret" });
  assert.equal(secretSearch.matchesReturned, 0);

  const readApp = await tools.execute("read_file", { path: "src/app.js", startLine: 1, endLine: 3 });
  assert.match(readApp.content, /1: export function greet\(\)/);
  assert.match(readApp.content, /2:   return 'world';/);

  await assert.rejects(() => tools.execute("read_file", { path: ".env" }), /readonly_sensitive_path_blocked/);
  await assert.rejects(() => tools.execute("read_file", { path: "../outside.txt" }), /readonly_path_outside_workspace|ENOENT/);
  await assert.rejects(() => tools.execute("read_file", { path: "src/escape-link.txt" }), /readonly_path_outside_workspace/);
  await assert.rejects(() => tools.execute("read_file", { path: "src/bin.dat" }), /readonly_binary_file_blocked/);

  const diffRes = await tools.execute("git_read", { op: "diff" });
  assert.match(diffRes.output, /return 'world'/);
  assert.match(diffRes.output, /\[redacted sensitive file diff\]/);
  assert.doesNotMatch(diffRes.output, /changed_secret/);

  await assert.rejects(() => tools.execute("git_read", { op: "log", ref: "--upload-pack=evil" }), /invalid_git_ref/);
  await assert.rejects(() => tools.execute("git_read", { op: "diff", path: "-c" }), /invalid_git_path/);
  await assert.rejects(() => tools.execute("git_read", { op: "push" }), /invalid_git_op/);

  const nonGitDir = makeTempDir(t);
  const nonGitTools = createReadonlyTools(nonGitDir, ".");
  await assert.rejects(() => nonGitTools.execute("git_read", { op: "status" }), /not_a_git_repository/);
});

test("ReadonlySubagentManager completes multi-step tool loop and returns citedFiles without exposing write/shell tools", async (t) => {
  const workspace = makeTempDir(t);
  mkdirSync(join(workspace, "pkg"), { recursive: true });
  writeFileSync(join(workspace, "pkg/auth.go"), "package pkg\nfunc VerifyToken() bool { return true }\n");

  const seenBodies = [];
  let round = 0;
  const manager = new ReadonlySubagentManager({
    baseURL: "http://litellm.local/v1",
    apiKey: "test-key",
    models: ["deepseek-flash", "gpt-6.2-astra"],
    fetchImpl: async (_url, init) => {
      round += 1;
      const body = JSON.parse(init.body);
      seenBodies.push(body);
      if (round === 1) {
        return new Response(JSON.stringify({
          id: "resp_1",
          output: [
            {
              type: "function_call",
              call_id: "call_search_1",
              name: "search_code",
              arguments: JSON.stringify({ query: "VerifyToken" }),
            },
          ],
        }), { status: 200, headers: { "content-type": "application/json" } });
      }
      if (round === 2) {
        return new Response(JSON.stringify({
          id: "resp_2",
          output: [
            {
              type: "function_call",
              call_id: "call_read_1",
              name: "read_file",
              arguments: JSON.stringify({ path: "pkg/auth.go", startLine: 1, endLine: 5 }),
            },
          ],
        }), { status: 200, headers: { "content-type": "application/json" } });
      }
      return new Response(JSON.stringify({
        id: "resp_3",
        output: [
          {
            type: "message",
            role: "assistant",
            content: [{ type: "output_text", text: "VerifyToken resides in pkg/auth.go:2 and returns true." }],
          },
        ],
      }), { status: 200, headers: { "content-type": "application/json" } });
    },
  });

  const { task } = await manager.run({
    principal: "alice",
    taskId: "0123456789abcdef0123456789abcdef",
    cwd: workspace,
    prompt: "Find where VerifyToken is defined.",
    role: "explore",
    scope: "pkg",
  });

  assert.match(task.id, /^sub_[0-9a-f]{12}$/);
  assert.equal(task.status, "completed");
  assert.equal(task.role, "explore");
  assert.equal(task.steps, 3);
  assert.equal(task.toolCalls, 2);
  assert.equal(task.exhausted, false);
  assert.equal(task.model, "deepseek-flash");
  assert.deepEqual(task.citedFiles, ["pkg/auth.go"]);
  assert.match(task.summary, /pkg\/auth\.go:2/);

  const firstToolNames = seenBodies[0].tools.map((tool) => tool.name);
  assert.deepEqual(firstToolNames, ["list_files", "search_code", "read_file", "git_read"]);
  assert.match(seenBodies[0].instructions, /READ-ONLY/);
});

test("ReadonlySubagentManager supports SSE responses, step-budget exhaustion closing summary, and review instructions", async (t) => {
  const workspace = makeTempDir(t);
  writeFileSync(join(workspace, "main.ts"), "export const x = 1;\n");

  const toolDisabledRequests = [];
  let round = 0;
  const manager = new ReadonlySubagentManager({
    baseURL: "http://litellm.local/v1",
    apiKey: "test-key",
    models: ["deepseek-flash"],
    fetchImpl: async (_url, init) => {
      round += 1;
      const body = JSON.parse(init.body);
      if (body.tool_choice === "none") {
        toolDisabledRequests.push(body);
        const sse = [
          "event: response.output_text.delta",
          "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Budget exhausted summary citing \"}",
          "",
          "event: response.output_text.delta",
          "data: {\"type\":\"response.output_text.delta\",\"delta\":\"main.ts:1.\"}",
          "",
          "event: response.completed",
          "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_done\"}}",
          "",
        ].join("\n");
        return new Response(sse, { status: 200, headers: { "content-type": "text/event-stream" } });
      }
      return new Response(JSON.stringify({
        id: `resp_${round}`,
        output: [
          {
            type: "function_call",
            call_id: `call_${round}`,
            name: "read_file",
            arguments: JSON.stringify({ path: "main.ts", startLine: 1, endLine: 2 }),
          },
        ],
      }), { status: 200, headers: { "content-type": "application/json" } });
    },
  });

  const { task } = await manager.run({
    principal: "alice",
    taskId: "0123456789abcdef0123456789abcdef",
    cwd: workspace,
    prompt: "Review changes in main.ts",
    role: "review",
    maxSteps: 2,
  });

  assert.equal(task.status, "completed");
  assert.equal(task.exhausted, true);
  assert.equal(task.steps, 3);
  assert.equal(toolDisabledRequests.length, 1);
  assert.match(toolDisabledRequests[0].instructions, /Review Subagent/);
  assert.match(task.summary, /Budget exhausted summary citing main\.ts:1\./);
  assert.deepEqual(task.citedFiles, ["main.ts"]);
});

test("ReadonlySubagentManager enforces concurrency caps and supports background wakeup events and cancellation", async (t) => {
  const workspace = makeTempDir(t);
  writeFileSync(join(workspace, "index.js"), "console.log('ok');\n");

  const events = [];
  const idleCalls = [];
  let releasePending = null;
  const manager = new ReadonlySubagentManager({
    baseURL: "http://litellm.local/v1",
    apiKey: "test-key",
    models: ["deepseek-flash"],
    maxConcurrentPerTask: 2,
    maxConcurrentPerPod: 4,
    onEvent: async (ev) => { events.push(ev); },
    onIdle: async (ev) => { idleCalls.push(ev); },
    fetchImpl: async (_url, init) => {
      const body = JSON.parse(init.body);
      if (String(body.input?.[0]?.content?.[0]?.text || "").includes("fast")) {
        return new Response(JSON.stringify({
          id: "resp_fast",
          output: [{ type: "message", role: "assistant", content: [{ type: "output_text", text: "fast done" }] }],
        }), { status: 200, headers: { "content-type": "application/json" } });
      }
      return await new Promise((resolve, reject) => {
        const onAbort = () => reject(new DOMException("aborted", "AbortError"));
        if (init.signal.aborted) return onAbort();
        init.signal.addEventListener("abort", onAbort, { once: true });
        releasePending = resolve;
      });
    },
  });

  const slow1 = await manager.run({
    principal: "alice",
    taskId: "0123456789abcdef0123456789abcdef",
    cwd: workspace,
    prompt: "slow task 1",
    background: true,
  });
  const slow2 = await manager.run({
    principal: "alice",
    taskId: "0123456789abcdef0123456789abcdef",
    cwd: workspace,
    prompt: "slow task 2",
    background: true,
  });
  assert.equal(slow1.task.status, "running");
  assert.equal(manager.backgroundRunningCountForTask("alice", "0123456789abcdef0123456789abcdef"), 2);

  await assert.rejects(() => manager.run({
    principal: "alice",
    taskId: "0123456789abcdef0123456789abcdef",
    cwd: workspace,
    prompt: "third task exceeds cap",
  }), /readonly_subagent_limit_reached/);

  manager.cancel("alice", "0123456789abcdef0123456789abcdef", slow1.task.id);
  manager.cancel("alice", "0123456789abcdef0123456789abcdef", slow2.task.id);
  await waitFor(() => manager.backgroundRunningCountForTask("alice", "0123456789abcdef0123456789abcdef") === 0);
  await waitFor(() => idleCalls.length === 1);
  assert.equal(releasePending !== null, true);

  const fastBg = await manager.run({
    principal: "alice",
    taskId: "0123456789abcdef0123456789abcdef",
    cwd: workspace,
    prompt: "fast background task",
    background: true,
  });
  await waitFor(() => events.length === 1);
  assert.equal(events[0].backgroundTaskId, fastBg.task.id);
  assert.equal(events[0].backgroundEventKind, "exited");
  assert.equal(events[0].backgroundStatus, "completed");
  assert.equal(events[0].backgroundExitCode, 0);
  assert.equal(events[0].backgroundOutputTail, "fast done");
  assert.equal(events[0].backgroundRemaining, 0);
});

test("readonly-subagent CLI validates flags, handles help/version, and calls loopback broker", async (t) => {
  const { stdout: verOut } = await execFileAsync(process.execPath, [cliPath, "--version"]);
  assert.match(verOut, /readonly-subagent version 1\.0\.0/);

  const { stdout: helpOut } = await execFileAsync(process.execPath, [cliPath, "--help"]);
  assert.match(helpOut, /Usage: readonly-subagent/);

  await assert.rejects(() => execFileAsync(process.execPath, [cliPath, "run", "--__proto__", "x", "--prompt", "hi"]));
  await assert.rejects(() => execFileAsync(process.execPath, [cliPath, "run", "--role", "admin", "--prompt", "hi"]));
  await assert.rejects(() => execFileAsync(process.execPath, [cliPath, "run", "--max-steps", "99", "--prompt", "hi"]));

  const received = [];
  const server = createServer(async (req, res) => {
    let raw = "";
    for await (const chunk of req) raw += chunk;
    received.push(JSON.parse(raw));
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ task: { id: "sub_0123456789ab", status: "completed", summary: "ok" } }));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  t.after(() => server.close());
  const port = server.address().port;

  const { stdout } = await execFileAsync(
    process.execPath,
    [cliPath, "run", "--role", "review", "--scope", "backend", "--max-steps", "6", "--timeout", "120", "--background", "--prompt", "check auth"],
    {
      env: {
        ...process.env,
        TUGANTRY_READONLY_SUBAGENT_BROKER_URL: `http://127.0.0.1:${port}/internal/v1/integrations/readonly-subagent/agent`,
      },
    },
  );
  assert.equal(JSON.parse(stdout).task.id, "sub_0123456789ab");
  assert.equal(received[0].action, "run");
  assert.equal(received[0].role, "review");
  assert.equal(received[0].scope, "backend");
  assert.equal(received[0].maxSteps, 6);
  assert.equal(received[0].timeoutSeconds, 120);
  assert.equal(received[0].background, true);
  assert.equal(received[0].prompt, "check auth");
});

test("bridge wires readonly-subagent", () => {
  const bridge = readFileSync(join(runtimeRoot, "bridge.mjs"), "utf8");
  assert.match(bridge, /pathname === "\/internal\/v1\/integrations\/readonly-subagent\/agent"/);
  assert.match(bridge, /readonlySubagents\.cancelAll\(\)/);
  assert.match(bridge, /backgroundTasks\.runningCount\(\) \+ readonlySubagents\.backgroundRunningCount\(\)/);
  assert.match(bridge, /getHeaders:\s*\(\{\s*taskId\s*\}\)\s*=>\s*buildLiteLLMRoutingHeaders/);
});

test("ReadonlySubagentManager injects dynamic getHeaders alongside principal headers", async (t) => {
  const workspace = makeTempDir(t);
  let capturedHeaders = null;
  const manager = new ReadonlySubagentManager({
    baseURL: "http://litellm.local/v1",
    apiKey: "test-key",
    models: ["deepseek-flash"],
    sendPrincipalHeader: true,
    getHeaders: ({ principal, taskId }) => ({
      "X-Litellm-Session-Id": taskId,
      "X-TuGantry-Call-Source": "agent",
      "X-Test-Principal": principal,
    }),
    fetchImpl: async (_url, init) => {
      capturedHeaders = init.headers;
      return new Response(JSON.stringify({
        id: "resp_headers",
        output: [{ type: "message", role: "assistant", content: [{ type: "output_text", text: "done" }] }],
      }), { status: 200, headers: { "content-type": "application/json" } });
    },
  });

  const { task } = await manager.run({
    principal: "alice",
    taskId: "0123456789abcdef0123456789abcdef",
    cwd: workspace,
    prompt: "Check headers",
  });
  assert.equal(task.status, "completed");
  assert.equal(capturedHeaders["X-TuGantry-Principal"], "alice");
  assert.equal(capturedHeaders["X-Litellm-Session-Id"], "0123456789abcdef0123456789abcdef");
  assert.equal(capturedHeaders["X-TuGantry-Call-Source"], "agent");
  assert.equal(capturedHeaders["X-Test-Principal"], "alice");
});

test("Dockerfiles and backend server.go wire readonly-subagent consistently", (t) => {
  const dockerfiles = ["Dockerfile", "Dockerfile.local"].map((name) => join(runtimeRoot, name));
  const serverGoPath = join(repoRoot, "backend/internal/httpapi/server.go");
  if (![...dockerfiles, serverGoPath].every((file) => existsSync(file))) {
    t.skip("source-level packaging assertions are covered before image sources are discarded");
    return;
  }
  for (const dockerfile of dockerfiles) {
    const content = readFileSync(dockerfile, "utf8");
    assert.match(content, /COPY runtime\/readonly-subagent\.mjs runtime\/readonly-subagent-cli\.mjs \/opt\/tugantry\/runtime\//);
    assert.match(content, /ln -s \/opt\/tugantry\/runtime\/readonly-subagent-cli\.mjs \/usr\/local\/bin\/readonly-subagent/);
    assert.match(content, /chmod 0555 \/opt\/tugantry\/runtime\/readonly-subagent-cli\.mjs/);
    assert.match(content, /test -f \/opt\/tugantry\/pi\/skills\/readonly-subagent\/SKILL\.md/);
    assert.match(content, /readonly-subagent --version/);
  }
  const serverGo = readFileSync(serverGoPath, "utf8");
  assert.match(serverGo, /"readonly-subagent":\s+"readonly-subagent"/);
});
