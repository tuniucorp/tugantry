const safeID = /^[a-f0-9]{32}$/u;
const safeFilename = /^[A-Za-z0-9._-]{1,128}$/u;

export function minimaxVideoBrowserPath(projectId, operationId, filename) {
  if (!safeID.test(String(projectId || "")) || !safeID.test(String(operationId || "")) || !safeFilename.test(String(filename || ""))) {
    throw new Error("MiniMax video browser path is unavailable");
  }
  return `/api/v1/files/files/${projectId}/generated/minimax/${operationId}/${encodeURIComponent(filename)}`;
}
