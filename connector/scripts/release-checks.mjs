import { createHash } from "node:crypto";
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";

export const releaseVersion = "0.4.4";
export const releaseTest = "release_assets_tests::packaged_frontend_matches_renderer";
export const protocolGuard = "WINDOWS_RELEASE_REQUIRES_CUSTOM_PROTOCOL";

export function sha256(content) {
  return createHash("sha256").update(content).digest("hex");
}

export function checkVersions(root) {
  const json = (path) => JSON.parse(readFileSync(join(root, path), "utf8"));
  const pkg = json("package.json");
  const lock = json("package-lock.json");
  const config = json("src-tauri/tauri.conf.json");
  const cargo = readFileSync(join(root, "src-tauri/Cargo.toml"), "utf8");
  const cargoLock = readFileSync(join(root, "src-tauri/Cargo.lock"), "utf8");
  const versions = [pkg.version, lock.version, lock.packages?.[""]?.version, config.version,
    cargo.match(/^\[package\]\s*\r?\n(?:(?!\[)[^\n]*\n)*?version = "([^"]+)"/m)?.[1],
    cargoLock.match(/^\[\[package\]\]\r?\nname = "tugantry-connector"\r?\nversion = "([^"]+)"/m)?.[1]];
  if (versions.some((version) => version !== releaseVersion)) {
    throw new Error(`应用版本及锁文件必须全部为 ${releaseVersion}`);
  }
  return releaseVersion;
}

export function rendererManifest(root) {
  const files = [];
  function walk(directory, prefix = "") {
    for (const entry of readdirSync(directory, { withFileTypes: true })) {
      const path = `${prefix}${entry.name}`;
      const absolute = join(directory, entry.name);
      if (entry.isDirectory()) walk(absolute, `${path}/`);
      else if (entry.isFile()) {
        const content = readFileSync(absolute);
        files.push({ path, bytes: content.length, sha256: sha256(content) });
      } else throw new Error(`Renderer 不允许链接或特殊文件: ${path}`);
    }
  }
  walk(root);
  files.sort((left, right) => left.path < right.path ? -1 : left.path > right.path ? 1 : 0);
  if (!files.some((file) => file.path === "index.html") ||
      ["js", "css", "png"].some((ext) => !files.some((file) => file.path.endsWith(`.${ext}`)))) {
    throw new Error("Renderer 必须包含入口 HTML、JS、CSS 和应用图片");
  }
  return { sha256: sha256(files.map((file) => `${file.sha256}  ${file.path}\n`).join("")), files };
}

export function checkRejectedRelease(result) {
  if (result.code === 0 || !Number.isInteger(result.code) ||
      !result.output.includes(protocolGuard) ||
      !/panicked at [^\r\n]*build\.rs:\d+:\d+:/.test(result.output)) {
    throw new Error("错误构建反例未命中资源协议拦截；其他编译错误不能算通过");
  }
}

export function checkReleaseTest(result) {
  const passed = result.output.split(/\r?\n/).filter((line) => line === `test ${releaseTest} ... ok`);
  if (result.code !== 0 || passed.length !== 1 ||
      !/test result: ok\. 1 passed; 0 failed; 0 ignored;/.test(result.output)) {
    throw new Error("发布资源专用测试必须实际执行并通过 1 项，零项或忽略不算通过");
  }
}

export function onlyInstaller(directory) {
  const files = readdirSync(directory, { withFileTypes: true })
    .filter((entry) => entry.isFile() && entry.name.endsWith("-setup.exe"));
  if (files.length !== 1) throw new Error("本次独立产物目录中必须恰好有一个 NSIS 安装包");
  return join(directory, files[0].name);
}
