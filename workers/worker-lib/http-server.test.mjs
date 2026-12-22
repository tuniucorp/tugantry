import assert from "node:assert/strict";
import { once } from "node:events";
import test from "node:test";
import {
  createWorkerHttpServer,
  fault,
  isBearerAuthorized,
  readBinaryBody,
  readJsonBody,
  sendJson,
  validatePrincipal,
} from "./http-server.mjs";

test("isBearerAuthorized validates constant-time bearer tokens", () => {
  const token = "0123456789abcdef0123456789abcdef";
  assert.equal(isBearerAuthorized(`Bearer ${token}`, token), true);
  assert.equal(isBearerAuthorized(`Bearer ${token}`, token, { requirePrefix: true }), true);
  assert.equal(isBearerAuthorized(token, token, { requirePrefix: true }), false);
  assert.equal(isBearerAuthorized("Bearer wrong", token), false);
  assert.equal(isBearerAuthorized("", token), false);
});

test("validatePrincipal enforces strict and relaxed formats", () => {
  assert.equal(validatePrincipal("employee:1001"), "employee:1001");
  assert.throws(() => validatePrincipal("bad\nprincipal"), /invalid_principal/);
  assert.throws(() => validatePrincipal("bad space"), /invalid_principal/);
  assert.equal(validatePrincipal("tenant user", { relaxed: true }), "tenant user");
});

test("createWorkerHttpServer serves healthz, status, auth, bounded bodies, and errors", async (t) => {
  const token = "0123456789abcdef0123456789abcdef";
  let configured = true;
  const server = createWorkerHttpServer({
    token,
    noStore: true,
    requireBearerPrefix: true,
    status: () => configured,
    onRequest: async (req, res, target) => {
      if (req.method === "POST" && target.pathname === "/v1/json") {
        const body = await readJsonBody(req, {
          maxBytes: 64,
          requirePlainObject: true,
          allowedKeys: ["ok"],
        });
        return sendJson(res, 200, body, { noStore: true });
      }
      if (req.method === "POST" && target.pathname === "/v1/bin") {
        const buf = await readBinaryBody(req, { maxBytes: 16, allowEmpty: false });
        return sendJson(res, 200, { bytes: buf.length });
      }
      throw fault(404, "not_found");
    },
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => server.close());
  const base = `http://127.0.0.1:${server.address().port}`;

  assert.equal((await fetch(`${base}/healthz`)).status, 200);
  assert.equal((await fetch(`${base}/v1/status`)).status, 401);

  const authHeaders = { authorization: `Bearer ${token}` };
  const statusRes = await fetch(`${base}/v1/status`, { headers: authHeaders });
  assert.equal(statusRes.status, 200);
  assert.deepEqual(await statusRes.json(), { ok: true, envConfigured: true });
  configured = false;
  assert.deepEqual(await (await fetch(`${base}/v1/status`, { headers: authHeaders })).json(), {
    ok: true,
    envConfigured: false,
  });

  assert.equal(
    (
      await fetch(`${base}/v1/json`, {
        method: "POST",
        headers: authHeaders,
        body: JSON.stringify({ ok: 1, extra: 2 }),
      })
    ).status,
    400,
  );
  assert.equal(
    (
      await fetch(`${base}/v1/bin`, {
        method: "POST",
        headers: authHeaders,
        body: "0".repeat(32),
      })
    ).status,
    413,
  );
  assert.equal((await fetch(`${base}/unknown`, { headers: authHeaders })).status, 404);
});
