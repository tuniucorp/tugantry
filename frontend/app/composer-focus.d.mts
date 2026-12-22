export type ComposerFocusState = {
  pendingTaskId: string | null;
  selectedTaskId: string | null;
  inputDisabled: boolean;
  workspaceVisible: boolean;
};

export function shouldRestoreComposerFocus(state: ComposerFocusState): boolean;
