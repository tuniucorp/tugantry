export type HelpTopic = {
  title: string;
  paragraphs?: string[];
  bullets?: string[];
  steps?: string[];
};

export type HelpSection = {
  id: string;
  title: string;
  intro: string;
  topics: HelpTopic[];
};

export type SkillHelp = {
  id: string;
  name: string;
  cli: string;
  availability: string;
  summary: string;
  useCases: string[];
  notes: string[];
  links?: Array<{ label: string; href: string }>;
};

export function buildHelpSections(brandName?: string): HelpSection[];
export function buildSkillHelp(brandName?: string): SkillHelp[];
export const helpSections: HelpSection[];
export const skillHelp: SkillHelp[];
