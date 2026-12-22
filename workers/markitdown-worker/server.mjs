#!/usr/bin/env node
import { spawn } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import {
  createWorkerHttpServer,
  fault,
  installShutdownHandlers,
  readBinaryBody,
  sendJson,
} from "../worker-lib/http-server.mjs";

const port = Number(process.env.PORT || 8794);
const token = process.env.MARKITDOWN_WORKER_TOKEN || "";
const python = process.env.MARKITDOWN_PYTHON || "/opt/tugantry/markitdown/.venv/bin/python";
const wrapper = process.env.MARKITDOWN_WRAPPER || "/opt/tugantry/markitdown/markitdown-wrapper.py";
const maxInput = 100 * 1024 * 1024;
const maxOutput = 16 * 1024 * 1024;
let active = false;
let activeChild = null;
if (token.length < 32) throw new Error("MARKITDOWN_WORKER_TOKEN must contain at least 32 characters");

const server = createWorkerHttpServer({
  token,
  defaultErrorStatus: 500,
  defaultErrorCode: "conversion_failed",
  onRequest: async (req, res, target) => {
    if (req.method !== "POST" || target.pathname !== "/v1/convert") {
      return sendJson(res, 404, { error: "not_found" });
    }
    if (active) return sendJson(res, 429, { error: "worker_busy" });
    active = true;
    try {
      const extension = String(req.headers["x-tugantry-input-extension"] || "").toLowerCase();
      if (!/^\.[a-z0-9]{1,8}$/.test(extension)) return sendJson(res, 400, { error: "invalid_request" });
      const input = await readBinaryBody(req, { maxBytes: maxInput, allowEmpty: false });
      const dir = await mkdtemp(join(tmpdir(), "tugantry-markitdown-"));
      try {
        const path = join(dir, `input${extension}`);
        await writeFile(path, input, { mode: 0o600 });
        const output = await execute(path, dir);
        res.writeHead(200, { "content-type": "text/markdown; charset=utf-8", "content-length": output.length });
        res.end(output);
      } finally {
        await rm(dir, { recursive: true, force: true });
      }
    } finally {
      active = false;
    }
  },
});
server.listen(port, "0.0.0.0");
installShutdownHandlers(server, () => {
  activeChild?.kill("SIGTERM");
});

function execute(path, root) {
  return new Promise((resolve, reject) => {
    const child = spawn(python, [wrapper, path], {
      env: { PATH: "/usr/bin:/bin", HOME: root, TUGANTRY_MARKITDOWN_ROOT: root },
      stdio: ["ignore", "pipe", "ignore"],
    });
    activeChild = child;
    const chunks = []; let size = 0;
    const timer = setTimeout(() => child.kill("SIGKILL"), 120_000);
    child.stdout.on("data", (chunk) => {
      size += chunk.length;
      if (size > maxOutput) child.kill("SIGKILL");
      else chunks.push(chunk);
    });
    child.on("error", reject);
    child.on("close", (code) => {
      activeChild = null;
      clearTimeout(timer);
      if (size > maxOutput) reject(fault(413, "output_too_large"));
      else if (code !== 0) reject(fault(422, "conversion_failed"));
      else resolve(Buffer.concat(chunks, size));
    });
  });
}
