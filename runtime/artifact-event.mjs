const taskChartPattern = /^\/api\/v1\/tasks\/([a-f0-9]{32})\/charts\/([a-f0-9]{32})$/;
const generationPattern = /^\/api\/v1\/tasks\/([a-f0-9]{32})\/generations\/([a-f0-9]{32})$/;
const taskAttachmentPattern = /^\/api\/v1\/tasks\/([a-f0-9]{32})\/attachments\/([a-f0-9]{32})$/;
const imageLibraryPattern = /^\/api\/v1\/images\/([a-f0-9]{32})\/content$/;
const projectFilePattern = /^\/api\/v1\/files\/(?:files\/)?([a-f0-9]{32})\/(generated\/(?:[A-Za-z0-9_-][A-Za-z0-9._-]*\/)*[A-Za-z0-9_-][A-Za-z0-9._-]*)$/;

export function isSafeDownloadName(name) {
  return typeof name === "string" && name.length > 0 && name.length <= 255 && name.trim() === name &&
    !name.startsWith(".") && !/[<>:"/\\|?*\p{Cc}\p{Cs}\u202a-\u202e\u2066-\u2069]/u.test(name) &&
    new TextEncoder().encode(name).length <= 255;
}

export function artifactEventsFromToolOutput(value, toolCallId) {
  const events = [];
  const seen = new Set();
  for (const candidate of declaredArtifacts(value)) {
    const artifact = validArtifact(candidate);
    if (!artifact || seen.has(`${artifact.kind}:${artifact.id}`)) continue;
    seen.add(`${artifact.kind}:${artifact.id}`);
    if (toolCallId) {
      artifact.toolCallId = toolCallId;
      artifact.artifactIndex = events.length;
    }
    events.push({ type: "artifact", data: artifact });
  }
  return events;
}

function* declaredArtifacts(value) {
  if (typeof value !== "string" || value.length > 65536) return;
  for (const rawLine of value.split("\n")) {
    const line = rawLine.trim();
    if (!line.startsWith("{") || !line.endsWith("}")) continue;
    try {
      const parsed = JSON.parse(line);
      if (Array.isArray(parsed?.artifacts)) yield* parsed.artifacts;
    } catch {}
  }
}

export function validArtifact(value) {
  if (!value || typeof value !== "object" || Array.isArray(value) || value.version !== 1) return null;
  if (value.kind === "generated-media") {
    const match = typeof value.url === "string" && value.url.match(generationPattern);
    if (!match) return null;
    return {version: 1, id: match[2], kind: value.kind, url: value.url, title: cleanTitle(value.title, "NiuFlux 生成作品")};
  }
  if (value.kind === "interactive-chart") {
    const match = typeof value.url === "string" ? value.url.match(taskChartPattern) : null;
    if (!match) return null;
    return {
      version: 1,
      id: match[2],
      kind: "interactive-chart",
      url: value.url,
      title: cleanTitle(value.title, "生成的交互图表"),
    };
  }
  if (value.kind === "image") {
    const url = typeof value.url === "string" ? value.url : "";
    const attachmentMatch = url.match(taskAttachmentPattern) || url.match(imageLibraryPattern);
    const projectMatch = attachmentMatch ? null : url.match(projectFilePattern);
    if (!attachmentMatch && !projectMatch) return null;
    return {
      version: 1,
      id: projectMatch ? `${projectMatch[1]}:${projectMatch[2]}` : (attachmentMatch[2] || attachmentMatch[1]),
      kind: "image",
      url,
      title: cleanTitle(value.title, "生成的图片"),
    };
  }
  if (value.kind === "file") {
    const match = typeof value.url === "string" ? value.url.match(projectFilePattern) : null;
    if (!match) return null;
    return {
      version: 1,
      id: `${match[1]}:${match[2]}`,
      kind: "file",
      url: value.url,
      title: cleanTitle(value.title, "生成的文件"),
      ...(isSafeDownloadName(value.downloadName) ? { downloadName: value.downloadName } : {}),
    };
  }
  return null;
}

function cleanTitle(value, fallback) {
  if (typeof value !== "string") return fallback;
  const title = value.replace(/[\u0000-\u001f\u007f]/g, " ").replace(/\s+/g, " ").trim().slice(0, 80);
  return title || fallback;
}
