export function appendVoiceText(current, transcript, maxLength = 32000) {
  const recognized = transcript.trim();
  if (!recognized) return current;
  const separator = current.length === 0 || /\s$/.test(current) ? "" : " ";
  const remaining = maxLength - current.length;
  if (remaining <= separator.length) return current.slice(0, maxLength);
  return `${current}${separator}${recognized.slice(0, remaining - separator.length)}`;
}

export function voiceDuration(seconds) {
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

export function voiceLevel(samples, previous = 0) {
  if (!samples?.length) return 0;
  let sumSquares = 0;
  for (let index = 0; index < samples.length; index++) sumSquares += samples[index] * samples[index];
  const measured = Math.min(1, Math.sqrt(sumSquares / samples.length) * 8);
  return Math.max(measured, Math.max(0, Math.min(1, previous)) * 0.72);
}

export function appendVoiceLevel(levels, level, size = 72) {
  const limit = Math.max(1, Math.floor(size));
  const next = [...(levels || []), Math.max(0, Math.min(1, Number(level) || 0))];
  return next.slice(-limit);
}
