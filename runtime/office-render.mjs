import { spawn } from "node:child_process";
import { constants } from "node:fs";
import { access, lstat, mkdir, mkdtemp, open, readdir, realpath, rename, rm, writeFile } from "node:fs/promises";
import { basename, dirname, isAbsolute, join, relative, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const MAX_FILE_BYTES = 32 * 1024 * 1024;
const MAX_TOOL_OUTPUT = 64 * 1024;
export const renderUsage = "office-python render --input FILE.pptx --output-dir NEW_DIRECTORY [--preview]";
const tools = Object.freeze({
  guard: "/usr/local/libexec/tugantry-landlock-exec",
  converter: "/usr/local/libexec/tugantry-office-convert",
  python: "/usr/local/bin/python3",
  inspector: "/opt/tugantry/office-python/pptx_inspect.py",
  pdfinfo: "/usr/bin/pdfinfo",
  rasterizer: "/usr/bin/pdftoppm",
});

export class OfficeRenderError extends Error {
  constructor(code, stage, exitCode = 2) {
    super(`office_render_${code} (${stage})`);
    this.code = `office_render_${code}`;
    this.stage = stage;
    this.exitCode = exitCode;
  }
}

function parse(argv) {
  const result = { preview: false };
  for (let i = 0; i < argv.length; i++) {
    const option = argv[i];
    if (option === "--preview" && !result.preview) { result.preview = true; continue; }
    const key = option === "--input" ? "input" : option === "--output-dir" ? "output" : undefined;
    if (!key || result[key] || !argv[i + 1] || argv[i + 1].startsWith("--")) throw new OfficeRenderError("invalid_arguments", "admission");
    result[key] = argv[++i];
  }
  if (!result.input || !result.output || !/\.pptx$/iu.test(result.input)) throw new OfficeRenderError("invalid_arguments", "admission");
  return result;
}

function inside(root, path) {
  const rel = relative(root, path);
  if (rel === ".." || rel.startsWith(`..${process.platform === "win32" ? "\\" : "/"}`) || isAbsolute(rel)) throw new OfficeRenderError("invalid_path", "admission");
  return path;
}

function localPath(root, value) {
  if (isAbsolute(value) || value.includes("\0")) throw new OfficeRenderError("invalid_path", "admission");
  const path = inside(root, resolve(root, value));
  if (path === root) throw new OfficeRenderError("invalid_path", "admission");
  return path;
}

async function snapshot(source, destination) {
  const input = await open(source, constants.O_RDONLY | constants.O_NOFOLLOW);
  let output;
  try {
    const before = await input.stat();
    if (!before.isFile() || before.size < 1 || before.size > MAX_FILE_BYTES) throw new OfficeRenderError("invalid_input", "admission");
    output = await open(destination, "wx", 0o600);
    const buffer = Buffer.alloc(64 * 1024);
    let total = 0;
    while (true) {
      const { bytesRead } = await input.read(buffer, 0, buffer.length, null);
      if (!bytesRead) break;
      total += bytesRead;
      if (total > MAX_FILE_BYTES) throw new OfficeRenderError("invalid_input", "admission");
      let offset = 0;
      while (offset < bytesRead) {
        const { bytesWritten } = await output.write(buffer, offset, bytesRead - offset);
        offset += bytesWritten;
      }
    }
    const after = await input.stat();
    if (total !== before.size || before.size !== after.size || before.mtimeMs !== after.mtimeMs || before.ctimeMs !== after.ctimeMs) throw new OfficeRenderError("input_changed", "admission");
  } finally {
    await output?.close();
    await input.close();
  }
}

function operation(timeoutMs) {
  const controller = new AbortController();
  const abort = error => { if (!controller.signal.aborted) controller.abort(error); };
  const timer = setTimeout(() => abort(new OfficeRenderError("timeout", "execution", 124)), timeoutMs);
  timer.unref();
  const interrupt = () => abort(new OfficeRenderError("cancelled", "execution", 130));
  const terminate = () => abort(new OfficeRenderError("cancelled", "execution", 143));
  process.on("SIGINT", interrupt);
  process.on("SIGTERM", terminate);
  return {
    signal: controller.signal,
    check() { if (controller.signal.aborted) throw controller.signal.reason; },
    close() { clearTimeout(timer); process.off("SIGINT", interrupt); process.off("SIGTERM", terminate); },
  };
}

async function execute(ctx, executable, argv, stage, paths, job, env) {
  ctx.check();
  return new Promise((resolveResult, reject) => {
    const child = spawn(paths.guard, ["--office-render", "--cwd", job, "--", executable, ...argv], {
      cwd: job, env, detached: true, stdio: ["ignore", "pipe", "pipe"],
    });
    const chunks = [];
    let bytes = 0, outputError, killTimer, stopping = false;
    const stop = () => {
      if (!child.pid || stopping) return;
      stopping = true;
      try { process.kill(-child.pid, "SIGTERM"); } catch {}
      killTimer = setTimeout(() => { try { process.kill(-child.pid, "SIGKILL"); } catch {} }, 500);
      killTimer.unref();
    };
    const receive = (chunk, stdout) => {
      bytes += chunk.length;
      if (bytes > MAX_TOOL_OUTPUT) { outputError = new OfficeRenderError("tool_output_limit", stage); stop(); }
      else if (stdout) chunks.push(chunk);
    };
    child.stdout.on("data", chunk => receive(chunk, true));
    child.stderr.on("data", chunk => receive(chunk, false));
    ctx.signal.addEventListener("abort", stop, { once: true });
    if (ctx.signal.aborted) stop();
    let spawnError;
    child.once("error", error => { spawnError = error; });
    child.once("close", code => {
      clearTimeout(killTimer);
      ctx.signal.removeEventListener("abort", stop);
      if (ctx.signal.aborted) reject(ctx.signal.reason);
      else if (outputError) reject(outputError);
      else if (spawnError?.code === "ENOENT") reject(new OfficeRenderError("dependency_missing", stage));
      else if (code === 125) reject(new OfficeRenderError("sandbox_unavailable", stage));
      else if (spawnError || code !== 0) reject(new OfficeRenderError(stage === "inspect" ? "invalid_input" : "conversion_failed", stage));
      else resolveResult(Buffer.concat(chunks).toString("utf8"));
    });
  });
}

function parsePages(value) {
  try {
    const result = JSON.parse(value);
    if (Number.isSafeInteger(result.pages) && result.pages > 0) return result.pages;
  } catch {}
  throw new OfficeRenderError("validation_failed", "inspect");
}

async function regularOutput(path) {
  const info = await lstat(path);
  if (!info.isFile() || info.size <= 0 || info.size > MAX_FILE_BYTES) throw new OfficeRenderError("validation_failed", "outputs");
}

// Dependency injection is for local contract tests; the CLI accepts no executable,
// endpoint, environment, filter, or timeout overrides from its caller.
export async function renderOffice(argv, cwd = process.cwd(), options = {}) {
  const args = parse(argv);
  const paths = options.tools || tools;
  const timeoutMs = options.timeoutMs ?? 120_000;
  const progress = options.progress || (stage => process.stderr.write(`office_render stage=${stage}\n`));
  const ctx = operation(timeoutMs);
  let job, output, outputIdentity;
  let stage = "admission";
  try {
    const root = await realpath(cwd);
    const input = inside(root, await realpath(localPath(root, args.input)));
    const requestedOutput = localPath(root, args.output);
    output = join(inside(root, await realpath(dirname(requestedOutput))), basename(requestedOutput));
    if (await lstat(output).then(() => true, error => { if (error.code === "ENOENT") return false; throw error; })) throw new OfficeRenderError("output_exists", stage);
    for (const name of ["guard", "converter", "python", "pdfinfo", ...(args.preview ? ["rasterizer"] : [])]) {
      try { await access(paths[name], constants.X_OK); } catch { throw new OfficeRenderError("dependency_missing", stage); }
    }
    try { await access(paths.inspector, constants.R_OK); } catch { throw new OfficeRenderError("dependency_missing", stage); }
    job = await mkdtemp(join(dirname(output), ".office-render-"));
    await snapshot(input, join(job, "source.pptx"));
    for (const directory of ["home", "tmp", "cache", "config", "profile/user"]) await mkdir(join(job, directory), { recursive: true, mode: 0o700 });
    await writeFile(join(job, "profile/user/registrymodifications.xcu"), '<?xml version="1.0"?><oor:items xmlns:oor="http://openoffice.org/2001/registry"><item oor:path="/org.openoffice.Office.Common/Security/Scripting"><prop oor:name="DisableMacrosExecution" oor:op="fuse"><value>true</value></prop><prop oor:name="MacroSecurityLevel" oor:op="fuse"><value>3</value></prop></item><item oor:path="/org.openoffice.Office.Common/Filter/PDF/Export"><prop oor:name="ExportNotesPages" oor:op="fuse"><value>false</value></prop><prop oor:name="ExportOnlyNotesPages" oor:op="fuse"><value>false</value></prop><prop oor:name="ExportHiddenSlides" oor:op="fuse"><value>false</value></prop></item></oor:items>', { mode: 0o600 });
    const env = {
      PATH: "/usr/local/bin:/usr/bin:/bin", HOME: join(job, "home"), TMPDIR: join(job, "tmp"),
      XDG_CACHE_HOME: join(job, "cache"), XDG_CONFIG_HOME: join(job, "config"),
      LANG: "C.UTF-8", LC_ALL: "C.UTF-8", SAL_USE_VCLPLUGIN: "svp", PYTHONDONTWRITEBYTECODE: "1",
    };
    const run = async (name, program, params) => { stage = name; progress(stage); return execute(ctx, program, params, stage, paths, job, env); };
    const pages = parsePages(await run("inspect", paths.python, ["-I", paths.inspector, "inspect"]));
    await run("convert", paths.converter, [pathToFileURL(join(job, "profile")).href, pathToFileURL(join(job, "source.pptx")).href, pathToFileURL(join(job, "document.pdf")).href]);
    stage = "validate";
    await regularOutput(join(job, "document.pdf"));
    const pdfHeader = await open(join(job, "document.pdf"), "r");
    try {
      const buffer = Buffer.alloc(5);
      await pdfHeader.read(buffer, 0, 5, 0);
      if (buffer.toString() !== "%PDF-") throw new OfficeRenderError("validation_failed", stage);
    } finally { await pdfHeader.close(); }
    const info = await run("validate", paths.pdfinfo, ["document.pdf"]);
    if (Number(info.match(/^Pages:\s+(\d+)\s*$/mu)?.[1]) !== pages) throw new OfficeRenderError("validation_failed", stage);
    let images = [];
    if (args.preview) {
      await run("preview", paths.rasterizer, ["-png", "-scale-to", "1600", "document.pdf", "page"]);
      images = (await readdir(job)).filter(name => /^page-\d+\.png$/u.test(name)).sort((a, b) => Number(a.match(/\d+/u)[0]) - Number(b.match(/\d+/u)[0]));
      if (images.length !== pages) throw new OfficeRenderError("validation_failed", "preview");
      await run("validate", paths.python, ["-I", paths.inspector, "verify-pngs", String(pages)]);
    }
    ctx.check();
    stage = "commit";
    // mkdir is the exclusive claim; no rename-over-existing or --force path.
    try { await mkdir(output, { mode: 0o700 }); } catch (error) { if (error.code === "EEXIST") throw new OfficeRenderError("output_exists", stage); throw error; }
    outputIdentity = await lstat(output);
    await rename(join(job, "document.pdf"), join(output, "slides.pdf"));
    const previews = [];
    for (const [index, name] of images.entries()) {
      ctx.check();
      const target = `page-${String(index + 1).padStart(4, "0")}.png`;
      await rename(join(job, name), join(output, target));
      previews.push(relative(root, join(output, target)));
    }
    const result = { pdf: relative(root, join(output, "slides.pdf")), pages, previews };
    ctx.check();
    await writeFile(join(output, "render.json"), JSON.stringify(result) + "\n", { flag: "wx", mode: 0o600 });
    await rm(job, { recursive: true, force: true });
    job = undefined;
    ctx.check();
    progress("ready");
    process.stdout.write(JSON.stringify(result) + "\n");
    return 0;
  } catch (error) {
    if (outputIdentity) {
      const current = await lstat(output).catch(() => null);
      if (current?.dev === outputIdentity.dev && current?.ino === outputIdentity.ino) {
        await rm(output, { recursive: true, force: true }).catch(() => { process.stderr.write("office_render cleanup_failed\n"); });
      }
    }
    if (ctx.signal.aborted) throw ctx.signal.reason;
    if (error instanceof OfficeRenderError) throw error;
    throw new OfficeRenderError(stage === "admission" ? "invalid_path" : "validation_failed", stage);
  } finally {
    ctx.close();
    if (job) await rm(job, { recursive: true, force: true }).catch(() => { process.stderr.write("office_render cleanup_failed\n"); });
  }
}
