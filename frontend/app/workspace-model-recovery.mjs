// Only bootstrap reads are replayable. Never reuse this helper for Turns or mutations.
export async function loadModelCompatibleWorkspace(read, update, onUpdating) {
  const response = await read();
  if (response.status !== 409 || (await response.clone().json().catch(() => ({})))?.error !== "runtime_personal_model_unsupported") {
    return { response, updated: false };
  }
  onUpdating();
  const result = await update().catch(() => null);
  const body = result ? await result.json().catch(() => ({})) : {};
  if (body?.error === "runtime_busy") throw new Error("当前任务正在运行，未更新运行环境。请在任务结束后重试。");
  if (result && !result.ok && result.status < 500) throw new Error("当前运行环境不支持所选模型，未能加载兼容版本。");
  // The old Pod may already have stopped when the gateway loses the reply.
  // Reconcile by reading the workspace through its normal readiness gate. Never repeat the POST.
  const workspace = await read();
  if (!workspace.ok) throw new Error("未能确认工作区已加载兼容版本，请稍后重试。");
  return { response: workspace, updated: true };
}
