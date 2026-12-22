export const mobileSidebarMaximumWidth = 700;
export const mobileSidebarEdgeWidth = 28;
export const mobileSidebarMinimumDistance = 72;
export const mobileSidebarOpenEvent = "tugantry:open-sidebar";

export function isMobileSidebarOpenSwipe({ startX, startY, endX, endY, viewportWidth }) {
  if (![startX, startY, endX, endY, viewportWidth].every(Number.isFinite)) return false;
  if (viewportWidth > mobileSidebarMaximumWidth || startX < 0 || startX > mobileSidebarEdgeWidth) return false;

  const horizontalDistance = endX - startX;
  const verticalDistance = Math.abs(endY - startY);
  return horizontalDistance >= mobileSidebarMinimumDistance
    && horizontalDistance >= verticalDistance * 1.5;
}
