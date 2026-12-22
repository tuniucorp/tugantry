const assistantContinuationError = "Cannot continue from message role: assistant";

export function isPiPostTurnContinuationError(engine, error) {
  return engine === "pi"
    && error instanceof Error
    && error.message === assistantContinuationError;
}

export function completedPiTurnDespitePostTurnError(engine, terminal, error, persistedCompletion = false) {
  return isPiPostTurnContinuationError(engine, error)
    && (terminal?.type === "done" || persistedCompletion);
}
