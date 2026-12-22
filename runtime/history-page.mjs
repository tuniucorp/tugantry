export const historyPageSize = 6;
export const historyPageMaxBytes = 100_000;
export const historyPagination = "cursor-v1";

function encodeCursor(turnID) {
  return Buffer.from(`v1:${turnID}`, "utf8").toString("base64url");
}

function decodeCursor(cursor) {
  if (!cursor || cursor.length > 512) throw new Error("invalid_history_cursor");
  let decoded;
  try { decoded = Buffer.from(cursor, "base64url").toString("utf8"); }
  catch { throw new Error("invalid_history_cursor"); }
  if (!decoded.startsWith("v1:") || decoded.length <= 3 || encodeCursor(decoded.slice(3)) !== cursor) {
    throw new Error("invalid_history_cursor");
  }
  return decoded.slice(3);
}

export function paginateHistoryTurns(turns, before = "") {
  let end = turns.length;
  if (before) {
    const turnID = decodeCursor(before);
    end = turns.findIndex((turn) => turn.id === turnID);
    if (end < 0) throw new Error("invalid_history_cursor");
  }
  let start = end;
  let page = historyPage(turns, start, end);
  while (start > 0 && end - start < historyPageSize) {
    const candidate = historyPage(turns, start - 1, end);
    const candidateBytes = Buffer.byteLength(JSON.stringify(candidate));
    if (page.turns.length > 0 && candidateBytes > historyPageMaxBytes) break;
    start -= 1;
    page = candidate;
  }
  return page;
}

function historyPage(turns, start, end) {
  const pageTurns = turns.slice(start, end);
  const hasMore = start > 0;
  return {
    turns: pageTurns,
    nextCursor: hasMore && pageTurns.length > 0 ? encodeCursor(pageTurns[0].id) : "",
    hasMore,
    pagination: historyPagination,
  };
}
