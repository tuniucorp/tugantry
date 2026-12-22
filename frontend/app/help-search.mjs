import { APP_BRAND_NAME } from "./brand.mjs";
import { buildHelpSections, buildSkillHelp } from "./help-content.mjs";
import { buildSkillExamples } from "./skill-examples.mjs";
import { workflowCases } from "./workflow-cases.mjs";

// 从页面使用的同一份文案建立本地索引；搜索词不发送到服务端，也不搜索用户任务与业务数据。
/**
 * Builds local help search index entries parameterized by runtime brand name.
 */
export function buildHelpSearchEntries(brandName = APP_BRAND_NAME) {
  const helpSections = buildHelpSections(brandName);
  const skillHelp = buildSkillHelp(brandName);
  const skillExamples = buildSkillExamples(brandName);
  return [
  ...helpSections.flatMap(section => [
    { anchor: `help-${section.id}`, title: section.title, group: "使用帮助", text: section.intro },
    ...section.topics.map((topic, index) => ({
      anchor: `help-topic-${section.id}-${index}`, title: topic.title, group: section.title,
      text: [...(topic.paragraphs || []), ...(topic.steps || []), ...(topic.bullets || [])].join(" "),
    })),
  ]),
  ...skillHelp.flatMap(skill => [
    { anchor: `help-skill-${skill.id}`, title: skill.name, group: "Skill 教程", text: [skill.summary, skill.availability, ...skill.notes, ...skill.useCases, ...(skill.links || []).map(link => link.label)].join(" ") },
    ...(skillExamples[skill.id] || []).map(example => ({
      anchor: `help-example-${skill.id}-${example.id}`, title: example.title, group: skill.name,
      text: [example.description, ...example.preparation, ...example.steps, example.prompt, ...example.followUps, ...example.expectedResult].join(" "),
    })),
  ]),
  ...workflowCases.map(item => ({
    anchor: `help-case-${item.id}`, caseId: item.id, title: item.title, group: "使用案例",
    text: [item.description, item.audience, item.output, ...item.preparation, ...item.stages.map(stage => stage.text), ...(typeof item.prompt === "string" ? [item.prompt] : item.prompt.flatMap(prompt => [prompt.title, prompt.text])), ...item.checks, item.followUp].join(" "),
  })),
];
}

export const helpSearchEntries = buildHelpSearchEntries();

export function searchHelp(query, entries = helpSearchEntries) {
  const terms = query.trim().toLocaleLowerCase().split(/\s+/).filter(Boolean);
  if (!terms.length) return [];
  return entries.flatMap(entry => {
    const title = entry.title.toLocaleLowerCase();
    const text = entry.text.toLocaleLowerCase();
    const searchable = `${title} ${entry.group.toLocaleLowerCase()} ${text}`;
    if (!terms.every(term => searchable.includes(term))) return [];
    const match = terms.map(term => text.indexOf(term)).filter(index => index >= 0);
    const start = match.length ? Math.max(0, Math.min(...match) - 16) : 0;
    return [{ ...entry, score: terms.filter(term => title.includes(term)).length,
      snippet: `${start > 0 ? "…" : ""}${entry.text.slice(start, start + 90)}${entry.text.length > start + 90 ? "…" : ""}` }];
  }).sort((a, b) => b.score - a.score);
}
