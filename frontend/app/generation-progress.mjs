export const DEFAULT_VIDEO_ESTIMATE_MODEL = {
  base_seconds: 65,
  ref_seconds: 1625,
  ref_pixels: 1280 * 736,
  ref_latent_frames: 72,
  exponent: 1.75,
};

function isFiniteNumber(value) {
  return typeof value === "number" && Number.isFinite(value);
}

function validEstimateModel(model) {
  if (!model || typeof model !== "object") return DEFAULT_VIDEO_ESTIMATE_MODEL;
  const keys = ["base_seconds", "ref_seconds", "ref_pixels", "ref_latent_frames", "exponent"];
  if (!keys.every(key => isFiniteNumber(model[key]) && model[key] > 0)) return DEFAULT_VIDEO_ESTIMATE_MODEL;
  return model;
}

export function parseServerClockOffset(headers, nowMs = Date.now()) {
  if (!headers || typeof headers.get !== "function" || !isFiniteNumber(nowMs)) return 0;
  const raw = headers.get("x-server-time");
  if (raw !== null && raw !== undefined && /^\d+(\.\d+)?$/.test(String(raw).trim())) {
    const serverSec = Number(String(raw).trim());
    if (serverSec > 1_000_000_000) {
      const offset = serverSec - nowMs / 1000;
      return Math.abs(offset) < 86400 * 365 ? offset : 0;
    }
  }
  const dateHeader = headers.get("date");
  if (dateHeader) {
    const parsedMs = Date.parse(dateHeader);
    if (Number.isFinite(parsedMs) && parsedMs > 1_000_000_000_000) {
      const offset = (parsedMs - nowMs) / 1000;
      return Math.abs(offset) < 86400 * 365 ? offset : 0;
    }
  }
  return 0;
}

export function formatElapsedZh(seconds) {
  const total = Math.max(0, Math.floor(isFiniteNumber(seconds) ? seconds : 0));
  if (total < 60) return `${total} 秒`;
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor((total % 3600) / 60);
  const secs = total % 60;
  if (hours > 0) return `${hours} 小时 ${String(minutes).padStart(2, "0")} 分`;
  return `${minutes} 分 ${String(secs).padStart(2, "0")} 秒`;
}

export function formatApproxZh(seconds) {
  const total = Math.max(1, Math.round(isFiniteNumber(seconds) ? seconds : 1));
  if (total < 60) return "不到 1 分钟";
  const minutes = Math.round(total / 60);
  if (minutes < 60) return `约 ${minutes} 分钟`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest === 0 ? `约 ${hours} 小时` : `约 ${hours} 小时 ${String(rest).padStart(2, "0")} 分钟`;
}

export function estimateVideoSeconds(format, durationSeconds, model) {
  if (!format || !isFiniteNumber(format.width) || !isFiniteNumber(format.height) || format.width <= 0 || format.height <= 0) {
    return null;
  }
  if (!Number.isInteger(durationSeconds) || durationSeconds < 4 || durationSeconds > 15) {
    return null;
  }
  const m = validEstimateModel(model);
  const canvasW = Math.ceil(format.width / 32) * 32;
  const canvasH = Math.ceil(format.height / 32) * 32;
  const frames = durationSeconds === 10 ? 243 : 24 * durationSeconds + ((5 - (24 * durationSeconds) % 17) + 17) % 17;
  const latentFrames = Math.round((frames * m.ref_latent_frames) / 243);
  const scale = ((canvasW * canvasH) / m.ref_pixels) * (latentFrames / m.ref_latent_frames);
  return Math.max(30, Math.round(m.base_seconds + m.ref_seconds * scale ** m.exponent));
}

export function estimateVideoHint(format, durationSeconds, model) {
  const seconds = estimateVideoSeconds(format, durationSeconds, model);
  if (seconds === null) return "";
  const base = `单条参考耗时${formatApproxZh(seconds)}（不含排队）`;
  return seconds >= 900 ? `${base}，建议先用 480p 或 5 秒试效果` : base;
}

export function describeJobProgress(job, nowSec) {
  const state = job?.state || "";
  const p = job?.progress && typeof job.progress === "object" ? job.progress : null;
  const now = isFiniteNumber(nowSec) ? nowSec : Date.now() / 1000;

  if (state === "queued") {
    const ahead = Number.isInteger(p?.queue_ahead) && p.queue_ahead >= 0 ? p.queue_ahead : null;
    const primaryText = ahead === null ? "等待进入生成队列"
      : ahead === 0 ? "即将开始生成"
      : `前面还有 ${ahead} 个任务排队`;
    let clockText = "";
    if (ahead !== null && ahead > 0 && isFiniteNumber(p?.estimated_start_at)) {
      const waitSec = p.estimated_start_at - now;
      if (waitSec >= 30) clockText = `预计等待${formatApproxZh(waitSec)}`;
    }
    return { barPercent: null, indeterminate: false, primaryText, clockText, tone: "active" };
  }

  if (state === "submission_unknown") {
    return {
      barPercent: null,
      indeterminate: false,
      primaryText: "正在核对生成状态，若长时间无进展请联系技术支持",
      clockText: "",
      tone: "warning",
    };
  }

  if (state === "ready") {
    return {
      barPercent: 98,
      indeterminate: false,
      primaryText: "生成完成，正在保存到作品库…",
      clockText: "",
      tone: "active",
    };
  }

  if (state === "cancelling") {
    const hasSteps = Number.isInteger(p?.step) && Number.isInteger(p?.total_steps) && p.total_steps > 0;
    const suffix = hasSteps ? `（当前 ${p.step}/${p.total_steps} 步）` : "";
    const barPercent = isFiniteNumber(p?.percent) ? Math.min(98, Math.max(0, Math.round(p.percent))) : null;
    return {
      barPercent,
      indeterminate: false,
      primaryText: `正在取消${suffix}，等待当前任务结束后丢弃结果`,
      clockText: "",
      tone: "warning",
    };
  }

  if (state === "submitting") {
    return {
      barPercent: 2,
      indeterminate: true,
      primaryText: "正在提交到生成引擎…",
      clockText: "",
      tone: "active",
    };
  }

  if (!p) {
    return { barPercent: null, indeterminate: true, primaryText: "正在生成中…", clockText: "", tone: "active" };
  }

  const barPercent = isFiniteNumber(p.percent) ? Math.min(98, Math.max(0, Math.round(p.percent))) : null;
  const label = typeof p.phase_label === "string" && p.phase_label ? p.phase_label : "正在生成";
  const hasSteps = p.phase === "sampling" && Number.isInteger(p.step) && Number.isInteger(p.total_steps) && p.total_steps > 0;
  let primaryText = label;
  if (barPercent !== null) {
    primaryText += ` · ${barPercent}%`;
  }
  if (hasSteps) {
    primaryText += `（${p.step}/${p.total_steps} 步）`;
  }

  const clockParts = [];
  if (isFiniteNumber(p.started_at)) {
    clockParts.push(`已用 ${formatElapsedZh(now - p.started_at)}`);
  }
  if (isFiniteNumber(p.estimated_ready_at)) {
    const remaining = p.estimated_ready_at - now;
    clockParts.push(remaining >= 15 ? `预计还剩${formatApproxZh(remaining)}` : "即将完成");
  } else if (isFiniteNumber(p.estimated_total_seconds) && p.estimated_total_seconds > 0) {
    clockParts.push(`预计总耗时${formatApproxZh(p.estimated_total_seconds)}`);
  }

  return {
    barPercent,
    indeterminate: barPercent === null,
    primaryText,
    clockText: clockParts.join(" · "),
    tone: "active",
  };
}
