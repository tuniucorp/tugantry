export function configuredGiteaOrigin(value = typeof process !== "undefined" && process.env ? process.env.NEXT_PUBLIC_GITEA_URL || "" : "") {
  const trimmed = String(value || "").trim().replace(/\/+$/, "");
  if (!trimmed) return "";
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === "https:" || parsed.protocol === "http:" ? trimmed : "";
  } catch {
    return "";
  }
}

export function buildGiteaRepositoryURL(owner, repository, origin = configuredGiteaOrigin()) {
  const base = configuredGiteaOrigin(origin);
  return base ? `${base}/${owner}/${repository}.git` : "";
}

export function projectCreationErrorMessage(code) {
  switch (code) {
    case "unsupported_repository_provider": return "暂不支持该仓库类型，请使用 Gitea 仓库。";
    case "scm_default_branch_unavailable": return "代码库没有 develop 或 main 分支。";
    case "project_default_branch_unavailable": return "项目还没有可用的权威分支，请重新打开项目后重试。";
    case "project_default_branch_conflict": return "项目分支存在冲突或正被其他任务使用，请先核对项目和任务分支后重试。";
    case "gitea_unavailable": return "当前未配置 Gitea 服务地址。";
    case "gitea_not_authorized": return "请先在“Skills → SCM 代码协作 → 授权配置”中完成 Gitea 授权后重试。";
    case "gitea_authorization_unavailable": return "暂时无法检查 Gitea 授权，请稍后重试。";
    case "gitea_operation_failed": return "代码库拉取失败，请检查 Gitea 授权和仓库信息后重试。";
    default: return "项目创建失败，请稍后重试。";
  }
}

export async function createWorkspaceProject(fetcher, input) {
  const hasGiteaRepository = Boolean(input.giteaOwner && input.giteaRepository);
  const giteaRepositoryUrl = hasGiteaRepository ? buildGiteaRepositoryURL(input.giteaOwner, input.giteaRepository, input.giteaOrigin) : "";
  const projectResponse = await fetcher("/api/v1/projects", {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      name: input.name,
      ...(hasGiteaRepository ? {
        giteaOwner: input.giteaOwner,
        giteaRepository: input.giteaRepository,
        ...(giteaRepositoryUrl ? { repositoryUrl: giteaRepositoryUrl } : {}),
      } : {}),
    }),
  });
  const projectBody = await projectResponse.json();
  if (projectResponse.status >= 500 && !projectBody?.error) throw new Error("unknown_project_creation_result");
  if (!projectResponse.ok) return { state: "project_failed", error: projectBody.error || "project_create_failed" };
  return { state: hasGiteaRepository ? "connected" : "created", project: projectBody };
}
