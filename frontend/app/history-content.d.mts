import type { HistoryTurn } from "./page";
import type { ProcessStep } from "./process-types";
export type HistoryContent = { id: string; contentCursor?: string; inputCursor?: string };
export function appendConversationContent<T extends { id: string; role: string; text: string; historyTurnId?: string; historyContent?: HistoryContent; process?: ProcessStep[] }>(messages: T[], turnID: string, cursor: string, piece: HistoryTurn): T[];
