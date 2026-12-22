"use client";

import { normalizeSMSDispatch, smsDispatchNotice, type SMSDispatch } from "./xiaohongshu-sms-dispatch.mjs";
import React, { useEffect, useRef, useState } from "react";
import { startXiaohongshuObservation, submitXiaohongshuSMS, type SMSChallenge, type SMSSubmission } from "./xiaohongshu-observation.mjs";
import { createRandomUUID } from "./random-id.mjs";

const receiptText: Record<string, string> = {
  pending: "正在提交验证码，请稍候…",
  delivered: "验证码已提交，正在等待验证结果…",
  rejected: "验证页面已变化，本次输入已停止。请先重新读取授权状态。",
  unknown: "本次输入结果暂不明确，请先读取授权状态，暂时不要重复提交。",
  interrupted: "本次验证已结束，请读取授权状态。",
};

export function XiaohongshuVerificationObservation({ authorizationId, expiresAt, fetcher, smsDispatch }: { authorizationId: string; expiresAt?: string; smsDispatch?: SMSDispatch; fetcher: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response> }) {
  const [dispatch, setDispatch] = useState<SMSDispatch | null>(() => normalizeSMSDispatch(smsDispatch));
  const notice = smsDispatchNotice(dispatch);
  const sendAccepted = dispatch?.state === "accepted";
  const [image, setImage] = useState<string | null>(null);
  const [unavailable, setUnavailable] = useState(false);
  const [revision, setRevision] = useState(0);
  const [size, setSize] = useState({ width: 1280, height: 960 });
  const [challenge, setChallenge] = useState<SMSChallenge | null>(null);
  const [code, setCode] = useState("");
  const [submission, setSubmission] = useState<SMSSubmission | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [smsSeen, setSmsSeen] = useState(false);
  const [region, setRegion] = useState<"sms" | "unknown" | null>(null);
  const [showOtherVerification, setShowOtherVerification] = useState(false);
  const request = useRef<AbortController | null>(null);
  const generation = useRef(0);
  const ownSubmission = useRef("");
  const busy = useRef(false);
  const lastChallengeId = useRef("");
  const canSubmit = Boolean(sendAccepted && challenge?.ready && submission?.challengeId !== challenge.challengeId);
  const waiting = smsSeen && sendAccepted && Boolean(submission || challenge?.submitted || !challenge);
  const showSMS = (smsSeen || Boolean(dispatch)) && !showOtherVerification;
  useEffect(() => {
    generation.current++;
    request.current?.abort();
    setCode(""); setSubmission(null); setSubmitting(false);
    ownSubmission.current = ""; busy.current = false;
    lastChallengeId.current = "";
    setSmsSeen(false); setShowOtherVerification(false);
    setDispatch(normalizeSMSDispatch(smsDispatch));
  }, [authorizationId]);
  useEffect(() => {
    generation.current++;
    setImage(null);
    setUnavailable(false);
    setCode(""); setSubmitting(false);
    if (busy.current) setSubmission(value => value ? { ...value, state: "unknown" } : value);
    busy.current = false;
    const stop = startXiaohongshuObservation({ authorizationId, expiresAt, fetcher, onImage: setImage,
      onRegion: value => { setRegion(value); if (value === "sms") setSmsSeen(true); },
      onError: () => { request.current?.abort(); setCode(""); setChallenge(null); setUnavailable(true);
        setDispatch(value => value?.state === "rejected" ? value : value ? { state: "unknown", phase: value.phase, reason: "response_unavailable" } : null); },
      onDispatch: value => {
        setDispatch(previous => value || (previous?.state === "rejected" ? previous : null));
        if (value) setSmsSeen(true);
        if (value?.state !== "accepted") { setCode(""); request.current?.abort(); }
      },
      onChallenge: value => {
        setChallenge(value);
        if (!value?.ready) setCode("");
        if (!value) return;
        setSmsSeen(true); setShowOtherVerification(false);
        // 缺帧不等于新组件；仅新的有效代次清理本人的提交回执。
        if (value.challengeId !== lastChallengeId.current) {
          lastChallengeId.current = value.challengeId;
          generation.current++; request.current?.abort();
          setCode(""); setSubmission(null); setSubmitting(false);
          ownSubmission.current = ""; busy.current = false;
        }
      },
      onSize: setSize, onSubmission: value => { if (value?.submissionId === ownSubmission.current) setSubmission(value); } });
    const stopAll = () => { generation.current++; stop(); request.current?.abort(); setCode(""); };
    window.addEventListener("pagehide", stopAll);
    return () => { window.removeEventListener("pagehide", stopAll); stopAll(); };
  }, [authorizationId, expiresAt, fetcher, revision]);
  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (busy.current || !challenge?.ready || !canSubmit || !/^[0-9]{6}$/.test(code)) return;
    const version = generation.current, submissionId = createRandomUUID(), challengeId = challenge.challengeId;
    const controller = new AbortController(); request.current = controller;
    busy.current = true; setSubmitting(true); setCode(""); ownSubmission.current = submissionId;
    setSubmission({ submissionId, challengeId, state: "pending" });
    const remaining = Date.parse(expiresAt || "") - Date.now();
    const timeout = setTimeout(() => controller.abort(), Math.max(1, Math.min(5000, remaining)));
    try {
      const value = await submitXiaohongshuSMS({ authorizationId, challengeId, submissionId, code, expiresAt, fetcher, signal: controller.signal });
      if (version === generation.current) setSubmission(value);
    } catch (error) {
      if (version === generation.current) setSubmission({ submissionId, challengeId, state: error instanceof Error && error.message === "verification_changed" ? "rejected" : "unknown" });
    } finally {
      clearTimeout(timeout);
      if (version === generation.current) { busy.current = false; setSubmitting(false); }
    }
  }
  return <section className={`xiaohongshu-verification-observation${showSMS ? " xiaohongshu-sms-verification" : ""}`} aria-label="小红书安全验证">
    {showSMS ? <>
      <span className="xiaohongshu-sms-icon" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round"><rect x="6" y="2" width="12" height="20" rx="3" /><path d="M10 5h4M11 18h2" /></svg></span>
      <div className="xiaohongshu-verification-heading"><h2>{waiting ? "正在等待小红书验证" : notice.title}</h2><p>{waiting ? "提交后还需等待小红书完成校验和登录。" : notice.text}</p></div>
    </> : <>
      <h2>小红书安全验证</h2>
      <p>如手机 App 出现验证提示，请在手机完成。下方画面仅供查看。</p>
      {image ? <img className="xiaohongshu-verification-preview" src={image} alt="本次小红书登录验证页面的只读画面" width={size.width} height={size.height} style={{ display: "block", width: "100%", height: "auto", maxWidth: size.width }} /> : <p role="status">{unavailable ? "暂时无法读取验证页面，请先核对当前授权状态。" : "正在读取验证要求，请保持此页打开…"}</p>}
    </>}
    {showSMS && sendAccepted && challenge && !waiting && <form className="xiaohongshu-sms-form" onSubmit={submit}>
      <label htmlFor="xiaohongshu-sms-code">短信验证码</label>
      <input id="xiaohongshu-sms-code" type="password" inputMode="numeric" autoComplete="one-time-code" maxLength={6} pattern="[0-9]{6}" placeholder="6 位验证码" aria-describedby="xiaohongshu-sms-help" value={code} onChange={event => setCode(event.target.value.replace(/[^0-9]/g, "").slice(0, 6))} disabled={!canSubmit || submitting} />
      <button type="submit" disabled={!canSubmit || submitting || !/^[0-9]{6}$/.test(code)}>{submitting || submission?.state === "pending" ? "正在验证…" : submission?.state === "delivered" || challenge.submitted ? "已提交" : "验证并继续"}</button>
      {challenge.retry && !submission && <p className="xiaohongshu-sms-status" role="status">验证码未通过，请核对后重新输入。</p>}
    </form>}
    {showSMS && sendAccepted && submission && <p className="xiaohongshu-sms-status" role="status">{receiptText[submission.state] || receiptText.unknown}</p>}
    {showSMS && sendAccepted && !submission && waiting && <p className="xiaohongshu-sms-status" role="status">{challenge?.submitted ? "本次验证码已提交，请等待授权结果。" : unavailable ? "暂时无法读取验证状态，请重新读取。" : "正在读取验证状态，暂时不要重复提交。"}</p>}
    {showSMS && <p className="xiaohongshu-sms-footnote" id="xiaohongshu-sms-help">{Number.isFinite(Date.parse(expiresAt || "")) ? `本次验证有效至 ${new Date(expiresAt!).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", second: "2-digit" })}，结果返回后会自动更新。` : "请保持此页打开，授权结果会自动更新。"}</p>}
    {smsSeen && region === "unknown" && image && <button type="button" onClick={() => setShowOtherVerification(value => !value)}>{showOtherVerification ? "返回验证状态" : "查看其他验证要求"}</button>}
    {(unavailable || showSMS && (!dispatch || dispatch.state === "unknown")) && <button type="button" onClick={() => setRevision(value => value + 1)}>重新读取验证页面</button>}
  </section>;
}
