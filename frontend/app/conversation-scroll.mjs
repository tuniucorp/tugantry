export const conversationBottomThreshold = 72;

/**
 * @param {{ scrollHeight: number, clientHeight: number, scrollTop: number }} metrics
 * @param {number} threshold
 */
export function isConversationNearBottom(metrics, threshold = conversationBottomThreshold) {
  return metrics.scrollHeight - metrics.clientHeight - metrics.scrollTop <= threshold;
}

/** 内容不足一屏时，无法依靠滚动事件加载更早记录。
 * @param {{ scrollHeight: number, clientHeight: number }} metrics
 */
export function shouldFillConversationHistory(metrics) {
  return metrics.clientHeight > 0 && metrics.scrollHeight <= metrics.clientHeight + 1;
}

/**
 * Keeps the same content under the reader's viewport after older items are prepended.
 * @param {{ scrollHeight: number, scrollTop: number }} previous
 * @param {number} nextScrollHeight
 */
export function preservedScrollTop(previous, nextScrollHeight) {
  return previous.scrollTop + Math.max(0, nextScrollHeight - previous.scrollHeight);
}
