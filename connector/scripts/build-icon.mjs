import { mkdir, rm } from "node:fs/promises";
import { spawnSync } from "node:child_process";

if (process.platform !== "darwin") {
  process.stdout.write("icon build skipped outside macOS\n");
  process.exit(0);
}

const root = new URL("../", import.meta.url);
const output = new URL(".build/", root);
const iconset = new URL("TuGantryConnector.iconset/", output);
const source = new URL("assets/tugantry-connector-app-icon.png", root);
const master = new URL("icon-1024.png", output);

function run(command, args) {
  const result = spawnSync(command, args, { stdio: "pipe" });
  if (result.status !== 0) throw new Error(`${command} failed (${result.status ?? "signal"})`);
}

await rm(iconset, { recursive: true, force: true });
await mkdir(iconset, { recursive: true });
run("sips", ["-s", "format", "png", source.pathname, "--out", master.pathname]);

for (const size of [16, 32, 128, 256, 512]) {
  run("sips", ["-z", String(size), String(size), master.pathname, "--out", new URL(`icon_${size}x${size}.png`, iconset).pathname]);
  run("sips", ["-z", String(size * 2), String(size * 2), master.pathname, "--out", new URL(`icon_${size}x${size}@2x.png`, iconset).pathname]);
}
run("iconutil", ["-c", "icns", iconset.pathname, "-o", new URL("TuGantryConnector.icns", output).pathname]);
await rm(iconset, { recursive: true, force: true });
await rm(master, { force: true });
