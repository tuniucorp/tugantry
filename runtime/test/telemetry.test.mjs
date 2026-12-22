import assert from "node:assert/strict";
import test from "node:test";

import { shouldEnableTracing, shutdownTracing, startAgentTurn } from "../telemetry.mjs";

test("shouldEnableTracing ignores non-HTTP OTLP endpoints such as BuildKit unix sockets", () => {
  assert.equal(shouldEnableTracing({
    OTEL_EXPORTER_OTLP_TRACES_ENDPOINT: "unix:///dev/otel-grpc.sock",
    OTEL_EXPORTER_OTLP_TRACES_PROTOCOL: "grpc",
  }), false);
  assert.equal(shouldEnableTracing({
    OTEL_EXPORTER_OTLP_ENDPOINT: "unix:///run/buildkit/otel.sock",
  }), false);
  assert.equal(shouldEnableTracing({
    OTEL_EXPORTER_OTLP_TRACES_ENDPOINT: "http://tugantry-otel-gateway:4318/v1/traces",
    OTEL_EXPORTER_OTLP_TRACES_PROTOCOL: "grpc",
  }), false);
  assert.equal(shouldEnableTracing({
    OTEL_EXPORTER_OTLP_TRACES_ENDPOINT: "http://tugantry-otel-gateway:4318/v1/traces",
    OTEL_EXPORTER_OTLP_TRACES_PROTOCOL: "http/protobuf",
  }), true);
  assert.equal(shouldEnableTracing({
    OTEL_SDK_DISABLED: "true",
    OTEL_EXPORTER_OTLP_TRACES_ENDPOINT: "https://otel.example.com/v1/traces",
  }), false);
});

test("runtime telemetry accepts every runtime engine lifecycle without recording content", () => {
  for (const engine of ["pi", "codex"]) {
    const turn = startAgentTurn({
      traceparent: "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01",
    }, {
      traceId: "0123456789abcdef0123456789abcdef",
      taskId: "task-1",
      runId: "run-1",
    }, {
      engine,
      modelId: "test-model",
    });
    turn.toolEvent({ type: "tool_start", data: { id: "call-1", name: "bash", summary: "secret command" } });
    turn.toolEvent({ type: "tool_end", data: { id: "call-1", name: "bash", output: "secret output", state: "completed" } });
    turn.end("done");
    turn.end("error", new Error("must be idempotent"));
  }
});

test("runtime telemetry safely closes incomplete tools", async () => {
  const turn = startAgentTurn({}, {
    traceId: "fedcba9876543210fedcba9876543210",
    taskId: "task-2",
    runId: "run-2",
  }, {
    engine: "pi",
    modelId: "test-model",
  });
  turn.toolEvent({ type: "tool_start", data: { id: "call-2", name: "custom/tool" } });
  turn.end("error", new TypeError("failed"));
  await assert.doesNotReject(shutdownTracing());
});
