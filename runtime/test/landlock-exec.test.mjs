import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { access, mkdtemp, mkdir, readFile, rm, symlink, writeFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";
import test from "node:test";

const execFileAsync = promisify(execFile);
const helper = process.env.TUGANTRY_LANDLOCK_EXEC || "/usr/local/libexec/tugantry-landlock-exec";

async function requireLandlock(t) {
  try {
    await access(helper);
    await execFileAsync(helper, ["--check"]);
  } catch (error) {
    t.skip(`Landlock helper or kernel support unavailable: ${error.code || error.message}`);
    return false;
  }
  return true;
}

async function sandboxExec(cwd, safeHome, command) {
  return execFileAsync(helper, [
    "--cwd", cwd,
    "--rw", safeHome,
    "--",
    "/bin/bash", "-lc", command,
  ], {
    env: {
      ...process.env,
      HOME: safeHome,
      TMPDIR: join(safeHome, "tmp"),
    },
  });
}

test("Landlock collaborator shell confines filesystem access but keeps network access", async (t) => {
  if (!await requireLandlock(t)) return;

  const root = await mkdtemp(join(tmpdir(), "tugantry-landlock-"));
  const task = join(root, "task");
  const sibling = join(root, "other-task");
  const safeHome = join(root, "safe-home");
  await Promise.all([
    mkdir(task),
    mkdir(sibling),
    mkdir(join(safeHome, "tmp"), { recursive: true }),
  ]);
  await writeFile(join(sibling, "secret.txt"), "owner-only\n");
  await symlink(join(sibling, "secret.txt"), join(task, "escape-link"));

  const server = createServer((_request, response) => {
    response.writeHead(200, { "content-type": "text/plain" });
    response.end("network-ok");
  });
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });

  try {
    await sandboxExec(task, safeHome, "printf task-ok > result.txt; printf temp-ok > \"$TMPDIR/result.txt\"");
    assert.equal(await readFile(join(task, "result.txt"), "utf8"), "task-ok");

    for (const command of [
      "cat ../other-task/secret.txt",
      "cat escape-link",
      "cat /proc/self/environ",
      `/usr/local/bin/python3 -c "open('${join(sibling, "secret.txt")}').read()"`,
    ]) {
      await assert.rejects(sandboxExec(task, safeHome, command));
    }

    const address = server.address();
    const { stdout } = await sandboxExec(
      task,
      safeHome,
      `/usr/local/bin/python3 -c "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:${address.port}').read().decode())"`,
    );
    assert.equal(stdout.trim(), "network-ok");
  } finally {
    await new Promise((resolve) => server.close(resolve));
    await rm(root, { recursive: true, force: true });
  }
});
