export type WorkflowCase = {
  id: string;
  category: string;
  title: string;
  description: string;
  output: string;
  audience: string;
  validation: "pending";
  preparation: string[];
  stages: Array<{ skillId: string; text: string }>;
  prompt: string | Array<{ title: string; text: string }>;
  checks: string[];
  followUp: string;
};
export const workflowCases: WorkflowCase[];
