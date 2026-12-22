import { spawn } from "node:child_process";
import { mkdtemp, open, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

const safeExecutable = /^\/[A-Za-z0-9._/-]+$/u;

export async function initializeManualCredentials({ executable, botID, botSecret, scriptExecutable = "/usr/bin/script", env = {}, platform = process.platform, credentialDirectory = tmpdir() }) {
  if (!safeExecutable.test(executable) || !safeExecutable.test(scriptExecutable)) throw new Error("invalid WeCom credential initializer executable");
  if (!botID || !botSecret || /[\r\n]/u.test(botID) || /[\r\n]/u.test(botSecret)) throw new Error("invalid WeCom credentials");
  const directory = await mkdtemp(join(credentialDirectory, "tugantry-wecom-auth-"));
  const inputPath = join(directory, "credentials");
  await writeFile(inputPath, `${botID}\n${botSecret}\n`, { mode: 0o600 });
  const input = await open(inputPath, "r");
  try {
    return await new Promise((resolve, reject) => {
      const args = platform === "darwin"
        ? ["-q", "/dev/null", executable, "auth", "init", "--manual"]
        : ["-q", "-e", "-c", `${executable} auth init --manual`, "/dev/null"];
      const child = spawn(scriptExecutable, args, {
        shell: false,
        stdio: [input.fd, "pipe", "pipe"],
        env,
      });
      const stdout = []; const stderr = []; let bytes = 0; let timedOut = false;
      const collect = (target) => (chunk) => {
        bytes += chunk.length;
        if (bytes > 1024 * 1024) child.kill("SIGKILL");
        else target.push(chunk);
      };
      child.stdout.on("data", collect(stdout));
      child.stderr.on("data", collect(stderr));
      child.once("error", reject);
      const timer = setTimeout(() => { timedOut = true; child.kill("SIGKILL"); }, 60_000);
      child.once("close", (code) => {
        clearTimeout(timer);
        const redact = (value) => value.replaceAll(botID, "[REDACTED]").replaceAll(botSecret, "[REDACTED]");
        resolve({
          exitCode: timedOut || bytes > 1024 * 1024 ? 1 : code ?? 1,
          stdout: redact(Buffer.concat(stdout).toString("utf8")),
          stderr: redact(Buffer.concat(stderr).toString("utf8")),
        });
      });
    });
  } finally {
    await input.close();
    await rm(directory, { recursive: true });
  }
}
