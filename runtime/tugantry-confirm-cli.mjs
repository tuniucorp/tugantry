#!/usr/bin/env node
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv = process.argv.slice(2);
if (argv.includes("--version") || argv[0] === "version") {
  process.stdout.write("tugantry-confirm version 1.0.0 (TuGantry Backend controlled)\n");
  process.exit(0);
}
if (!argv.length || argv.includes("--help") || argv.includes("-h")) {
  process.stdout.write("Usage: tugantry-confirm confirm|reject --confirmation-key KEY\n");
  process.exit(0);
}

const decision = argv[0];
if (!["confirm", "reject"].includes(decision)) fail("unsupported confirmation decision");
if (argv.length !== 3 || argv[1] !== "--confirmation-key" || !/^[a-f0-9]{32}$/u.test(argv[2])) fail("a valid --confirmation-key is required");

const body = await postBridgeBroker(
  process.env.TUGANTRY_CONFIRMATION_BROKER_URL || "http://127.0.0.1:8787/internal/v1/integrations/confirmation/agent",
  { cwd: process.cwd(), decision, confirmationKey: argv[2] },
  {
    unavailableMessage: "TuGantry confirmation broker is unavailable",
    onErrorResponse: (errBody, status) => {
      const failure = {
        error: typeof errBody.error === "string" ? errBody.error : `confirmation request failed (${status})`,
        status: Number.isInteger(errBody.status) ? errBody.status : status,
      };
      for (const key of ["payload", "traceId", "operation", "reasonCode", "field", "msg", "failurePhase", "errors", "errorCode", "errorCount", "unavailableCount", "hasMoreErrors", "message", "result", "operationId", "clientRequestId", "nextStep", "businessStatus"]) {
        if (Object.prototype.hasOwnProperty.call(errBody, key)) failure[key] = errBody[key];
      }
      return JSON.stringify(failure);
    },
  },
).catch((err) => fail(err.message));
process.stdout.write(JSON.stringify(body) + "\n");

function fail(message) { process.stderr.write(message + "\n"); process.exit(2); }
