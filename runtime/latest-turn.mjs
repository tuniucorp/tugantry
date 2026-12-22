export async function replaceLatestTurn(session) {
  const branch = session.sessionManager.getBranch();
  const latestUser = branch.findLast((entry) => entry?.type === "message" && entry.message?.role === "user");
  if (!latestUser) throw new Error("latest_turn_not_found");
  const result = await session.navigateTree(latestUser.id, { summarize: false });
  if (result.cancelled) throw new Error("replace_latest_cancelled");
  return latestUser.id;
}
