import assert from "node:assert/strict";
import test from "node:test";

import { MERMAID_MAX_SOURCE_LENGTH, mermaidRenderConfig, safeMermaidSVG, validateMermaidSource } from "./mermaid-diagram.mjs";

test("accepts the reviewed Mermaid diagram types", () => {
  for (const source of [
    "flowchart LR\nA --> B",
    "graph TD\nA --> B",
    "sequenceDiagram\nAlice->>Bob: Hello",
    "classDiagram\nAnimal <|-- Duck",
    "stateDiagram-v2\n[*] --> Ready",
    "erDiagram\nUSER ||--o{ ORDER : places",
    "gantt\ndateFormat YYYY-MM-DD",
  ]) assert.equal(validateMermaidSource(source).ok, true, source);
});

test("rejects configuration, interactions, remote resources, unsupported types and oversized input", () => {
  for (const source of [
    "---\nconfig:\n  securityLevel: loose\n---\nflowchart LR\nA-->B",
    "%%{init: {'securityLevel': 'loose'}}%%\nflowchart LR\nA-->B",
    "flowchart LR\nA-->B\nclick A href https://example.com",
    "flowchart LR\nA[https://example.com]",
    "mindmap\n  root((TuGantry))",
    `flowchart LR\n${"A".repeat(MERMAID_MAX_SOURCE_LENGTH)}`,
  ]) assert.equal(validateMermaidSource(source).ok, false, source.slice(0, 80));
});

test("uses fixed strict Mermaid security limits", () => {
  const config = mermaidRenderConfig();
  assert.equal(config.securityLevel, "strict");
  assert.equal(config.startOnLoad, false);
  assert.equal(config.htmlLabels, false);
  assert.equal(config.maxEdges, 500);
  assert.ok(config.secure.includes("securityLevel"));
  assert.ok(config.secure.includes("themeVariables"));
});

test("rejects malformed or executable SVG before DOM insertion", () => {
  assert.equal(safeMermaidSVG('<svg viewBox="0 0 10 10"><path d="M0 0"/></svg>'), true);
  for (const value of ["not svg", "<svg><script>alert(1)</script></svg>", '<svg onload="alert(1)"></svg>', '<svg><image href="https://example.com/a.png"/></svg>']) {
    assert.equal(safeMermaidSVG(value), false);
  }
});
