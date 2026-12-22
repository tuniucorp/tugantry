export const MERMAID_MAX_SOURCE_LENGTH = 50_000;

const diagramStart = /^(?:flowchart|graph|sequenceDiagram|classDiagram|stateDiagram(?:-v2)?|erDiagram|gantt)(?:\s|$)/;
const forbiddenDirective = /%%\s*\{/;
const forbiddenInteraction = /^\s*(?:click|callback|link)\b/im;
const externalResource = /(?:https?:\/\/|data:|javascript:|\bsrc\s*=|\bhref\s*=)/i;

export function validateMermaidSource(value) {
  const source = typeof value === "string" ? value.trim() : "";
  if (!source) return { ok: false, source: "", error: "empty" };
  if (source.length > MERMAID_MAX_SOURCE_LENGTH) return { ok: false, source, error: "too_large" };
  if (/^---(?:\r?\n|$)/.test(source) || forbiddenDirective.test(source)) return { ok: false, source, error: "configuration_forbidden" };
  if (forbiddenInteraction.test(source) || externalResource.test(source)) return { ok: false, source, error: "interaction_forbidden" };

  const firstStatement = source.split(/\r?\n/).map((line) => line.trim()).find((line) => line && !line.startsWith("%%")) || "";
  if (!diagramStart.test(firstStatement)) return { ok: false, source, error: "diagram_type_forbidden" };
  return { ok: true, source, error: null };
}

export function mermaidRenderConfig() {
  return {
    startOnLoad: false,
    securityLevel: "strict",
    suppressErrorRendering: true,
    theme: "neutral",
    htmlLabels: false,
    maxTextSize: MERMAID_MAX_SOURCE_LENGTH,
    maxEdges: 500,
    secure: ["secure", "securityLevel", "startOnLoad", "maxTextSize", "maxEdges", "suppressErrorRendering", "theme", "themeCSS", "themeVariables", "htmlLabels", "dompurifyConfig"],
  };
}

export function safeMermaidSVG(value) {
  if (typeof value !== "string" || !/^\s*<svg\b/i.test(value)) return false;
  return !/(?:<\s*(?:script|foreignObject|iframe|object|embed)\b|\son[a-z]+\s*=|javascript:|(?:href|src)\s*=\s*["']?\s*(?:https?:\/\/|\/\/|data:)|url\(\s*["']?\s*(?:https?:\/\/|\/\/|data:))/i.test(value);
}
