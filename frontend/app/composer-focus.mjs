/**
 * @param {{ pendingTaskId: string | null, selectedTaskId: string | null, inputDisabled: boolean, workspaceVisible: boolean }} state
 */
export function shouldRestoreComposerFocus(state) {
  return Boolean(
    state.pendingTaskId &&
    state.pendingTaskId === state.selectedTaskId &&
    !state.inputDisabled &&
    state.workspaceVisible,
  );
}
