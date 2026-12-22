export function popularSkills<T extends { id: string; origin?: string; available: boolean; enabled: boolean; recentUses?: number }>(skills: T[]): T[];
