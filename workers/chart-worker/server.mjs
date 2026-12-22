#!/usr/bin/env node
import { spawn } from "node:child_process";
import {
  createWorkerHttpServer,
  fault,
  installShutdownHandlers,
  readBinaryBody,
  sendJson,
} from "../worker-lib/http-server.mjs";

const port = Number(process.env.PORT || 8802);
const token = process.env.CHART_WORKER_TOKEN || "";
const renderer = process.env.CHART_RENDERER || new URL("./render.mjs", import.meta.url).pathname;
const maxInput = 2 * 1024 * 1024;
const maxOutput = 10 * 1024 * 1024;
let active = 0;
const children = new Set();
if (token.length < 32) throw new Error("CHART_WORKER_TOKEN must contain at least 32 characters");

const server = createWorkerHttpServer({
  token,
  defaultErrorStatus: 422,
  defaultErrorCode: "render_failed",
  onRequest: async (req, res, target) => {
    if (req.method !== "POST" || target.pathname !== "/v1/render") {
      return sendJson(res, 404, { error: "not_found" });
    }
    if (active >= 2) return sendJson(res, 429, { error: "worker_busy" });
    active += 1;
    try {
      const body = await readBinaryBody(req, { maxBytes: maxInput, allowEmpty: false });
      const output = await execute(body);
      res.writeHead(200, { "content-type": "application/json", "content-length": output.length });
      res.end(output);
    } finally {
      active -= 1;
    }
  },
});
server.listen(port, "0.0.0.0");
installShutdownHandlers(server, () => {
  for (const child of children) child.kill("SIGTERM");
});

function execute(body) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [renderer], {
      cwd: "/tmp",
      env: { PATH: process.env.PATH || "/usr/local/bin:/usr/bin:/bin", HOME: "/tmp" },
      stdio: ["pipe", "pipe", "ignore"],
    });
    children.add(child);
    const chunks = []; let size = 0; let timedOut = false;
    const timer = setTimeout(() => { timedOut = true; child.kill("SIGKILL"); }, 20_000);
    child.stdout.on("data", (chunk) => {
      size += chunk.length;
      if (size > maxOutput) child.kill("SIGKILL");
      else chunks.push(chunk);
    });
    child.on("error", reject);
    child.on("close", (code) => {
      clearTimeout(timer); children.delete(child);
      if (timedOut) reject(fault(504, "render_timeout"));
      else if (size > maxOutput) reject(fault(413, "output_too_large"));
      else if (code !== 0) reject(fault(422, "render_failed"));
      else resolve(Buffer.concat(chunks, size));
    });
    child.stdin.end(body);
  });
}
