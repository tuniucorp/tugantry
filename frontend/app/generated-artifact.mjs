const TASK_ATTACHMENT = /^\/api\/v1\/tasks\/[a-f0-9]{32}\/attachments\/[a-f0-9]{32}$/;
const IMAGE_LIBRARY_CONTENT = /^\/api\/v1\/images\/[a-f0-9]{32}\/content$/;
const TASK_CHART = /^\/api\/v1\/tasks\/[a-f0-9]{32}\/charts\/[a-f0-9]{32}$/;
const PROJECT_FILE = /^\/api\/v1\/files\/(?:files\/)?[a-f0-9]{32}\/generated\/(?:[A-Za-z0-9_-][A-Za-z0-9._-]*\/)*[A-Za-z0-9_-][A-Za-z0-9._-]*$/;
const EMBEDDED_CHART_MARKDOWN = /!\[[^\]\n]*\]\(\/api\/v1\/tasks\/[a-f0-9]{32}\/charts\/[a-f0-9]{32}\)/g;
const EMBEDDED_IMAGE_MARKDOWN = /!\[[^\]\n]*\]\(\/api\/v1\/tasks\/[a-f0-9]{32}\/attachments\/[a-f0-9]{32}\)/g;
const EMBEDDED_FILE_MARKDOWN = /!?\[[^\]\n]*\]\(\/api\/v1\/files\/(?:files\/)?[a-f0-9]{32}\/generated\/(?:[A-Za-z0-9_-][A-Za-z0-9._-]*\/)*[A-Za-z0-9_-][A-Za-z0-9._-]*\)/g;

export function safeGeneratedImageSource(value) {
  return typeof value === "string" && (TASK_ATTACHMENT.test(value) || IMAGE_LIBRARY_CONTENT.test(value) || PROJECT_FILE.test(value)) ? value : "";
}

export function safeGeneratedChartSource(value) {
  return typeof value === "string" && TASK_CHART.test(value) ? value : "";
}

export function safeGeneratedFileSource(value) {
  return typeof value === "string" && PROJECT_FILE.test(value) ? value : "";
}

export function generatedDocumentLink(value, title, fileBrowserEnabled = true, sharedAsCollaborator = false, downloadName) {
  const link = documentDownloadLink(safeGeneratedFileSource(value), title, downloadName);
  if (!link.href) return link;
  if (sharedAsCollaborator) return { href: "", title: link.title, hint: "请联系任务所有者获取文件" };
  if (!fileBrowserEnabled) return { href: "", title: link.title, hint: "当前环境未开启文件下载" };
  return link;
}

function safeDownloadName(name, maxBytes) {
  return typeof name === "string" && name.length > 0 && name.length <= maxBytes && name.trim() === name &&
    !name.startsWith(".") && !/[<>:"/\\|?*\p{Cc}\p{Cs}\u202a-\u202e\u2066-\u2069]/u.test(name) &&
    new TextEncoder().encode(name).length <= maxBytes;
}

function documentDownloadLink(source, title, downloadName) {
  if (!source) return { href: "", title };
  const href = safeDownloadName(downloadName, 255) ? source + "?downloadName=" + encodeURIComponent(downloadName) : source;
  return { href, title };
}

export function withoutRenderedArtifactMarkdown(value, artifacts = []) {
  if (typeof value !== "string") return "";
  const kinds = new Set((Array.isArray(artifacts) ? artifacts : []).map((artifact) => artifact?.kind));
  let result = value;
  if (kinds.has("interactive-chart")) result = result.replace(EMBEDDED_CHART_MARKDOWN, "");
  if (kinds.has("image")) result = result.replace(EMBEDDED_IMAGE_MARKDOWN, "");
  if (kinds.has("file")) result = result.replace(EMBEDDED_FILE_MARKDOWN, "");
  return result.replace(/\n{3,}/g, "\n\n").trim();
}

export function validGeneratedChartArtifact(value) {
  if (!value || typeof value !== "object" || Array.isArray(value) || value.version !== 1) return null;
  if (!Number.isInteger(value.width) || !Number.isInteger(value.height) || value.width < 1 || value.height < 1 || value.width > 4000 || value.height > 4000) return null;
  if (!value.option || typeof value.option !== "object" || Array.isArray(value.option)) return null;
  const queue = [{ value: value.option, key: "", depth: 0 }];
  let nodes = 0;
  while (queue.length) {
    const current = queue.pop();
    if (++nodes > 100_000 || current.depth > 30) return null;
    if (current.value == null || typeof current.value === "boolean") continue;
    if (typeof current.value === "number") { if (!Number.isFinite(current.value)) return null; continue; }
    if (typeof current.value === "string") {
      const text = current.value.trim().toLowerCase();
      if (text.includes("javascript:") || text.includes("<script")) return null;
      if (["image", "url", "source"].includes(current.key) && /^(?:https?:|data:|file:|\/\/)/i.test(text)) return null;
      if (current.key === "symbol" && /^(?:image|path):\/\//i.test(text)) return null;
      continue;
    }
    if (Array.isArray(current.value)) {
      for (const child of current.value) queue.push({ value: child, key: current.key, depth: current.depth + 1 });
      continue;
    }
    if (typeof current.value !== "object" || Object.getPrototypeOf(current.value) !== Object.prototype) return null;
    for (const [key, child] of Object.entries(current.value)) {
      if (["__proto__", "prototype", "constructor", "formatter", "renderItem"].includes(key)) return null;
      queue.push({ value: child, key, depth: current.depth + 1 });
    }
  }
  if (Object.keys(value.option).some((key) => key.startsWith("_"))) return null;
  return { version: 1, width: value.width, height: value.height, option: value.option };
}
