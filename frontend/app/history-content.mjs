import { applyProcessEvent, finishProcess } from "./process-records.mjs";
import { applyModelProgress, finishModelProgress } from "./model-progress.mjs";
import { appendTurnGuidance } from "./turn-guidance.mjs";
import { HistoryReadError } from "./history-client.mjs";

// Apply only the newly read slice to its original turn. A live journal can
// remove historyContent to take ownership; delayed history then becomes inert.
export function appendConversationContent(messages, turnID, cursor, piece) {
  if (piece.id !== turnID || piece.readCursor !== cursor) throw new HistoryReadError();
  const start = messages.findIndex(message => message.historyContent?.id === turnID);
  if (start < 0) return messages;
  const content = messages[start].historyContent;
  const field = content.contentCursor === cursor ? "contentCursor" : content.inputCursor === cursor ? "inputCursor" : "";
  if (!field) return messages;
  if (piece[field] === cursor) throw new HistoryReadError();
  let end = start + 1;
  while (messages[end]?.historyTurnId === turnID) end++;
  let updated = messages.slice(start, end);
  if (field === "inputCursor") updated = updated.map((message, index) => index === 0 ? { ...message, text: message.text + piece.message } : message);
  else {
    for (const event of piece.events) {
      if (event.type === "user_guidance") {
        const id = `${turnID}:guidance:${event.data.id}`;
        if (updated.some(message => message.id === id)) updated = updated.map(message => message.id === id ? { ...message, text: message.text + event.data.message } : message);
        else updated = appendTurnGuidance(updated, event.data, updated[0].engine, turnID, false, true);
      }
      updated = applyModelProgress(applyProcessEvent(updated, event, true), event);
    }
    updated = finishModelProgress(finishProcess(updated));
  }
  const next = { ...content, [field]: piece[field] || "" };
  updated = updated.map(message => ({ ...message, historyTurnId: turnID, historyContent: next.contentCursor || next.inputCursor ? next : undefined }));
  return [...messages.slice(0, start), ...updated, ...messages.slice(end)];
}
