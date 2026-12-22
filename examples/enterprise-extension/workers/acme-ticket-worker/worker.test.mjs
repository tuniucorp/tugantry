import assert from "node:assert/strict";
import test from "node:test";
import { createWorkerServer } from "./server.mjs";

const WORKER_TOKEN = "acme-worker-test-secret-0123456789abcdef";

async function startTestServer(extraEnv = {}) {
  const server = createWorkerServer({
    ACME_TICKET_WORKER_TOKEN: WORKER_TOKEN,
    ACME_TICKET_DEFAULT_TOKEN: extraEnv.ACME_TICKET_DEFAULT_TOKEN ?? "",
    ACME_TICKET_ENDPOINT: "https://tickets.acme.example",
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  return {
    baseUrl: `http://127.0.0.1:${port}`,
    close: () => new Promise((resolve) => server.close(resolve)),
  };
}

test("rejects unauthenticated requests and reports status", async () => {
  const { baseUrl, close } = await startTestServer({ ACME_TICKET_DEFAULT_TOKEN: "fallback-token" });
  try {
    const unauth = await fetch(`${baseUrl}/v1/execute`, { method: "POST", body: JSON.stringify({ argv: ["list"] }) });
    assert.equal(unauth.status, 401);

    const status = await fetch(`${baseUrl}/v1/status`, {
      headers: { Authorization: `Bearer ${WORKER_TOKEN}` },
    });
    assert.equal(status.status, 200);
    assert.deepEqual(await status.json(), { envConfigured: true });
  } finally {
    await close();
  }
});

test("lists and creates tickets with Backend plugin credentials without leaking secrets", async () => {
  const { baseUrl, close } = await startTestServer();
  try {
    const missingCreds = await fetch(`${baseUrl}/v1/execute`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${WORKER_TOKEN}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ principal: "alice", argv: ["list"] }),
    });
    const missingPayload = await missingCreds.json();
    assert.equal(missingPayload.exitCode, 1);

    const credHeaders = {
      Authorization: `Bearer ${WORKER_TOKEN}`,
      "Content-Type": "application/json",
      "X-TuGantry-Actor-Username": "alice",
      "X-TuGantry-Delegated-Token": "delegated-jwt-sample",
      "X-TuGantry-Plugin-Credentials": JSON.stringify({
        apiToken: "super-secret-ticket-token",
        endpoint: "https://internal-tickets.acme.example",
      }),
    };

    const listed = await fetch(`${baseUrl}/v1/execute`, {
      method: "POST",
      headers: credHeaders,
      body: JSON.stringify({ principal: "alice", argv: ["list", "--status", "open"] }),
    });
    const listedPayload = await listed.json();
    assert.equal(listedPayload.exitCode, 0);
    assert.doesNotMatch(listedPayload.stdout, /super-secret-ticket-token/);
    const parsedList = JSON.parse(listedPayload.stdout);
    assert.equal(parsedList.actor, "alice");
    assert.equal(parsedList.delegatedAuthPresent, true);
    assert.equal(parsedList.endpoint, "https://internal-tickets.acme.example");
    assert.equal(parsedList.tickets.length, 1);

    const created = await fetch(`${baseUrl}/v1/execute`, {
      method: "POST",
      headers: credHeaders,
      body: JSON.stringify({ principal: "alice", argv: ["create", "Enable", "canary", "alerts", "--priority", "p1"] }),
    });
    const createdPayload = await created.json();
    assert.equal(createdPayload.exitCode, 0);
    const parsedCreated = JSON.parse(createdPayload.stdout);
    assert.equal(parsedCreated.created.title, "Enable canary alerts");
    assert.equal(parsedCreated.created.priority, "p1");
    assert.equal(parsedCreated.created.createdBy, "alice");
  } finally {
    await close();
  }
});
