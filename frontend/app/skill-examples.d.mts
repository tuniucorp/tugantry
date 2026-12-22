export type SkillExample = {
  id: string;
  title: string;
  description: string;
  preparation: string[];
  steps: string[];
  prompt: string;
  followUps: string[];
  expectedResult: string[];
};

export function buildSkillExamples(brandName?: string): Record<string, SkillExample[]>;
export const skillExamples: Record<string, SkillExample[]>;
