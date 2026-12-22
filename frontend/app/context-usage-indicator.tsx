"use client";

import { useEffect, useId, useRef, useState } from "react";
import { contextUsageTone, formatTokenCount, usageBreakdown, type ContextUsage } from "./context-usage.mjs";

const RING_RADIUS = 7.2;
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS;
const HOVER_OPEN_DELAY_MS = 160;
const HOVER_CLOSE_DELAY_MS = 120;

export function ContextUsageIndicator({
  taskId,
  usage,
}: {
  taskId?: string;
  usage: ContextUsage | null | undefined;
}) {
  const [hovered, setHovered] = useState(false);
  const [pinned, setPinned] = useState(false);
  const open = hovered || pinned;
  const anchorRef = useRef<HTMLDivElement>(null);
  const hoverTimerRef = useRef<number | null>(null);
  const popoverId = useId();

  function clearHoverTimer() {
    if (hoverTimerRef.current !== null) {
      window.clearTimeout(hoverTimerRef.current);
      hoverTimerRef.current = null;
    }
  }

  useEffect(() => {
    clearHoverTimer();
    setPinned(false);
    setHovered(false);
  }, [taskId]);

  useEffect(() => () => clearHoverTimer(), []);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: PointerEvent) => {
      if (anchorRef.current && !anchorRef.current.contains(event.target as Node)) {
        clearHoverTimer();
        setPinned(false);
        setHovered(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        clearHoverTimer();
        setPinned(false);
        setHovered(false);
      }
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  if (!usage) return null;

  const tone = contextUsageTone(usage);
  const breakdown = usageBreakdown(usage);
  const clampedPercent = usage.percent === null ? 0 : Math.max(0, Math.min(100, usage.percent));
  const strokeDashoffset = breakdown
    ? RING_CIRCUMFERENCE * (1 - Math.max(0.05, clampedPercent / 100))
    : RING_CIRCUMFERENCE * 0.82;
  const prefix = usage.estimated ? "约 " : "";
  const showLongTaskHint = tone === "warn" || tone === "high";
  const titleText = breakdown
    ? `对话容量：已用 ${usage.percent}%（${prefix}${formatTokenCount(breakdown.usedTokens)} / ${formatTokenCount(usage.contextWindow)}）`
    : "对话容量：已自动整理早期对话";

  function handleMouseEnter() {
    if (typeof window !== "undefined" && !window.matchMedia("(hover: hover)").matches) return;
    clearHoverTimer();
    hoverTimerRef.current = window.setTimeout(() => {
      hoverTimerRef.current = null;
      setHovered(true);
    }, HOVER_OPEN_DELAY_MS);
  }

  function handleMouseLeave() {
    clearHoverTimer();
    hoverTimerRef.current = window.setTimeout(() => {
      hoverTimerRef.current = null;
      setHovered(false);
    }, HOVER_CLOSE_DELAY_MS);
  }

  return (
    <div
      className="context-usage-anchor"
      ref={anchorRef}
      data-tone={tone}
      onMouseEnter={handleMouseEnter}
      onMouseLeave={handleMouseLeave}
    >
      <button
        type="button"
        className={open ? "context-usage-trigger context-usage-trigger--open" : "context-usage-trigger"}
        aria-label={titleText}
        title={open ? undefined : titleText}
        aria-expanded={open}
        aria-controls={popoverId}
        onClick={() => {
          clearHoverTimer();
          setPinned((current) => !current);
          setHovered(false);
        }}
      >
        <svg className="context-usage-ring" viewBox="0 0 20 20" aria-hidden="true" focusable="false">
          <circle className="context-usage-ring-track" cx="10" cy="10" r={RING_RADIUS} />
          <circle
            className="context-usage-ring-fill"
            cx="10"
            cy="10"
            r={RING_RADIUS}
            strokeDasharray={RING_CIRCUMFERENCE}
            strokeDashoffset={strokeDashoffset}
          />
        </svg>
      </button>

      {open && (
        <div
          id={popoverId}
          className="context-usage-popover"
          role="dialog"
          aria-label="对话容量占用详情"
        >
          <div className="context-usage-eyebrow">对话容量</div>
          {breakdown ? (
            <>
              <div className="context-usage-summary">
                <strong>已用 {usage.percent}%</strong>
                <span>{prefix}{formatTokenCount(breakdown.usedTokens)} / {formatTokenCount(usage.contextWindow)}</span>
              </div>

              <div className="context-usage-bar-track" aria-hidden="true">
                {breakdown.systemTokens !== null && breakdown.systemPercent > 0 && (
                  <span
                    className="context-usage-bar-system"
                    style={{ width: `${Math.max(1.5, breakdown.systemPercent)}%` }}
                  />
                )}
                {breakdown.conversationPercent > 0 && (
                  <span
                    className="context-usage-bar-conversation"
                    style={{
                      left: `${breakdown.systemTokens !== null ? breakdown.systemPercent : 0}%`,
                      width: `${Math.max(1.5, breakdown.conversationPercent)}%`,
                    }}
                  />
                )}
              </div>

              <dl className="context-usage-breakdown">
                {breakdown.systemTokens !== null && breakdown.conversationTokens !== null ? (
                  <>
                    <div>
                      <dt><i className="context-usage-dot context-usage-dot--system" aria-hidden="true" />说明和工具</dt>
                      <dd>{formatTokenCount(breakdown.systemTokens)}</dd>
                    </div>
                    <div>
                      <dt><i className="context-usage-dot context-usage-dot--conversation" aria-hidden="true" />对话</dt>
                      <dd>{prefix}{formatTokenCount(breakdown.conversationTokens)}</dd>
                    </div>
                  </>
                ) : (
                  <div>
                    <dt><i className="context-usage-dot context-usage-dot--conversation" aria-hidden="true" />已用</dt>
                    <dd>{prefix}{formatTokenCount(breakdown.usedTokens)}</dd>
                  </div>
                )}
                <div>
                  <dt><i className="context-usage-dot context-usage-dot--free" aria-hidden="true" />剩余</dt>
                  <dd>{formatTokenCount(breakdown.remainingTokens)}</dd>
                </div>
              </dl>

              {showLongTaskHint && (
                <p className="context-usage-footer-hint">不同工作建议新建任务，响应更快</p>
              )}
            </>
          ) : (
            <p className="context-usage-empty-note">已自动整理早期对话，下轮回复后更新。</p>
          )}
        </div>
      )}
    </div>
  );
}
