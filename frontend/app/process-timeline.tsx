"use client";
import { useEffect, useRef, useState, type ReactNode } from "react";
import type { ToolState, ThinkingStep, ToolStep, AnswerStep, ArtifactStep, ProcessStep, HistoryProcessStep } from "./process-types";
import { groupProcessTimeline, processBatchSummary, processStepPreview } from "./process-batch.mjs";
import { HistoryReadError, loadPiConversationDetail } from "./history-client.mjs";
import { applyProcessEvent, finishProcess } from "./process-records.mjs";
import { compactionDividerDetail } from "./context-usage.mjs";
import type { HistoryTurn } from "./page";

export type HistoryReadState = { loading: boolean; error?: HistoryReadError; retry?: () => void };
export type HistoryReadReporter = (id: symbol, state: HistoryReadState | null) => void;

export function HistoryContinuation({ taskId, cursor, section = "content", fetcher, onPage, onAccessDenied, onReadState, enabled = true }: {
  taskId: string; cursor: string; section?: "content" | "process"; fetcher: typeof fetch;
  onPage: (piece: HistoryTurn, cursor: string) => void; onAccessDenied?: (error: HistoryReadError) => void;
  onReadState?: HistoryReadReporter; enabled?: boolean;
}) {
  const anchor = useRef<HTMLDivElement>(null);
  const callbacks = useRef({ fetcher, onPage, onAccessDenied, onReadState });
  callbacks.current = { fetcher, onPage, onAccessDenied, onReadState };
  useEffect(() => {
    const element = anchor.current;
    if (!element || !cursor || !enabled) return;
    const controller = new AbortController();
    // 每次读取独立登记，取消旧请求不能清除另一段的加载或失败状态。
    const readId = Symbol();
    const report = callbacks.current.onReadState;
    let attempted = false, nearby = false, failed = false;
    const read = async () => {
      if (attempted || !nearby || document.visibilityState === "hidden") return;
      attempted = true;
      report?.(readId, { loading: true });
      try {
        const page = await loadPiConversationDetail(taskId, callbacks.current.fetcher, controller.signal, cursor, section);
        const piece = page.turns[0];
        if ([piece.contentCursor, piece.inputCursor, piece.detailCursor].includes(cursor)) throw new HistoryReadError();
        if (!controller.signal.aborted) {
          callbacks.current.onPage(piece, cursor);
          report?.(readId, null);
        }
      } catch (reason) {
        if (controller.signal.aborted || (reason as Error).name === "AbortError") return;
        const failure = reason instanceof HistoryReadError ? reason : new HistoryReadError();
        if ([401, 403, 404].includes(failure.status)) {
          report?.(readId, null);
          callbacks.current.onAccessDenied?.(failure);
          return;
        }
        failed = true;
        report?.(readId, { loading: false, error: failure, retry: () => {
          if (controller.signal.aborted || !failed) return;
          failed = false;
          attempted = false;
          // 页面入口可能位于当前段之外，用户显式重试不再等待滚到锚点。
          nearby = true;
          void read();
        } });
      }
    };
    const observer = new IntersectionObserver(entries => { nearby = entries.some(entry => entry.isIntersecting); void read(); }, { root: element.closest(".conversation"), rootMargin: "400px" });
    observer.observe(element);
    document.addEventListener("visibilitychange", read);
    return () => { controller.abort(); observer.disconnect(); document.removeEventListener("visibilitychange", read); report?.(readId, null); };
  }, [taskId, cursor, section, enabled]);
  // 只保留视口读取锚点；反馈和重试统一交给页面原有历史入口。
  return <div ref={anchor} aria-hidden="true" />;
}

function HistoryProcessBatch({ taskId, messageId, batchId, step, expandedItems, onExpandedChange, renderThinking, historyFetcher, onHistoryAccessDenied, onHistoryReadState, historyReadEnabled }: {
  taskId: string; messageId: string; batchId: string; step: HistoryProcessStep; expandedItems: Set<string>;
  onExpandedChange: (taskId: string, itemKey: string, expanded: boolean) => void;
  renderThinking: (text: string) => ReactNode; historyFetcher: typeof fetch; onHistoryAccessDenied?: (error: HistoryReadError) => void;
  onHistoryReadState?: HistoryReadReporter; historyReadEnabled?: boolean;
}) {
  const key = processBatchKey(messageId, batchId);
  const expanded = expandedItems.has(key);
  const [cursor, setCursor] = useState(step.cursor);
  const [steps, setSteps] = useState<ProcessStep[]>([]);
  const summary = processBatchSummary(step.names.map(name => ({ type: "tool" as const, id: name, name, state: "completed" as const })), false);
  return <details className="process-step process-batch completed" data-process-step-key={key} open={expanded}>
    <summary onClick={event => { event.preventDefault(); onExpandedChange(taskId, key, !expanded); }}><span>{summary.label}</span><span className="process-chevron" aria-hidden="true">›</span>{step.preview && <span className="process-preview">{step.preview}</span>}</summary>
    {expanded && <div className="process-batch-body">
      {steps.filter((item): item is ThinkingStep | ToolStep => item.type === "thinking" || item.type === "tool").map(item => <ProcessDetail key={`${item.type}-${item.id}`} taskId={taskId} messageId={messageId} batchId={batchId} step={item.type === "thinking" ? { ...item, active: false } : item} expandedItems={expandedItems} onExpandedChange={onExpandedChange} renderThinking={renderThinking} />)}
      {cursor && <HistoryContinuation taskId={taskId} cursor={cursor} section="process" fetcher={historyFetcher} onAccessDenied={onHistoryAccessDenied} onReadState={onHistoryReadState} enabled={historyReadEnabled} onPage={piece => {
        setSteps(previous => {
          let messages = [{ id: batchId, role: "assistant", text: "", process: previous }];
          for (const event of piece.events) messages = applyProcessEvent(messages, event);
          if (!piece.detailCursor) messages = finishProcess(messages);
          return messages[0].process;
        });
        setCursor(piece.detailCursor || "");
      }} />}
    </div>}
  </details>;
}

function toolLabel(name: string) {
  return ({ bash: "执行命令", read: "查看文件", write: "写入文件", edit: "编辑文件" } as Record<string, string>)[name] || name;
}

function toolStateLabel(state: ToolState) {
  return ({ running: "运行中", completed: "已完成", failed: "失败", stopped: "已停止" } as Record<ToolState, string>)[state];
}

function processBatchKey(messageId: string, batchId: string) {
  return `${messageId}:${batchId}`;
}

function processDetailKey(messageId: string, batchId: string, step: ThinkingStep | ToolStep) {
  return `${messageId}:${batchId}:${step.type}:${step.id}`;
}

function ProcessDetail({ taskId, messageId, batchId, step, expandedItems, onExpandedChange, renderThinking }: {
  taskId: string;
  messageId: string;
  batchId: string;
  step: ThinkingStep | ToolStep;
  renderThinking: (text: string) => ReactNode;
  expandedItems: Set<string>;
  onExpandedChange: (taskId: string, itemKey: string, expanded: boolean) => void;
}) {
  const itemKey = processDetailKey(messageId, batchId, step);
  const expanded = expandedItems.has(itemKey);
  if (step.type === "thinking") return <details className={`process-detail thinking-detail ${step.active ? "running" : "completed"}`} open={expanded}>
    <summary onClick={(event) => { event.preventDefault(); onExpandedChange(taskId, itemKey, !expanded); }}><span>{step.active ? "正在思考" : "思考过程"}</span><span className="detail-chevron" aria-hidden="true">›</span>{step.text && <span className="detail-preview">{processStepPreview(step)}</span>}</summary>
    {expanded && step.text && <div className="thinking-body">{renderThinking(step.text)}</div>}
  </details>;
  return <details className={`process-detail tool-detail ${step.state}`} open={expanded}>
    <summary onClick={(event) => { event.preventDefault(); onExpandedChange(taskId, itemKey, !expanded); }}><span>{toolLabel(step.name)}</span><span className="detail-chevron" aria-hidden="true">›</span>{step.summary && <code>{step.summary}</code>}<em>{toolStateLabel(step.state)}</em></summary>
    {expanded && step.output && <pre>{step.output}</pre>}{expanded && step.truncated && <p className="tool-truncated">输出已截断</p>}
  </details>;
}

export function SharedProcessTimeline({ taskId, messageId, steps, running, renderAnswer, renderArtifact, renderThinking, expandedItems, onExpandedChange, historyFetcher = fetch, onHistoryAccessDenied, onHistoryReadState, historyReadEnabled }: {
  taskId: string;
  messageId: string;
  steps: ProcessStep[];
  running: boolean;
  renderAnswer: (step: AnswerStep, artifacts: ArtifactStep[]) => ReactNode;
  renderArtifact: (step: ArtifactStep) => ReactNode;
  renderThinking: (text: string) => ReactNode;
  expandedItems: Set<string>;
  onExpandedChange: (taskId: string, itemKey: string, expanded: boolean) => void;
  historyFetcher?: typeof fetch;
  onHistoryAccessDenied?: (error: HistoryReadError) => void;
  onHistoryReadState?: HistoryReadReporter;
  historyReadEnabled?: boolean;
}) {
  const timeline = groupProcessTimeline(steps);
  const artifacts = steps.filter((step): step is ArtifactStep => step.type === "artifact");
  return <div className="process-timeline">{timeline.map((item, itemIndex) => {
    if (item.kind === "history-process") return <HistoryProcessBatch key={`${item.id}:${item.step.cursor}`} taskId={taskId} messageId={messageId} batchId={item.id} step={item.step} expandedItems={expandedItems} onExpandedChange={onExpandedChange} renderThinking={renderThinking} historyFetcher={historyFetcher} onHistoryAccessDenied={onHistoryAccessDenied} onHistoryReadState={onHistoryReadState} historyReadEnabled={historyReadEnabled} />;
    if (item.kind === "answer") return <div className="process-step answer completed" key={item.id}><div className="markdown">{renderAnswer(item.step, artifacts)}</div></div>;
    if (item.kind === "artifact") {
      return <div className="process-step artifact completed" key={item.id}>{renderArtifact(item.step)}</div>;
    }
    if (item.kind === "compaction") {
      const detail = compactionDividerDetail(item.step);
      return (
        <div
          key={item.id}
          className="compaction-divider"
          role="status"
          aria-label="已自动整理早期对话"
          title={detail ? `已自动整理早期对话（${detail}）` : "已自动整理早期对话"}
        >
          <span>已自动整理早期对话</span>
        </div>
      );
    }
    const batchKey = processBatchKey(messageId, item.id);
    const expanded = expandedItems.has(batchKey);
    const batchRunning = running && itemIndex === timeline.length - 1;
    const summary = processBatchSummary(item.steps, batchRunning);
    return <details className={`process-step process-batch ${batchRunning ? "running" : "completed"}`} data-process-step-key={batchKey} key={item.id} open={expanded}>
      <summary onClick={(event) => { event.preventDefault(); onExpandedChange(taskId, batchKey, !expanded); }}><span>{summary.label}</span><span className="process-chevron" aria-hidden="true">›</span>{summary.preview && <span className="process-preview">{summary.preview}</span>}</summary>
      {expanded && <div className="process-batch-body">{item.steps.map((step) => <ProcessDetail renderThinking={renderThinking} taskId={taskId} messageId={messageId} batchId={item.id} step={step} expandedItems={expandedItems} onExpandedChange={onExpandedChange} key={`${step.type}-${step.id}`} />)}</div>}
    </details>;
  })}</div>;
}

