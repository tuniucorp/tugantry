import { execFile } from "node:child_process";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const execute = promisify(execFile);
const publisher = fileURLToPath(new URL("./project-files-cli.mjs", import.meta.url));

// Use the same ownership, hidden-file and symlink checks as explicit publishing.
// Return one declaration so live events and history both retain every file.
export async function publishBrowserArtifacts(files, options = {}) {
  const artifacts = [];
  for (const file of files) {
    const { stdout } = await execute(process.execPath, [publisher, "publish", file], {
      env: {
        TUGANTRY_PROJECT_ID: process.env.TUGANTRY_PROJECT_ID,
        TUGANTRY_TASK_ID: process.env.TUGANTRY_TASK_ID,
        TUGANTRY_PROJECT_ROOT: process.env.TUGANTRY_PROJECT_ROOT,
        TUGANTRY_TASK_WORKDIR: process.env.TUGANTRY_TASK_WORKDIR,
        TUGANTRY_FILE_PUBLISH_PORT: process.env.TUGANTRY_FILE_PUBLISH_PORT,
        TUGANTRY_FILE_CALL_ID: process.env.TUGANTRY_FILE_CALL_ID,
        TUGANTRY_RUN_ID: process.env.TUGANTRY_RUN_ID,
        CODEX_THREAD_ID: process.env.CODEX_THREAD_ID,
        CODEX_TOOL_CALL_ID: process.env.CODEX_TOOL_CALL_ID,
      },
      ...options, maxBuffer: 65536,
    });
    artifacts.push(...JSON.parse(stdout).artifacts);
  }
  return artifacts;
}
