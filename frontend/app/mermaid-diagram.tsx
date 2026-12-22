"use client";

import { useEffect, useId, useMemo, useRef, useState } from "react";

import { mermaidRenderConfig, safeMermaidSVG, validateMermaidSource } from "./mermaid-diagram.mjs";

type View = "diagram" | "source";

let initializedMermaid: Promise<typeof import("mermaid")["default"]> | null = null;

async function loadMermaid() {
  if (!initializedMermaid) {
    initializedMermaid = import("mermaid").then(({ default: mermaid }) => {
      mermaid.initialize(mermaidRenderConfig());
      return mermaid;
    });
  }
  return initializedMermaid;
}

function renderErrorMessage(error: string | null) {
  if (error === "too_large") return "图示源码过长，已保留源码显示。";
  if (error === "configuration_forbidden" || error === "interaction_forbidden") return "图示包含不允许的配置、链接或交互，已保留源码显示。";
  if (error === "diagram_type_forbidden") return "当前图示类型暂不支持，已保留源码显示。";
  return "Mermaid 图示无法渲染，已保留源码显示。";
}

export function MermaidDiagram({ source }: { source: string }) {
  const validation = useMemo(() => validateMermaidSource(source), [source]);
  const renderID = `mermaid-${useId().replace(/[^a-zA-Z0-9_-]/g, "")}`;
  const figure = useRef<HTMLElement>(null);
  const [visible, setVisible] = useState(false);
  const [view, setView] = useState<View>(validation.ok ? "diagram" : "source");
  const [svg, setSVG] = useState("");
  const [error, setError] = useState<string | null>(validation.error);
  const [copied, setCopied] = useState(false);
  const [zoom, setZoom] = useState(1);

  useEffect(() => {
    if (!validation.ok || !figure.current || typeof IntersectionObserver === "undefined") {
      setVisible(validation.ok);
      return;
    }
    const observer = new IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting) {
        setVisible(true);
        observer.disconnect();
      }
    }, { rootMargin: "240px" });
    observer.observe(figure.current);
    return () => observer.disconnect();
  }, [validation.ok]);

  useEffect(() => {
    if (!validation.ok) {
      setSVG("");
      setError(validation.error);
      setView("source");
      return;
    }
    if (!visible) return;
    let active = true;
    setSVG("");
    setError(null);
    void (async () => {
      try {
        const [{ default: DOMPurify }, mermaid] = await Promise.all([import("dompurify"), loadMermaid()]);
        const result = await mermaid.render(renderID, validation.source);
        const sanitized = DOMPurify.sanitize(result.svg, {
          USE_PROFILES: { svg: true, svgFilters: true },
          FORBID_TAGS: ["script", "foreignObject", "iframe", "object", "embed", "a"],
          FORBID_ATTR: ["href", "xlink:href"],
        });
        if (!safeMermaidSVG(sanitized)) throw new Error("unsafe_mermaid_svg");
        if (active) setSVG(sanitized);
      } catch {
        if (active) {
          setError("render_failed");
          setView("source");
        }
      }
    })();
    return () => { active = false; };
  }, [renderID, validation, visible]);

  async function copySource() {
    try {
      await navigator.clipboard.writeText(validation.source);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      setCopied(false);
    }
  }

  return <figure ref={figure} className="mermaid-diagram">
    <figcaption>
      <span>Mermaid 图示</span>
      <span className="mermaid-diagram-actions">
        <button type="button" className={view === "diagram" ? "active" : ""} onClick={() => setView("diagram")} disabled={!validation.ok}>图表</button>
        <button type="button" className={view === "source" ? "active" : ""} onClick={() => setView("source")}>源码</button>
        <button type="button" onClick={() => { void copySource(); }}>{copied ? "已复制" : "复制源码"}</button>
      </span>
    </figcaption>
    {view === "diagram" ? <div className="mermaid-diagram-stage">
      <div className="mermaid-diagram-zoom" aria-label="图示缩放">
        <button type="button" onClick={() => setZoom((value) => Math.max(.75, value - .25))} disabled={zoom <= .75}>−</button>
        <span>{Math.round(zoom * 100)}%</span>
        <button type="button" onClick={() => setZoom((value) => Math.min(2, value + .25))} disabled={zoom >= 2}>＋</button>
      </div>
      {svg ? <div className="mermaid-diagram-scroll"><div className="mermaid-diagram-svg" style={{ width: `${zoom * 100}%` }} role="img" aria-label="Mermaid 图示" dangerouslySetInnerHTML={{ __html: svg }} /></div> : <span className="mermaid-diagram-status">{visible ? "正在渲染图示…" : "图示将在进入视野时渲染"}</span>}
    </div> : <div className="mermaid-diagram-source">
      {error && <p role="status">{renderErrorMessage(error)}</p>}
      <pre><code className="language-mermaid">{validation.source || source}</code></pre>
    </div>}
  </figure>;
}
