import React from "react";
import { popularSkills } from "./popular-skills.mjs";

type PopularSkill = { id: string; name: string; description: string; origin?: string; available: boolean; enabled: boolean; recentUses?: number };

export function PopularSkillsPanel({ skills, loading, unavailable }: { skills: PopularSkill[]; loading: boolean; unavailable: boolean }) {
  const ranked = popularSkills(skills);
  return <section className="empty popular-skills" aria-labelledby="popular-skills-title">
    <h1 id="popular-skills-title">最近热门使用 Skill</h1>
    <p className="popular-skills-caption">近 30 天 · 平台常用</p>
    {loading ? <p role="status">正在读取热门 Skills…</p> : unavailable ? <p role="status">热门 Skills 暂时不可用</p> : ranked.length === 0 ? <p>暂无可展示的热门 Skill，使用后会逐步生成排行。</p> : <ol className="popular-skills-list">{ranked.map((skill, index) => <li key={skill.id} title={`${skill.name}：${skill.description}`}>
      <span className="popular-skill-rank" aria-hidden="true">{index + 1}</span><strong>{skill.name}</strong><span className="popular-skill-description">{skill.description}</span>
    </li>)}</ol>}
  </section>;
}
