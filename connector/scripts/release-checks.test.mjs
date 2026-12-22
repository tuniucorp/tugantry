import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { checkRejectedRelease, checkReleaseTest, checkVersions, onlyInstaller,
  protocolGuard, releaseTest, rendererManifest } from "./release-checks.mjs";

function fixture(t) {
  const root = mkdtempSync(join(tmpdir(), "connector-release-check-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return root;
}

test("macOS 发布配置不包含硬编码公司签名并保留环境变量覆盖的公证参数", () => {
  const config = JSON.parse(readFileSync(new URL("../src-tauri/tauri.conf.json", import.meta.url), "utf8"));
  assert.equal(config.bundle.macOS.signingIdentity, undefined);
  const script = readFileSync(new URL("./notarize-dmgs.sh", import.meta.url), "utf8");
  assert.ok(script.includes('${TUGANTRY_NOTARY_PROFILE:-tugantry-connector}'));
  assert.doesNotMatch(script, /97VW5H693V|--password/);
});

test("发布测试拒绝零项、忽略、错误名称和失败退出，接受真实单项通过", () => {
  const output = `running 1 test\r\ntest ${releaseTest} ... ok\r\ntest result: ok. 1 passed; 0 failed; 0 ignored; 42 filtered out;\r\n`;
  checkReleaseTest({ code: 0, output });
  for (const invalid of ["test result: ok. 0 passed; 0 failed; 0 ignored;", output.replace("... ok", "... ignored"),
    output.replace(releaseTest, "some_other_test"), output + output]) {
    assert.throws(() => checkReleaseTest({ code: 0, output: invalid }), /必须实际执行/);
  }
  assert.throws(() => checkReleaseTest({ code: 101, output }), /必须实际执行/);
});

test("错误构建只接受 build.rs 的协议拦截，拒绝工具链错误或伪成功", () => {
  const output = `thread 'main' (123) panicked at build.rs:80:9:\n${protocolGuard}: required\n`;
  checkRejectedRelease({ code: 101, output });
  for (const result of [{ code: 0, output }, { code: null, output },
    { code: 101, output: "link.exe not found" }, { code: 101, output: `syntax error: ${protocolGuard}` }]) {
    assert.throws(() => checkRejectedRelease(result), /反例未命中/);
  }
});

test("Renderer 清单覆盖嵌套文件，使用稳定的 / 路径，内容变化会改变摘要", (t) => {
  const root = fixture(t);
  mkdirSync(join(root, "assets", "图标"), { recursive: true });
  for (const path of ["index.html", "assets/index.js", "assets/index.css", "assets/图标/app.png"]) {
    writeFileSync(join(root, path), path);
  }
  const before = rendererManifest(root);
  assert.equal(before.files.length, 4);
  assert.ok(before.files.some((file) => file.path === "assets/图标/app.png"));
  assert.deepEqual(rendererManifest(root), before);
  writeFileSync(join(root, "assets/index.js"), "changed");
  assert.notEqual(rendererManifest(root).sha256, before.sha256);
  rmSync(join(root, "index.html"));
  assert.throws(() => rendererManifest(root), /入口 HTML/);
});

test("只接受本次目录的唯一安装包，不从邻近历史目录补选", (t) => {
  const root = fixture(t);
  const current = join(root, "current");
  mkdirSync(current);
  writeFileSync(join(root, "old-setup.exe"), "old");
  assert.throws(() => onlyInstaller(current), /恰好有一个/);
  writeFileSync(join(current, "new-setup.exe"), "new");
  assert.equal(onlyInstaller(current), join(current, "new-setup.exe"));
  writeFileSync(join(current, "extra-setup.exe"), "extra");
  assert.throws(() => onlyInstaller(current), /恰好有一个/);
});

test("版本门禁拒绝锁文件自身版本落后，支持 Windows 换行", (t) => {
  const root = fixture(t);
  const source = fileURLToPath(new URL("../", import.meta.url));
  mkdirSync(join(root, "src-tauri"));
  const paths = ["package.json", "package-lock.json", "src-tauri/tauri.conf.json", "src-tauri/Cargo.toml", "src-tauri/Cargo.lock"];
  for (const path of paths) writeFileSync(join(root, path), readFileSync(join(source, path), "utf8").replace(/\r?\n/g, "\r\n"));
  assert.equal(checkVersions(root), "0.4.4");
  const lock = JSON.parse(readFileSync(join(root, "package-lock.json"), "utf8"));
  lock.packages[""].version = "0.4.1";
  writeFileSync(join(root, "package-lock.json"), JSON.stringify(lock));
  assert.throws(() => checkVersions(root), /锁文件必须全部/);
});
