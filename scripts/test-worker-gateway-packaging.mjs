import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { posix as path } from "node:path";

const WORKER_DOCKERFILES = [
  "workers/chart-worker/Dockerfile",
  "workers/chart-worker/Dockerfile.local",
  "workers/dreamina-adapter/Dockerfile",
  "workers/dreamina-adapter/Dockerfile.local",
  "workers/gcx-worker/Dockerfile",
  "workers/gcx-worker/Dockerfile.local",
  "workers/markitdown-worker/Dockerfile",
  "workers/markitdown-worker/Dockerfile.local",
  "workers/media-worker/Dockerfile",
  "workers/media-worker/Dockerfile.local",
  "workers/ocr-adapter/Dockerfile",
  "workers/ocr-adapter/Dockerfile.local",
  "workers/qichacha-worker/Dockerfile",
  "workers/qichacha-worker/Dockerfile.local",
  "workers/video-index-worker/Dockerfile",
  "workers/video-index-worker/Dockerfile.local",
  "workers/wecom-worker/Dockerfile",
  "workers/xiaohongshu-worker/Dockerfile",
  "workers/xiaohongshu-worker/Dockerfile.local",
];

// Explicit COPY lists can omit a new relative dependency even though local
// module tests pass. Verify the module closure at the deployed image path.
function copiedFiles(dockerfile) {
  const text = readFileSync(dockerfile, "utf8");
  const files = new Map();
  let workdir = "/";
  for (const rawLine of text.split("\n")) {
    const line = rawLine.trim();
    if (line.startsWith("WORKDIR ")) {
      const next = line.slice(8).trim();
      workdir = next.startsWith("/") ? path.normalize(next) : path.resolve(workdir, next);
      continue;
    }
    if (!line.startsWith("COPY ") || line.startsWith("COPY --") || line.startsWith("COPY [")) {
      continue;
    }
    const args = line.slice(5).trim().split(/\s+/);
    const rawDest = args.pop();
    const isDirDest = rawDest.endsWith("/");
    const resolvedDest = rawDest.startsWith("/") ? path.normalize(rawDest) : path.resolve(workdir, rawDest);
    for (const source of args) {
      if (!source.endsWith(".mjs")) continue;
      const destPath = isDirDest ? path.join(resolvedDest, source.split("/").at(-1)) : resolvedDest;
      files.set(destPath, source);
    }
  }
  return files;
}

for (const dockerfile of WORKER_DOCKERFILES) {
  test(`${dockerfile} includes relative JS dependencies`, () => {
    const files = copiedFiles(dockerfile);
    assert.ok(files.size > 0);
    for (const [dest, source] of files) {
      const code = readFileSync(source, "utf8");
      for (const m of code.matchAll(/(?:from\s+|import\s*)["'](\.\.?\/[^"']+\.mjs)["']/g)) {
        const expected = new URL(m[1], `file://${dest}`).pathname;
        assert.ok(files.has(expected), `${source} requires ${expected}, missing from ${dockerfile}`);
      }
    }
  });
}
