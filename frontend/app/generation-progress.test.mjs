import assert from "node:assert/strict";
import test from "node:test";
import {
  describeJobProgress,
  estimateVideoHint,
  estimateVideoSeconds,
  formatApproxZh,
  formatElapsedZh,
  parseServerClockOffset,
} from "./generation-progress.mjs";

test("parseServerClockOffset prefers X-Server-Time, falls back to Date, and guards invalid values", () => {
  const nowMs = 1_797_236_000_000;
  assert.equal(parseServerClockOffset(new Headers({ "X-Server-Time": "1797236300" }), nowMs), 300);
  const dateHeader = new Date(nowMs - 120_000).toUTCString();
  assert.equal(parseServerClockOffset(new Headers({ Date: dateHeader }), nowMs), -120);
  assert.equal(parseServerClockOffset(new Headers(), nowMs), 0);
  assert.equal(parseServerClockOffset(new Headers({ "X-Server-Time": "invalid" }), nowMs), 0);
});

test("formatters produce clear Chinese elapsed and approximate durations", () => {
  assert.equal(formatElapsedZh(-5), "0 秒");
  assert.equal(formatElapsedZh(45), "45 秒");
  assert.equal(formatElapsedZh(980), "16 分 20 秒");
  assert.equal(formatElapsedZh(3900), "1 小时 05 分");
  assert.equal(formatApproxZh(25), "不到 1 分钟");
  assert.equal(formatApproxZh(660), "约 11 分钟");
  assert.equal(formatApproxZh(3600), "约 1 小时");
  assert.equal(formatApproxZh(3900), "约 1 小时 05 分钟");
});

test("estimateVideoSeconds and estimateVideoHint align with 106 baselines and suggest quick drafts for long jobs", () => {
  const portrait720 = { width: 720, height: 1280 };
  const landscape480 = { width: 854, height: 480 };
  assert.equal(estimateVideoSeconds(portrait720, 10), 1690);
  const short480 = estimateVideoHint(landscape480, 5);
  assert.match(short480, /单条参考耗时约 3 分钟（不含排队）$/);
  const long720 = estimateVideoHint(portrait720, 10);
  assert.match(long720, /约 28 分钟（不含排队），建议先用 480p 或 5 秒试效果/);
  const customFast = estimateVideoSeconds(portrait720, 10, {
    base_seconds: 20, ref_seconds: 280, ref_pixels: 1280 * 736, ref_latent_frames: 72, exponent: 1.5,
  });
  assert.equal(customFast, 300);
});

test("describeJobProgress covers queued, running, multi-image, overrun, cancelling, unknown, and legacy jobs", () => {
  const queuedAhead = describeJobProgress({
    state: "queued",
    progress: { phase: "queued", queue_ahead: 2, estimated_start_at: 2500 },
  }, 1000);
  assert.equal(queuedAhead.barPercent, null);
  assert.equal(queuedAhead.primaryText, "前面还有 2 个任务排队");
  assert.equal(queuedAhead.clockText, "预计等待约 25 分钟");

  const queuedNext = describeJobProgress({
    state: "queued",
    progress: { phase: "queued", queue_ahead: 0, estimated_start_at: null },
  }, 1000);
  assert.equal(queuedNext.primaryText, "即将开始生成");
  assert.equal(queuedNext.clockText, "");

  const sampling = describeJobProgress({
    state: "running",
    progress: {
      phase: "sampling",
      phase_label: "视频采样",
      percent: 56,
      step: 12,
      total_steps: 20,
      started_at: 1000,
      estimated_ready_at: 2660,
    },
  }, 1980);
  assert.equal(sampling.barPercent, 56);
  assert.equal(sampling.primaryText, "视频采样 · 56%（12/20 步）");
  assert.equal(sampling.clockText, "已用 16 分 20 秒 · 预计还剩约 11 分钟");

  const overrun = describeJobProgress({
    state: "running",
    progress: {
      phase: "sampling",
      phase_label: "视频采样",
      percent: 86,
      step: 19,
      total_steps: 20,
      started_at: 1000,
      estimated_ready_at: 2660,
    },
  }, 2700);
  assert.equal(overrun.clockText, "已用 28 分 20 秒 · 即将完成");

  const cancelling = describeJobProgress({
    state: "cancelling",
    progress: { phase: "sampling", percent: 56, step: 12, total_steps: 20 },
  }, 1980);
  assert.equal(cancelling.tone, "warning");
  assert.match(cancelling.primaryText, /正在取消（当前 12\/20 步）/);

  const unknown = describeJobProgress({ state: "submission_unknown" }, 1980);
  assert.equal(unknown.tone, "warning");
  assert.equal(unknown.barPercent, null);

  const ready = describeJobProgress({ state: "ready" }, 1980);
  assert.equal(ready.barPercent, 98);

  const legacy = describeJobProgress({ state: "running" }, 1980);
  assert.equal(legacy.indeterminate, true);
  assert.equal(legacy.primaryText, "正在生成中…");
});
