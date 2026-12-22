import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("page attaches live background_wakeup Turns via SSE without polling", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /source: "manual" \| "scheduled" \| "background_wakeup"/);
  assert.match(page, /pendingWakeupTimers\?: number; backgroundActive\?: boolean/);
  assert.match(page, /item\.source === "background_wakeup"/);
  assert.match(page, /taskBackgroundWatch\[selectedTask\.id\]/);
  assert.match(page, /wakeupItems\.find\(\(item\) => item\.status === "running"\)/);
  assert.match(page, /await attachQueuedTaskRun\(task, runningItem, \[\]\)/);
});
