type ProjectCreationInput = {
  name: string;
  giteaOwner?: string;
  giteaRepository?: string;
  giteaOrigin?: string;
};

type ProjectCreationResult<Project> =
  | { state: "created"; project: Project }
  | { state: "connected"; project: Project }
  | { state: "project_failed"; error: string };

export function createWorkspaceProject<Project>(
  fetcher: typeof fetch,
  input: ProjectCreationInput,
): Promise<ProjectCreationResult<Project>>;

export function configuredGiteaOrigin(value?: string): string;
export function buildGiteaRepositoryURL(owner: string, repository: string, origin?: string): string;
export function projectCreationErrorMessage(code: string): string;
