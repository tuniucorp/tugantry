import { normalizeSMSDispatch, smsDispatchNotice } from "./xiaohongshu-sms-dispatch.mjs";

export function xiaohongshuFailureText(reason, smsDispatch) {
  const dispatch = normalizeSMSDispatch(smsDispatch);
  if (reason === "verification_required" && ["rejected", "unknown"].includes(dispatch?.state)) return `本次授权已结束。${smsDispatchNotice(dispatch).text}`;
  const messages = {
    xiaohongshu_busy: "当前有其他用户正在扫码授权，或服务暂时繁忙，请稍后重试。",
    browser_unavailable: "小红书授权服务缺少浏览器运行环境，请联系管理员。",
    browser_launch_failed: "小红书授权浏览器启动失败，请稍后重试；持续失败请联系管理员。",
    authorization_interrupted: "本次扫码授权已中断，请重新发起。",
    qr_expired: "二维码已过期，请重新生成并在手机端完成确认。",
    status_poll_failed: "扫码状态查询连续失败，请检查网络后重新生成二维码。",
    confirmation_missing_user: "手机端已确认，但小红书没有返回有效账号，请重新授权。",
    session_completion_failed: "手机端已确认，但小红书未能建立登录会话，请重新授权。",
    cookie_incomplete: "小红书返回的登录状态不完整，请重新授权。",
    verification_required: "小红书要求额外验证，本次扫码已结束，旧二维码无法继续使用。",
    signature_verification_failed: "小红书登录校验未通过，请联系管理员排查。",
    risk_controlled: "本次登录触发了小红书安全风控，请稍后在常用网络环境重试。",
    upstream_response_invalid: "小红书返回了无法识别的登录响应，请稍后重试。",
    upstream_api_error: "小红书登录接口返回异常，请稍后重试。",
  };
  return Object.hasOwn(messages, reason || "") ? messages[reason] : "本次扫码登录未完成，请重新发起。";
}

export function xiaohongshuStartFailure(status, code) {
  return { state: "failed", error: status === 429 && code === "xiaohongshu_busy" ? "xiaohongshu_busy" : "authorization_start_failed" };
}

export function xiaohongshuStatusUnavailable(current) {
  return { ...(current || { state: "unavailable" }), statusUnavailable: true };
}

export function xiaohongshuProgressTitle(status) {
  if (status?.state === "persisting") return "正在安全保存登录状态";
  if (status?.stage === "awaiting_verification") return "小红书要求额外验证，正在等待结果";
  return status?.state === "confirming" ? "手机端已确认，正在建立登录会话" : "正在生成登录二维码";
}

export function xiaohongshuProgressText(status) {
  return status?.stage === "awaiting_verification"
    ? "如手机 App 出现验证提示，请完成验证。请保持此页打开，暂时不要重复扫码。"
    : "请保持当前页面打开，完成后会自动更新。";
}
