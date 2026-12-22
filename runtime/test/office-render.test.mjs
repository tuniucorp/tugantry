import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { chmod, lstat, mkdir, mkdtemp, readFile, readdir, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import test from "node:test";
import { renderOffice } from "../office-render.mjs";

// These small executables exercise orchestration failures and cancellation.
// Actual conversion, Poppler validation and process guards run in the Linux suite.
async function fixture(t, converter) {
  const cwd = await mkdtemp(join(tmpdir(), "office-render-contract-"));
  t.after(() => rm(cwd, { recursive: true, force: true }));
  const bin = join(cwd, "tools");
  await mkdir(bin);
  const programs = {
    guard: '#!/bin/sh\n[ "$1" = --office-render ] || exit 125\nshift\n[ "$1" = --cwd ] || exit 125\nshift 2\n[ "$1" = -- ] || exit 125\nshift\nexec "$@"\n',
    converter: `#!${process.execPath}\n${converter || `if (process.env.TEST_OFFICE_SECRET || process.env.HOME === ${JSON.stringify(process.env.HOME)}) process.exit(8); require('fs').writeFileSync('document.pdf', '%PDF-1.4\\nfixture');`}\n`,
    python: `#!${process.execPath}\nconsole.log(JSON.stringify({pages:2}));\n`,
    pdfinfo: '#!/bin/sh\nprintf "Title: private fixture text\\nPages: 2\\n"\n',
    rasterizer: '#!/bin/sh\nexit 7\n',
    inspector: "fixture",
  };
  const tools = {};
  for (const [name, content] of Object.entries(programs)) {
    const path = join(bin, name);
    await writeFile(path, content);
    await chmod(path, 0o700);
    tools[name] = path;
  }
  await writeFile(join(cwd, "原始课件.pptx"), "original input");
  return { cwd, tools, options: { tools, progress() {} }, args: ["--input", "原始课件.pptx", "--output-dir", "预览输出"] };
}

test("render publishes only validated relative paths and leaves its input intact", async t => {
  const f = await fixture(t);
  process.env.TEST_OFFICE_SECRET = "synthetic-do-not-forward";
  t.after(() => { delete process.env.TEST_OFFICE_SECRET; });
  assert.equal(await renderOffice(f.args, f.cwd, f.options), 0);
  const result = JSON.parse(await readFile(join(f.cwd, "预览输出/render.json"), "utf8"));
  assert.deepEqual(result, { pdf: "预览输出/slides.pdf", pages: 2, previews: [] });
  assert.equal(await readFile(join(f.cwd, "原始课件.pptx"), "utf8"), "original input");
  assert.equal((await readdir(f.cwd)).some(name => name.startsWith(".office-render-")), false);
});

test("existing output and escaped input paths are refused before conversion", async t => {
  const f = await fixture(t, "throw Error('converter should not run')");
  await mkdir(join(f.cwd, "预览输出"));
  await writeFile(join(f.cwd, "预览输出/保留.txt"), "keep");
  await assert.rejects(renderOffice(f.args, f.cwd, f.options), { code: "office_render_output_exists" });
  assert.equal(await readFile(join(f.cwd, "预览输出/保留.txt"), "utf8"), "keep");
  const outside = await mkdtemp(join(tmpdir(), "office-render-outside-"));
  t.after(() => rm(outside, { recursive: true, force: true }));
  await writeFile(join(outside, "secret.pptx"), "secret");
  await symlink(join(outside, "secret.pptx"), join(f.cwd, "link.pptx"));
  for (const input of ["../secret.pptx", join(outside, "secret.pptx"), "link.pptx"]) {
    await assert.rejects(renderOffice(["--input", input, "--output-dir", "new"], f.cwd, f.options), { code: "office_render_invalid_path" });
  }
});

test("render refuses unknown and repeated options including object prototype names", async t => {
  const f = await fixture(t);
  for (const extra of [["__proto__", "ignored"], ["constructor", "ignored"], ["--preview", "--preview"], ["--input", "other.pptx"], ["--timeout", "900"]]) {
    await assert.rejects(renderOffice([...f.args, ...extra], f.cwd, f.options), { code: "office_render_invalid_arguments" });
  }
  assert.equal((await readdir(f.cwd)).some(name => name.startsWith(".office-render-")), false);
});

test("zero exit without a PDF and a wrong page count cannot report success", async t => {
  const f = await fixture(t, "process.exit(0)");
  await assert.rejects(renderOffice(f.args, f.cwd, f.options), { code: "office_render_validation_failed" });
  assert.equal(await lstat(join(f.cwd, "预览输出")).then(() => true, () => false), false);
  await writeFile(f.tools.converter, `#!${process.execPath}\nrequire('fs').writeFileSync('document.pdf', '%PDF-1.4\\nfixture');\n`);
  await writeFile(f.tools.pdfinfo, '#!/bin/sh\nprintf "Pages: 1\\n"\n');
  await assert.rejects(renderOffice(f.args, f.cwd, f.options), { code: "office_render_validation_failed" });
});

test("a concurrent creator keeps its directory and files", async t => {
  const f = await fixture(t);
  await writeFile(f.tools.converter, `#!${process.execPath}\nconst fs=require('fs');fs.mkdirSync(${JSON.stringify(join(f.cwd, "预览输出"))});fs.writeFileSync(${JSON.stringify(join(f.cwd, "预览输出/keep"))},'concurrent');fs.writeFileSync('document.pdf','%PDF-1.4\\nfixture');\n`);
  await assert.rejects(renderOffice(f.args, f.cwd, f.options), { code: "office_render_output_exists" });
  assert.equal(await readFile(join(f.cwd, "预览输出/keep"), "utf8"), "concurrent");
});

test("missing dependencies and unsupported sandbox do not retry or retain output", async t => {
  const f = await fixture(t);
  await rm(f.tools.converter);
  await assert.rejects(renderOffice(f.args, f.cwd, f.options), { code: "office_render_dependency_missing" });
  await writeFile(f.tools.converter, '#!/bin/sh\nexit 0\n', { mode: 0o700 });
  await writeFile(f.tools.guard, '#!/bin/sh\nexit 125\n');
  await assert.rejects(renderOffice(f.args, f.cwd, f.options), { code: "office_render_sandbox_unavailable" });
  assert.equal((await readdir(f.cwd)).some(name => name.startsWith(".office-render-")), false);
});

test("timeout kills a converter ignoring SIGTERM and cleans its staging directory", async t => {
  const f = await fixture(t, "process.on('SIGTERM',()=>{});require('fs').writeFileSync('../converter.pid',String(process.pid));setInterval(()=>{},1000);");
  const start = performance.now();
  await assert.rejects(renderOffice(f.args, f.cwd, { ...f.options, timeoutMs: 1500 }), { code: "office_render_timeout", exitCode: 124 });
  const elapsed = performance.now() - start;
  assert.ok(elapsed >= 1950 && elapsed < 6000, `TERM-ignoring converter ended after ${elapsed}ms`);
  const pid = Number(await readFile(join(f.cwd, "converter.pid"), "utf8"));
  assert.throws(() => process.kill(pid, 0), { code: "ESRCH" });
  assert.equal((await readdir(f.cwd)).some(name => name.startsWith(".office-render-")), false);
  assert.equal(await lstat(join(f.cwd, "预览输出")).then(() => true, () => false), false);
});

test("tool output is bounded and never copied into its error", async t => {
  const f = await fixture(t, "process.stdout.write('private'.repeat(20000));setInterval(()=>{},1000);");
  await assert.rejects(renderOffice(f.args, f.cwd, f.options), error => error.code === "office_render_tool_output_limit" && !error.message.includes("private"));
});

for (const [signal, expectedExit] of [["SIGINT", 130], ["SIGTERM", 143]]) {
test(`${signal} ends the operation and leaves no converter process`, async t => {
  const f = await fixture(t, "require('fs').writeFileSync('pid',String(process.pid));setInterval(()=>{},1000);");
  const module = pathToFileURL(fileURLToPath(new URL("../office-render.mjs", import.meta.url))).href;
  const driver = join(f.cwd, "driver.mjs");
  await writeFile(driver, `import {renderOffice} from ${JSON.stringify(module)};try{await renderOffice(${JSON.stringify(f.args)},${JSON.stringify(f.cwd)},{tools:${JSON.stringify(f.tools)}});}catch(e){console.error(e.message);process.exitCode=e.exitCode||2;}`);
  const child = spawn(process.execPath, [driver], { stdio: ["ignore", "pipe", "pipe"] });
  t.after(() => { if (child.exitCode === null) child.kill("SIGKILL"); });
  let stderr = "";
  child.stderr.on("data", data => { stderr += data; });
  let pid;
  const deadline = Date.now() + 4000;
  while (!pid && Date.now() < deadline) {
    for (const name of await readdir(f.cwd)) {
      if (name.startsWith(".office-render-")) pid = await readFile(join(f.cwd, name, "pid"), "utf8").catch(() => null);
    }
    if (!pid) await new Promise(resolve => setTimeout(resolve, 20));
  }
  assert.ok(pid, "converter did not start");
  const exited = new Promise(resolve => child.once("close", resolve));
  child.kill(signal);
  assert.equal(await exited, expectedExit, stderr);
  assert.match(stderr, /office_render_cancelled/);
  assert.throws(() => process.kill(Number(pid), 0), { code: "ESRCH" });
  assert.equal((await readdir(f.cwd)).some(name => name.startsWith(".office-render-")), false);
});
}
