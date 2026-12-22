import { spawn, spawnSync } from "node:child_process";
import { appendFileSync, copyFileSync, cpSync, existsSync, mkdirSync, mkdtempSync,
  readFileSync, realpathSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { release as osRelease } from "node:os";
import { basename, join } from "node:path";
import { fileURLToPath } from "node:url";
import { checkRejectedRelease, checkReleaseTest, checkVersions, onlyInstaller,
  releaseTest, rendererManifest, sha256 } from "./release-checks.mjs";
import { checkUnpackedFiles, nsisInstalledProgram, verifyWindowsAssets, windowsTestBinary } from "./windows-artifacts.mjs";

const root = fileURLToPath(new URL("../", import.meta.url));
const target = "x86_64-pc-windows-msvc";
const cross = process.argv[2] === "--cross-from-macos";
const nativeProgram = (name) => process.platform === "win32" ? `${name}.exe` : name;
let work;
let pending;

function git(args) {
  const result = spawnSync(nativeProgram("git"), ["-C", root, ...args], { encoding: "utf8" });
  if (result.error || result.status !== 0) throw new Error("无法读取 Git 源码状态");
  return result.stdout.trim();
}

function checkSource(commit) {
  if (git(["rev-parse", "HEAD"]) !== commit) throw new Error("当前 HEAD 与指定修复提交不一致");
  const dirty = git(["status", "--porcelain=v1", "--untracked-files=normal"]);
  if (dirty) {
    throw new Error(`源码检出目录不干净；请从修复提交另建干净检出，不要清理现有工作区\n${dirty}`);
  }
}

async function main() {
  const osArchitecture = process.env.PROCESSOR_ARCHITEW6432 ?? process.env.PROCESSOR_ARCHITECTURE;
  if (cross ? process.platform !== "darwin" || process.arch !== "arm64" :
    process.platform !== "win32" || process.arch !== "x64" || osArchitecture !== "AMD64" ||
      Number(osRelease().split(".")[0]) < 10) {
    throw new Error("请在 Windows 10/11 x64 原生构建，或显式选择 Mac arm64 交叉构建入口");
  }
  if (process.versions.node.split(".")[0] !== "24") throw new Error("构建必须使用 Node.js 24");
  const commit = process.argv[cross ? 3 : 2]?.toLowerCase();
  if (process.argv.length !== (cross ? 4 : 3) || !/^[a-f0-9]{40}$/.test(commit ?? "")) {
    throw new Error("请通过 build-windows.ps1 -SourceCommit <40位SHA> 或 npm run build:windows:cross -- <40位SHA> 构建");
  }
  checkSource(commit);
  const version = checkVersions(root);
  const npmCli = realpathSync(process.env.npm_execpath ?? "");
  if (basename(npmCli) !== "npm-cli.js") throw new Error("请使用 npm 正式构建入口");
  for (const key of ["TAURI_CONFIG", "RUSTFLAGS", "CARGO_ENCODED_RUSTFLAGS", "CARGO_BUILD_RUSTFLAGS",
    "RUSTC", "RUSTC_WRAPPER", "RUSTC_WORKSPACE_WRAPPER", "CARGO_BUILD_TARGET", "TUGANTRY_RENDERER_TEST_DIR",
    "CARGO_TARGET_X86_64_PC_WINDOWS_MSVC_RUSTFLAGS", "CARGO_TARGET_X86_64_PC_WINDOWS_MSVC_LINKER"]) {
    if (process.env[key]) throw new Error(`正式构建不允许覆盖 ${key}`);
  }
  if (!cross && (process.env.VSCMD_ARG_TGT_ARCH !== "x64" || !process.env.VisualStudioVersion?.startsWith("17.") ||
      !process.env.VCToolsVersion || !process.env.WindowsSDKVersion?.startsWith("10."))) {
    throw new Error("请在 Visual Studio 2022 的 x64 Developer PowerShell 中运行，安装 C++ Build Tools 与 Windows SDK");
  }

  mkdirSync(join(root, ".build"), { recursive: true });
  work = mkdtempSync(join(root, `.build/windows-${version}-`));
  const logs = join(work, "logs");
  mkdirSync(logs);
  const host = cross ? "aarch64-apple-darwin" : target;
  // 沿用 Tauri 的静态 VCRuntime + Windows 系统 UCRT；不叠加 cargo-xwin 的全静态 CRT 参数。
  const env = { ...process.env, CONNECTOR_BUILD_PLATFORM: cross ? "darwin-arm64" : "win32-x64",
    CARGO_TERM_COLOR: "never", RUSTUP_TOOLCHAIN: `1.93.0-${host}`, CARGO_TARGET_DIR: join(work, "target"),
    STATIC_VCRUNTIME: "true" };
  if (cross) Object.assign(env, { XWIN_VERSION: "17", XWIN_ARCH: "x86_64", XWIN_VARIANT: "desktop",
    XWIN_CROSS_COMPILER: "clang-cl", XWIN_SDK_VERSION: "10.0.26100",
    XWIN_CACHE_DIR: process.env.XWIN_CACHE_DIR || join(work, "sdk-cache") });
  const commands = [];
  async function run(label, program, args, allowFailure = false) {
    const logName = `${String(commands.length + 1).padStart(2, "0")}.log`;
    const logPath = join(logs, logName);
    writeFileSync(logPath, "");
    const record = { label, program, args, log: `logs/${logName}` };
    commands.push(record);
    process.stdout.write(`\n${label}\n`);
    const code = await new Promise((resolve, reject) => {
      const child = spawn(program, args, { cwd: root, env, stdio: ["ignore", "pipe", "pipe"], shell: false });
      for (const [stream, terminal] of [[child.stdout, process.stdout], [child.stderr, process.stderr]]) {
        stream.on("data", (chunk) => { appendFileSync(logPath, chunk); terminal.write(chunk); });
      }
      child.on("error", reject);
      child.on("close", resolve);
    });
    record.exitCode = code;
    const output = readFileSync(logPath, "utf8");
    if (!allowFailure && code !== 0) throw new Error(`${label} 失败，退出码 ${code}`);
    return { code, output };
  }
  const npm = (label, args) => run(label, process.execPath, [npmCli, ...args]);
  const rustc = (await run("核对 Rust 工具链", nativeProgram("rustc"), ["-vV"])).output.trim();
  const cargo = (await run("核对 Cargo 版本", nativeProgram("cargo"), ["--version"])).output.trim();
  if (!/^rustc 1\.93\.0\s/.test(rustc) || !rustc.includes(`host: ${host}`) || !/^cargo 1\.93\.0\s/.test(cargo)) {
    throw new Error("必须使用对应主机的 Rust/Cargo 1.93.0 工具链");
  }
  const tools = { node: process.version, rustc, cargo, host, os: osRelease() };
  if (cross) {
    tools.cargoXwin = (await run("记录交叉编译器版本", "cargo-xwin", ["--version"])).output.trim();
    if (tools.cargoXwin !== "cargo-xwin 0.23.1") throw new Error("交叉构建必须使用 cargo-xwin 0.23.1");
    tools.clang = (await run("记录 Clang 版本", "clang-cl", ["--version"])).output.trim();
    tools.lld = (await run("记录 LLD 版本", "lld-link", ["--version"])).output.trim();
    tools.nsis = (await run("记录 NSIS 版本", "makensis", ["-VERSION"])).output.trim();
    tools.sevenZip = (await run("记录解包工具版本", "7zz", ["i"])).output.split(/\r?\n/).find((line) => line.startsWith("7-Zip"));
    if (!tools.clang.includes("version 23.1.0") || !tools.lld.includes("23.1.0") || tools.nsis !== "v3.12") {
      throw new Error("本次交叉构建要求 LLVM/LLD 23.1.0 和 NSIS 3.12");
    }
    await run("准备 Microsoft CRT 与 Windows SDK", "cargo-xwin", ["cache", "xwin"]);
    const cacheRoot = join(env.XWIN_CACHE_DIR, "xwin");
    tools.xwinPackages = readFileSync(join(cacheRoot, "DONE"), "utf8").split(/\r?\n/).filter(Boolean).sort();
    const crt = readFileSync(join(cacheRoot, "crt/include/crtversion.h"), "utf8");
    tools.crt = ["MAJOR", "MINOR", "BUILD", "RBUILD"].map((part) =>
      crt.match(new RegExp(`#define _VC_CRT_${part}_VERSION (\\d+)`))?.[1]).join(".");
    tools.windowsSdk = env.XWIN_SDK_VERSION;
    if (tools.crt !== "14.44.35220.0" || !tools.xwinPackages.includes("Win11SDK_10.0.26100_headers.msi")) {
      throw new Error("CRT/SDK 缓存与本次审核版本不一致");
    }
  } else {
    // cl 无输入文件可能非零退出；这里只读取版本，实际编译成功仍由 Cargo 决定。
    tools.msvc = (await run("记录 MSVC 编译器版本", "cl.exe", [], true)).output.match(/\b19\.\d+\.\d+(?:\.\d+)?\b/)?.[0];
    if (!tools.msvc) throw new Error("无法核实当前 MSVC 编译器版本");
    Object.assign(tools, { vcTools: process.env.VCToolsVersion, visualStudio: process.env.VisualStudioVersion,
      windowsSdk: process.env.WindowsSDKVersion.replace(/[\\/]+$/, "") });
  }
  tools.npm = (await npm("记录 npm 版本", ["--version"])).output.trim();
  await npm("安装锁文件依赖", ["ci"]);
  tools.tauri = (await npm("记录 Tauri CLI 版本", ["exec", "--no", "--", "tauri", "--version"])).output.trim();
  await npm("校验并准备主机固定版本 sidecar", ["run", "vendor"]);
  await npm("运行主机连接器测试及 Renderer 构建", ["test"]);
  const releaseArgs = ["test", "--locked", "--manifest-path", "src-tauri/Cargo.toml",
    "--release", "--features", "tauri/custom-protocol", "--lib"];
  const testArgs = [releaseTest, "--", "--ignored", "--exact", "--nocapture"];
  if (cross) {
    checkReleaseTest(await run("Mac 主机真实内嵌资源测试", "cargo", [...releaseArgs, ...testArgs]));
    env.CONNECTOR_BUILD_PLATFORM = "win32-x64";
    await npm("校验并准备 Windows 固定版本 sidecar", ["run", "vendor"]);
  }
  const windowsCargo = cross ? "cargo-xwin" : "cargo.exe";
  checkRejectedRelease(await run("Windows 目标错误构建：必须因缺少资源协议失败", windowsCargo,
    ["build", "--locked", "--manifest-path", "src-tauri/Cargo.toml", "--target", target, "--release"], true));

  // tauri build 自动启用 custom-protocol；交叉编译仍使用该正式入口。
  await npm("正式生成本次 NSIS 测试安装包", cross ?
    ["exec", "--no", "--", "tauri", "build", "--runner", "cargo-xwin", "--target", target, "--bundles", "nsis", "--", "--locked"] :
    ["run", "dist:win"]);
  const renderer = rendererManifest(join(root, "dist/renderer"));
  let resourceTestBinary;
  if (cross) {
    resourceTestBinary = windowsTestBinary((await run("生成 Windows 资源测试程序（待实机执行）", windowsCargo,
      [...releaseArgs, "--target", target, "--no-run", "--message-format=json-render-diagnostics"])).output);
  } else {
    checkReleaseTest(await run("Windows 真实内嵌资源测试", windowsCargo,
      [...releaseArgs, "--target", target, ...testArgs]));
  }
  if (renderer.sha256 !== rendererManifest(join(root, "dist/renderer")).sha256) {
    throw new Error("资源测试期间 Renderer 发生变化，必须重新构建");
  }

  const release = join(env.CARGO_TARGET_DIR, target, "release");
  const builtInstaller = onlyInstaller(join(release, "bundle/nsis"));
  const installedFiles = ["tugantry-connector.exe", "frpc.exe", "agent-browser.exe"].map((name) => {
    const content = readFileSync(join(release, name));
    return { name, ...(name === "tugantry-connector.exe" ? nsisInstalledProgram(content) :
      { bytes: content.length, sha256: sha256(content) }) };
  });
  for (const name of ["frpc", "agent-browser"]) {
    const vetted = sha256(readFileSync(join(root, "src-tauri/binaries", `${name}-${target}.exe`)));
    if (vetted !== installedFiles.find((file) => file.name === `${name}.exe`).sha256) {
      throw new Error(`${name} 构建输出与经过校验的 sidecar 不一致`);
    }
  }
  let mainProgram = join(release, "tugantry-connector.exe");
  let unpackedFiles;
  if (cross) {
    const unpacked = join(work, "unpacked");
    await run("解包本次最终 NSIS 安装程序", "7zz", ["x", builtInstaller, `-o${unpacked}`, "-y"]);
    unpackedFiles = checkUnpackedFiles(unpacked, installedFiles);
    mainProgram = join(unpacked, unpackedFiles.find((file) => file.name === "tugantry-connector.exe").archivePath);
  }
  const staticAssets = verifyWindowsAssets(mainProgram, join(release, "build"), join(root, "dist/renderer"));
  checkSource(commit);
  checkVersions(root);
  const installer = { name: `connector-${version}-windows10-x64-setup.exe`, sha256: sha256(readFileSync(builtInstaller)) };
  const verification = resourceTestBinary ? { path: "verification/connector-resource-test.exe",
    sha256: sha256(readFileSync(resourceTestBinary)), bytes: readFileSync(resourceTestBinary).length,
    rendererDirectory: "verification/renderer", testName: releaseTest, status: "待 Windows 实机执行" } : undefined;
  const manifest = {
    schemaVersion: 1, version, target, sourceCommit: commit, sourceClean: true,
    classification: "内部未签名测试版", buildStatus: "构建完成", acceptanceStatus: "待验收",
    buildMode: cross ? "macos-cross" : "windows-native", builtAt: new Date().toISOString(), tools,
    buildEnvironment: { CONNECTOR_BUILD_PLATFORM: env.CONNECTOR_BUILD_PLATFORM,
      RUSTUP_TOOLCHAIN: env.RUSTUP_TOOLCHAIN, CARGO_TARGET_DIR: "本次独立目录/target",
      STATIC_VCRUNTIME: env.STATIC_VCRUNTIME,
      ...(cross ? { XWIN_VERSION: env.XWIN_VERSION, XWIN_ARCH: env.XWIN_ARCH, XWIN_VARIANT: env.XWIN_VARIANT,
        XWIN_CROSS_COMPILER: env.XWIN_CROSS_COMPILER, XWIN_SDK_VERSION: env.XWIN_SDK_VERSION } : {}) },
    commands, renderer, installedFiles, installer, staticAssets, unpackedFiles, verification,
  };

  pending = join(work, "delivery.pending");
  mkdirSync(pending);
  copyFileSync(builtInstaller, join(pending, installer.name));
  if (sha256(readFileSync(join(pending, installer.name))) !== installer.sha256) throw new Error("安装包复制摘要不一致");
  writeFileSync(join(pending, `${installer.name}.sha256`), `${installer.sha256}  ${installer.name}\n`);
  if (verification) {
    mkdirSync(join(pending, "verification"));
    copyFileSync(resourceTestBinary, join(pending, verification.path));
    cpSync(join(root, "dist/renderer"), join(pending, verification.rendererDirectory), { recursive: true });
    if (sha256(readFileSync(join(pending, verification.path))) !== verification.sha256 ||
        rendererManifest(join(pending, verification.rendererDirectory)).sha256 !== renderer.sha256) {
      throw new Error("资源验证程序或样本复制摘要不一致");
    }
  }
  cpSync(logs, join(pending, "logs"), { recursive: true });
  copyFileSync(join(root, "scripts/verify-windows-install.ps1"), join(pending, "verify-windows-install.ps1"));
  copyFileSync(join(root, "docs/windows-acceptance.md"), join(pending, "验收记录.md"));
  writeFileSync(join(pending, "build-manifest.json"), `${JSON.stringify(manifest, null, 2)}\n`);
  const delivery = join(work, "delivery");
  renameSync(pending, delivery);
  process.stdout.write(`\n构建完成、待验收：${delivery}\n安装包 SHA-256：${installer.sha256}\n`);
}

main().catch((error) => {
  if (pending && existsSync(pending)) rmSync(pending, { recursive: true, force: true });
  process.stderr.write(`\nWindows 测试包构建失败：${error.message}\n${work ? `本次日志：${join(work, "logs")}\n` : ""}`);
  process.exitCode = 1;
});
