import { normalizeSMSDispatch } from "./xiaohongshu-sms-dispatch.mjs";
const locatorPattern = /^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/;
const submissionStates = ["pending", "delivered", "rejected", "unknown", "interrupted"];

export function startXiaohongshuObservation({ authorizationId, expiresAt, fetcher, onImage, onError, onChallenge, onSubmission, onSize, onRegion, onDispatch, now = Date.now, schedule = setTimeout, unschedule = clearTimeout }) {
  let stopped = false, timer, timeout, controller, sequence = 0;
  const deadline = Date.parse(expiresAt || "");
  const stop = () => { stopped = true; unschedule(timer); unschedule(timeout); controller?.abort(); onImage(null); onRegion?.(null); onChallenge?.(null); onSubmission?.(null); };
  const fail = () => { stop(); onError(); };
  if (!locatorPattern.test(authorizationId || "") || !Number.isFinite(deadline) || deadline <= now()) { fail(); return stop; }
  async function read() {
    if (stopped) return;
    if (now() >= deadline) { fail(); return; }
    controller = new AbortController();
    timeout = schedule(() => controller.abort(), Math.min(5000, deadline - now()));
    try {
      const response = await fetcher("/api/v1/settings/xiaohongshu/observation", { method: "POST", credentials: "include", cache: "no-store", headers: { "content-type": "application/json" }, body: JSON.stringify({ authorizationId }), signal: controller.signal });
      if (!response.ok) throw new Error("observation_unavailable");
      const value = await response.json();
      if (stopped) return;
      if (now() >= deadline || value.authorizationId !== authorizationId || value.readOnly !== true || typeof value.available !== "boolean") throw new Error("invalid_observation");
      const dispatch = normalizeSMSDispatch(value.smsDispatch);
      onDispatch?.(dispatch);
      if (!value.available) { onImage(null); onRegion?.(null); onChallenge?.(null); }
      else {
        const sms = value.region === "sms";
        const dimensions = sms ? locatorPattern.test(value.challengeId || "") && Number.isInteger(value.width) && value.width >= 200 && value.width <= 641 && Number.isInteger(value.height) && value.height >= 150 && value.height <= 721 : value.region === undefined && value.width === 1280 && value.height === 960;
        if (!Number.isSafeInteger(value.sequence) || value.sequence < sequence || value.sequence < 1 || !dimensions || typeof value.image !== "string" || value.image.length > 192 * 1024 || !/^data:image\/jpeg;base64,[A-Za-z0-9+/=]+$/.test(value.image)) throw new Error("invalid_observation");
        let challenge = null;
        if (value.smsChallenge) {
          const c = value.smsChallenge;
          if (!sms || c.challengeId !== value.challengeId || !["ready", "submitted", "retry"].every(key => typeof c[key] === "boolean")) throw new Error("invalid_observation");
          challenge = { challengeId: c.challengeId, ready: c.ready && dispatch?.state === "accepted", submitted: c.submitted, retry: c.retry };
        }
        sequence = value.sequence;
        onSize?.({ width: value.width, height: value.height });
        onRegion?.(sms ? "sms" : "unknown");
        onChallenge?.(challenge);
        onImage(value.image);
      }
      if (value.submission) {
        const s = value.submission;
        if (!locatorPattern.test(s.submissionId || "") || !locatorPattern.test(s.challengeId || "") || !submissionStates.includes(s.state)) throw new Error("invalid_observation");
        onSubmission?.({ submissionId: s.submissionId, challengeId: s.challengeId, state: s.state });
      }
      timer = schedule(read, 1000);
    } catch { if (!stopped) fail(); }
    finally { unschedule(timeout); }
  }
  void read();
  return stop;
}

export async function submitXiaohongshuSMS({ authorizationId, challengeId, submissionId, code, expiresAt, fetcher, signal, now = Date.now }) {
  if (![authorizationId, challengeId, submissionId].every(value => locatorPattern.test(value || "")) || typeof code !== "string" || !/^[0-9]{6}$/.test(code) || !(Date.parse(expiresAt || "") > now())) throw new Error("invalid_submission");
  const response = await fetcher("/api/v1/settings/xiaohongshu/sms", { method: "POST", credentials: "include", cache: "no-store", headers: { "content-type": "application/json" }, body: JSON.stringify({ authorizationId, challengeId, submissionId, code }), signal });
  code = "";
  if (!response.ok) throw new Error([404, 409].includes(response.status) ? "verification_changed" : "submission_unknown");
  const value = await response.json();
  if (value.authorizationId !== authorizationId || value.challengeId !== challengeId || value.submissionId !== submissionId || !submissionStates.includes(value.state)) throw new Error("submission_unknown");
  return { submissionId, challengeId, state: value.state };
}
