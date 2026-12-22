// Test-only preload: the production entry has no endpoint/path override.
import AiBot from "@wecom/aibot-node-sdk";
import { registerHooks } from "node:module";
const Original = AiBot.WSClient;
AiBot.WSClient = class extends Original {
  constructor(options) { super({ ...options, wsUrl: process.env.WECOM_TEST_PEER, maxReconnectAttempts: 0 }); }
};
registerHooks({ load(url, context, next) {
  const result = next(url, context);
  if (url === new URL("../server.mjs", import.meta.url).href) {
    result.source = String(result.source).replaceAll('"/tmp/wecom/', JSON.stringify(process.env.WECOM_TEST_ROOT).slice(0, -1) + '/');
  }
  return result;
} });
