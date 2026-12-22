import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { brotliCompressSync } from "node:zlib";
import test from "node:test";
import { sha256 } from "./release-checks.mjs";
import { checkUnpackedFiles, nsisInstalledProgram, verifyWindowsAssets, windowsTestBinary } from "./windows-artifacts.mjs";

function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), "connector-windows-artifacts-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return root;
}

test("Windows 资源测试产物门禁拒绝空结果、普通应用和多项测试程序", () => {
  const item = { reason: "compiler-artifact", target: { name: "tugantry_connector_lib" },
    profile: { test: true }, executable: "/tmp/check.exe" };
  const valid = JSON.stringify(item);
  assert.equal(windowsTestBinary(`compiler log\n${valid}\n`), item.executable);
  for (const invalid of ["", `${valid}\n${valid}`, JSON.stringify({ ...item, profile: { test: false } })]) {
    assert.throws(() => windowsTestBinary(invalid), /唯一/);
  }
});

test("PE 静态资源检查接受 CSP 差异，拒绝仅有资源名称、损坏内容及错误架构", (t) => {
  const root = fixture(t);
  const renderer = join(root, "renderer");
  const build = join(root, "build");
  const cache = join(build, "connector", "out", "tauri-codegen-assets");
  mkdirSync(join(renderer, "assets"), { recursive: true });
  mkdirSync(cache, { recursive: true });
  const html = '<main id="app"></main><script src="./assets/app.js"></script><link rel="stylesheet" href="./assets/app.css">';
  const files = { "index.html": html, "assets/app.js": "app()", "assets/app.css": "main{}", "assets/app.png": "image fixture" };
  const payloads = [];
  for (const [path, content] of Object.entries(files)) {
    writeFileSync(join(renderer, path), content);
    const embedded = path.endsWith(".html") ? content.replace('<script ', '<script nonce="tauri" ') : content;
    const compressed = brotliCompressSync(Buffer.from(embedded));
    writeFileSync(join(cache, `cache.${path.split(".").at(-1)}`), compressed);
    payloads.push(Buffer.from(`/${path}`), compressed);
  }
  const header = Buffer.alloc(160);
  header.writeUInt32LE(64, 60); header.writeUInt32LE(0x4550, 64);
  header.writeUInt16LE(0x8664, 68); header.writeUInt16LE(0x20b, 88);
  const executable = join(root, "fixture.exe");
  const binary = Buffer.concat([header, ...payloads]);
  writeFileSync(executable, binary);
  assert.equal(verifyWindowsAssets(executable, build, renderer).resources.length, 4);
  writeFileSync(executable, Buffer.concat([header, ...Object.keys(files).map((path) => Buffer.from(`/${path}`))]));
  assert.throws(() => verifyWindowsAssets(executable, build, renderer), /未嵌入本次资源内容/);
  writeFileSync(executable, binary);
  writeFileSync(join(renderer, "assets/app.js"), "corrupted");
  assert.throws(() => verifyWindowsAssets(executable, build, renderer), /未嵌入本次资源内容/);
  header.writeUInt16LE(0x14c, 68);
  writeFileSync(executable, Buffer.concat([header, ...payloads]));
  assert.throws(() => verifyWindowsAssets(executable, build, renderer), /Windows x64/);
});

test("解包核对拒绝旧程序及遗漏项，不允许用重复副本蒙混通过", (t) => {
  const root = fixture(t);
  const expected = ["tugantry-connector.exe", "frpc.exe", "agent-browser.exe"].map((name) => {
    writeFileSync(join(root, name), name);
    const content = readFileSync(join(root, name));
    return { name, bytes: content.length, sha256: sha256(content) };
  });
  assert.equal(checkUnpackedFiles(root, expected).length, 3);
  writeFileSync(join(root, "tugantry-connector.exe"), "old executable");
  assert.throws(() => checkUnpackedFiles(root, expected), /构建输出不一致/);
  writeFileSync(join(root, "tugantry-connector.exe"), "tugantry-connector.exe");
  rmSync(join(root, "frpc.exe"));
  assert.throws(() => checkUnpackedFiles(root, expected), /恰好存在一个/);
  writeFileSync(join(root, "frpc.exe"), "frpc.exe");
  mkdirSync(join(root, "extra")); writeFileSync(join(root, "extra/frpc.exe"), "frpc.exe");
  assert.throws(() => checkUnpackedFiles(root, expected), /恰好存在一个/);
});

test("NSIS 摘要仅接受官方包类型变换，额外改动和缺失或重复标志均拒绝", (t) => {
  const root = fixture(t);
  const marker = "__TAURI_BUNDLE_TYPE_VAR_UNK";
  const source = Buffer.from(`prefix${marker}suffix`);
  const main = { name: "tugantry-connector.exe", ...nsisInstalledProgram(source) };
  const expected = [main, ...["frpc.exe", "agent-browser.exe"].map((name) => {
    const content = Buffer.from(name);
    writeFileSync(join(root, name), content);
    return { name, bytes: content.length, sha256: sha256(content) };
  })];
  writeFileSync(join(root, main.name), source.toString().replace("_UNK", "_NSS"));
  assert.equal(checkUnpackedFiles(root, expected).length, 3);
  assert.equal(main.buildOutputSha256, sha256(source));
  writeFileSync(join(root, main.name), source.toString().replace("_UNK", "_NSS").replace("prefix", "PREFIX"));
  assert.throws(() => checkUnpackedFiles(root, expected), /构建输出不一致/);
  for (const invalid of ["", marker + marker, marker.replace("_UNK", "_NSS")]) {
    assert.throws(() => nsisInstalledProgram(Buffer.from(invalid)), /唯一/);
  }
});
