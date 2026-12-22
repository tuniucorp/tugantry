import assert from "node:assert/strict";
import test from "node:test";

import { artifactEventsFromToolOutput } from "../artifact-event.mjs";

const task = "a".repeat(32);
const chart = "b".repeat(32);
const url = `/api/v1/tasks/${task}/charts/${chart}`;

test("collects all valid declaration lines in publication order and deduplicates by resource", () => {
  const file = (path, title) => ({ version: 1, kind: "file", title,
    url: `/api/v1/files/files/${task}/generated/${path}` });
  const a = file("a.html", "同名");
  const b = file("b.csv", "同名");
  const line = (...artifacts) => JSON.stringify({ artifacts });
  const output = [line(a), "progress", "{bad}", line({ ...b, url: "https://example.com/b" }, b),
    line({ ...a, title: "重复" }), line()].join("\r\n");
  const events = artifactEventsFromToolOutput(output);
  assert.deepEqual(events.map(({ data }) => [data.url, data.title]), [[a.url, a.title], [b.url, b.title]]);
  assert.deepEqual(artifactEventsFromToolOutput(output.padEnd(65536)), events);
  assert.deepEqual(artifactEventsFromToolOutput(output.padEnd(65537)), []);
});

test("maps a generic controlled artifact declaration to a TuGantry event", () => {
  assert.deepEqual(artifactEventsFromToolOutput(JSON.stringify({ output: "chart.png", artifacts: [{ version: 1, kind: "interactive-chart", url, title: "月度\n收入趋势" }] })), [{
    type: "artifact",
    data: { version: 1, id: chart, kind: "interactive-chart", url, title: "月度 收入趋势" },
  }]);
});

test("finds a declaration in command output and rejects unreviewed artifacts", () => {
  assert.equal(artifactEventsFromToolOutput(`progress\n${JSON.stringify({ artifacts: [{ version: 1, kind: "interactive-chart", url }] })}\n`).length, 1);
  for (const value of [
    JSON.stringify({ artifacts: [{ version: 1, kind: "interactive-chart", url: "https://example.com/chart" }] }),
    JSON.stringify({ artifacts: [{ version: 1, kind: "html", url }] }),
    JSON.stringify({ artifacts: [{ version: 2, kind: "interactive-chart", url }] }),
    "not json",
  ]) assert.deepEqual(artifactEventsFromToolOutput(value), []);
});

test("supports protected image artifacts through the same event contract", () => {
  const image = "c".repeat(32);
  const imageURL = `/api/v1/tasks/${task}/attachments/${image}`;
  assert.deepEqual(artifactEventsFromToolOutput(JSON.stringify({ artifacts: [{ version: 1, kind: "image", url: imageURL, title: "图表快照" }] })), [{
    type: "artifact",
    data: { version: 1, id: image, kind: "image", url: imageURL, title: "图表快照" },
  }]);
});

test("supports protected semantic image library artifacts", () => {
  const id = "c".repeat(32), url = `/api/v1/images/${id}/content`;
  assert.deepEqual(artifactEventsFromToolOutput(JSON.stringify({ artifacts: [{ version: 1, kind: "image", url, title: "机场柜台" }] })), [{
    type: "artifact", data: { version: 1, id, kind: "image", url, title: "机场柜台" },
  }]);
});

test("supports protected workspace project-root generated image artifacts", () => {
  const projectId = "a".repeat(32);
  const rel = `generated/minimax/${"b".repeat(32)}/minimax-image-1.jpg`;
  const url = `/api/v1/files/files/${projectId}/${rel}`;
  assert.deepEqual(artifactEventsFromToolOutput(JSON.stringify({ artifacts: [{ version: 1, kind: "image", url, title: "MiniMax 生成图片" }] })), [{
    type: "artifact", data: { version: 1, id: `${projectId}:${rel}`, kind: "image", url, title: "MiniMax 生成图片" },
  }]);
});

test("supports protected generated project file artifacts", () => {
  const project = "d".repeat(32), fileURL = `/api/v1/files/files/${project}/generated/reports/4200/abcdef123456/detail.csv`;
  assert.deepEqual(artifactEventsFromToolOutput(JSON.stringify({ artifacts: [{ version: 1, kind: "file", url: fileURL, title: "明细.csv" }] })), [{
    type: "artifact", data: { version: 1, id: `${project}:generated/reports/4200/abcdef123456/detail.csv`, kind: "file", url: fileURL, title: "明细.csv" },
  }]);
});

test("keeps historical single-files project artifacts readable", () => {
  const project = "d".repeat(32), fileURL = `/api/v1/files/${project}/generated/reports/4200/abcdef123456/detail.csv`;
  assert.equal(artifactEventsFromToolOutput(JSON.stringify({ artifacts: [{ version: 1, kind: "file", url: fileURL, title: "历史文件" }] }))[0]?.data.url, fileURL);
});
