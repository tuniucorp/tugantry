export function mergeAdjacent(scenes) {
  const groups = [];
  for (const scene of scenes) {
    const current = groups.at(-1);
    if (!current) groups.push([scene]);
    else {
      const duration = scene.end - current[0].start;
      const similar = cosine(averageVectors(current.map((item) => item.textEmbedding)), scene.textEmbedding) >= 0.78;
      if (duration <= 90 && (similar || current.at(-1).end - current[0].start < 8 || scene.end - scene.start < 5)) current.push(scene);
      else groups.push([scene]);
    }
  }
  return groups;
}

export function histogram(buffer) {
  const vector = Array(24).fill(0);
  for (let index = 0; index + 2 < buffer.length; index += 3) {
    vector[Math.floor(buffer[index] / 32)] += 1;
    vector[8 + Math.floor(buffer[index + 1] / 32)] += 1;
    vector[16 + Math.floor(buffer[index + 2] / 32)] += 1;
  }
  const norm = Math.sqrt(vector.reduce((sum, value) => sum + value * value, 0)) || 1;
  return vector.map((value) => value / norm);
}

export function averageVectors(vectors) {
  if (!vectors.length) return [];
  const result = Array(vectors[0].length).fill(0);
  for (const vector of vectors) for (let index = 0; index < result.length; index += 1) result[index] += vector[index] / vectors.length;
  return result;
}

export function cosine(a, b) {
  if (!a.length || a.length !== b.length) return 0;
  let dot = 0, left = 0, right = 0;
  for (let index = 0; index < a.length; index += 1) { dot += a[index] * b[index]; left += a[index] ** 2; right += b[index] ** 2; }
  return left && right ? dot / Math.sqrt(left * right) : 0;
}
