const mask = "【已隐藏】";
const privateText = /token|cookie|authorization|bearer|session|password|secret|\botp\b|api *key|access *key|令牌|密钥|密码|会话标识|凭证|口令|签名|[A-Za-z]{20,}|[A-Za-z\u4e00-\u9fff][A-Za-z\u4e00-\u9fff-]*\.[A-Za-z\u4e00-\u9fff]/iu;

export function normalizeSMSDispatch(value) {
  if (!value || !["init", "send"].includes(value.phase)) return null;
  const result = { state: value.state, phase: value.phase };
  if (["pending", "accepted"].includes(value.state)) {
    return value.reason === undefined && value.message === undefined && value.upstreamCode === undefined && (value.state !== "accepted" || value.phase === "send") ? result : null;
  }
  if (value.state === "unknown") {
    return ["http_error", "network_error", "response_unavailable"].includes(value.reason) && value.message === undefined && value.upstreamCode === undefined ? { ...result, reason: value.reason } : null;
  }
  if (value.state !== "rejected" || !["daily_limit", "upstream_rejected"].includes(value.reason) || !Number.isInteger(value.upstreamCode) || value.upstreamCode === 0 || value.upstreamCode < -2147483648 || value.upstreamCode > 2147483647) return null;
  result.reason = value.reason; result.upstreamCode = value.upstreamCode;
  const text = value.message, plain = typeof text === "string" ? text.replaceAll(mask, "") : "";
  if (typeof text === "string" && text && text.trim() === text && new TextEncoder().encode(text).length <= 240 && /^[\u4e00-\u9fffA-Za-z ,.!?;:()'"\-\[\]，。！？；：、（）]*$/u.test(plain) && /[\u4e00-\u9fffA-Za-z]/u.test(plain) && !privateText.test(plain)) result.message = text;
  if (result.reason === "daily_limit" && (result.upstreamCode !== 40012 || result.message !== "Exceeded today's SMS limit.")) result.reason = "upstream_rejected";
  return result;
}

export function smsDispatchNotice(value) {
  const d = normalizeSMSDispatch(value);
  if (d?.state === "pending") return { title: "正在确认短信发送结果", text: "请保持此页打开，暂时不要重复扫码。" };
  if (d?.state === "accepted") return { title: "输入短信验证码", text: "小红书已受理短信发送，请在收到后输入 6 位验证码。" };
  if (d?.state === "rejected") {
    if (d.reason === "daily_limit") return { title: "今日短信额度已用尽", text: "小红书提示今日短信额度已用尽，本次无法发送验证码。请等待额度恢复后再试。" };
    return { title: d.phase === "init" ? "短信验证暂不可用" : "短信发送被拒绝", text: `${d.phase === "init" ? "短信验证初始化被拒绝" : "小红书拒绝了短信发送"}（错误码 ${d.upstreamCode}）。${d.message || "暂时无法获取具体说明，请稍后核对。"}` };
  }
  const reasons = { http_error: "短信请求返回异常", network_error: "短信请求出现网络异常", response_unavailable: "暂时无法读取有效的短信响应" };
  return { title: "短信发送结果未确认", text: `${reasons[d?.reason] || reasons.response_unavailable}，请重新读取状态，暂时不要重复扫码或提交。` };
}
