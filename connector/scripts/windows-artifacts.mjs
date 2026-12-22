import { readFileSync, readdirSync } from "node:fs";
import { basename, extname, join } from "node:path";
import { brotliDecompressSync } from "node:zlib";
import { rendererManifest, sha256 } from "./release-checks.mjs";

function filesUnder(root, prefix = "") {
  return readdirSync(root, { withFileTypes: true }).flatMap((entry) => {
    const name = `${prefix}${entry.name}`;
    const path = join(root, entry.name);
    if (entry.isDirectory()) return filesUnder(path, `${name}/`);
    if (!entry.isFile()) throw new Error(`构建产物中不允许链接或特殊文件: ${name}`);
    return [{ name, path }];
  });
}

export function windowsTestBinary(output) {
  const paths = [];
  for (const line of output.split(/\r?\n/)) {
    if (!line.startsWith("{")) continue;
    let item;
    try { item = JSON.parse(line); } catch { continue; }
    if (item.reason === "compiler-artifact" && item.target?.name === "tugantry_connector_lib" &&
        item.profile?.test && typeof item.executable === "string" && item.executable.endsWith(".exe")) {
      paths.push(item.executable);
    }
  }
  if (paths.length !== 1) throw new Error("必须实际生成唯一的 Windows 资源测试 EXE");
  return paths[0];
}

function htmlReferences(html) {
  const references = [];
  for (const tag of html.matchAll(/<(script|link)\b([^>]*)>/gi)) {
    const attrs = Object.fromEntries([...tag[2].matchAll(/([\w:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')/g)]
      .map((attr) => [attr[1].toLowerCase(), attr[2] ?? attr[3]]));
    if (tag[1].toLowerCase() === "script" && attrs.src) references.push(["script", attrs.src]);
    if (tag[1].toLowerCase() === "link" && ["stylesheet", "modulepreload"].includes(attrs.rel)) {
      references.push([attrs.rel, attrs.href]);
    }
  }
  return references.sort((a, b) => JSON.stringify(a).localeCompare(JSON.stringify(b), "en"));
}

function htmlMatches(source, embedded) {
  const mount = /<[a-z][a-z0-9:-]*\b[^>]*\bid\s*=\s*["']app["']/i;
  const refs = htmlReferences(source);
  return mount.test(source) && mount.test(embedded) &&
    refs.some(([kind]) => kind === "script") && refs.some(([kind]) => kind === "stylesheet") &&
    JSON.stringify(refs) === JSON.stringify(htmlReferences(embedded));
}

export function verifyWindowsAssets(executable, buildDirectory, rendererDirectory) {
  const binary = readFileSync(executable);
  const pe = binary.length >= 64 ? binary.readUInt32LE(60) : 0;
  if (pe < 64 || pe + 26 > binary.length || binary.readUInt32LE(pe) !== 0x4550 ||
      binary.readUInt16LE(pe + 4) !== 0x8664 || binary.readUInt16LE(pe + 24) !== 0x20b) {
    throw new Error("主程序必须为有效的 Windows x64 PE32+ 程序");
  }
  const cache = filesUnder(buildDirectory).filter((file) => file.name.includes("/tauri-codegen-assets/"))
    .map((file) => {
      const compressed = readFileSync(file.path);
      return { compressed, extension: extname(file.path),
        content: brotliDecompressSync(compressed, { maxOutputLength: 32 * 1024 * 1024 }) };
    });
  const renderer = rendererManifest(rendererDirectory);
  const resources = renderer.files.map((file) => {
    const key = `/${file.path}`;
    if (!binary.includes(Buffer.from(key))) throw new Error(`Windows EXE 缺少资源键: ${key}`);
    const source = readFileSync(join(rendererDirectory, file.path));
    const embedded = cache.find((entry) => entry.extension === extname(file.path) &&
      (file.path.endsWith(".html") ? htmlMatches(source.toString("utf8"), entry.content.toString("utf8")) :
        source.equals(entry.content)) && binary.includes(entry.compressed));
    if (!embedded) throw new Error(`Windows EXE 未嵌入本次资源内容: ${key}`);
    return { path: file.path, sourceSha256: file.sha256,
      embeddedSha256: sha256(embedded.content), compressedSha256: sha256(embedded.compressed),
      compressedBytes: embedded.compressed.length };
  });
  // 此处只证明最终 PE 包含本次资源数据；实际 Context 读取和 WebView 仍在 Windows 验收。
  return { method: "PE 内嵌 Brotli 内容与本次 Renderer 比对", status: "通过", resources };
}

export function checkUnpackedFiles(directory, expected) {
  if (expected.length !== 3 || new Set(expected.map((file) => file.name)).size !== 3) {
    throw new Error("解包核对必须包含主程序及两个 sidecar");
  }
  const files = filesUnder(directory);
  return expected.map((file) => {
    const matches = files.filter((item) => basename(item.path) === file.name);
    if (matches.length !== 1) throw new Error(`解包后必须恰好存在一个 ${file.name}`);
    const content = readFileSync(matches[0].path);
    if (content.length !== file.bytes || sha256(content) !== file.sha256) {
      throw new Error(`安装包内的 ${file.name} 与本次构建输出不一致`);
    }
    return { ...file, archivePath: matches[0].name };
  });
}

export function nsisInstalledProgram(content) {
  const original = Buffer.from("__TAURI_BUNDLE_TYPE_VAR_UNK");
  const packaged = Buffer.from("__TAURI_BUNDLE_TYPE_VAR_NSS");
  const offset = content.indexOf(original);
  if (offset === -1 || content.indexOf(original, offset + original.length) !== -1) {
    throw new Error("编译程序必须包含唯一的 Tauri 原始包类型标志");
  }
  // Tauri bundler 写入 NSS 后打包，再恢复编译目录的 UNK。只计算这项官方变换的预期摘要，
  // 不修改程序或安装包；解包结果必须逐字节等价，其他差异仍拒绝。
  const installed = Buffer.from(content);
  packaged.copy(installed, offset);
  return { bytes: installed.length, sha256: sha256(installed), buildOutputSha256: sha256(content),
    packagingTransform: { marker: "__TAURI_BUNDLE_TYPE_VAR_", from: "UNK", to: "NSS", offset } };
}
