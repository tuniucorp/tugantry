const defaultUpdateIntervalMs = 250;

export function createStreamReplyPublisher({ reply, now = Date.now, updateIntervalMs = defaultUpdateIntervalMs }) {
  if (typeof reply !== "function" || typeof now !== "function" || !Number.isFinite(updateIntervalMs) || updateIntervalMs < 0) {
    throw new TypeError("invalid_stream_reply_publisher");
  }

  let started = false;
  let firstContentSent = false;
  let lastContent = "";
  let lastSentAt = 0;

  async function start() {
    if (started) return;
    started = true;
    await reply("正在处理…", false);
    lastSentAt = now();
  }

  async function progress(content) {
    if (typeof content !== "string" || !content || content === lastContent) return false;
    lastContent = content;
    const currentTime = now();
    if (firstContentSent && currentTime - lastSentAt < updateIntervalMs) return false;
    await reply(content, false);
    firstContentSent = true;
    lastSentAt = currentTime;
    return true;
  }

  async function finish(content, fallback = "任务已完成。") {
    const finalContent = content || lastContent || fallback;
    if (!started) await start();
    await reply(finalContent, true);
    return finalContent;
  }

  return {
    start,
    progress,
    finish,
  };
}
