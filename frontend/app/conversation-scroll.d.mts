export type ConversationScrollMetrics = {
  scrollHeight: number;
  clientHeight: number;
  scrollTop: number;
};

export const conversationBottomThreshold: number;

export function shouldFillConversationHistory(
  metrics: Pick<ConversationScrollMetrics, "scrollHeight" | "clientHeight">,
): boolean;

export function isConversationNearBottom(
  metrics: ConversationScrollMetrics,
  threshold?: number,
): boolean;

export function preservedScrollTop(
  previous: Pick<ConversationScrollMetrics, "scrollHeight" | "scrollTop">,
  nextScrollHeight: number,
): number;
