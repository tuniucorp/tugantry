export function composerTextareaHeight(
  scrollHeight: number,
  lineHeight: number,
  paddingBlock?: number,
  minRows?: number,
  maxRows?: number,
): { height: number; scrollable: boolean };

export function resizeComposerTextarea(textarea: HTMLTextAreaElement | null): void;
