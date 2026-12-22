"use client";

import { useEffect, useRef, useState } from "react";
import { useBrand } from "./brand-provider";
import { generationMedia } from "./generation-media.mjs";
import { describeJobProgress, parseServerClockOffset, type FluxJobProgress } from "./generation-progress.mjs";

type Status = {
  state: string;
  provider?: string;
  title?: string;
  kind?: "image" | "video";
  contentUrl?: string;
  contentType?: string;
  images?: { index: number; filename: string; contentUrl: string }[];
  error?: string;
  progress?: FluxJobProgress;
};

const states: Record<string, string> = {
  loading: "正在读取",
  offline: "暂时无法读取状态",
  pending: "等待确认",
  executing: "正在提交",
  submitting: "正在提交",
  accepted: "已受理",
  queued: "排队中",
  running: "正在生成",
  submission_unknown: "正在核实生成状态",
  unknown: "提交结果待核实",
  cancelling: "正在取消",
  cancelled: "已取消",
  aborted: "已取消",
  ready: "正在保存作品",
  delivered: "作品已就绪",
  expired: "已过期",
  failed: "生成失败",
  unavailable: "此作品不可访问",
};

const reasons: Record<string, string> = {
  authorization_denied: "当前账号缺少生成权限",
  queue_full: "生成队列已满",
  scratch_full: "生成服务存储空间不足",
  engine_not_configured: "该生成引擎暂不可用",
  preview_replaced: "已由新版规格取代",
  request_rejected: "生成服务拒绝了该请求",
  recovery_window_elapsed: "已超过可安全重试的期限",
  idempotency_conflict: "请求与已登记内容不一致",
  receipt_unconfirmed: "正在核实提交回执",
  submission_unconfirmed: "正在核实提交回执",
  recovery_capabilities_unavailable: "正在等待确认服务的恢复条件",
};

const terminal = new Set(["aborted", "cancelled", "expired", "failed", "unknown", "unavailable", "delivered"]);
const activeProgressStates = new Set(["queued", "submitting", "running", "ready", "cancelling", "submission_unknown"]);

function generationErrorReason(code: string | undefined, brandName: string): string {
  if (!code) return "";
  if (code === "employee_authorization_required") return `请重新登录 ${brandName}，系统会继续提交`;
  if (code === "niuflux_authorization_required") return `请重新登录 ${brandName} 以授权 NiuFlux AI 素材生成`;
  return Object.hasOwn(reasons, code) ? reasons[code] : "";
}

export function GenerationCard({ url }: { url: string }) {
  const brand = useBrand();
  const root = useRef<HTMLElement>(null);
  const [status, setStatus] = useState<Status>({ state: "loading" });
  const [clockOffset, setClockOffset] = useState(0);
  const [nowSec, setNowSec] = useState(() => Date.now() / 1000);
  const showProgress = !status.contentUrl && activeProgressStates.has(status.state);

  useEffect(() => {
    if (!showProgress) return;
    setNowSec(Date.now() / 1000);
    const timer = setInterval(() => setNowSec(Date.now() / 1000), 1000);
    return () => clearInterval(timer);
  }, [showProgress]);

  useEffect(() => {
    let mounted = true;
    let inView = typeof IntersectionObserver === "undefined";
    let finished = false;
    let pending = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const controller = new AbortController();

    async function read() {
      clearTimeout(timer);
      if (!mounted || finished || pending || !inView || document.hidden) return;
      pending = true;
      try {
        const res = await fetch(url, {
          credentials: "same-origin",
          cache: "no-store",
          redirect: "error",
          signal: controller.signal,
        });
        let next: Status;
        if ([401, 403, 404].includes(res.status)) {
          next = { state: "unavailable" };
        } else {
          if (!res.ok) throw Error();
          const body = await res.json();
          if (!Object.hasOwn(states, body.state)) throw Error();
          const offset = parseServerClockOffset(res.headers);
          if (mounted) setClockOffset(offset);
          const media = generationMedia(body, url);
          next = {
            state: body.state,
            provider: typeof body.provider === "string" ? body.provider : undefined,
            title: typeof body.title === "string" ? body.title : undefined,
            error: body.error,
            kind: body.kind,
            progress: body.progress && typeof body.progress === "object" ? body.progress : undefined,
            ...media,
          };
        }
        if (mounted) setStatus(next);
        finished = Boolean(next.contentUrl) || terminal.has(next.state);
      } catch {
        if (mounted) setStatus({ state: "offline" });
      } finally {
        pending = false;
        if (mounted && !finished && inView && !document.hidden) timer = setTimeout(read, 5000);
      }
    }

    const observer = typeof IntersectionObserver === "undefined" ? null : new IntersectionObserver(([entry]) => {
      inView = entry.isIntersecting;
      void read();
    });
    if (root.current) observer?.observe(root.current);
    document.addEventListener("visibilitychange", read);
    void read();
    return () => {
      mounted = false;
      clearTimeout(timer);
      controller.abort();
      observer?.disconnect();
      document.removeEventListener("visibilitychange", read);
    };
  }, [url]);

  const isVideo = status.kind === "video";
  const title = isVideo ? "NiuFlux 视频" : status.kind === "image" ? "NiuFlux 图片" : "NiuFlux 作品";
  const description = status.contentUrl ? states.delivered : states[status.state];
  const reason = generationErrorReason(status.error, brand.name);
  const progress = showProgress && status.progress ? describeJobProgress({ state: status.state, progress: status.progress }, nowSec + clockOffset) : null;
  return (
    <section ref={root} className="generation-card" aria-label={title}>
      <p role="status">{title} · {description}{reason && "，" + reason}</p>
      {progress && (
        <div className="generation-progress" data-tone={progress.tone}>
          {(progress.barPercent !== null || progress.indeterminate) && (
            <div className="generation-progress-track" role="progressbar" aria-label={title + " 生成进度"}
              aria-valuemin={0} aria-valuemax={100} aria-valuenow={progress.barPercent ?? undefined} aria-valuetext={progress.primaryText}>
              <span className={progress.indeterminate ? "generation-progress-indeterminate" : "generation-progress-fill"}
                style={progress.barPercent !== null ? { width: progress.barPercent + "%" } : undefined}/>
            </div>
          )}
          <div className="generation-progress-meta">
            <span>{progress.primaryText}</span>
            {progress.clockText && <span className="generation-progress-clock">{progress.clockText}</span>}
          </div>
        </div>
      )}
      {status.contentUrl && <>
        {status.images && status.images.length > 0 ? <div className="generation-image-grid">{status.images.map(image => <figure key={image.index}>
          <a href={image.contentUrl} target="_blank" rel="noopener noreferrer"><img src={image.contentUrl} alt={`生成的图片 ${image.index}`} loading="lazy" decoding="async"/></a>
          <figcaption><a className="generated-file-link" href={image.contentUrl} download={image.filename}>下载第 {image.index} 张</a></figcaption>
        </figure>)}</div> : isVideo ? (
          <video className="generated-chart" src={status.contentUrl} controls preload="metadata" aria-label={title} />
        ) : (
          <a href={status.contentUrl} target="_blank" rel="noopener noreferrer">
            <img className="generated-chart" src={status.contentUrl} alt={title} loading="lazy" decoding="async" />
          </a>
        )}
        <a className="generated-file-link" href={status.contentUrl} download={isVideo ? "niuflux.mp4" : status.contentType === "application/zip" ? "images.zip" : "niuflux.png"}>
          {isVideo ? "下载视频" : status.contentType === "application/zip" ? "下载全部图片" : "下载图片"}
        </a>
      </>}
    </section>
  );
}
