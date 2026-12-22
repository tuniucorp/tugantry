#!/usr/bin/env node
import { spawn } from "node:child_process";
import { lstat, realpath, stat } from "node:fs/promises";
import { dirname, isAbsolute, relative, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { renderOffice, renderUsage } from "./office-render.mjs";

const MAX_FILE_BYTES = 32 * 1024 * 1024;
const usage = `Usage: office-python run SCRIPT [--input FILE]... --output FILE [--output FILE]... [-- SCRIPT_ARG...]\n       ${renderUsage}\n`;

// Path validation is a convenience, not a Python sandbox. Execution inherits
// the existing Runtime owner/collaborator process boundary and cancellation.
export async function runOffice(argv, cwd = process.cwd()) {
  if (argv[0] === "--help" || argv[0] === "-h") { process.stdout.write(usage); return 0; }
  if (argv[0] === "--version") { process.stdout.write("office-python 2 (local)\n"); return 0; }
  if (argv[0] === "render") return renderOffice(argv.slice(1), cwd);
  const [command, scriptArg, ...args] = argv;
  if (command !== "run" || !scriptArg) throw new Error(usage.trim());
  const root = await realpath(cwd);
  const inputs = [], outputs = [], scriptArgs = [];
  for (let i = 0; i < args.length; i++) {
    if (args[i] === "--") { scriptArgs.push(...args.slice(i + 1)); break; }
    const option = args[i];
    if (option !== "--input" && option !== "--output") throw new Error(`unsupported option: ${option}`);
    const value = args[++i];
    if (!value || value.startsWith("--")) throw new Error(`${option} requires a path`);
    (option === "--input" ? inputs : outputs).push(value);
  }
  if (!outputs.length) throw new Error("at least one --output path is required");
  const inside = (path) => {
    const rel = relative(root, path);
    if (rel === ".." || rel.startsWith("../") || isAbsolute(rel)) throw new Error("Office files must remain inside the current task directory");
    return path;
  };
  const localPath = (value) => {
    if (isAbsolute(value) || value.includes("\0")) throw new Error("Office paths must be relative to the current task directory");
    return inside(resolve(root, value));
  };
  const regularFile = async (path) => {
    inside(await realpath(path));
    const info = await stat(path);
    if (!info.isFile() || info.size <= 0 || info.size > MAX_FILE_BYTES) throw new Error("Office files must be regular files between 1 byte and 32 MiB");
  };
  const script = localPath(scriptArg);
  if (!script.endsWith(".py")) throw new Error("Office script must use the .py extension");
  await regularFile(script);
  for (const value of inputs) await regularFile(localPath(value));
  const paths = outputs.map(localPath);
  const previous = new Map();
  if (new Set(paths).size !== paths.length || paths.includes(script)) throw new Error("Office output paths must be unique and cannot overwrite the script");
  for (const path of paths) {
    inside(await realpath(dirname(path)));
    const info = await lstat(path).catch((error) => { if (error.code !== "ENOENT") throw error; });
    if (info && (!info.isFile() || info.isSymbolicLink())) throw new Error("Office output must be a regular file, not a symlink");
    previous.set(path, info);
  }
  const code = await new Promise((resolveExit, reject) => {
    const child = spawn("python3", ["-I", "-u", script, ...scriptArgs], { cwd: root, stdio: "inherit" });
    const onTerm = () => child.kill("SIGTERM");
    const onInt = () => child.kill("SIGINT");
    process.on("SIGTERM", onTerm);
    process.on("SIGINT", onInt);
    const cleanup = () => { process.off("SIGTERM", onTerm); process.off("SIGINT", onInt); };
    child.once("error", (error) => { cleanup(); reject(error); });
    child.once("exit", (code, signal) => { cleanup(); resolveExit(code ?? (signal === "SIGINT" ? 130 : 143)); });
  });
  if (code !== 0) return code;
  for (const path of paths) {
    await regularFile(path);
    const before = previous.get(path), after = await stat(path);
    if (before && before.ino === after.ino && before.size === after.size && before.mtimeMs === after.mtimeMs && before.ctimeMs === after.ctimeMs) {
      throw new Error(`Office script did not update output: ${relative(root, path)}`);
    }
  }
  return 0;
}

if (process.argv[1] && import.meta.url === pathToFileURL(await realpath(process.argv[1])).href) {
  try { process.exitCode = await runOffice(process.argv.slice(2)); }
  catch (error) { process.stderr.write(`Office local execution failed: ${error.message}\n`); process.exitCode = error.exitCode || 2; }
}
