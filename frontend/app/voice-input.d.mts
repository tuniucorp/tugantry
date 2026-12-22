export function appendVoiceText(current: string, transcript: string, maxLength?: number): string;
export function voiceDuration(seconds: number): string;
export function voiceLevel(samples: ArrayLike<number>, previous?: number): number;
export function appendVoiceLevel(levels: number[], level: number, size?: number): number[];
