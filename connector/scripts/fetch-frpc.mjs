import { createHash } from "node:crypto";
import { chmod, mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";

import { selectedPlatform } from "./platforms.mjs";
const platform = selectedPlatform();

const version = "0.71.0";
const base = (process.env.FRP_DOWNLOAD_BASE || `https://github.com/fatedier/frp/releases/download/v${version}`).replace(/\/+$/, "");
const root = new URL("../vendor/frp/", import.meta.url);
const tauriRoot = new URL("../src-tauri/binaries/", import.meta.url);

async function download(url) {
  const result = spawnSync("curl", [
    "-fsSL", "--retry", "3", "--retry-all-errors", "--connect-timeout", "30", "--max-time", "180",
    "--user-agent", "TuGantry-Connector-Build/0.4.4", url,
  ], { maxBuffer: 100 * 1024 * 1024 });
  if (result.status !== 0) throw new Error(`download failed (${result.status ?? "signal"})`);
  return result.stdout;
}

const checksumText = (await download(`${base}/frp_sha256_checksums.txt`)).toString("utf8");
{
  const arch = platform.arch;
  const archive = `frp_${version}_${platform.os}_${arch}.${platform.os === "windows" ? "zip" : "tar.gz"}`;
  const match = checksumText.match(new RegExp(`^([a-f0-9]{64})\\s+${archive.replaceAll(".", "\\.")}$`, "m"));
  if (!match) throw new Error(`official checksum missing for ${archive}`);
  const content = await download(`${base}/${archive}`);
  const actual = createHash("sha256").update(content).digest("hex");
  if (actual !== match[1]) throw new Error(`checksum mismatch for ${archive}`);

  const work = join(tmpdir(), `tugantry-frpc-${process.pid}-${arch}`);
  await rm(work, { recursive: true, force: true });
  await mkdir(work, { recursive: true });
  const archivePath = join(work, archive);
  await writeFile(archivePath, content, { mode: 0o600 });
  const extracted = spawnSync("tar", ["-xf", archivePath, "-C", work], { stdio: "pipe" });
  if (extracted.status !== 0) throw new Error(`cannot extract ${archive}`);
  const extractedDir = join(work, `frp_${version}_${platform.os}_${arch}`);
  const expectedLicense = (await readFile(new URL("../resources/frp.LICENSE", import.meta.url), "utf8")).replace(/\r\n/g, "\n");
  const archiveLicense = (await readFile(join(extractedDir, "LICENSE"), "utf8")).replace(/\r\n/g, "\n");
  if (expectedLicense !== archiveLicense) throw new Error("frp LICENSE does not match vendored resource");
  const source = join(extractedDir, `frpc${platform.extension}`);
  const binary = await readFile(source);
  const targetDir = new URL(`./${platform.key}/`, root);
  await mkdir(targetDir, { recursive: true });
  const target = new URL(`frpc${platform.extension}`, targetDir);
  await writeFile(target, binary, { mode: 0o755 });
  await chmod(target, 0o755);
  await mkdir(tauriRoot, { recursive: true });
  const sidecar = new URL(`frpc-${platform.triple}${platform.extension}`, tauriRoot);
  await writeFile(sidecar, binary, { mode: 0o755 });
  await chmod(sidecar, 0o755);
  await rm(work, { recursive: true, force: true });
  process.stdout.write(`vendored ${archive}\n`);
}
