/**
 * Example isolated HTTP ToolWorker for TuGantry declarative plugins.
 *
 * Implements:
 *   GET  /healthz     — container/pod liveness & readiness probe
 *   GET  /v1/status   — reports whether env-level fallback credentials are present
 *   POST /v1/execute  — executes bounded ticket subcommands using Backend-verified identity & credentials
 */
import crypto from "node:crypto";
import http from "node:http";

const MAX_BODY_BYTES = 64 * 1024;
const ALLOWED_PRIORITIES = new Set(["p1", "p2", "p3"]);

function constantTimeEquals(expected, actual) {
  if (typeof expected !== "string" || typeof actual !== "string" || expected.length === 0) {
    return false;
  }
  const left = crypto.createHash("sha256").update(expected, "utf8").digest();
  const right = crypto.createHash("sha256").update(actual, "utf8").digest();
  return crypto.timingSafeEqual(left, right);
}

function sendJson(res, status, payload) {
  const body = JSON.stringify(payload);
  res.writeHead(status, {
    "Content-Type": "application/json; charset=utf-8",
    "Content-Length": Buffer.byteLength(body),
  });
  res.end(body);
}

function readJsonBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let total = 0;
    req.on("data", (chunk) => {
      total += chunk.length;
      if (total > MAX_BODY_BYTES) {
        req.destroy();
        reject(Object.assign(new Error("request_too_large"), { status: 413 }));
        return;
      }
      chunks.push(chunk);
    });
    req.on("end", () => {
      try {
        const parsed = JSON.parse(Buffer.concat(chunks).toString("utf8") || "{}");
        resolve(parsed && typeof parsed === "object" ? parsed : {});
      } catch {
        reject(Object.assign(new Error("invalid_json"), { status: 400 }));
      }
    });
    req.on("error", (err) => reject(err));
  });
}

function parsePluginCredentials(req, env) {
  const raw = req.headers["x-tugantry-plugin-credentials"];
  if (typeof raw === "string" && raw.trim()) {
    try {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === "object") {
        return {
          apiToken: String(parsed.apiToken || "").trim(),
          endpoint: String(parsed.endpoint || env.ACME_TICKET_ENDPOINT || "https://tickets.example.invalid").trim(),
        };
      }
    } catch {
      return { apiToken: "", endpoint: "" };
    }
  }
  const fallback = String(env.ACME_TICKET_DEFAULT_TOKEN || "").trim();
  const upstream = String(req.headers["x-tugantry-upstream-credential"] || "").trim();
  return {
    apiToken: upstream || fallback,
    endpoint: String(env.ACME_TICKET_ENDPOINT || "https://tickets.example.invalid").trim(),
  };
}

function runCommand(argv, context, store) {
  if (!Array.isArray(argv) || argv.length === 0) {
    return { exitCode: 2, stdout: "", stderr: "usage: ticket <list|get|create> [args...]\n" };
  }
  const [subcommand, ...rest] = argv.map((v) => String(v));

  if (subcommand === "list") {
    let statusFilter = "";
    for (let i = 0; i < rest.length; i += 1) {
      if (rest[i] === "--status" && rest[i + 1]) {
        statusFilter = rest[i + 1];
        i += 1;
      }
    }
    const items = store.filter((item) => !statusFilter || item.status === statusFilter);
    return {
      exitCode: 0,
      stdout: JSON.stringify({
        endpoint: context.endpoint,
        actor: context.actor,
        delegatedAuthPresent: context.hasDelegatedToken,
        tickets: items,
      }, null, 2),
      stderr: "",
    };
  }

  if (subcommand === "get") {
    const id = String(rest[0] || "").trim();
    if (!id) {
      return { exitCode: 2, stdout: "", stderr: "ticket get requires <ticket-id>\n" };
    }
    const found = store.find((item) => item.id === id);
    if (!found) {
      return { exitCode: 1, stdout: "", stderr: `ticket not found: ${id}\n` };
    }
    return { exitCode: 0, stdout: JSON.stringify(found, null, 2), stderr: "" };
  }

  if (subcommand === "create") {
    let priority = "p2";
    const titleParts = [];
    for (let i = 0; i < rest.length; i += 1) {
      if (rest[i] === "--priority" && rest[i + 1]) {
        priority = rest[i + 1].toLowerCase();
        i += 1;
      } else {
        titleParts.push(rest[i]);
      }
    }
    const title = titleParts.join(" ").trim();
    if (!title) {
      return { exitCode: 2, stdout: "", stderr: "ticket create requires <title>\n" };
    }
    if (!ALLOWED_PRIORITIES.has(priority)) {
      return { exitCode: 2, stdout: "", stderr: "invalid priority; expected p1, p2, or p3\n" };
    }
    const created = {
      id: `ACME-${100 + store.length + 1}`,
      title,
      priority,
      status: "open",
      createdBy: context.actor || context.principal || "unknown",
    };
    store.push(created);
    return { exitCode: 0, stdout: JSON.stringify({ created }, null, 2), stderr: "" };
  }

  return { exitCode: 2, stdout: "", stderr: `unsupported subcommand: ${subcommand}\n` };
}

export function createWorkerServer(env = process.env) {
  const workerToken = String(env.ACME_TICKET_WORKER_TOKEN || "").trim();
  const store = [
    { id: "ACME-101", title: "Verify staging ingress TLS certificate", priority: "p2", status: "open", createdBy: "alice" },
    { id: "ACME-102", title: "Prepare weekly change advisory summary", priority: "p3", status: "closed", createdBy: "bob" },
  ];

  return http.createServer(async (req, res) => {
    const url = new URL(req.url || "/", "http://127.0.0.1");
    if (req.method === "GET" && url.pathname === "/healthz") {
      return sendJson(res, 200, { ok: true });
    }

    const authHeader = String(req.headers.authorization || "");
    const bearer = authHeader.startsWith("Bearer ") ? authHeader.slice(7).trim() : "";
    if (!workerToken || !constantTimeEquals(workerToken, bearer)) {
      return sendJson(res, 401, { error: "unauthorized" });
    }

    if (req.method === "GET" && url.pathname === "/v1/status") {
      return sendJson(res, 200, {
        envConfigured: Boolean(String(env.ACME_TICKET_DEFAULT_TOKEN || "").trim()),
      });
    }

    if (req.method === "POST" && url.pathname === "/v1/execute") {
      let body;
      try {
        body = await readJsonBody(req);
      } catch (err) {
        return sendJson(res, err.status || 400, { error: err.message || "bad_request" });
      }
      const creds = parsePluginCredentials(req, env);
      if (!creds.apiToken) {
        return sendJson(res, 200, {
          exitCode: 1,
          stdout: "",
          stderr: "acme-ticket is missing credentials (configure Skills -> Authorization or ACME_TICKET_DEFAULT_TOKEN)\n",
        });
      }
      const result = runCommand(body.argv, {
        principal: String(body.principal || ""),
        actor: String(req.headers["x-tugantry-actor-username"] || ""),
        endpoint: creds.endpoint,
        hasDelegatedToken: Boolean(String(req.headers["x-tugantry-delegated-token"] || "").trim()),
      }, store);
      return sendJson(res, 200, result);
    }

    return sendJson(res, 404, { error: "not_found" });
  });
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const token = String(process.env.ACME_TICKET_WORKER_TOKEN || "").trim();
  if (token.length < 24) {
    console.error("ACME_TICKET_WORKER_TOKEN must be at least 24 characters");
    process.exit(1);
  }
  const port = Number(process.env.PORT || 8899);
  const server = createWorkerServer(process.env);
  server.listen(port, "0.0.0.0", () => {
    console.log(`acme-ticket-worker listening on :${port}`);
  });
}
