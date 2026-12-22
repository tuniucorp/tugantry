// Node loader hook used only by the startup tests, never a production flag.
import { registerHooks } from "node:module";
const sdkURL = new URL("../../sdk-runtime.mjs", import.meta.url).href;
registerHooks({
  load(url, context, nextLoad) {
    if (url !== sdkURL) return nextLoad(url, context);
    return { format: "module", shortCircuit: true, source: `
      import { writeFile, access } from 'node:fs/promises';
      import { setTimeout as delay } from 'node:timers/promises';
      await writeFile(process.env.RUNTIME_STARTUP_MARKER, 'loaded');
      if (process.env.RUNTIME_STARTUP_MODE !== 'held') throw new Error('startup-private-error-do-not-log');
      while (true) {
        try { await access(process.env.RUNTIME_STARTUP_RELEASE); break; } catch {}
        await delay(10);
      }
      export function createSDKRuntime() { throw new Error('startup-only-no-session'); }
    ` };
  },
});
globalThis.fetch = () => { throw new Error("startup-test-network-forbidden"); };
