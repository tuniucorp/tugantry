import assert from "node:assert/strict";
import test from "node:test";

import config from "./next.config.mjs";
import fs from "node:fs";

test("rewrite proxy has no absolute Agent Turn timeout", () => {
  assert.equal(config.experimental?.proxyTimeout, undefined);
});

test("loopback remains an allowed development origin", () => {
  assert.deepEqual(config.allowedDevOrigins, ["127.0.0.1"]);
});

test("app shell, Connector and initialization pages are revalidated after frontend deployments", async () => {
  const headers = await config.headers();
  assert.deepEqual(
    headers.map(({ source }) => source),
    ["/", "/skills/local-computer", "/connectors", "/connectors/:path*", "/workspace-initialize"],
  );
  for (const route of headers) {
    assert.deepEqual(route.headers, [
      {
        key: "Cache-Control",
        value: "no-cache, max-age=0, must-revalidate",
      },
    ]);
  }

  for (const layout of ["app/connectors/layout.tsx", "app/skills/local-computer/layout.tsx", "app/workspace-initialize/layout.tsx"]) {
    const source = fs.readFileSync(new URL(layout, import.meta.url), "utf8");
    assert.match(source, /dynamic = "force-dynamic"/u);
    assert.match(source, /revalidate = 0/u);
  }
});
