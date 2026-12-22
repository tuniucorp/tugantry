"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import type { ECharts } from "echarts";

import { safeGeneratedChartSource, validGeneratedChartArtifact } from "./generated-artifact.mjs";

const chartMIME = "application/vnd.tugantry.echarts+json";

export function InteractiveChart({ src, alt }: { src: string; alt: string }) {
  const safeSource = useMemo(() => safeGeneratedChartSource(src), [src]);
  const container = useRef<HTMLDivElement>(null);
  const [state, setState] = useState<"loading" | "ready" | "fallback">("loading");
  const [size, setSize] = useState({ width: 16, height: 9 });

  useEffect(() => {
    if (!safeSource || !container.current) { setState("fallback"); return; }
    const controller = new AbortController();
    let chart: ECharts | null = null;
    let observer: ResizeObserver | null = null;
    setState("loading");
    setSize({ width: 16, height: 9 });
    void (async () => {
      try {
        const response = await fetch(`${safeSource}?format=echarts`, { credentials: "include", headers: { accept: chartMIME }, signal: controller.signal });
        const declaredLength = Number(response.headers.get("content-length") || 0);
        if (!response.ok || !response.headers.get("content-type")?.startsWith(chartMIME) || declaredLength > 1024 * 1024) throw new Error("invalid_chart_response");
        const artifact = validGeneratedChartArtifact(await response.json());
        if (!artifact || controller.signal.aborted || !container.current) throw new Error("invalid_chart_artifact");
        setSize({ width: artifact.width, height: artifact.height });
        const echarts = await import("echarts");
        if (controller.signal.aborted || !container.current) return;
        chart = echarts.init(container.current, undefined, { renderer: "canvas" });
        chart.setOption({ ...artifact.option, aria: { enabled: true } }, { notMerge: true, lazyUpdate: false });
        observer = new ResizeObserver(() => chart?.resize());
        observer.observe(container.current);
        setState("ready");
      } catch (error) {
        if (!controller.signal.aborted) setState("fallback");
      }
    })();
    return () => { controller.abort(); observer?.disconnect(); chart?.dispose(); };
  }, [safeSource]);

  if (!safeSource) return <span className="markdown-image-placeholder">[交互图表地址无效]</span>;
  return <figure className="interactive-chart">
    <figcaption><span>{alt || "生成的交互图表"}</span><a href={safeSource} target="_blank" rel="noreferrer noopener" download>查看 PNG</a></figcaption>
    <div className={`interactive-chart-stage ${state}`} style={{ aspectRatio: `${size.width} / ${size.height}` }}>
      <img src={safeSource} alt={alt || "生成的图表"} loading="lazy" />
      <div ref={container} className="interactive-chart-canvas" role="img" aria-label={alt || "生成的交互图表"} />
      {state === "loading" && <span className="interactive-chart-status">正在加载交互图表…</span>}
      {state === "fallback" && <span className="interactive-chart-status">当前显示 PNG 快照</span>}
    </div>
  </figure>;
}
