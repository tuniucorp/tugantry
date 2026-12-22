import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";

const source = readFileSync(new URL("../src/renderer.ts", import.meta.url), "utf8");
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
});

test("旧状态携带运行日志时，连接和异常界面仍只提供日志导出", async () => {
  const status = {
    phase: "connected", connectorId: "test", capabilities: [], recentLogs: ["测试用 FRP 运行明细"],
    browserInstallation: { state: "ready" }, frpVersion: "0.71.0", updatedAt: "2026-11-27T00:00:00Z",
  };
  const listeners = new Map();
  const app = { innerHTML: "" };
  let notify;
  let exports = 0;
  const api = {
    onStatus(callback) { notify = callback; },
    async getStatus() { return status; },
    async exportDiagnostics() {
      exports++;
      return { path: "/test/diagnostics.zip", folderOpened: true, partial: false };
    },
  };
  runInNewContext(outputText, {
    exports: {},
    require: (name) => name === "./tauri" ? { tugantryConnector: api } : {},
    document: {
      querySelector(selector) {
        if (selector === "#app") return app;
        if (!app.innerHTML.includes('id="' + selector.slice(1) + '"')) return null;
        return { addEventListener(event, handler) { if (event === "click") listeners.set(selector, handler); } };
      },
    },
  });
  await new Promise(setImmediate);
  for (const phase of ["connected", "disconnected", "error"]) {
    notify({ ...status, phase, error: phase === "error" ? "连接超时" : undefined });
    assert.doesNotMatch(app.innerHTML, /测试用 FRP 运行明细|显示最近的安全日志|复制日志|copy-recent-logs|<details/);
    assert.match(app.innerHTML, /id="export-diagnostics"[^>]*>导出日志<\/button>/);
    if (phase === "error") assert.match(app.innerHTML, /role="alert"[^>]*>连接超时<\/p>/);
  }
  await listeners.get("#export-diagnostics")();
  assert.equal(exports, 1);
  assert.match(app.innerHTML, /role="status"[^>]*>[^<]*diagnostics\.zip<\/p>/);
});
