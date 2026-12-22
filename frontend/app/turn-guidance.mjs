function finishAssistant(message) {
  return {
    ...message,
    process: message.process?.map((step) => step?.type === "thinking" && step.active
      ? { ...step, active: false }
      : step?.type === "tool" && step.state === "running" ? { ...step, state: "stopped" } : step),
  };
}

export function appendTurnGuidance(messages, value, engine, turnID = "turn", pending = false, fragmented = false) {
  if (!value || typeof value !== "object" || typeof value.id !== "string" || typeof value.message !== "string" || (!fragmented && !value.message.trim())) return messages;
  const id = `${turnID}:guidance:${value.id}`;
  // A Runtime-native guidance id is only guaranteed to be stable inside one
  // Turn. Match confirmed history by its Turn-scoped message id; the raw id is
  // used across Turn ids only while replacing the optimistic pending message.
  const existingIndex = messages.findIndex((message) => message.id === id || (message.guidancePending && message.guidanceId === value.id));
  if (existingIndex >= 0) {
    const existing = messages[existingIndex];
    if (pending) return messages;
    if (!existing.guidancePending && !Array.isArray(value.attachments)) return messages;
    return messages.map((message, index) => index === existingIndex ? {
      ...message,
      guidancePending: false,
      attachments: Array.isArray(value.attachments) ? value.attachments : message.attachments,
      createdAt: typeof value.createdAt === "string" && value.createdAt ? value.createdAt : message.createdAt,
      actorUsername: typeof value.actorUsername === "string" ? value.actorUsername : message.actorUsername,
    } : message);
  }
  const projected = [...messages];
  const latest = projected.at(-1);
  if (!pending && latest?.role === "assistant") {
    const visible = Boolean(latest.text || latest.process?.length);
    if (visible) projected[projected.length - 1] = finishAssistant(latest);
    else projected.pop();
  }
  projected.push({
    id,
    role: "user",
    kind: "agent",
    guidance: true,
    guidanceId: value.id,
    guidancePending: pending,
    attachments: Array.isArray(value.attachments) ? value.attachments : [],
    text: value.message,
    createdAt: typeof value.createdAt === "string" && value.createdAt ? value.createdAt : new Date().toISOString(),
    engine,
    actorUsername: typeof value.actorUsername === "string" ? value.actorUsername : "",
  });
  return projected;
}

export function removePendingTurnGuidance(messages, guidanceId) {
  return messages.filter((message) => message.guidanceId !== guidanceId || !message.guidancePending);
}
