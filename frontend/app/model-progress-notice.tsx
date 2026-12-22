"use client";

import { useEffect, useState } from "react";
import { modelProgressText, type ModelProgress } from "./model-progress.mjs";

export function ModelProgressNotice({ progress }: { progress: ModelProgress }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    setNow(Date.now());
    if (progress.phase !== "model_waiting") return;
    const remaining = Math.max(0, Date.parse(progress.startedAt) + 30_000 - Date.now());
    const timer = setTimeout(() => setNow(Math.max(Date.now(), Date.parse(progress.startedAt) + 30_000)), Math.min(remaining, 30_000));
    return () => clearTimeout(timer);
  }, [progress.phase, progress.startedAt]);
  return <p className="model-progress-notice" role="status">{modelProgressText(progress, now)}</p>;
}
