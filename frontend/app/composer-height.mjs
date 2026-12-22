export function composerTextareaHeight(scrollHeight, lineHeight, paddingBlock = 0, minRows = 2, maxRows = 4) {
  const safeLineHeight = Number.isFinite(lineHeight) && lineHeight > 0 ? lineHeight : 24;
  const safePadding = Number.isFinite(paddingBlock) && paddingBlock > 0 ? paddingBlock : 0;
  const minimum = safeLineHeight * minRows + safePadding;
  const maximum = safeLineHeight * maxRows + safePadding;
  const contentHeight = Number.isFinite(scrollHeight) && scrollHeight > 0 ? scrollHeight : minimum;
  return {
    height: Math.min(maximum, Math.max(minimum, contentHeight)),
    scrollable: contentHeight > maximum,
  };
}

export function resizeComposerTextarea(textarea) {
  if (!textarea) return;
  textarea.style.height = "auto";
  const styles = window.getComputedStyle(textarea);
  const lineHeight = Number.parseFloat(styles.lineHeight);
  const paddingBlock = Number.parseFloat(styles.paddingTop) + Number.parseFloat(styles.paddingBottom);
  const sizing = composerTextareaHeight(textarea.scrollHeight, lineHeight, paddingBlock);
  textarea.style.height = `${sizing.height}px`;
  textarea.style.overflowY = sizing.scrollable ? "auto" : "hidden";
}
