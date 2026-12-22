import { spawn } from "node:child_process";
import { mkdir } from "node:fs/promises";

const gitMutation = /\bgit(?:\s+-[A-Za-z]\s+\S+|\s+-C\s+\S+|\s+--git-dir(?:=|\s+)\S+|\s+--work-tree(?:=|\s+)\S+)*\s+(?:add|am|apply|branch|checkout|cherry-pick|clean|commit|config|fetch|merge|mv|pull|push|rebase|reset|restore|revert|rm|stash|switch|tag|update-ref)\b/iu;
const authenticatedCLI = /(?:^|[;&|()\s])(?:command\s+|exec\s+|env\s+)*(?:mcp|dws|wecom-cli|xiaohongshu(?:-cli)?|niuflux|minimax|hunyuan-3d|dreamina|tugantry-confirm|flint-chart|playwright-cli|qichacha|zhihu|tencent-web-search|tencent-ocr|background-task|readonly-subagent|scheduled-task)(?:\s|$)/iu;
const protectedPath = /(?:^|[\s"'`])(?:\/proc|\/run|\/home\/node|\/opt\/tugantry|\/workspace|\.git|\.\.)(?:\/|(?=[\s"'`]|$))/u;

export function collaboratorCommandViolation(command) {
  if (typeof command !== "string" || !command.trim()) return "invalid_command";
  if (gitMutation.test(command)) return "git_mutation_forbidden";
  if (authenticatedCLI.test(command)) return "employee_capability_forbidden";
  if (protectedPath.test(command)) return "protected_path_forbidden";
  return "";
}

export function collaboratorEnvironment(source, safeHome) {
  const env = {
    ...source,
    HOME: safeHome,
    USERPROFILE: safeHome,
    TMPDIR: `${safeHome}/tmp`,
    PATH: "/usr/local/bin:/usr/bin:/bin",
    TUGANTRY_EXECUTION_PROFILE: "collaborator_safe",
  };
  for (const key of Object.keys(env)) {
    if (/(TOKEN|SECRET|PASSWORD|COOKIE|API_KEY|APIKEY|CREDENTIAL|AUTH_BUNDLE|BRIDGE_TOKEN|^SSH_|^GIT_|^LD_|BASH_ENV|^ENV$|NODE_OPTIONS|PYTHONPATH|PYTHONHOME)/i.test(key)) delete env[key];
  }
  return env;
}

export const collaboratorSandboxExecutable = process.env.TUGANTRY_LANDLOCK_EXEC || "/usr/local/libexec/tugantry-landlock-exec";

function waitForExit(child, signal, timeoutSeconds) {
  return new Promise((resolve, reject) => {
    let timedOut = false;
    let timer;
    const terminate = () => {
      if (!child.pid) return;
      try { process.kill(-child.pid, "SIGTERM"); } catch {}
      setTimeout(() => { try { process.kill(-child.pid, "SIGKILL"); } catch {} }, 1000).unref();
    };
    const abort = () => terminate();
    if (signal?.aborted) terminate();
    else signal?.addEventListener("abort", abort, { once: true });
    if (timeoutSeconds > 0) {
      timer = setTimeout(() => { timedOut = true; terminate(); }, timeoutSeconds * 1000);
    }
    child.once("error", reject);
    child.once("close", (code) => {
      if (timer) clearTimeout(timer);
      signal?.removeEventListener("abort", abort);
      if (signal?.aborted) reject(new Error("aborted"));
      else if (timedOut) reject(new Error(`timeout:${timeoutSeconds}`));
      else resolve(code);
    });
  });
}

export async function assertCollaboratorSandbox(executable = collaboratorSandboxExecutable) {
  const child = spawn(executable, ["--check"], { stdio: ["ignore", "pipe", "pipe"] });
  let stderr = "";
  child.stderr?.setEncoding("utf8");
  child.stderr?.on("data", (value) => { stderr += value; });
  const code = await waitForExit(child);
  if (code !== 0) throw new Error(`collaborator_sandbox_unavailable:${stderr.trim().slice(0, 200)}`);
}

export async function resolveCollaboratorSandbox({
  executable = collaboratorSandboxExecutable,
  allowChatOnlyFallback = false,
} = {}) {
  try {
    await assertCollaboratorSandbox(executable);
    return "shell";
  } catch (error) {
    if (!allowChatOnlyFallback) throw error;
    return "chat_only";
  }
}

export function createCollaboratorBashOperations(safeHome, executable = collaboratorSandboxExecutable) {
  return {
    async exec(command, cwd, { onData, signal, timeout, env }) {
      await mkdir(`${safeHome}/tmp`, { recursive: true, mode: 0o700 });
      const child = spawn(executable, [
        "--cwd", cwd,
        "--rw", safeHome,
        "--",
        "/bin/bash", "-lc", command,
      ], {
        cwd,
        detached: true,
        env,
        stdio: ["ignore", "pipe", "pipe"],
      });
      child.stdout?.on("data", onData);
      child.stderr?.on("data", onData);
      return { exitCode: await waitForExit(child, signal, timeout) };
    },
  };
}
