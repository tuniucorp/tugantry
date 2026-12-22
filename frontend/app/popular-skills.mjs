export function popularSkills(skills) {
  return skills.filter(skill => skill.origin !== "personal" && skill.available && skill.enabled && Number.isSafeInteger(skill.recentUses) && skill.recentUses > 0)
    .sort((a, b) => b.recentUses - a.recentUses || a.id.localeCompare(b.id, "en"))
    .slice(0, 10);
}
