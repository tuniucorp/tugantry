import { createHash } from "node:crypto";
import { createReadStream } from "node:fs";
import { lstat, readdir, readlink, realpath } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { inspectRestoredNavigation, RestoreCheckError } from "./restore-check.mjs";

// Maintenance-only, never registered as an employee tool. These roots contain
// user files, task workspaces and sessions; mutable platform caches/auth and the
// physical navigation DB are excluded (navigation is compared logically).
const roots = ["projects", "shared-workbenches", ".agents/skills", ".tugantry/projects", ".tugantry/pi/sessions", ".tugantry/codex", ".tugantry/codex-openai"];

export async function inspectRestoreFiles(workspace) {
  const root = await realpath(workspace);
  const digest = createHash("sha256");
  let files = 0, bytes = 0;
  const observed = [];
  async function visit(relative, optional = false) {
    const path = join(root, relative);
    let before;
    try { before = await lstat(path); } catch (error) {
      if (error.code === "ENOENT" && optional) { observed.push([path, null]); return; }
      throw new RestoreCheckError(error.code === "ENOENT" ? "restore_inventory_changed" : "restore_inventory_unavailable");
    }
    observed.push([path, before]);
    if (await realpath(dirname(path)) !== resolve(dirname(path))) throw new RestoreCheckError("restore_inventory_invalid_path");
    if (before.isSymbolicLink()) {
      digest.update(JSON.stringify(["symlink", relative, await readlink(path)]) + "\n");
      files++;
    } else if (before.isDirectory()) {
      // Reject symlinked ancestors as well; never follow a path outside the PVC.
      if (await realpath(path) !== resolve(path)) throw new RestoreCheckError("restore_inventory_invalid_path");
      digest.update(JSON.stringify(["directory", relative]) + "\n");
      const names = await readdir(path, { encoding: "buffer" });
      if (names.some((name) => !Buffer.from(name.toString("utf8")).equals(name))) throw new RestoreCheckError("restore_inventory_invalid_path");
      for (const entry of names.map((name) => name.toString("utf8")).sort()) await visit(join(relative, entry));
    } else if (before.isFile()) {
      if (await realpath(path) !== resolve(path)) throw new RestoreCheckError("restore_inventory_invalid_path");
      const fileDigest = createHash("sha256");
      for await (const chunk of createReadStream(path)) fileDigest.update(chunk);
      const after = await lstat(path);
      if (["ino", "dev", "size", "mtimeMs", "ctimeMs"].some((key) => before[key] !== after[key])) throw new RestoreCheckError("restore_inventory_changed");
      digest.update(JSON.stringify(["file", relative, before.size, fileDigest.digest("hex")]) + "\n");
      files++; bytes += before.size;
    } else { throw new RestoreCheckError("restore_inventory_invalid_file"); }
  }
  for (const relative of roots) await visit(relative, true);
  for (const [path, before] of observed) {
    const after = await lstat(path).catch((error) => { if (error.code === "ENOENT") return null; throw error; });
    if (before === null && after === null) continue;
    if (!before || !after || ["ino", "dev", "size", "mtimeMs", "ctimeMs"].some((key) => before[key] !== after[key])) throw new RestoreCheckError("restore_inventory_changed");
  }
  return { version: 1, digest: digest.digest("hex"), files, bytes };
}

export async function inspectRecoveryWorkspace(workspace) {
  return { version: 1, navigation: await inspectRestoredNavigation(workspace), files: await inspectRestoreFiles(workspace) };
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  if (process.argv.length !== 4 || process.argv[2] !== "--workspace") {
    process.stderr.write("usage: node restore-inspect.mjs --workspace <read-only-mount>\n");
    process.exitCode = 2;
  } else {
    try { process.stdout.write(JSON.stringify(await inspectRecoveryWorkspace(process.argv[3])) + "\n"); }
    catch (error) { process.stderr.write(JSON.stringify({ error: error instanceof RestoreCheckError ? error.code : "restore_inspection_failed" }) + "\n"); process.exitCode = 1; }
  }
}
