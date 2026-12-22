import assert from "node:assert/strict";
import test from "node:test";
import { generatedDocumentLink, safeGeneratedChartSource, safeGeneratedFileSource, safeGeneratedImageSource, validGeneratedChartArtifact, withoutRenderedArtifactMarkdown } from "./generated-artifact.mjs";

const task = "a".repeat(32);
const attachment = "b".repeat(32);

test("published cards use a separate original download name and keep their entry permissions", () => {
  const base = "/api/v1/files/files/" + task + "/generated/artifacts/" + attachment + "/";
  for (const ext of [".docx", ".pdf", ".xlsx", ".zip", ""]) {
    const source = base + "artifact--n-988f23e139042f37-abcd123456789abc" + ext;
    const name = "季度方案（修订 & 交付版）" + ext.toUpperCase();
    const title = "交付文件";
    const owner = generatedDocumentLink(source, title, true, false, name);
    assert.equal(owner.title, title);
    assert.equal(new URL(owner.href, "https://example.test").searchParams.get("downloadName"), name);
    assert.equal(generatedDocumentLink(source, title, false, false, name).href, "");
    assert.equal(generatedDocumentLink(source, title, true, true, name).href, "");
    for (const invalid of ["../其他文件", "a\r\nb", "\ud800", "行".repeat(86)]) {
      assert.deepEqual(generatedDocumentLink(source, title, true, false, invalid), { href: source, title });
    }
  }
});

test("file cards reflect the current entry's file browser capability", () => {
  const url = `/api/v1/files/files/${task}/generated/artifacts/${task}/report.docx`;
  assert.deepEqual(generatedDocumentLink(url, "方案.docx"), { href: url, title: "方案.docx" });
  assert.deepEqual(generatedDocumentLink(url, "方案.docx", false), { href: "", title: "方案.docx", hint: "当前环境未开启文件下载" });
  assert.deepEqual(generatedDocumentLink(url, "方案.docx", true, true), { href: "", title: "方案.docx", hint: "请联系任务所有者获取文件" });
  assert.deepEqual(generatedDocumentLink("/unrelated", "无效", false), { href: "", title: "无效" });
});

test("allows only protected same-origin task attachments", () => {
  assert.equal(safeGeneratedImageSource(`/api/v1/tasks/${task}/attachments/${attachment}`), `/api/v1/tasks/${task}/attachments/${attachment}`);
  for (const value of [
    `https://example.com/api/v1/tasks/${task}/attachments/${attachment}`,
    `/api/v1/tasks/${task}/attachments/${attachment}?download=1`,
    `/api/v1/tasks/${task}/attachments/../${attachment}`,
    "data:image/png;base64,AAAA",
    "javascript:alert(1)",
  ]) assert.equal(safeGeneratedImageSource(value), "");
});

test("allows only protected same-origin semantic image content", () => {
  const image = `/api/v1/images/${attachment}/content`;
  const generated = `/api/v1/files/files/${task}/generated/minimax/${attachment}/minimax-image-1.jpg`;
  assert.equal(safeGeneratedImageSource(image), image);
  assert.equal(safeGeneratedImageSource(generated), generated);
  for (const value of [`${image}?download=1`, `https://example.com${image}`, `/api/v1/images/../${attachment}/content`, `/api/v1/files/files/${task}/generated/../secret.png`]) assert.equal(safeGeneratedImageSource(value), "");
});

test("allows only protected same-origin task chart resources", () => {
  const chart = `/api/v1/tasks/${task}/charts/${attachment}`;
  assert.equal(safeGeneratedChartSource(chart), chart);
  for (const value of [`${chart}?format=echarts`, `https://example.com${chart}`, `/api/v1/tasks/${task}/charts/../${attachment}`, "javascript:alert(1)"]) {
    assert.equal(safeGeneratedChartSource(value), "");
  }
});

test("allows only protected generated project files", () => {
  const file = `/api/v1/files/files/${task}/generated/workspace/4200/abcdef123456/detail.csv`;
  assert.equal(safeGeneratedFileSource(file), file);
  const legacyFile = `/api/v1/files/${task}/generated/workspace/4200/abcdef123456/detail.csv`;
  assert.equal(safeGeneratedFileSource(legacyFile), legacyFile);
  for (const value of [`${file}?download=1`, `https://example.com${file}`, `/api/v1/files/${task}/downloads/detail.csv`, `/api/v1/files/${task}/generated/../detail.csv`]) {
    assert.equal(safeGeneratedFileSource(value), "");
  }
});

test("removes model-rendered artifact markdown when a structured artifact is present", () => {
  const chartURL = `/api/v1/tasks/${task}/charts/${attachment}`;
  const imageURL = `/api/v1/tasks/${task}/attachments/${attachment}`;
  const fileURL = `/api/v1/files/files/${task}/generated/artifacts/${attachment}/abcdef1234567890/report.pdf`;
  assert.equal(withoutRenderedArtifactMarkdown(`说明\n\n![图表](${chartURL})`, [{ kind: "interactive-chart" }]), "说明");
  assert.equal(withoutRenderedArtifactMarkdown(`说明\n\n![图片](${imageURL})`, [{ kind: "image" }]), "说明");
  assert.equal(withoutRenderedArtifactMarkdown(`说明\n\n[下载报告](${fileURL})`, [{ kind: "file" }]), "说明");
  assert.equal(withoutRenderedArtifactMarkdown(`说明\n\n![图片](${imageURL})`, [{ kind: "interactive-chart" }]), `说明\n\n![图片](${imageURL})`);
});

test("validates declarative ECharts artifacts and rejects executable or remote content", () => {
  assert.deepEqual(validGeneratedChartArtifact({ version: 1, width: 640, height: 360, option: { tooltip: { renderMode: "richText" }, series: [{ type: "bar", data: [1, 2] }] } })?.option.series[0].data, [1, 2]);
  for (const option of [
    { series: [{ formatter: "{value}" }] },
    { series: [{ symbol: "image://https://example.com/a.png" }] },
    { graphic: [{ image: "data:image/png;base64,AAAA" }] },
    { _transform: {} },
  ]) assert.equal(validGeneratedChartArtifact({ version: 1, width: 640, height: 360, option }), null);
});
