import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

const [page, styles] = await Promise.all([
  readFile(new URL("./page.tsx", import.meta.url), "utf8"),
  readFile(new URL("./globals.css", import.meta.url), "utf8"),
]);

test("video library is exposed through the Agent skill without a standalone workspace", async () => {
  assert.doesNotMatch(page, /VideoLibrary|videoLibraryView|videoLibraryEnabled|\/api\/v1\/videos\/status|>▻ 视频<\/button>/u);
  assert.doesNotMatch(styles, /library-navigation-button|video-library-toolbar|video-library-layout|video-assets|video-detail/u);
  await assert.rejects(access(new URL("./video-library.tsx", import.meta.url)));
  await assert.rejects(access(new URL("./image-library.tsx", import.meta.url)));
});
