export const mobileSidebarMaximumWidth: number;
export const mobileSidebarEdgeWidth: number;
export const mobileSidebarMinimumDistance: number;
export const mobileSidebarOpenEvent: string;

export function isMobileSidebarOpenSwipe(input: {
  startX: number;
  startY: number;
  endX: number;
  endY: number;
  viewportWidth: number;
}): boolean;
