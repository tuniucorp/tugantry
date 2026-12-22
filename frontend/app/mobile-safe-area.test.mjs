import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("mobile workspace uses a white status area and keeps the composer above the safe area", async () => {
  const [layout, page, styles] = await Promise.all([
    readFile(new URL("./layout.tsx", import.meta.url), "utf8"),
    readFile(new URL("./page.tsx", import.meta.url), "utf8"),
    readFile(new URL("./globals.css", import.meta.url), "utf8"),
  ]);

  assert.match(layout, /viewportFit:\s*"cover"/);
  assert.match(layout, /themeColor:\s*"#ffffff"/);
  assert.match(page, /className="mobile-status-area" aria-hidden="true"/);
  assert.match(styles, /\.app \{[^}]*height: 100vh; height: 100dvh;/);
  assert.match(styles, /\.mobile-status-area \{[^}]*z-index: 100;[^}]*height: env\(safe-area-inset-top, 0px\);[^}]*background: #fff;/);
  assert.match(styles, /\.sidebar \{[^}]*box-shadow: none;/);
  assert.match(styles, /\.sidebar\.open \{[^}]*box-shadow: 18px 0 50px #17211c24;/);
  assert.match(styles, /\.sidebar-backdrop \{[^}]*inset: env\(safe-area-inset-top, 0px\) 0 0;[^}]*background: linear-gradient\(to bottom, #fff 0 56px, #17211c52 56px\);/);
  assert.match(styles, /\.composer \{ width: calc\(100% - 28px\); margin-bottom: max\(8px, env\(safe-area-inset-bottom, 0px\)\); box-shadow: none; \}/);
  assert.match(styles, /\.task-model-control \{ width: clamp\(142px, 43vw, 184px\); min-width: 142px; \}/);
});
