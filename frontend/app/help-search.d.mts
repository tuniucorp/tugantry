export type HelpSearchEntry = { anchor: string; title: string; group: string; text: string; caseId?: string };
export function buildHelpSearchEntries(brandName?: string): HelpSearchEntry[];
export const helpSearchEntries: HelpSearchEntry[];
export function searchHelp(query: string, entries?: HelpSearchEntry[]): Array<HelpSearchEntry & { score: number; snippet: string }>;
