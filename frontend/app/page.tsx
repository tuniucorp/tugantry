"use client";
import dynamic from "next/dynamic";
import { GenerationCard } from "./generation-card";
import { ProjectFolderIcon } from "./project-folder-icon";
import { skillPolicyText, skillSize, skillTransferMessage, SkillTransferFailure, type SkillImportPolicy } from "./personal-skill-transfer.mjs";
import { SkillIntegrationAuthorization } from "./integration-authorization";
import { applyIntegrationStatuses, integrationSkillStatusLabel, type IntegrationStatusItem } from "./integration-authorization.mjs";
import { ManualQueueSubmissions, type QueueDraft } from "./manual-queue-submissions";

import { applyProcessEvent, updateLastAssistant, startThinking, appendThinking, endThinking, appendAnswer, finishProcess, updateTool, appendArtifact } from "./process-records.mjs";
import React, { ClipboardEvent as ReactClipboardEvent, DragEvent as ReactDragEvent, FormEvent, KeyboardEvent as ReactKeyboardEvent, MouseEvent as ReactMouseEvent, TouchEvent as ReactTouchEvent, memo, type ReactElement, type ReactNode, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import { mathRemarkPlugins, mathRehypePlugins, normalizeMathDelimiters } from "./math-markdown.mjs";
import { copyTextToClipboard } from "./clipboard.mjs";
import { UnassignedTaskActions } from "./unassigned-task-actions";
import { TaskCreation, type TaskDraft } from "./task-creation";
import { generatedDocumentLink, safeGeneratedChartSource, safeGeneratedImageSource, withoutRenderedArtifactMarkdown } from "./generated-artifact.mjs";
import { xiaohongshuFailureText, xiaohongshuStartFailure, xiaohongshuStatusUnavailable, xiaohongshuProgressTitle, xiaohongshuProgressText } from "./xiaohongshu-auth.mjs";
import { normalizeSMSDispatch, type SMSDispatch } from "./xiaohongshu-sms-dispatch.mjs";

import { beginActiveRunReplay, isProcessFoldedEvent, markProcessFolded, shouldClearStaleRunState, taskRunNeedsHistory, taskRunTerminalErrorMessage, taskRunTransportFailureMessage, type TaskRunStreamResult } from "./active-run-recovery.mjs";
import { normalizeWorkspaceStorageSummary, shouldShowStorageBanner, workspaceStorageBannerText, type WorkspaceStorageSummary } from "./workspace-storage.mjs";
import { appendHistoryDetail, HistoryReadError, historyInputDigest, loadPiHistory, loadPiConversation } from "./history-client.mjs";
import { appendConversationContent, type HistoryContent } from "./history-content.mjs";
import { PopularSkillsPanel } from "./popular-skills-panel";
import { consumeSubmittedAttachments, effectiveAttachmentPolicy, legacyAttachmentPolicy, attachmentBudgetError, attachmentFailureMessage, isAttachmentFailureReason, formatAttachmentBytes, createAttachmentUploadQueue, unsupportedAttachmentExtensionError, imageModelPayloadWarning, hasDraggedFiles, uploadAttachmentWithProgress, isComposerImage, type AttachmentPolicy } from "./composer-attachments.mjs";
import { preprocessComposerImage } from "./composer-image-preprocess.mjs";
import { attachmentPolicyNotice, startAttachmentPolicyQuery, type AttachmentCapability } from "./attachment-policy-query.mjs";
import { shouldRestoreComposerFocus } from "./composer-focus.mjs";
import { resizeComposerTextarea } from "./composer-height.mjs";
import { isConversationNearBottom, preservedScrollTop, shouldFillConversationHistory } from "./conversation-scroll.mjs";
import { ConnectorPanel } from "./connectors/connector-panel";
import { MobileClientPanel } from "./mobile-client-panel";
import { InteractiveChart } from "./interactive-chart";
import { MermaidDiagram } from "./mermaid-diagram";
import { isMobileSidebarOpenSwipe, mobileSidebarEdgeWidth, mobileSidebarMaximumWidth, mobileSidebarOpenEvent } from "./mobile-sidebar-gesture.mjs";
import { formatCompactNumber, formatUSDCost, formatInputCacheHitRate, showQichachaUsage, formatQichachaCost } from "./profile-formatters.mjs";
import { SharedProcessTimeline, HistoryContinuation, type HistoryReadState, type HistoryReadReporter } from "./process-timeline";
import { applyModelProgress, finishModelProgress, modelOutcomeText, type ModelOutcome, type ModelProgress } from "./model-progress.mjs";
import { ModelProgressNotice } from "./model-progress-notice";
import { parseContextUsage, type ContextUsage } from "./context-usage.mjs";
import { ContextUsageIndicator } from "./context-usage-indicator";
import { appendTurnGuidance, removePendingTurnGuidance } from "./turn-guidance.mjs";
import { createWorkspaceProject, projectCreationErrorMessage } from "./project-creation.mjs";
import { shouldReloadForFrontendVersion } from "./frontend-version.mjs";
import { authenticationRedirectPath, defaultSessionProbeIntervalMs, isTuGantryAPIRequest, sessionProbeDelay } from "./session-monitor.mjs";
import { createRandomHexId, createRandomUUID } from "./random-id.mjs";
import { applySharedTaskRuntimeUpdates, changedSharedTaskIDs, reconcileSharedTaskFlags, reconcileSharedTaskList, reconcileTaskSharedFlag, taskHeaderSubtitle, unreadSharedTaskIDs } from "./shared-task-sync.mjs";
import { appendVoiceLevel, appendVoiceText, voiceDuration, voiceLevel as calculateVoiceLevel } from "./voice-input.mjs";
import { readWorkspaceProjects, readSharedTasks, notificationTarget, preferredTaskStorageKey, selectInitialTask, shouldLoadInitialTaskHistory } from "./workspace-bootstrap.mjs";
import { useWorkspaceView } from "./use-workspace-view";
import { loadModelCompatibleWorkspace } from "./workspace-model-recovery.mjs";
import { useBrand } from "./brand-provider";

const XiaohongshuVerificationObservation = dynamic(() => import("./xiaohongshu-verification-observation").then((mod) => mod.XiaohongshuVerificationObservation), { ssr: false });
const HelpDocument = dynamic(() => import("./help-document").then((mod) => mod.HelpDocument), { ssr: false });

import type { ToolState, ThinkingStep, ToolStep, AnswerStep, ArtifactStep, ProcessStep } from "./process-types";
type RuntimeEngine = "pi" | "codex";
type ImageAttachment = { id: string; name: string; mimeType: string; width: number; height: number; size: number; url: string };
type ComposerAttachment = ImageAttachment & { status: "preparing" | "queued" | "uploading" | "ready" | "failed"; localUrl: string; persisted?: boolean; error?: string; notice?: string; file?: File; uploadPolicy?: AttachmentPolicy; progress?: number | null; stage?: "uploading" | "verifying" };
type GoalStatus = "continue" | "complete" | "blocked";
const maximumGoalAttempts = 20;
type GoalRun = { id: string; text: string; attempt: number };
type QueuedPrompt = { id: string; text: string; attachmentIds?: string[]; source: "manual" | "scheduled" | "background_wakeup"; status: "waiting" | "steering" | "dispatching" | "running"; queuedAt: string; actorUsername?: string };
type RecoverableAttachmentPrompt = { id: string; message: string; attachmentIds: string[]; errorCode: string; actorUsername?: string };
type TaskQueueSnapshot = { recoverableAttachments?: RecoverableAttachmentPrompt[]; items?: Array<Omit<QueuedPrompt, "text"> & { message?: string; text?: string }>; latestFinished?: { id?: string; status?: string; errorCode?: string; finishedAt?: string } | null; pendingWakeupTimers?: number; backgroundActive?: boolean };
type Message = { id: string; role: "user" | "assistant"; kind?: "agent" | "chat"; text: string; attachments?: ImageAttachment[]; process?: ProcessStep[]; processFolded?: boolean; modelProgress?: ModelProgress; modelOutcome?: ModelOutcome; createdAt: string; engine?: RuntimeEngine; actorUsername?: string; guidance?: boolean; guidanceId?: string; guidancePending?: boolean; historyDetail?: HistoryTurn; historyContent?: HistoryContent; historyTurnId?: string; inputDigest?: string };
type WorkspaceTask = { objectType?: string; objectId?: string; id: string; projectId: string; name: string; engine: RuntimeEngine; modelId: string; reasoningEffort?: string; createdAt: string; shared?: boolean; dingTalkBound?: boolean; weComBound?: boolean; sharedAsCollaborator?: boolean; ownerUsername?: string; ownerDisplayName?: string; projectName?: string; sharedAt?: string };
type WorkspaceProject = { id: string; name: string; repositoryProvider?: "gitea"; tasks: WorkspaceTask[] };
type TaskMember = { id: string; username: string; displayName: string; sharedAt: string };
type TaskOwner = { username: string; displayName: string };
type DingTalkTaskBinding = { taskId: string; openConversationId: string; conversationTitle: string; createdAt: string };
type ArchivedTask = WorkspaceTask & { projectName: string; archivedAt: string; projectArchived: boolean };
type ArchivedProject = WorkspaceProject & { archivedAt: string };
type ScheduledTaskOverview = {
  id: string; projectId: string; taskId: string; projectName: string; taskName: string;
  name: string; prompt: string; scheduleType?: "cron" | "once"; cron: string; runAt?: string;
  timezone: string; status: "active" | "paused" | "completed";
  nextRunAt?: string; lastRunStatus?: string; lastRunAt?: string; lastErrorCode?: string;
};

function formatScheduledDateTime(value?: string) {
  if (!value) return "—";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return value;
  return parsed.toLocaleString("zh-CN", { timeZone: "Asia/Shanghai", hour12: false });
}

function scheduledTaskStatusLabel(schedule: ScheduledTaskOverview) {
  if (schedule.status === "active") return schedule.scheduleType === "once" ? "待执行" : "运行中";
  if (schedule.status === "paused") return "已暂停";
  return schedule.lastRunStatus === "waiting" || schedule.lastRunStatus === "running" ? "已触发" : "已结束";
}

function scheduledTaskActionErrorMessage(code?: string) {
  if (code === "scheduled_run_at_in_past") return "原定执行时间已过，无法恢复，请重新创建定时任务。";
  if (code === "scheduled_task_already_completed") return "该一次性定时任务已触发结束，不支持暂停或恢复。";
  return "未能确认操作结果，请核对列表状态。";
}
type NameEdit = { kind: "project" | "task"; id: string; value: string };
type HistoryEvent = { type: string; data?: unknown };
export type HistoryTurn = { id: string; kind?: "chat"; message: string; attachments?: ImageAttachment[]; events: HistoryEvent[]; createdAt: string; engine?: RuntimeEngine; actorUsername?: string; detailCursor?: string; contentCursor?: string; inputCursor?: string; readCursor?: string; fragment?: { position: number }; inputDigest?: string };
type HistoryPage = { messages: Message[]; nextCursor: string; hasMore: boolean; formatVersion?: number; contextUsage?: ContextUsage };
type ActiveTaskRun = { active: boolean; runId?: string; startedAt?: string };
type TaskHistoryPage = { nextCursor: string; hasMore: boolean; loadingOlder: boolean; formatVersion?: number };
type MentionParticipant = { username: string; displayName: string; role: "owner" | "member" };
type DingTalkAuth = { state: string; verificationUri?: string; userCode?: string; expiresAt?: string; corpName?: string; userName?: string; error?: string };
type DingTalkBotAuth = { state: string; pairingCode?: string; expiresAt?: string; verifiedAt?: string; taskId?: string; taskName?: string; error?: string };
type XiaohongshuAuth = { smsDispatch?: SMSDispatch; state: string; authorizationId?: string; qrImage?: string; expiresAt?: string; error?: string; stage?: string; statusUnavailable?: boolean };
type WeComAuth = { state: string; pairingCode?: string; expiresAt?: string; verifiedAt?: string; taskId?: string; taskName?: string; error?: string };
type RuntimeStatus = { attemptId?: string; errorCode?: string; message?: string; state: "creating" | "archived" | "storage_restoring" | "storage_verifying" | "storage" | "scheduling" | "pulling" | "initializing" | "starting" | "connecting" | "switching" | "restoring" | "ready" | "idle" | "failed"; progress: number };
type LiteLLMMetrics = { spend: number; promptTokens: number; completionTokens: number; totalTokens: number; apiRequests: number; cacheReadInputTokens?: number | null };
type WorkspaceProjectStorage = { id?: string; key: string; name: string; archived: boolean; bytes: number };
type UserProfile = {
  qichacha?: { available: boolean; periodStart?: string; periodEnd?: string; requests: number; succeeded: number; failed: number; unknown: number; pricedRequests: number; unpricedRequests: number; estimatedCostMilliCNY: number; backfilledRequests?: number };
  displayName: string; username: string; email: string;
  storage: {
    usedBytes: number;
    developmentCacheBytes?: number;
    totalBytes: number;
    availableBytes?: number;
    minFreeBytes?: number;
    usageRatio?: number;
    level?: "ok" | "warning" | "critical" | "full";
    skillsBytes?: number;
    otherBytes?: number;
    scanTruncated?: boolean;
    projects?: WorkspaceProjectStorage[];
  };
  litellm: { available: boolean; periodStart?: string; periodEnd?: string; total: LiteLLMMetrics; daily: Array<LiteLLMMetrics & { date: string }> };
  litellmKeyRotationAvailable?: boolean;
};
type GiteaAuth = { state: string; username?: string };
type AutomationToken = { id: string; name: string; createdAt: string; expiresAt: string; lastUsedAt?: string; scopes?: string[] };
type RuntimeGateStatus = RuntimeStatus & { error?: string };
type AgentRuntimeTransition = { phase: "switching" | "completed"; target: RuntimeEngine; progress: number; stage: string };
type SystemLLMSettings = {
  configured: boolean;
  source: "env" | "database" | "none";
  managedByProxy?: boolean;
  runtimeMode?: string;
  canConfigure: boolean;
  provider: string;
  baseUrl: string;
  modelId: string;
  models: string[];
  maskedApiKey?: string;
  updatedBy?: string;
  updatedAt?: string;
};
type InitialControlData = {
  sharedTasks: WorkspaceTask[];
  model: { configured: boolean; provider?: string; modelId?: string };
  agent: { engine?: string; runtimeEngine?: string; modelId?: string };
  llm: SystemLLMSettings | null;
};
type SkillAuthorizationKind = "gitea" | "dingtalk" | "wecom" | "xiaohongshu" | "integration" | "local-computer";
type InstalledSkill = { recentUses?: number; origin?: "personal"; id: string; name: string; cli: string; version: string; versionSource: "skill" | "tugantry" | "unknown"; description: string; availability: string; available: boolean; userEnabled: boolean; enabled: boolean; authorizationKind?: SkillAuthorizationKind; authorizationState?: string; integrationProvider?: string; effectiveSource?: string };
type InstalledSkillWire = Omit<InstalledSkill, "cli" | "version" | "versionSource" | "available" | "userEnabled"> & { cli?: string; version?: string; versionSource?: "skill" | "tugantry"; available?: boolean; userEnabled?: boolean };
type VoiceState = "idle" | "starting" | "listening" | "transcribing";
type VoiceEvent = { type: "listening" | "partial" | "final" | "error"; text?: string; fullText?: string; message?: string; maxDurationSeconds?: number };

const voiceWaveformSize = 144;
const emptyVoiceWaveform = () => Array<number>(voiceWaveformSize).fill(0);
const frontendVersion = process.env.NEXT_PUBLIC_TUGANTRY_FRONTEND_VERSION || "development";
let loginRedirectStarted = false;
let activeAuthMode = "";
let builtinSessionInvalidHandler: (() => void) | null = null;

function redirectToLogin() {
  if (loginRedirectStarted || typeof window === "undefined") return;
  loginRedirectStarted = true;
  window.location.replace("/api/v1/auth/login");
}

function redirectToReauthentication() {
  if (loginRedirectStarted || typeof window === "undefined") return;
  loginRedirectStarted = true;
  window.location.replace("/api/v1/auth/reauth");
}

function handleUnauthorizedResponse(errorCode?: string) {
  const path = authenticationRedirectPath(errorCode);
  if (activeAuthMode === "builtin") builtinSessionInvalidHandler?.();
  else if (path === "/api/v1/auth/reauth") redirectToReauthentication();
  else if (path === "/api/v1/auth/login") redirectToLogin();
}

async function authenticatedFetch(input: RequestInfo | URL, init?: RequestInit) {
  const response = await fetch(input, init);
  if (response.status === 401 && isTuGantryAPIRequest(input, window.location.origin)) {
    const body = await response.clone().json().catch(() => null) as { error?: string } | null;
    handleUnauthorizedResponse(body?.error);
  }
  return response;
}

const skillCLIs: Record<string, string> = {
  "scm-git": "git / scm", dws: "dws", "xiaohongshu-cli": "xhs", "dreamina-cli": "dreamina",
  markitdown: "markitdown", "flint-chart": "flint-chart", "playwright-cli": "playwright-cli",
  "local-computer": "local-computer", "tencent-ocr": "tencent-ocr", "grafana-gcx": "gcx",
};

function normalizeInstalledSkill(skill: InstalledSkillWire, brandName: string): InstalledSkill {
  // During a rolling deployment, an older Backend may not return the new
  // preference fields. Missing userEnabled means the employee has not opted
  // out, so preserve the product default of enabled.
  const available = typeof skill.available === "boolean" ? skill.available : skill.enabled;
  const userEnabled = skill.userEnabled !== false;
  const brandFallback = skill.id === "mermaid-diagrams" || skill.id === "bind-dingtalk-group" ? brandName : "";
  return {
    ...skill,
    cli: skill.cli || skillCLIs[skill.id] || brandFallback || skill.id,
    version: skill.version || "版本暂不可用",
    versionSource: skill.versionSource || "unknown",
    available,
    userEnabled,
    enabled: available && userEnabled,
  };
}

function skillAvailabilityLabel(value: string): string {
  return value.replace(/[（(].*$/, "").trim();
}

const runtimeStageText: Record<RuntimeStatus["state"], string> = {
  creating: "正在创建专属运行环境",
  archived: "正在准备从快照恢复个人工作空间",
  storage_restoring: "正在从快照恢复个人工作空间存储",
  storage_verifying: "正在校验恢复后的项目与会话",
  storage: "正在挂载持久工作空间",
  scheduling: "正在分配运行资源",
  pulling: "正在准备 Agent 容器",
  initializing: "正在恢复授权并初始化文件服务",
  starting: "正在启动 Agent Runtime",
  connecting: "正在检查 Agent Runtime 服务",
  switching: "正在切换 Agent Runtime",
  restoring: "正在恢复项目和任务",
  ready: "Agent Runtime 已就绪",
  idle: "正在唤醒专属运行环境",
  failed: "运行环境初始化失败",
};

const runtimeStageOrder: RuntimeStatus["state"][] = ["archived", "storage_restoring", "storage", "scheduling", "pulling", "initializing", "starting", "connecting", "storage_verifying", "restoring", "ready"];

function agentDisplayName(engine: RuntimeEngine) {
  if (engine === "codex") return "Codex";
  return "Pi Agent";
}

function parseRuntimeEngine(value: unknown): RuntimeEngine {
  return value === "codex" ? "codex" : "pi";
}

function runtimeSwitchStage(progress: number) {
  if (progress < 20) return "正在检查当前 Agent Runtime";
  if (progress < 30) return "正在安全停止当前 Agent Runtime";
  if (progress < 45) return "正在创建目标 Agent Runtime";
  if (progress < 58) return "正在分配运行资源并准备容器";
  if (progress < 80) return "正在恢复工作空间与授权";
  if (progress < 90) return "正在启动目标 Agent Runtime";
  if (progress < 100) return "正在检查目标 Agent Runtime 服务";
  return "切换已经完成";
}

function formatStorageBytes(bytes: number) {
  if (!Number.isFinite(bytes) || bytes < 0) return "—";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) { value /= 1024; unit += 1; }
  return `${value >= 10 || unit === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[unit]}`;
}

function MicrophoneIcon() {
  return <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 15a4 4 0 0 0 4-4V6a4 4 0 1 0-8 0v5a4 4 0 0 0 4 4Z" /><path d="M5.5 10.5v.5a6.5 6.5 0 0 0 13 0v-.5M12 17.5V21M9 21h6" /></svg>;
}

function ScrollToLatestIcon() {
  return <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 4v14M6.5 12.5 12 18l5.5-5.5" /></svg>;
}

function QueueIcon() {
  return <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 6h11M5 12h11M5 18h8" /><path d="m17 16 3 2-3 2" /></svg>;
}

function QueueDragIcon() {
  return <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="8" cy="6" r="1" /><circle cx="16" cy="6" r="1" /><circle cx="8" cy="12" r="1" /><circle cx="16" cy="12" r="1" /><circle cx="8" cy="18" r="1" /><circle cx="16" cy="18" r="1" /></svg>;
}

function SteerIcon() {
  return <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 6v5a4 4 0 0 0 4 4h10" /><path d="m16 12 3 3-3 3" /></svg>;
}

function TrashIcon() {
  return <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 7h16M9 7V4h6v3M7 7l1 13h8l1-13M10 11v5M14 11v5" /></svg>;
}

function GoalIcon() {
  return <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="8" /><circle cx="12" cy="12" r="4" /><path d="m14.5 9.5 5-5M16 4.5h3.5V8" /></svg>;
}

const markdownComponents: Components = {
  a({ node: _node, ...props }) { return <a {...props} target="_blank" rel="noreferrer noopener" />; },
  img({ node: _node, alt, src }) {
    const chart = safeGeneratedChartSource(src);
    if (chart) return <InteractiveChart src={chart} alt={alt || "生成的交互图表"} />;
    const safe = safeGeneratedImageSource(src);
    return safe ? <a className="generated-chart-link" href={safe} target="_blank" rel="noreferrer noopener"><img className="generated-chart" src={safe} alt={alt || "生成的图表"} loading="lazy" /></a> : <span className="markdown-image-placeholder">[图片未自动加载{alt ? `：${alt}` : ""}]</span>;
  },
  table({ node: _node, ...props }) { return <div className="table-wrap"><table {...props} /></div>; },
};

function markdownNodeText(children: ReactNode): string {
  if (typeof children === "string" || typeof children === "number") return String(children);
  if (Array.isArray(children)) return children.map(markdownNodeText).join("");
  return "";
}

const answerMarkdownComponents: Components = {
  ...markdownComponents,
  pre({ node: _node, children, ...props }) {
    const child = React.isValidElement(children) ? children as ReactElement<{ className?: string; children?: ReactNode }> : null;
    if (child?.props.className?.split(/\s+/).includes("language-mermaid")) {
      return <MermaidDiagram source={markdownNodeText(child.props.children).replace(/\n$/, "")} />;
    }
    return <pre {...props}>{children}</pre>;
  },
};

function updateLastUser(messages: Message[], update: (message: Message) => Message) {
  const index = messages.findLastIndex((message) => message.role === "user");
  return index < 0 ? messages : messages.map((message, messageIndex) => messageIndex === index ? update(message) : message);
}

const EMPTY_MESSAGES: Message[] = [];
const EMPTY_EXPANDED_ITEMS = new Set<string>();

const renderThinkingMarkdown = (text: string) => (
  <ReactMarkdown remarkPlugins={mathRemarkPlugins} rehypePlugins={mathRehypePlugins} skipHtml components={markdownComponents}>
    {normalizeMathDelimiters(text)}
  </ReactMarkdown>
);

const ProcessTimeline = memo(function ProcessTimeline(props: {
  fileBrowserEnabled: boolean;
  sharedAsCollaborator?: boolean;
  taskId: string; messageId: string; steps: ProcessStep[]; running: boolean;
  expandedItems: Set<string>; onExpandedChange: (taskId: string, itemKey: string, expanded: boolean) => void;
  historyFetcher?: typeof fetch; onHistoryAccessDenied?: (error: HistoryReadError) => void;
  onHistoryReadState?: HistoryReadReporter; historyReadEnabled?: boolean;
}) {
  const { fileBrowserEnabled, sharedAsCollaborator, taskId, running } = props;
  const renderAnswer = useCallback((step: AnswerStep, artifacts: ArtifactStep[]) => (
    step.id === "scm-result"
      ? <div style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{step.text}</div>
      : <ReactMarkdown remarkPlugins={mathRemarkPlugins} rehypePlugins={mathRehypePlugins} skipHtml components={running ? markdownComponents : answerMarkdownComponents}>{normalizeMathDelimiters(withoutRenderedArtifactMarkdown(step.text, artifacts))}</ReactMarkdown>
  ), [running]);
  const renderArtifact = useCallback((step: ArtifactStep) => {
    if (step.kind === "generated-media") {
      const path = "/api/v1/tasks/" + taskId + "/generations/" + step.id;
      return /^[a-f0-9]{32}$/.test(step.id) && /^[a-f0-9]{32}$/.test(taskId) && step.url === path ? <GenerationCard key={path} url={path}/> : null;
    }
    const imageSource = step.kind === "image" ? safeGeneratedImageSource(step.url) : "";
    const file = step.kind === "file" ? generatedDocumentLink(step.url, step.title, fileBrowserEnabled, sharedAsCollaborator, step.downloadName) : null;
    if (file?.hint) return <span>{file.title}（{file.hint}）</span>;
    return step.kind === "interactive-chart" ? <InteractiveChart src={step.url} alt={step.title} /> : imageSource ? <a className="generated-chart-link" href={imageSource} target="_blank" rel="noreferrer noopener"><img className="generated-chart" src={imageSource} alt={step.title} loading="lazy" /></a> : file?.href ? <a className="generated-file-link" href={file.href} target="_blank" rel="noreferrer noopener"><span aria-hidden="true">↗</span>{file.title}</a> : null;
  }, [taskId, fileBrowserEnabled, sharedAsCollaborator]);
  return <SharedProcessTimeline {...props} renderThinking={renderThinkingMarkdown} renderAnswer={renderAnswer} renderArtifact={renderArtifact} />;
});

function replayHistory(turns: HistoryTurn[]) {
  let messages: Message[] = [];
  for (const turn of turns) {
    const start = messages.length;
    messages = [...messages, { id: `${turn.id}:user`, role: "user", kind: turn.kind === "chat" ? "chat" : "agent", text: turn.message, attachments: turn.attachments, createdAt: turn.createdAt, engine: turn.engine, actorUsername: turn.actorUsername, historyDetail: turn.detailCursor ? turn : undefined, inputDigest: turn.inputDigest }];
    if (turn.kind === "chat") continue;
    messages = [...messages, { id: `${turn.id}:assistant`, role: "assistant", kind: "agent", text: "", createdAt: turn.createdAt, engine: turn.engine }];
    for (const event of turn.events || []) {
      if (event.type === "user_guidance") messages = appendTurnGuidance(messages, event.data, turn.engine, turn.id, false, Boolean(turn.contentCursor));
      messages = applyProcessEvent(messages, event, Boolean(turn.contentCursor));
      messages = applyModelProgress(messages, event);
    }
    messages = finishModelProgress(finishProcess(messages));
    for (let index = start; index < messages.length; index++) messages[index] = { ...messages[index], historyTurnId: turn.id,
      ...(turn.contentCursor || turn.inputCursor ? { historyContent: { id: turn.id, contentCursor: turn.contentCursor, inputCursor: turn.inputCursor } } : {}),
    };
  }
  return messages;
}

function messageTime(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "" : date.toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hour12: false });
}

function leadingMentionQuery(value: string) {
  const match = value.match(/^@([^\s]*)$/);
  return match ? match[1] : null;
}

const UserMessage = memo(function UserMessage({ message, shared, ownerUsername, onImagePreview }: { message: Message; shared: boolean; ownerUsername?: string; onImagePreview: (image: { src: string; name: string }) => void }) {
  const actorUsername = message.actorUsername || (shared ? ownerUsername : "");
  return <>{actorUsername && <div className="message-author" aria-label={`发送者 ${actorUsername}`}><strong>{actorUsername}</strong></div>}{message.attachments && message.attachments.length > 0 && <div className="message-attachments">{message.attachments.map((attachment) => attachment.mimeType.startsWith("image/") ? <button key={attachment.id} className="message-image-preview" type="button" aria-label={`查看图片 ${attachment.name || "用户上传的图片"}`} onClick={() => onImagePreview({ src: attachment.url, name: attachment.name || "用户上传的图片" })}><img src={attachment.url} alt={attachment.name || "用户上传的图片"} /></button> : <a key={attachment.id} href={attachment.url} target="_blank" rel="noreferrer"><span className="message-file">📄 {attachment.name}</span></a>)}</div>}<p className="message-text">{message.text}</p></>;
});

const ConversationMessageItem = memo(function ConversationMessageItem({
  message: m,
  index: i,
  isLatest,
  hasNextSameHistoryTurn,
  canEdit,
  isCopied,
  isCopyFailed,
  running,
  historyLoading,
  historyDetailBusy,
  fileBrowserEnabled,
  taskId,
  shared,
  sharedAsCollaborator,
  ownerUsername,
  expandedItems,
  onExpandedChange,
  historyFetcher,
  onHistoryAccessDenied,
  onHistoryReadState,
  onAppendHistoryContent,
  onLoadHistoryDetail,
  onCopyMessage,
  onEditMessage,
  onImagePreview,
}: {
  message: Message;
  index: number;
  isLatest: boolean;
  hasNextSameHistoryTurn: boolean;
  canEdit: boolean;
  isCopied: boolean;
  isCopyFailed: boolean;
  running: boolean;
  historyLoading: boolean;
  historyDetailBusy: boolean;
  fileBrowserEnabled: boolean;
  taskId: string;
  shared: boolean;
  sharedAsCollaborator: boolean;
  ownerUsername: string;
  expandedItems: Set<string>;
  onExpandedChange: (taskId: string, itemKey: string, expanded: boolean) => void;
  historyFetcher: typeof fetch;
  onHistoryAccessDenied: (taskId: string, failure: HistoryReadError) => void;
  onHistoryReadState: (taskId: string, id: symbol, state: HistoryReadState | null) => void;
  onAppendHistoryContent: (taskId: string, turnId: string, piece: HistoryTurn, cursor: string) => void;
  onLoadHistoryDetail: (turn: HistoryTurn) => void;
  onCopyMessage: (event: ReactMouseEvent<HTMLButtonElement>, message: Message, index: number) => void;
  onEditMessage: (message: Message) => void;
  onImagePreview: (image: { src: string; name: string }) => void;
}) {
  const handleAccessDenied = useCallback((failure: HistoryReadError) => {
    onHistoryAccessDenied(taskId, failure);
  }, [onHistoryAccessDenied, taskId]);
  const handleReadState = useCallback((id: symbol, state: HistoryReadState | null) => {
    onHistoryReadState(taskId, id, state);
  }, [onHistoryReadState, taskId]);
  const historyContentId = m.historyContent?.id || "";
  const handleAppendContent = useCallback((piece: HistoryTurn, cursor: string) => {
    if (historyContentId) onAppendHistoryContent(taskId, historyContentId, piece, cursor);
  }, [onAppendHistoryContent, taskId, historyContentId]);
  const isStreamingThisMessage = running && isLatest;
  const historyReadEnabled = !historyLoading && !running;
  return (
    <article data-message-id={m.id} className={`${m.role}${m.kind === "chat" ? " member-chat" : ""}`}>
      <div className={`message-column ${m.role === "assistant" ? "assistant-content" : ""}`}>
        {m.role === "assistant" && isStreamingThisMessage && m.modelProgress && <ModelProgressNotice progress={m.modelProgress} />}
        {m.role === "assistant" && m.processFolded && <p className="model-progress-notice" role="status">较早的思考和进度已折叠，完成后自动同步完整记录。</p>}
        {m.role === "assistant" && m.modelOutcome && <p className={m.modelOutcome === "stopped" ? "model-progress-notice" : "error"} role={m.modelOutcome === "stopped" ? "status" : "alert"}>{modelOutcomeText(m.modelOutcome)}</p>}
        {m.role === "assistant" ? (m.process && m.process.length > 0 && taskId
          ? <ProcessTimeline fileBrowserEnabled={fileBrowserEnabled} sharedAsCollaborator={sharedAsCollaborator} taskId={taskId} messageId={m.id} steps={m.process} running={isStreamingThisMessage} expandedItems={expandedItems} onExpandedChange={onExpandedChange} historyFetcher={historyFetcher} onHistoryAccessDenied={handleAccessDenied} onHistoryReadState={handleReadState} historyReadEnabled={historyReadEnabled} />
          : <div className="markdown"><ReactMarkdown remarkPlugins={mathRemarkPlugins} rehypePlugins={mathRehypePlugins} skipHtml components={answerMarkdownComponents}>{normalizeMathDelimiters(isStreamingThisMessage ? (m.modelProgress ? "" : "正在生成回答…") : m.text)}</ReactMarkdown></div>)
          : <UserMessage message={m} shared={shared} ownerUsername={ownerUsername} onImagePreview={onImagePreview} />}
        {m.historyContent && taskId && m.id === `${m.historyContent.id}:user` && m.historyContent.inputCursor && <HistoryContinuation taskId={taskId} cursor={m.historyContent.inputCursor} fetcher={historyFetcher} onPage={handleAppendContent} onAccessDenied={handleAccessDenied} onReadState={handleReadState} enabled={historyReadEnabled} />}
        {m.historyContent && taskId && m.historyContent.contentCursor && !hasNextSameHistoryTurn && <HistoryContinuation taskId={taskId} cursor={m.historyContent.contentCursor} fetcher={historyFetcher} onPage={handleAppendContent} onAccessDenied={handleAccessDenied} onReadState={handleReadState} enabled={historyReadEnabled} />}
        {m.historyDetail?.detailCursor && taskId && <button type="button" className="history-detail-action" disabled={historyDetailBusy || running || historyLoading} onClick={() => { if (m.historyDetail) onLoadHistoryDetail(m.historyDetail); }}>{historyDetailBusy ? "正在读取详情…" : m.historyDetail.fragment?.position ? "继续展开历史" : "展开完整历史"}</button>}
        <div className="message-meta">
          {m.kind === "chat" && <span>成员聊天</span>}
          {m.guidance && <span>{m.guidancePending ? "引导中" : "引导"}</span>}
          <time>{messageTime(m.createdAt)}</time>
          <button type="button" onClick={(event) => { onCopyMessage(event, m, i); }} aria-label={`复制${m.role === "user" ? "输入" : "输出"}内容`}>{isCopied ? "已复制" : isCopyFailed ? "复制失败" : "复制"}</button>
          {canEdit && <button type="button" onClick={() => { onEditMessage(m); }}>编辑</button>}
        </div>
      </div>
    </article>
  );
});

function skillAuthorizationLabel(state?: string, kind?: SkillAuthorizationKind, effectiveSource?: string) {
  if (kind === "integration") return integrationSkillStatusLabel(state, effectiveSource);
  if (state === "authorized") return "已授权";
  if (state === "connected") return "已连接";
  if (state === "offline") return "已离线";
  if (state === "not_connected") return "未连接";
  if (state === "unconfigured") return "待配置";
  if (["starting", "pending", "scanned", "confirming", "persisting"].includes(state || "")) return "授权中";
  if (state === "failed") return "授权失败";
  if (state === "invalid" || state === "expired") return "授权已失效";
  if (state === "unavailable") return "状态不可用";
  return "未授权";
}

async function fetchTaskHistory(taskId: string, fetcher: typeof fetch = fetch, signal?: AbortSignal, before = "", engine?: RuntimeEngine,
  { formatVersion, retryInitialSnapshot }: { formatVersion?: number; retryInitialSnapshot?: boolean } = {}): Promise<HistoryPage> {
  if (engine === "pi") {
    const page = await loadPiConversation(taskId, fetcher, signal, before, formatVersion, retryInitialSnapshot);
    const contextUsage = !before ? (parseContextUsage(page.contextUsage) ?? undefined) : undefined;
    return { ...page, messages: replayHistory(page.turns), ...(contextUsage ? { contextUsage } : {}) };
  }
  const query = `?limit=6${before ? `&before=${encodeURIComponent(before)}` : ""}`;
  const response = await fetcher(`/api/v1/tasks/${taskId}/history${query}`, { credentials: "include", signal });
  if (!response.ok) throw new Error("无法读取任务历史会话");
  const data = await response.json();
  if (!Array.isArray(data.turns)) throw new Error("无法读取任务历史会话");
  const contextUsage = !before ? (parseContextUsage(data.contextUsage) ?? undefined) : undefined;
  return {
    messages: replayHistory(data.turns || []),
    nextCursor: typeof data.nextCursor === "string" ? data.nextCursor : "",
    hasMore: data.hasMore === true,
    ...(contextUsage ? { contextUsage } : {}),
  };
}

async function fetchInitialControlData(): Promise<InitialControlData> {
  const llmPromise = authenticatedFetch("/api/v1/settings/llm", { credentials: "include" })
    .then(async (response) => (response.ok ? await response.json() as SystemLLMSettings : null))
    .catch(() => null);
  const [sharedResponse, modelResponse, agentResponse] = await Promise.all([
    authenticatedFetch("/api/v1/shared-tasks", { credentials: "include" }),
    authenticatedFetch("/api/v1/settings/model", { credentials: "include" }),
    authenticatedFetch("/api/v1/settings/agent", { credentials: "include" }),
  ]);
  if (!sharedResponse.ok) throw new Error("无法读取共享任务");
  if (!modelResponse.ok) throw new Error("无法读取模型配置");
  if (!agentResponse.ok) throw new Error("无法读取 Agent 设置");
  const [shared, model, agent, llm] = await Promise.all([
    sharedResponse.json(),
    modelResponse.json(),
    agentResponse.json(),
    llmPromise,
  ]);
  return {
    sharedTasks: readSharedTasks<WorkspaceTask>(shared),
    model,
    agent,
    llm,
  };
}

function isAbortError(reason: unknown) {
  return reason instanceof DOMException && reason.name === "AbortError";
}

class TerminalTaskRunError extends Error {
  code: string;

  constructor(message: string, code: string) {
    super(message);
    this.name = "TerminalTaskRunError";
    this.code = code;
  }
}

const LLM_PROVIDER_OPTIONS: Array<{ value: string; label: string; badge?: string; description: string }> = [
  { value: "deepseek", label: "DeepSeek", badge: "默认推荐", description: "DeepSeek API（deepseek-flash / deepseek-chat / deepseek-reasoner）" },
  { value: "litellm", label: "LiteLLM Gateway", description: "对接自建或团队统一 LiteLLM 网关" },
  { value: "openai-compatible", label: "OpenAI 兼容接口", description: "OneAPI、Ollama、vLLM 等兼容端点" },
];

function LlmProviderSelect({
  id,
  value,
  disabled,
  onChange,
}: {
  id: string;
  value: string;
  disabled?: boolean;
  onChange: (provider: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement | null>(null);
  const selected = LLM_PROVIDER_OPTIONS.find((item) => item.value === value) || LLM_PROVIDER_OPTIONS[0];

  useEffect(() => {
    if (!open) return;
    const handlePointerDown = (event: MouseEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false);
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setOpen(false);
    };
    document.addEventListener("mousedown", handlePointerDown);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("mousedown", handlePointerDown);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [open]);

  return (
    <div className={`llm-provider-select ${open ? "open" : ""}`} ref={rootRef}>
      <button
        id={id}
        type="button"
        className="llm-provider-trigger"
        aria-haspopup="listbox"
        aria-expanded={open}
        disabled={disabled}
        onClick={() => setOpen((prev) => !prev)}
      >
        <span className="llm-provider-value">
          <strong>{selected.label}</strong>
          {selected.badge && <span className="llm-provider-badge">{selected.badge}</span>}
        </span>
        <svg className="llm-provider-chevron" width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true">
          <path d="M4.25 6.25L8 10L11.75 6.25" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </button>
      {open && (
        <ul className="llm-provider-menu" role="listbox" aria-labelledby={id}>
          {LLM_PROVIDER_OPTIONS.map((option) => {
            const active = option.value === selected.value;
            return (
              <li key={option.value} role="option" aria-selected={active}>
                <button
                  type="button"
                  className={`llm-provider-option ${active ? "active" : ""}`}
                  onClick={() => {
                    setOpen(false);
                    if (option.value !== value) onChange(option.value);
                  }}
                >
                  <span className="llm-provider-option-main">
                    <strong>{option.label}</strong>
                    <small>{option.description}</small>
                  </span>
                  {active && (
                    <svg className="llm-provider-check" width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                      <path d="M3.5 8.2L6.5 11.2L12.5 5.2" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
                    </svg>
                  )}
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

type CatalogPlatformModel = { id: string; name: string; group?: string; imageInput?: boolean };

export default function Home() {
  const brand = useBrand();
  const [name, setName] = useState<string | null>(null);
  const [username, setUsername] = useState("");
  const [fileBrowserEnabled, setFileBrowserEnabled] = useState(false);
  const [asrEnabled, setAsrEnabled] = useState(false);
  const [localDevUser, setLocalDevUser] = useState<"alice" | "bob">("alice");
  const [authMode, setAuthMode] = useState<"" | "dev" | "oidc" | "builtin">("");
  const [authNeedsSetup, setAuthNeedsSetup] = useState(false);
  const [isAdmin, setIsAdmin] = useState(false);
  const [authUsername, setAuthUsername] = useState("");
  const [authPassword, setAuthPassword] = useState("");
  const [authDisplayName, setAuthDisplayName] = useState("");
  const [authSubmitting, setAuthSubmitting] = useState(false);
  const [platformModels, setPlatformModels] = useState<CatalogPlatformModel[]>([]);
  const [modelReady, setModelReady] = useState<boolean | null>(null);
  const [llmSettings, setLlmSettings] = useState<SystemLLMSettings | null>(null);
  const [llmSetupSkipped, setLlmSetupSkipped] = useState(false);
  const [llmProviderDraft, setLlmProviderDraft] = useState("deepseek");
  const [llmBaseUrlDraft, setLlmBaseUrlDraft] = useState("https://api.deepseek.com/v1");
  const [llmModelIdDraft, setLlmModelIdDraft] = useState("deepseek-chat");
  const [llmModelsDraft, setLlmModelsDraft] = useState("deepseek-chat, deepseek-reasoner");
  const [llmApiKeyDraft, setLlmApiKeyDraft] = useState("");
  const [llmSaving, setLlmSaving] = useState(false);
  const [llmNotice, setLlmNotice] = useState("");
  const [llmError, setLlmError] = useState("");
  const [runtimeStatus, setRuntimeStatus] = useState<RuntimeStatus | null>(null);
  const [runtimeRecoveryActive, setRuntimeRecoveryActive] = useState(false);
  const [taskMessages, setTaskMessages] = useState<Record<string, Message[]>>({});
  const [taskDraftAttachments, setTaskDraftAttachments] = useState<Record<string, ComposerAttachment[]>>({});
  const taskDraftAttachmentsRef = useRef<Record<string, ComposerAttachment[]>>({});
  const uploadQueueRef = useRef<ReturnType<typeof createAttachmentUploadQueue> | null>(null);
  if (!uploadQueueRef.current) uploadQueueRef.current = createAttachmentUploadQueue(2);
  const imagePreprocessControllersRef = useRef<Map<string, AbortController>>(new Map());
  const attachmentPolicySequenceRef = useRef<Record<string, number>>({});
  const [attachmentCapabilities, setAttachmentCapabilities] = useState<Record<string, AttachmentCapability>>({});
  const [attachmentPolicyRetry, setAttachmentPolicyRetry] = useState(0);

  const [taskPromptQueues, setTaskPromptQueues] = useState<Record<string, QueuedPrompt[]>>({});
  const [recoverableAttachmentPrompts, setRecoverableAttachmentPrompts] = useState<Record<string, RecoverableAttachmentPrompt[]>>({});
  const [draggingQueuedPromptId, setDraggingQueuedPromptId] = useState<string | null>(null);
  const [queueActionIds, setQueueActionIds] = useState<Set<string>>(() => new Set());
  const [expandedProcessItems, setExpandedProcessItems] = useState<Record<string, Set<string>>>({});
  const [input, setInput] = useState("");
  const [goalMode, setGoalMode] = useState(false);
  const [editingLatest, setEditingLatest] = useState(false);
  const [runningTaskIds, setRunningTaskIds] = useState<Set<string>>(() => new Set());
  const [stoppingTaskIds, setStoppingTaskIds] = useState<Set<string>>(() => new Set());
  const [error, setError] = useState("");
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const [navigationNotice, setNavigationNotice] = useState("");
  const [projects, setProjects] = useState<WorkspaceProject[]>([]);
  const [sharedTasks, setSharedTasks] = useState<WorkspaceTask[]>([]);
  const [collapsedProjects, setCollapsedProjects] = useState<Set<string>>(() => new Set());
  const [completedTaskIds, setCompletedTaskIds] = useState<Set<string>>(() => new Set());
  const [updatedSharedTaskIds, setUpdatedSharedTaskIds] = useState<Set<string>>(() => new Set());
  const [selectedTask, setSelectedTask] = useState<WorkspaceTask | null>(null);
  const [creatingProject, setCreatingProject] = useState(false);
  const [creatingTaskProjectId, setCreatingTaskProjectId] = useState<string | null>(null);
  const [taskCreationProject, setTaskCreationProject] = useState<WorkspaceProject | null>(null);
  const [workspaceLoaded, setWorkspaceLoaded] = useState(false);
  const [creationNeedsCheck, setCreationNeedsCheck] = useState(false);
  const [checkingCreation, setCheckingCreation] = useState(false);
  const creationBusyRef = useRef(false);
  const creationNavigationRef = useRef(0);
  const [taskCreationError, setTaskCreationError] = useState("");
  const [accountMenuOpen, setAccountMenuOpen] = useState(false);
  const [openProjectMenuId, setOpenProjectMenuId] = useState<string | null>(null);
  const [openTaskMenuId, setOpenTaskMenuId] = useState<string | null>(null);
  const {
    workspaceView, setCreateTaskView, archiveView, connectorView, dingTalkView, weComView, xiaohongshuView, giteaView, integrationAuthView,
    skillsView, settingsView, profileView, helpView, scheduledTasksView,
    permissionsView, setTaskView, setArchiveView, setConnectorView, setDingTalkView, setWeComView, setXiaohongshuView,
    setGiteaView, setIntegrationAuthView, setSkillsView, setSettingsView, setProfileView, setHelpView,
    setScheduledTasksView, setPermissionsView,
  } = useWorkspaceView();
  const unreadCompletedTaskCount = [...completedTaskIds].filter((id) => !runningTaskIds.has(id)).length;
  const [scheduledTasks, setScheduledTasks] = useState<ScheduledTaskOverview[]>([]);
  const [scheduledTasksLoading, setScheduledTasksLoading] = useState(false);
  const [scheduledTaskActionID, setScheduledTaskActionID] = useState<string | null>(null);
  const [scheduledTasksNotice, setScheduledTasksNotice] = useState("");
  const [helpAnchor, setHelpAnchor] = useState("");
  const [helpReturnToSkills, setHelpReturnToSkills] = useState(false);
  const [profile, setProfile] = useState<UserProfile | null>(null);
  const [workspaceStorageSummary, setWorkspaceStorageSummary] = useState<WorkspaceStorageSummary | null>(null);
  const [storageBannerDismissedLevel, setStorageBannerDismissedLevel] = useState("");
  const [taskContextUsageById, setTaskContextUsageById] = useState<Record<string, ContextUsage>>({});
  const [profileLoading, setProfileLoading] = useState(false);
  const [profileError, setProfileError] = useState("");
  const [liteLLMKeyAction, setLiteLLMKeyAction] = useState<"" | "rotate">("");
  const [liteLLMKeyNotice, setLiteLLMKeyNotice] = useState("");
  const [developmentCacheClearing, setDevelopmentCacheClearing] = useState(false);
  const [developmentCacheNotice, setDevelopmentCacheNotice] = useState("");
  const [permissionTask, setPermissionTask] = useState<WorkspaceTask | null>(null);
  const [taskOwner, setTaskOwner] = useState<TaskOwner | null>(null);
  const [taskMembers, setTaskMembers] = useState<TaskMember[]>([]);
  const [mentionParticipants, setMentionParticipants] = useState<MentionParticipant[]>([]);
  const [mentionSelection, setMentionSelection] = useState(0);
  const [mentionDismissed, setMentionDismissed] = useState(false);
  const [inviteUsername, setInviteUsername] = useState("");
  const [permissionsLoading, setPermissionsLoading] = useState(false);
  const [permissionsNotice, setPermissionsNotice] = useState("");
  const [dingTalkTaskBinding, setDingTalkTaskBinding] = useState<DingTalkTaskBinding | null>(null);
  const [dingTalkConversationID, setDingTalkConversationID] = useState("");
  const [dingTalkConversationTitle, setDingTalkConversationTitle] = useState("");
  const [agentEngine, setAgentEngine] = useState<RuntimeEngine>("pi");
  const [agentDraft, setAgentDraft] = useState<RuntimeEngine>("pi");
  const [agentModel, setAgentModel] = useState("deepseek-flash");
  const [openAIModels, setOpenAIModels] = useState<Record<string, string[]>>({});
  const [agentModelDraft, setAgentModelDraft] = useState("deepseek-flash");
  const [runtimeEngine, setRuntimeEngine] = useState<RuntimeEngine>("pi");
  const [agentSettingsSaving, setAgentSettingsSaving] = useState(false);
  const [agentSettingsNotice, setAgentSettingsNotice] = useState("");
  const [runtimeUpdateChecking, setRuntimeUpdateChecking] = useState(false);
  const [runtimeUpdateNotice, setRuntimeUpdateNotice] = useState("");
  const effectiveAgentModelDraft = platformModels.length > 0 && !platformModels.some((item) => item.id === agentModelDraft)
    ? platformModels[0].id
    : agentModelDraft;
  const agentSettingsUnchanged = agentDraft === agentEngine && agentDraft === runtimeEngine && effectiveAgentModelDraft === agentModel;
  const [agentRuntimeTransition, setAgentRuntimeTransition] = useState<AgentRuntimeTransition | null>(null);
  const [skills, setSkills] = useState<InstalledSkill[]>([]);
  const [skillImportPolicy, setSkillImportPolicy] = useState<SkillImportPolicy | null>(null);
  const skillImportRef = useRef<HTMLInputElement | null>(null);
  const [skillTransferBusy, setSkillTransferBusy] = useState(false);
  const [skillTransferNotice, setSkillTransferNotice] = useState("");
  const [popularityAvailable, setPopularityAvailable] = useState(false);
  const [skillsLoading, setSkillsLoading] = useState(true);
  const [skillsLoadFailed, setSkillsLoadFailed] = useState(false);
  const [skillSavingID, setSkillSavingID] = useState<string | null>(null);
  const [dingTalkAuth, setDingTalkAuth] = useState<DingTalkAuth | null>(null);
	const [dingTalkBotAuth, setDingTalkBotAuth] = useState<DingTalkBotAuth | null>(null);
	const [dingTalkBotCopyState, setDingTalkBotCopyState] = useState<"" | "copied" | "failed">("");
  const [dingTalkLoading, setDingTalkLoading] = useState(false);
  const [weComAuth, setWeComAuth] = useState<WeComAuth | null>(null);
  const [weComLoading, setWeComLoading] = useState(false);
  const [weComCopyState, setWeComCopyState] = useState<"" | "copied" | "failed">("");
  const [xiaohongshuAuth, setXiaohongshuAuth] = useState<XiaohongshuAuth | null>(null);
  const [xiaohongshuLoading, setXiaohongshuLoading] = useState(false);
  const xiaohongshuGeneration = useRef(0);
  const [gitAuthorName, setGitAuthorName] = useState("");
  const [gitAuthorEmail, setGitAuthorEmail] = useState("");
  const [gitAuthorLoading, setGitAuthorLoading] = useState(false);
  const [gitAuthorNotice, setGitAuthorNotice] = useState("");
  const [giteaAuth, setGiteaAuth] = useState<GiteaAuth | null>(null);
  const [giteaUsername, setGiteaUsername] = useState("");
  const [giteaToken, setGiteaToken] = useState("");
  const [giteaLoading, setGiteaLoading] = useState(false);
  const [giteaNotice, setGiteaNotice] = useState("");
  useEffect(() => {
    if (!giteaView) setGiteaToken("");
  }, [giteaView]);
  const [integrationItems, setIntegrationItems] = useState<IntegrationStatusItem[]>([]);
  const [activeIntegrationProvider, setActiveIntegrationProvider] = useState("tencent-web-search");
  const [automationAPIEnabled, setAutomationAPIEnabled] = useState(false);
  const [automationTokens, setAutomationTokens] = useState<AutomationToken[]>([]);
  const [automationTokenName, setAutomationTokenName] = useState("");
  const [automationTokenSecret, setAutomationTokenSecret] = useState("");
  const [automationTokenNotice, setAutomationTokenNotice] = useState("");
  const [automationTokenLoading, setAutomationTokenLoading] = useState(false);
  const [newProjectFromGitea, setNewProjectFromGitea] = useState(false);
  const [newProjectGiteaOwner, setNewProjectGiteaOwner] = useState("");
  const [newProjectGiteaRepository, setNewProjectGiteaRepository] = useState("");
  const [newProjectLoading, setNewProjectLoading] = useState(false);
  const [newProjectNotice, setNewProjectNotice] = useState("");
  const [archivedTasks, setArchivedTasks] = useState<ArchivedTask[]>([]);
  const [archivedProjects, setArchivedProjects] = useState<ArchivedProject[]>([]);
  const [archiveLoading, setArchiveLoading] = useState(false);
  const [taskMutationId, setTaskMutationId] = useState<string | null>(null);
  const [nameEdit, setNameEdit] = useState<NameEdit | null>(null);
  const [copiedMessage, setCopiedMessage] = useState<number | null>(null);
  const [copyFailedMessage, setCopyFailedMessage] = useState<number | null>(null);
  const [imagePreview, setImagePreview] = useState<{ src: string; name: string } | null>(null);
  const [newProjectName, setNewProjectName] = useState("");
  // A refresh must never render the selected task as empty before its first
  // native history request has resolved.
  const [historyLoading, setHistoryLoading] = useState(true);
  const [conversationAwayFromBottom, setConversationAwayFromBottom] = useState(false);
  const [historyDetailLoading, setHistoryDetailLoading] = useState<AbortController | null>(null);
  const [taskHistoryPages, setTaskHistoryPages] = useState<Record<string, TaskHistoryPage>>({});
  const [historyReads, setHistoryReads] = useState<Map<symbol, HistoryReadState & { taskId: string }>>(new Map());
  const [attachedQueueRunIds, setAttachedQueueRunIds] = useState<Set<string>>(new Set());
  const [voiceState, setVoiceState] = useState<VoiceState>("idle");
  const [voiceElapsed, setVoiceElapsed] = useState(0);
  const [voiceWaveform, setVoiceWaveform] = useState<number[]>(emptyVoiceWaveform);
  const abortControllersRef = useRef<Map<string, AbortController>>(new Map());
  const taskRecoveryVersionsRef = useRef<Map<string, number>>(new Map());
  const activeGoalIdsRef = useRef<Map<string, string>>(new Map());
  const goalRunsRef = useRef<Map<string, GoalRun>>(new Map());
  const activeRunProbeInFlightRef = useRef<Set<string>>(new Set());
  const completedQueueRunIdsRef = useRef<Set<string>>(new Set());
  const knownQueueRunIdsRef = useRef<Map<string, Set<string>>>(new Map());
  const steeringQueueRunIdsRef = useRef<Set<string>>(new Set());
  const selectedTaskIdRef = useRef<string | null>(null);
  const historyRequestRef = useRef(0);
  const historyAbortControllerRef = useRef<AbortController | null>(null);
  const historyContentAnchorRef = useRef<{ taskId: string; messageId: string; offset: number; scrollTop: number } | null>(null);
  const workspaceBootstrapStartedRef = useRef(false);
  const initialControlDataRef = useRef<Promise<InitialControlData> | null>(null);
  const runtimePollFailuresRef = useRef(0);
  const runtimeInitializationVersionRef = useRef(0);
  const runtimeRecoveryPromiseRef = useRef<Promise<void> | null>(null);
  const sharedTaskVersionsRef = useRef<Record<string, number>>({});
  const sharedHistoryRefreshRef = useRef<Set<string>>(new Set());
  const inputHistoryIndexRef = useRef(-1);
  const inputHistoryDraftRef = useRef("");
  const conversationRef = useRef<HTMLElement | null>(null);
  const conversationAutoFollowRef = useRef(true);
  const conversationScrollFrameRef = useRef(0);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const composerFileRef = useRef<HTMLInputElement | null>(null);
  const nameInputRef = useRef<HTMLInputElement | null>(null);
  const pendingHistoryScrollRef = useRef(false);
  const pendingTaskFocusRef = useRef(false);
  const pendingSubmitFocusTaskRef = useRef<string | null>(null);
  const pendingHistoryAnchorRef = useRef<{ taskId: string; scrollHeight: number; scrollTop: number } | null>(null);
  const automaticHistoryCursorsRef = useRef<{ taskId: string; cursors: Set<string> }>({ taskId: "", cursors: new Set() });

  function beginHistoryRequest() {
    historyAbortControllerRef.current?.abort();
    const controller = new AbortController();
    historyAbortControllerRef.current = controller;
    return controller;
  }

  function finishHistoryRequest(controller: AbortController) {
    if (historyAbortControllerRef.current === controller) historyAbortControllerRef.current = null;
  }

  useEffect(() => () => historyAbortControllerRef.current?.abort(), []);

  useEffect(() => {
    const checkRestoredPageVersion = async (event: PageTransitionEvent) => {
      if (!event.persisted) return;
      try {
        const response = await fetch("/version", { cache: "no-store", headers: { Accept: "application/json" } });
        if (!response.ok) return;
        const payload = await response.json() as { version?: string };
        if (shouldReloadForFrontendVersion(frontendVersion, payload.version)) window.location.reload();
      } catch {
        // Version checks are best-effort. A temporary network failure must not
        // replace the restored workspace with an error page.
      }
    };
    window.addEventListener("pageshow", checkRestoredPageVersion);
    return () => window.removeEventListener("pageshow", checkRestoredPageVersion);
  }, []);
  const cancelNameEditRef = useRef(false);
  const sidebarSwipeStartRef = useRef<{ x: number; y: number } | null>(null);
  const accountAreaRef = useRef<HTMLDivElement | null>(null);
  const voiceSocketRef = useRef<WebSocket | null>(null);
  const voiceStreamRef = useRef<MediaStream | null>(null);
  const voiceContextRef = useRef<AudioContext | null>(null);
  const voiceSourceRef = useRef<MediaStreamAudioSourceNode | null>(null);
  const voiceProcessorRef = useRef<ScriptProcessorNode | null>(null);
  const voiceTimerRef = useRef<number | null>(null);
  const voiceLimitTimerRef = useRef<number | null>(null);
  const voiceCompletedRef = useRef(false);
  const voiceStateRef = useRef<VoiceState>("idle");
  const voiceLevelRef = useRef(0);
  const voiceLevelUpdatedAtRef = useRef(0);
  const voiceBaseInputRef = useRef("");
  const voiceLatestTranscriptRef = useRef("");
  const messages = selectedTask ? taskMessages[selectedTask.id] || EMPTY_MESSAGES : EMPTY_MESSAGES;
  const visibleHistoryReads = [...historyReads.values()].filter(read => read.taskId === selectedTask?.id);
  const historyReadLoading = visibleHistoryReads.some(read => read.loading);
  const historyReadFailures = visibleHistoryReads.filter(read => read.error);
  const historyReadError = historyReadFailures.find(read => read.error?.code === "history_snapshot_expired")?.error || historyReadFailures[0]?.error;
  const visibleError = historyReadError?.message || error;
  const running = selectedTask ? runningTaskIds.has(selectedTask.id) : false;
  const runtimeEngineMismatch = Boolean(selectedTask && selectedTask.engine !== runtimeEngine);
  const taskWorkspaceVisible = workspaceView === "task";
  const taskNavigationActive = taskWorkspaceVisible && !creatingProject;
  const unassignedComposer = workspaceLoaded && !selectedTask && !historyLoading;
  useLayoutEffect(() => {
    creationNavigationRef.current++;
  }, [workspaceView, creatingProject, taskCreationProject?.id, selectedTask?.id, username]);
  const composerInputDisabled = Boolean(historyLoading || voiceState !== "idle");
  const selectedTaskSkillModelId = selectedTask?.modelId && (platformModels.length === 0 || platformModels.some((item) => item.id === selectedTask.modelId))
    ? selectedTask.modelId
    : "";
  const skillModelId = selectedTaskSkillModelId
    || (platformModels.some((item) => item.id === agentModel) ? agentModel : platformModels[0]?.id)
    || llmSettings?.modelId
    || "";
  const draftAttachments = selectedTask ? taskDraftAttachments[selectedTask.id] || [] : [];
  const attachmentCapability = selectedTask ? attachmentCapabilities[selectedTask.id] : undefined;
  const composerPolicy = effectiveAttachmentPolicy(attachmentCapability);
  const attachmentNotice = attachmentPolicyNotice(attachmentCapability);
  const attachmentCapacityError = attachmentBudgetError(draftAttachments, composerPolicy);
  const attachmentImageWarning = imageModelPayloadWarning(draftAttachments);
  const [composerFileDragActive, setComposerFileDragActive] = useState(false);
  const composerDragDepthRef = useRef(0);
  const queuedPrompts = selectedTask ? taskPromptQueues[selectedTask.id] || [] : [];
  const visibleQueuedPrompts = queuedPrompts.filter((queued) => queued.source === "manual" && !attachedQueueRunIds.has(queued.id));
  const queueing = running || visibleQueuedPrompts.length > 0;
  const [, renderQueueSubmissions] = React.useReducer((value: number) => value + 1, 0);
  const [queueSubmissions] = useState(() => new ManualQueueSubmissions<ComposerAttachment>(authenticatedFetch, renderQueueSubmissions));
  const [rejectedQueueDrafts, setRejectedQueueDrafts] = useState<Record<string, { id: string; reason: string; draft: QueueDraft<ComposerAttachment> }[]>>({});
  const queueSnapshotsRef = useRef(new Map<string, { version: number; busy?: boolean }>());
  const [queuesAwaitingSnapshot, setQueuesAwaitingSnapshot] = useState<Set<string>>(new Set());
  const [taskBackgroundWatch, setTaskBackgroundWatch] = useState<Record<string, boolean>>({});
  const watchSelectedQueue = visibleQueuedPrompts.length > 0 || Boolean(selectedTask && (queuesAwaitingSnapshot.has(selectedTask.id) || taskBackgroundWatch[selectedTask.id]));
  const queueUsernameRef = useRef(username);
  const queueScope = { username, taskId: selectedTask?.id || "" };
  const pendingQueue = queueSubmissions.current(queueScope);
  const rejectedQueueKey = JSON.stringify([username, selectedTask?.id]);
  useLayoutEffect(() => {
    queueUsernameRef.current = username;
    if (username && selectedTask) void queueSubmissions.recover({ username, taskId: selectedTask.id }, queueCallbacks(selectedTask));
  }, [username, selectedTask?.id, queueSubmissions]);
  const attachmentsUploading = draftAttachments.some((attachment) => ["preparing", "queued", "uploading"].includes(attachment.status));
  const attachmentsFailed = draftAttachments.some((attachment) => attachment.status === "failed");
  const storagePercent = profile?.storage.totalBytes
    ? Math.min(100, Math.max(0, (profile.storage.usedBytes / profile.storage.totalBytes) * 100))
    : 0;
  const storageAvailableBytes = profile?.storage
    ? (typeof profile.storage.availableBytes === "number" ? profile.storage.availableBytes : Math.max(0, profile.storage.totalBytes - profile.storage.usedBytes))
    : 0;
  const storageLevel = profile?.storage.level
    || (storageAvailableBytes <= 0 ? "full" : storagePercent >= 90 ? "critical" : storagePercent >= 80 ? "warning" : "ok");
  const developmentCacheBytes = profile?.storage.developmentCacheBytes || 0;
  const storageProjects = profile?.storage.projects || [];
  const storageBannerVisible = shouldShowStorageBanner(workspaceStorageSummary, storageBannerDismissedLevel);

  async function refreshWorkspaceStorageSummary() {
    if (!name) return;
    try {
      const response = await authenticatedFetch("/api/v1/workspace/storage-summary", { credentials: "include" });
      if (!response.ok) return;
      const summary = normalizeWorkspaceStorageSummary(await response.json().catch(() => null));
      setWorkspaceStorageSummary(summary);
      if (summary?.level === "ok") setStorageBannerDismissedLevel("");
    } catch {
      // Passive storage summary refresh must never interrupt normal work.
    }
  }

  const prevRunningTaskCountRef = useRef(0);
  useEffect(() => {
    if (!name || runtimeStatus?.state !== "ready") return;
    void refreshWorkspaceStorageSummary();
  }, [name, runtimeStatus?.state]);

  useEffect(() => {
    const previous = prevRunningTaskCountRef.current;
    prevRunningTaskCountRef.current = runningTaskIds.size;
    if (name && runtimeStatus?.state === "ready" && runningTaskIds.size < previous) {
      void refreshWorkspaceStorageSummary();
    }
  }, [name, runtimeStatus?.state, runningTaskIds.size]);
  const liteLLMMaxDailyTokens = Math.max(1, ...(profile?.litellm?.daily || []).map((day) => day.totalTokens));

  useEffect(() => {
    if (!selectedTask) return;
    const taskId = selectedTask.id;
    const sequence = (attachmentPolicySequenceRef.current[taskId] || 0) + 1;
    attachmentPolicySequenceRef.current[taskId] = sequence;
    // /attachment-policy is read-only; shared tasks use the owner's readiness.
    if (runtimeUpdateChecking || (!selectedTask.shared && runtimeStatus?.state !== "ready")) {
      setAttachmentCapabilities(current => ({ ...current, [taskId]: { state: "waiting-runtime", policy: legacyAttachmentPolicy } }));
      return;
    }
    const query = startAttachmentPolicyQuery(taskId, {
      fetch,
      onChange: capability => {
        if (attachmentPolicySequenceRef.current[taskId] === sequence) setAttachmentCapabilities(current => ({ ...current, [taskId]: capability }));
      },
      onUnauthorized: () => { if (attachmentPolicySequenceRef.current[taskId] === sequence) setName(null); },
    });
    return () => query.cancel();
  }, [selectedTask?.id, selectedTask?.engine, selectedTask?.shared, runtimeStatus?.state, runtimeUpdateChecking, attachmentPolicyRetry]);
  useEffect(() => () => {
    uploadQueueRef.current?.close();
    for (const controller of imagePreprocessControllersRef.current.values()) controller.abort();
    imagePreprocessControllersRef.current.clear();
  }, []);

  useEffect(() => {
    if (!agentRuntimeTransition) return;
    if (agentRuntimeTransition.phase === "completed") {
      const timer = window.setTimeout(() => setAgentRuntimeTransition(null), 1800);
      return () => window.clearTimeout(timer);
    }
    const warnBeforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", warnBeforeUnload);
    return () => window.removeEventListener("beforeunload", warnBeforeUnload);
  }, [agentRuntimeTransition]);

  useEffect(() => {
    if (!settingsView || !name) return;
    let cancelled = false;
    void (async () => {
      try {
        const response = await authenticatedFetch("/api/v1/settings/llm", { credentials: "include" });
        if (!response.ok || cancelled) return;
        const payload = await response.json() as SystemLLMSettings;
        if (!cancelled) applyLlmSettingsResponse(payload);
      } catch {}
    })();
    return () => { cancelled = true; };
  }, [settingsView, name]);

  useEffect(() => () => cleanupVoiceInput(), []);

  useEffect(() => {
    voiceStateRef.current = voiceState;
  }, [voiceState]);

  useEffect(() => {
    cleanupVoiceInput();
    voiceStateRef.current = "idle";
    setVoiceState("idle");
    setVoiceElapsed(0);
    setVoiceWaveform(emptyVoiceWaveform());
  }, [selectedTask?.id]);

  useEffect(() => {
    if (!accountMenuOpen && !openProjectMenuId && !openTaskMenuId) return;
    const closeOutsideMenus = (event: PointerEvent) => {
      const target = event.target;
      if (!(target instanceof Node)) return;
      if (accountMenuOpen && !accountAreaRef.current?.contains(target)) setAccountMenuOpen(false);
      if (openProjectMenuId && (!(target instanceof Element) || !target.closest(".project-menu-container"))) setOpenProjectMenuId(null);
      if (openTaskMenuId && (!(target instanceof Element) || !target.closest(".task-menu-container"))) setOpenTaskMenuId(null);
    };
    document.addEventListener("pointerdown", closeOutsideMenus);
    return () => document.removeEventListener("pointerdown", closeOutsideMenus);
  }, [accountMenuOpen, openProjectMenuId, openTaskMenuId]);

  function updateTaskMessages(taskId: string, update: Message[] | ((current: Message[]) => Message[])) {
    setTaskMessages((all) => {
      const current = all[taskId] || [];
      const next = typeof update === "function" ? update(current) : update;
      return next === current ? all : { ...all, [taskId]: next };
    });
  }

  function advanceTaskRecovery(taskId: string) {
    const version = (taskRecoveryVersionsRef.current.get(taskId) || 0) + 1;
    taskRecoveryVersionsRef.current.set(taskId, version);
    return version;
  }

  function isTaskRecoveryCurrent(taskId: string, version: number) {
    return (taskRecoveryVersionsRef.current.get(taskId) || 0) === version;
  }

  async function refreshTaskRunHistory(task: WorkspaceTask, version: number) {
    if (!isTaskRecoveryCurrent(task.id, version) || abortControllersRef.current.has(task.id)) return;
    try {
      const history = await fetchTaskHistory(task.id, runtimeFetch, undefined, "", task.engine);
      if (!isTaskRecoveryCurrent(task.id, version) || abortControllersRef.current.has(task.id)) return;
      updateTaskMessages(task.id, history.messages);
      storeHistoryPage(task.id, history);
    } catch (reason) {
      if (!isAbortError(reason) && isTaskRecoveryCurrent(task.id, version) &&
          !abortControllersRef.current.has(task.id) && selectedTaskIdRef.current === task.id) {
        setError(current => current || "任务记录暂未更新，请重新打开任务查看。");
      }
    }
  }

  function storeTaskContextUsage(taskId: string, usage: ContextUsage | null | undefined) {
    if (!usage) return;
    setTaskContextUsageById((all) => ({ ...all, [taskId]: usage }));
  }

  function storeHistoryPage(taskId: string, page: HistoryPage, loadingOlder = false) {
    setTaskHistoryPages((all) => ({
      ...all,
      [taskId]: { nextCursor: page.nextCursor, hasMore: page.hasMore, loadingOlder, formatVersion: page.formatVersion },
    }));
    if (!loadingOlder && page.contextUsage) {
      storeTaskContextUsage(taskId, page.contextUsage);
    }
  }

  function setProcessItemExpanded(taskId: string, itemKey: string, expanded: boolean) {
    setExpandedProcessItems((all) => {
      const current = all[taskId] || new Set<string>();
      if (current.has(itemKey) === expanded) return all;
      const next = new Set(current);
      if (expanded) next.add(itemKey); else next.delete(itemKey);
      return { ...all, [taskId]: next };
    });
  }

  function markSelectedTaskViewed() {
    if (!taskWorkspaceVisible || creatingProject) return;
    const taskId = selectedTaskIdRef.current;
    if (!taskId) return;
    setCompletedTaskIds((current) => {
      if (!current.has(taskId)) return current;
      const next = new Set(current); next.delete(taskId); return next;
    });
    setUpdatedSharedTaskIds((current) => {
      if (!current.has(taskId)) return current;
      const next = new Set(current); next.delete(taskId); return next;
    });
  }

  function beginSidebarSwipe(event: ReactTouchEvent<HTMLElement>) {
    sidebarSwipeStartRef.current = null;
    if (sidebarOpen || !taskWorkspaceVisible || window.innerWidth > mobileSidebarMaximumWidth || event.touches.length !== 1) return;
    const touch = event.touches[0];
    if (touch.clientX > mobileSidebarEdgeWidth) return;
    sidebarSwipeStartRef.current = { x: touch.clientX, y: touch.clientY };
  }

  function finishSidebarSwipe(event: ReactTouchEvent<HTMLElement>) {
    const start = sidebarSwipeStartRef.current;
    sidebarSwipeStartRef.current = null;
    if (!start || event.changedTouches.length !== 1) return;
    const touch = event.changedTouches[0];
    if (isMobileSidebarOpenSwipe({
      startX: start.x,
      startY: start.y,
      endX: touch.clientX,
      endY: touch.clientY,
      viewportWidth: window.innerWidth,
    })) setSidebarOpen(true);
  }

  useEffect(() => {
    const openSidebarFromNativeGesture = () => {
      if (taskWorkspaceVisible && window.innerWidth <= mobileSidebarMaximumWidth) setSidebarOpen(true);
    };
    window.addEventListener(mobileSidebarOpenEvent, openSidebarFromNativeGesture);
    return () => window.removeEventListener(mobileSidebarOpenEvent, openSidebarFromNativeGesture);
  }, [taskWorkspaceVisible]);

  function scrollConversationToBottom() {
    const conversation = conversationRef.current;
    if (!conversation) return;
    conversationAutoFollowRef.current = true;
    conversation.scrollTop = conversation.scrollHeight;
    setConversationAwayFromBottom(false);
  }

  function jumpToLatestMessage() {
    scrollConversationToBottom();
  }

  function handleConversationScroll() {
    const conversation = conversationRef.current;
    if (!conversation) return;
    const shouldFollow = isConversationNearBottom(conversation);
    conversationAutoFollowRef.current = shouldFollow;
    setConversationAwayFromBottom(!shouldFollow);
    if (!shouldFollow) {
      cancelAnimationFrame(conversationScrollFrameRef.current);
      conversationScrollFrameRef.current = 0;
    }
    if (conversation.scrollTop <= 72) void loadOlderHistory();
  }

  async function loadOlderHistory() {
    const task = selectedTask;
    const page = task ? taskHistoryPages[task.id] : undefined;
    if (!task || !page?.hasMore || !page.nextCursor || page.loadingOlder || historyLoading || running || historyAbortControllerRef.current) return;
    const controller = beginHistoryRequest();
    if (automaticHistoryCursorsRef.current.taskId !== task.id) {
      automaticHistoryCursorsRef.current = { taskId: task.id, cursors: new Set() };
    }
    const attempted = automaticHistoryCursorsRef.current.cursors;
    attempted.add(page.nextCursor);
    setTaskHistoryPages((all) => ({ ...all, [task.id]: { ...page, loadingOlder: true } }));
    let released = false;
    const releaseRequest = () => {
      if (released) return;
      released = true;
      // 导航取消立即释放原任务；旧请求稍后结束时不再清理新请求。
      if (controller.signal.aborted) attempted.delete(page.nextCursor);
      finishHistoryRequest(controller);
      setTaskHistoryPages((all) => all[task.id]?.loadingOlder ? { ...all, [task.id]: { ...all[task.id], loadingOlder: false } } : all);
    };
    controller.signal.addEventListener("abort", releaseRequest, { once: true });
    try {
      const older = await fetchTaskHistory(task.id, runtimeFetch, controller.signal, page.nextCursor, task.engine, { formatVersion: page.formatVersion });
      if (controller.signal.aborted || selectedTaskIdRef.current !== task.id) return;
      const conversation = conversationRef.current;
      if (conversation) pendingHistoryAnchorRef.current = { taskId: task.id, scrollHeight: conversation.scrollHeight, scrollTop: conversation.scrollTop };
      updateTaskMessages(task.id, (current) => {
        const existing = new Set(current.map((message) => message.id));
        return [...older.messages.filter((message) => !existing.has(message.id)), ...current];
      });
      storeHistoryPage(task.id, older);
      setError((current) => current === "无法读取任务历史会话" || current.startsWith("历史记录") ? "" : current);
    } catch (reason) {
      if (!controller.signal.aborted && !isAbortError(reason) && selectedTaskIdRef.current === task.id) setError(reason instanceof HistoryReadError ? reason.message : "无法读取任务历史会话");
    } finally {
      controller.signal.removeEventListener("abort", releaseRequest);
      releaseRequest();
    }
  }

  async function loadHistoryDetail(task: WorkspaceTask, turn: HistoryTurn) {
    if (!turn.detailCursor || historyAbortControllerRef.current || abortControllersRef.current.has(task.id)) return;
    const controller = beginHistoryRequest();
    const version = taskRecoveryVersionsRef.current.get(task.id) || 0;
    setHistoryDetailLoading(controller);
    try {
      const page = await loadPiHistory(task.id, runtimeFetch, controller.signal, turn.detailCursor, true);
      const expanded = replayHistory([appendHistoryDetail(turn, page.turns)]);
      if (controller.signal.aborted || selectedTaskIdRef.current !== task.id || !isTaskRecoveryCurrent(task.id, version) || abortControllersRef.current.has(task.id)) return;
      updateTaskMessages(task.id, current => {
        const start = current.findIndex(message => message.historyDetail?.detailCursor === turn.detailCursor);
        if (start < 0) return current;
        let end = start + 1;
        while (current[end]?.historyTurnId === turn.id) end++;
        return [...current.slice(0, start), ...expanded, ...current.slice(end)];
      });
      setError(current => current === "" || current.startsWith("历史记录") ? "" : current);
    } catch (reason) {
      if (!controller.signal.aborted && selectedTaskIdRef.current === task.id && isTaskRecoveryCurrent(task.id, version)) setError((reason as Error).message);
    } finally {
      finishHistoryRequest(controller);
      setHistoryDetailLoading(current => current === controller ? null : current);
    }
  }

  async function reloadVisibleHistory(task: WorkspaceTask) {
    if (historyAbortControllerRef.current || abortControllersRef.current.has(task.id)) return;
    const controller = beginHistoryRequest();
    const version = advanceTaskRecovery(task.id);
    setHistoryLoading(true);
    try {
      const history = await fetchTaskHistory(task.id, runtimeFetch, controller.signal, "", task.engine, { retryInitialSnapshot: true });
      if (controller.signal.aborted || selectedTaskIdRef.current !== task.id || !isTaskRecoveryCurrent(task.id, version)) return;
      updateTaskMessages(task.id, history.messages);
      storeHistoryPage(task.id, history);
      automaticHistoryCursorsRef.current = { taskId: task.id, cursors: new Set() };
      setError("");
    } catch (reason) {
      if (!controller.signal.aborted && selectedTaskIdRef.current === task.id && isTaskRecoveryCurrent(task.id, version)) setError((reason as Error).message);
    } finally {
      if (historyAbortControllerRef.current === controller) setHistoryLoading(false);
      finishHistoryRequest(controller);
    }
  }

  function reportHistoryRead(taskId: string, id: symbol, state: HistoryReadState | null) {
    if (state && selectedTaskIdRef.current !== taskId) return;
    setHistoryReads(current => {
      if (!state && !current.has(id)) return current;
      const next = new Map(current);
      if (state) next.set(id, { ...state, taskId });
      else next.delete(id);
      return next;
    });
  }

  function retryVisibleHistory(task: WorkspaceTask) {
    if (historyReadFailures.length && historyReadError?.code !== "history_snapshot_expired") {
      // 复用页面重试入口，只续读失败段，保留已显示正文、过程和阅读位置。
      for (const failure of historyReadFailures) failure.retry?.();
      return;
    }
    void reloadVisibleHistory(task);
  }

  function historyAccessDenied(taskId: string, failure: HistoryReadError) {
    advanceTaskRecovery(taskId);
    setTaskMessages(all => { const next = { ...all }; delete next[taskId]; return next; });
    setTaskHistoryPages(all => { const next = { ...all }; delete next[taskId]; return next; });
    setExpandedProcessItems(all => { const next = { ...all }; delete next[taskId]; return next; });
    if (selectedTaskIdRef.current === taskId) setError(failure.message);
  }

  function appendHistoryContent(taskId: string, turnId: string, piece: HistoryTurn, cursor: string) {
    if (selectedTaskIdRef.current !== taskId) return;
    if (piece.id !== turnId || piece.readCursor !== cursor) throw new HistoryReadError();
    if (!messages.some(message => message.historyContent?.id === turnId && [message.historyContent.contentCursor, message.historyContent.inputCursor].includes(cursor))) return;
    const conversation = conversationRef.current;
    if (conversation) {
      const top = conversation.getBoundingClientRect().top;
      const anchor = [...conversation.querySelectorAll<HTMLElement>("article[data-message-id]")].find(element => element.getBoundingClientRect().bottom > top);
      if (anchor) historyContentAnchorRef.current = { taskId, messageId: anchor.dataset.messageId || "", offset: anchor.getBoundingClientRect().top - top, scrollTop: conversation.scrollTop };
      conversationAutoFollowRef.current = false;
    }
    updateTaskMessages(taskId, current => appendConversationContent(current, turnId, cursor, piece));
  }

  useLayoutEffect(() => {
    const anchor = historyContentAnchorRef.current, conversation = conversationRef.current;
    if (!anchor || !conversation || selectedTask?.id !== anchor.taskId) return;
    historyContentAnchorRef.current = null;
    const element = conversation.querySelector<HTMLElement>(`article[data-message-id="${CSS.escape(anchor.messageId)}"]`);
    conversation.scrollTop = element ? conversation.scrollTop + element.getBoundingClientRect().top - conversation.getBoundingClientRect().top - anchor.offset : anchor.scrollTop;
    setConversationAwayFromBottom(!isConversationNearBottom(conversation));
  }, [messages, selectedTask?.id]);

  useLayoutEffect(() => {
    const anchor = pendingHistoryAnchorRef.current;
    const conversation = conversationRef.current;
    if (!anchor || !conversation || selectedTask?.id !== anchor.taskId) return;
    pendingHistoryAnchorRef.current = null;
    conversation.scrollTop = preservedScrollTop(anchor, conversation.scrollHeight);
  }, [messages, selectedTask?.id]);

  useEffect(() => {
    const conversation = conversationRef.current;
    const taskId = selectedTask?.id;
    const page = taskId ? taskHistoryPages[taskId] : undefined;
    if (!conversation || !taskId || !taskWorkspaceVisible || historyLoading || running || !page?.hasMore || !page.nextCursor || page.loadingOlder) return;
    if (automaticHistoryCursorsRef.current.taskId !== taskId) {
      automaticHistoryCursorsRef.current = { taskId, cursors: new Set() };
    }
    const fillViewport = () => {
      if (historyAbortControllerRef.current || !shouldFillConversationHistory(conversation)) return;
      const attempted = automaticHistoryCursorsRef.current.cursors;
      // 请求失败或服务端游标重复时，等待用户手动重试。
      if (attempted.has(page.nextCursor)) return;
      void loadOlderHistory();
    };
    const frame = requestAnimationFrame(fillViewport);
    const observer = new ResizeObserver(fillViewport);
    observer.observe(conversation);
    return () => { cancelAnimationFrame(frame); observer.disconnect(); };
  }, [historyLoading, running, selectedTask?.id, taskHistoryPages, taskWorkspaceVisible, messages, runtimeEngineMismatch]);

  useLayoutEffect(() => {
    resizeComposerTextarea(inputRef.current);
  }, [input, selectedTask?.id, taskWorkspaceVisible]);

  useEffect(() => {
    const textarea = inputRef.current;
    const container = textarea?.parentElement;
    if (!textarea || !container || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => resizeComposerTextarea(textarea));
    observer.observe(container);
    return () => observer.disconnect();
  }, [selectedTask?.id, taskWorkspaceVisible]);

  useEffect(() => {
    if (historyLoading || (!pendingHistoryScrollRef.current && !pendingTaskFocusRef.current)) return;
    const shouldScroll = pendingHistoryScrollRef.current;
    const shouldFocus = pendingTaskFocusRef.current;
    pendingHistoryScrollRef.current = false;
    pendingTaskFocusRef.current = false;
    const frame = requestAnimationFrame(() => {
      if (shouldScroll) scrollConversationToBottom();
      if (shouldFocus) inputRef.current?.focus();
    });
    return () => cancelAnimationFrame(frame);
  }, [historyLoading, messages]);

  useEffect(() => {
    const pendingTaskId = pendingSubmitFocusTaskRef.current;
    if (!pendingTaskId) return;
    if (selectedTask?.id !== pendingTaskId) {
      pendingSubmitFocusTaskRef.current = null;
      return;
    }
    if (!shouldRestoreComposerFocus({
      pendingTaskId,
      selectedTaskId: selectedTask.id,
      inputDisabled: composerInputDisabled,
      workspaceVisible: taskWorkspaceVisible && !runtimeEngineMismatch,
    })) return;
    pendingSubmitFocusTaskRef.current = null;
    const frame = requestAnimationFrame(() => inputRef.current?.focus());
    return () => cancelAnimationFrame(frame);
  }, [composerInputDisabled, runtimeEngineMismatch, selectedTask?.id, taskWorkspaceVisible]);

  useEffect(() => {
    if (!running) return;
    const conversation = conversationRef.current;
    if (!conversation) return;
    let observedTail: Element | null = null;
    const scheduleScroll = () => {
      if (!conversationAutoFollowRef.current) return;
      cancelAnimationFrame(conversationScrollFrameRef.current);
      conversationScrollFrameRef.current = requestAnimationFrame(() => {
        if (conversationAutoFollowRef.current) scrollConversationToBottom();
      });
    };
    const resizeObserver = new ResizeObserver(scheduleScroll);
    const observeTail = () => {
      const nextTail = conversation.lastElementChild;
      if (nextTail === observedTail) return;
      resizeObserver.disconnect();
      observedTail = nextTail;
      if (observedTail) resizeObserver.observe(observedTail);
    };
    const mutationObserver = new MutationObserver(() => {
      observeTail();
      scheduleScroll();
    });
    observeTail();
    mutationObserver.observe(conversation, { childList: true, characterData: true, subtree: true });
    scheduleScroll();
    return () => {
      cancelAnimationFrame(conversationScrollFrameRef.current);
      conversationScrollFrameRef.current = 0;
      mutationObserver.disconnect();
      resizeObserver.disconnect();
    };
  }, [running, selectedTask?.id]);

  useEffect(() => {
    const conversation = conversationRef.current;
    if (!conversation || !taskWorkspaceVisible) return;
    conversation.addEventListener("scroll", handleConversationScroll, { passive: true });
    return () => conversation.removeEventListener("scroll", handleConversationScroll);
  }, [historyLoading, modelReady, running, runtimeStatus?.state, selectedTask?.id, taskHistoryPages, taskWorkspaceVisible]);

  useEffect(() => {
    if (!taskWorkspaceVisible) return;
    const frame = requestAnimationFrame(scrollConversationToBottom);
    return () => cancelAnimationFrame(frame);
  }, [taskWorkspaceVisible]);

  useEffect(() => {
    conversationAutoFollowRef.current = true;
    setConversationAwayFromBottom(false);
  }, [selectedTask?.id]);

  useEffect(() => {
    builtinSessionInvalidHandler = () => {
      setName(null);
      setIsAdmin(false);
      setAuthPassword("");
    };
    return () => {
      if (builtinSessionInvalidHandler) builtinSessionInvalidHandler = null;
    };
  }, []);

  useEffect(() => {
    if (!name) return;
    let stopped = false;
    let probing = false;
    let timer = 0;

    const schedule = (delay = defaultSessionProbeIntervalMs) => {
      if (stopped || loginRedirectStarted) return;
      window.clearTimeout(timer);
      timer = window.setTimeout(() => void probe(), delay);
    };
    const probe = async () => {
      if (stopped || probing || loginRedirectStarted) return;
      probing = true;
      try {
        // This endpoint intentionally bypasses authenticatedFetch: a 401 is
        // handled here, and the Backend does not refresh LastSeen.
        const response = await fetch("/api/v1/auth/session", {
          credentials: "include",
          cache: "no-store",
        });
        if (response.status === 401) {
          if (authMode === "builtin") {
            setName(null);
            setIsAdmin(false);
            return;
          }
          // An open workspace may have lost only the application
          // session while the Keycloak SSO session is still valid. Try the
          // standards-based silent flow first; the Backend falls back to the
          // interactive login page when user interaction is required.
          redirectToReauthentication();
          return;
        }
        if (!response.ok) {
          schedule();
          return;
        }
        const status = await response.json() as { expiresAt?: string };
        schedule(sessionProbeDelay(status.expiresAt));
      } catch {
        // A transient network failure is not proof that authentication
        // expired. Retry passively and let business requests retain their
        // existing diagnostic behavior.
        schedule();
      } finally {
        probing = false;
      }
    };
    const probeWhenVisible = () => {
      if (document.visibilityState !== "visible") return;
      window.clearTimeout(timer);
      void probe();
    };

    void probe();
    window.addEventListener("focus", probeWhenVisible);
    document.addEventListener("visibilitychange", probeWhenVisible);
    return () => {
      stopped = true;
      window.clearTimeout(timer);
      window.removeEventListener("focus", probeWhenVisible);
      document.removeEventListener("visibilitychange", probeWhenVisible);
    };
  }, [name, authMode]);

  useEffect(() => {
    if (window.location.hostname.startsWith("bob.")) setLocalDevUser("bob");
    (async () => {
      let detectedMode = "";
      try {
        const modeRes = await fetch("/api/v1/auth/mode", { credentials: "include", cache: "no-store" });
        if (modeRes.ok) {
          const modeData = await modeRes.json() as { mode?: string; needsSetup?: boolean };
          detectedMode = modeData.mode || "";
          activeAuthMode = detectedMode;
          setAuthMode((detectedMode as "" | "dev" | "oidc" | "builtin") || "");
          setAuthNeedsSetup(modeData.needsSetup === true);
        }
      } catch { /* Fall back to /api/v1/me when /api/v1/auth/mode is unavailable. */ }
      const r = await authenticatedFetch("/api/v1/me", { credentials: "include" });
      if (r.status === 401) { setHistoryLoading(false); return; }
      if (!r.ok) throw new Error("身份服务暂不可用");
      const data = await r.json();
      const effectiveMode = (data.authMode || detectedMode || "") as "" | "dev" | "oidc" | "builtin";
      if (effectiveMode) {
        activeAuthMode = effectiveMode;
        setAuthMode(effectiveMode);
      }
      setAuthMode(effectiveMode || "");
      await enterAuthenticatedWorkspace(data);
    })().catch((e: Error) => { setHistoryLoading(false); setError(e.message); });
  }, []);

  useEffect(() => {
    setMentionParticipants([]);
    setMentionSelection(0);
    setMentionDismissed(false);
    if (selectedTask?.shared) void loadMentionParticipants(selectedTask.id);
  }, [selectedTask?.id, selectedTask?.shared]);

  useEffect(() => {
    if (!username || !selectedTask?.id) return;
    const key = preferredTaskStorageKey(username);
    if (!key) return;
    try { window.localStorage.setItem(key, selectedTask.id); } catch { /* Browser storage is an optional navigation hint. */ }
  }, [selectedTask?.id, username]);

  useEffect(() => {
    if (!name || runtimeUpdateChecking || !runtimeStatus || ["ready", "restoring", "failed"].includes(runtimeStatus.state)) return;
    let cancelled = false;
    const version = runtimeInitializationVersionRef.current;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      authenticatedFetch("/api/v1/runtime/status", { credentials: "include", cache: "no-store", signal: controller.signal }).then(async (response) => {
        if (!response.ok) throw new Error("runtime_status_unavailable");
        const status = await response.json() as RuntimeStatus;
        if (!cancelled && version === runtimeInitializationVersionRef.current) { runtimePollFailuresRef.current = 0; setRuntimeStatus(status); }
      }).catch(() => {
        if (cancelled || version !== runtimeInitializationVersionRef.current) return;
        runtimePollFailuresRef.current += 1;
        if (runtimePollFailuresRef.current >= 3) setRuntimeStatus({ state: "failed", progress: 0 });
        else setRuntimeStatus((current) => current ? { ...current } : { state: "creating", progress: 5 });
      });
    }, 1000);
    return () => { cancelled = true; controller.abort(); window.clearTimeout(timer); };
  }, [name, runtimeStatus, runtimeUpdateChecking]);

  useEffect(() => {
    if (name && runtimeStatus?.state === "failed") void reportRuntimeInitialization("failed");
  }, [name, runtimeStatus?.state, runtimeEngine]);

  useEffect(() => {
    if (!name || !selectedTask || runtimeStatus?.state !== "ready" || historyLoading) return;
    void loadAndAttachQueuedPrompt(selectedTask);
  }, [name, selectedTask?.id, runtimeStatus?.state, historyLoading]);

  useEffect(() => {
    if (!name || !selectedTask || runtimeStatus?.state !== "ready" || historyLoading || !watchSelectedQueue) return;
    const task = selectedTask;
    const controller = new AbortController();
    void watchTaskTurnQueue(task, controller.signal);
    return () => controller.abort();
  }, [name, selectedTask?.id, runtimeStatus?.state, historyLoading, watchSelectedQueue]);

  useEffect(() => {
    if (!name || runtimeStatus?.state !== "ready" || workspaceBootstrapStartedRef.current) return;
    workspaceBootstrapStartedRef.current = true;
    setRuntimeStatus({ state: "restoring", progress: 94 });
    const bootstrap = async () => {
      const {response: workspaceResponse, updated} = await loadModelCompatibleWorkspace(
        () => runtimeFetch("/api/v1/workspace", { credentials: "include" }),
        () => authenticatedFetch("/api/v1/settings/agent/check-update", {method: "POST", credentials: "include", signal: AbortSignal.timeout(6 * 60 * 1000)}),
        () => setRuntimeStatus({state: "restoring", progress: 94, message: "当前运行环境不支持所选模型，正在检查并加载新版…"}),
      );
      if (!workspaceResponse.ok) throw new Error("无法读取项目和任务");
      const control = await ((!updated && initialControlDataRef.current) || fetchInitialControlData());
      const workspace = await workspaceResponse.json();
      const nextProjects: WorkspaceProject[] = readWorkspaceProjects<WorkspaceProject>(workspace);
      const nextSharedTasks = control.sharedTasks;
      const preferenceKey = preferredTaskStorageKey(username);
      let preferredTaskID = "";
      try { preferredTaskID = preferenceKey ? window.localStorage.getItem(preferenceKey) || "" : ""; } catch { /* Fall back to the first visible task. */ }
      const notificationTask = notificationTarget(nextProjects, nextSharedTasks, window.location.search);
      if (notificationTask) preferredTaskID = notificationTask.id;
      const initialTask = selectInitialTask(nextProjects, nextSharedTasks, preferredTaskID) as WorkspaceTask | null;
      setProjects(nextProjects);
      setSharedTasks(nextSharedTasks);
      selectedTaskIdRef.current = initialTask?.id || null;
      setSelectedTask(initialTask);
      setWorkspaceLoaded(true);
      setModelReady(control.model.configured);
      applyLlmSettingsResponse(control.llm);
      const nextAgent = parseRuntimeEngine(control.agent.engine);
      setAgentEngine(nextAgent); setAgentDraft(nextAgent);
      const nextRuntimeEngine = parseRuntimeEngine(control.agent.runtimeEngine);
      setRuntimeEngine(nextRuntimeEngine);
      const loadInitialHistory = shouldLoadInitialTaskHistory(initialTask, nextRuntimeEngine);
      setHistoryLoading(loadInitialHistory);
      setRuntimeStatus({ state: "ready", progress: 100 });
      if (initialTask && loadInitialHistory) {
        const historyVersion = advanceTaskRecovery(initialTask.id);
        const controller = beginHistoryRequest();
        void (async () => {
          let outcome: "ready" | "degraded" = "ready";
          try {
            const history = await fetchTaskHistory(initialTask.id, runtimeFetch, controller.signal, "", initialTask.engine, { retryInitialSnapshot: true });
            if (selectedTaskIdRef.current !== initialTask.id || !isTaskRecoveryCurrent(initialTask.id, historyVersion)) return;
            updateTaskMessages(initialTask.id, history.messages);
            storeHistoryPage(initialTask.id, history);
            pendingHistoryScrollRef.current = true;
          } catch (reason) {
            if (!isAbortError(reason) && selectedTaskIdRef.current === initialTask.id && isTaskRecoveryCurrent(initialTask.id, historyVersion)) {
              outcome = "degraded";
              setError((reason as Error).message);
            }
          } finally {
            finishHistoryRequest(controller);
            if (selectedTaskIdRef.current === initialTask.id) {
              setHistoryLoading(false);
              void resumeActiveTaskRun(initialTask);
            }
            void reportRuntimeInitialization(outcome);
          }
        })();
      } else {
        setHistoryLoading(false);
        void reportRuntimeInitialization("ready");
      }
    };
    bootstrap().catch((reason) => {
      if (isAbortError(reason)) {
        setRuntimeStatus({ state: "ready", progress: 100 });
        return;
      }
      setError((reason as Error).message);
      setRuntimeStatus({ state: "failed", progress: 0, message: (reason as Error).message });
      void reportRuntimeInitialization("failed");
    });
  }, [name, runtimeStatus?.state]);

  useEffect(() => {
    if (runtimeStatus?.state !== "ready" || runningTaskIds.size === 0) return;
    const visibleTasks = new Map<string, WorkspaceTask>();
    for (const project of projects) {
      for (const task of project.tasks) visibleTasks.set(task.id, task);
    }
    for (const task of sharedTasks) visibleTasks.set(task.id, task);

    const reconcileDetachedRuns = () => {
      if (document.visibilityState !== "visible") return;
      for (const taskID of runningTaskIds) {
        if (abortControllersRef.current.has(taskID) || activeRunProbeInFlightRef.current.has(taskID)) continue;
        const task = visibleTasks.get(taskID);
        if (!task) continue;
        activeRunProbeInFlightRef.current.add(taskID);
        void resumeActiveTaskRun(task).finally(() => activeRunProbeInFlightRef.current.delete(taskID));
      }
    };
    const reconcileWhenVisible = () => {
      if (document.visibilityState === "visible") reconcileDetachedRuns();
    };

    reconcileDetachedRuns();
    const timer = window.setInterval(reconcileDetachedRuns, 5000);
    window.addEventListener("focus", reconcileWhenVisible);
    document.addEventListener("visibilitychange", reconcileWhenVisible);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", reconcileWhenVisible);
      document.removeEventListener("visibilitychange", reconcileWhenVisible);
    };
  }, [projects, sharedTasks, runningTaskIds, runtimeStatus?.state]);

  useEffect(() => {
    if (!name || runtimeStatus?.state !== "ready") return;
    let cancelled = false;
    let inFlight = false;
    const poll = () => {
      if (cancelled || inFlight || document.visibilityState !== "visible") return;
      inFlight = true;
      authenticatedFetch("/api/v1/shared-tasks", { credentials: "include" }).then(async (response) => {
        if (!response.ok) throw new Error("shared_tasks_unavailable");
        const data = await response.json();
        if (cancelled) return;
        const next: WorkspaceTask[] = readSharedTasks<WorkspaceTask>(data);
        setSharedTasks((current) => reconcileSharedTaskList(current, next));
        const visibleSharedTaskIDs = new Set([
          ...projects.flatMap((project) => project.tasks.filter((task) => task.shared).map((task) => task.id)),
          ...next.map((task) => task.id),
        ]);
        setUpdatedSharedTaskIds((current) => {
          const retained = new Set([...current].filter((taskID) => visibleSharedTaskIDs.has(taskID)));
          return retained.size === current.size ? current : retained;
        });
        const selected = selectedTaskIdRef.current;
        if (selected && !projects.some((project) => project.tasks.some((task) => task.id === selected)) && !next.some((task) => task.id === selected)) {
          const fallback = projects.flatMap((project) => project.tasks)[0] || next[0] || null;
          selectedTaskIdRef.current = fallback?.id || null;
          setSelectedTask(fallback);
          setInput(""); setGoalMode(false); setEditingLatest(false);
          setNavigationNotice("任务所有者已移除你的共享权限。");
        }
      }).catch(() => undefined).finally(() => { inFlight = false; });
    };
    const onVisible = () => { if (document.visibilityState === "visible") poll(); };
    document.addEventListener("visibilitychange", onVisible);
    const timer = window.setInterval(poll, 2000);
    return () => { cancelled = true; window.clearInterval(timer); document.removeEventListener("visibilitychange", onVisible); };
  }, [name, projects, runtimeStatus?.state]);

  useEffect(() => {
    if (!name || runtimeStatus?.state !== "ready") return;
    let cancelled = false;
    let inFlight = false;
    const poll = async () => {
      if (cancelled || inFlight || document.visibilityState !== "visible") return;
      inFlight = true;
      try {
        const response = await authenticatedFetch("/api/v1/shared-task-updates", { credentials: "include" });
        if (!response.ok) throw new Error("shared_task_updates_unavailable");
        const data = await response.json();
        if (cancelled) return;
        const runtimeUpdates = (Array.isArray(data.updates) ? data.updates : [])
          .filter((update: { taskId?: unknown; engine?: unknown; modelId?: unknown; reasoningEffort?: unknown }) =>
            typeof update.taskId === "string" &&
            (update.engine === "pi" || update.engine === "codex") &&
            typeof update.modelId === "string",
          ) as { taskId: string; engine: RuntimeEngine; modelId: string; reasoningEffort?: "high" }[];
        setProjects((current) => {
          let changed = false;
          const next = current.map((project) => {
            const tasks = applySharedTaskRuntimeUpdates(project.tasks, runtimeUpdates);
            if (tasks === project.tasks) return project;
            changed = true;
            return { ...project, tasks };
          });
          return changed ? next : current;
        });
        setSharedTasks((current) => applySharedTaskRuntimeUpdates(current, runtimeUpdates));
        setSelectedTask((current) => {
          if (!current) return current;
          const [next] = applySharedTaskRuntimeUpdates([current], runtimeUpdates);
          return next;
        });
        const nextVersions = Object.fromEntries(
          (Array.isArray(data.updates) ? data.updates : [])
            .filter((update: { taskId?: unknown; version?: unknown }) => typeof update.taskId === "string" && typeof update.version === "number")
            .map((update: { taskId: string; version: number }) => [update.taskId, update.version]),
        );
        if (data.dingTalkBindings && typeof data.dingTalkBindings === "object") {
          const bindings = data.dingTalkBindings as Record<string, boolean>;
          const weComBindings = (data.weComBindings ?? {}) as Record<string, boolean>;
          const updateBindings = (tasks: WorkspaceTask[]) => {
            let changed = false;
            const next = tasks.map((task) => {
              const bound = bindings[task.id] === true;
              const weComBound = weComBindings[task.id] === true;
              if (Boolean(task.dingTalkBound) === bound && Boolean(task.weComBound) === weComBound) return task;
              changed = true;
              return { ...task, dingTalkBound: bound, weComBound };
            });
            return changed ? next : tasks;
          };
          setProjects((current) => {
            let changed = false;
            const next = current.map((project) => {
              const tasks = updateBindings(project.tasks);
              if (tasks === project.tasks) return project;
              changed = true;
              return { ...project, tasks };
            });
            return changed ? next : current;
          });
          setSharedTasks(updateBindings);
        }
        const previousVersions = sharedTaskVersionsRef.current;
        const changedTaskIDs = changedSharedTaskIDs(previousVersions, nextVersions);
        sharedTaskVersionsRef.current = nextVersions;
        const sharedTaskIDs = Object.keys(nextVersions);
        setProjects((current) => reconcileSharedTaskFlags(current, sharedTaskIDs) as WorkspaceProject[]);
        setSelectedTask((current) => reconcileTaskSharedFlag(current, nextVersions));
        setPermissionTask((current) => reconcileTaskSharedFlag(current, nextVersions));
        if (changedTaskIDs.length === 0) return;

        const selectedTaskID = selectedTaskIdRef.current;
        const selectedChanged = Boolean(selectedTaskID && changedTaskIDs.includes(selectedTaskID));
        const selectedHistoryEngine = runtimeUpdates.find(task => task.taskId === selectedTaskID)?.engine || runtimeEngine;
        const unreadTaskIDs = unreadSharedTaskIDs(changedTaskIDs, selectedTaskID);
        if (unreadTaskIDs.length > 0) {
          setUpdatedSharedTaskIds((current) => new Set([...current, ...unreadTaskIDs]));
        }
        setTaskMessages((current) => {
          const next = { ...current };
          let invalidated = false;
          for (const taskID of changedTaskIDs) {
            if (taskID === selectedTaskID && !abortControllersRef.current.has(taskID)) continue;
            if (taskID !== selectedTaskID && Object.prototype.hasOwnProperty.call(next, taskID)) {
              delete next[taskID];
              invalidated = true;
            }
          }
          return invalidated ? next : current;
        });
        if (!selectedChanged || !selectedTaskID || abortControllersRef.current.has(selectedTaskID) || sharedHistoryRefreshRef.current.has(selectedTaskID) || historyAbortControllerRef.current) return;

        sharedHistoryRefreshRef.current.add(selectedTaskID);
        const historyVersion = advanceTaskRecovery(selectedTaskID);
        const controller = beginHistoryRequest();
        try {
          const history = await fetchTaskHistory(selectedTaskID, runtimeFetch, controller.signal, "", selectedHistoryEngine);
          if (!cancelled && selectedTaskIdRef.current === selectedTaskID && isTaskRecoveryCurrent(selectedTaskID, historyVersion)) {
            updateTaskMessages(selectedTaskID, history.messages);
            storeHistoryPage(selectedTaskID, history);
            setError("");
            setUpdatedSharedTaskIds((current) => {
              if (!current.has(selectedTaskID)) return current;
              const next = new Set(current); next.delete(selectedTaskID); return next;
            });
            if (conversationAutoFollowRef.current) requestAnimationFrame(scrollConversationToBottom);
          }
        } catch (reason) {
          if (isAbortError(reason)) return;
          setUpdatedSharedTaskIds((current) => new Set(current).add(selectedTaskID));
          const previousVersion = previousVersions[selectedTaskID];
          if (typeof previousVersion === "number") {
            sharedTaskVersionsRef.current = { ...sharedTaskVersionsRef.current, [selectedTaskID]: previousVersion };
          }
        } finally {
          finishHistoryRequest(controller);
          sharedHistoryRefreshRef.current.delete(selectedTaskID);
        }
      } catch {
        // Shared activity is a best-effort invalidation signal. Existing task
        // content remains usable and the next successful poll retries it.
      } finally {
        inFlight = false;
      }
    };
    const onVisible = () => { if (document.visibilityState === "visible") void poll(); };
    document.addEventListener("visibilitychange", onVisible);
    void poll();
    const timer = window.setInterval(() => { void poll(); }, 2000);
    return () => { cancelled = true; window.clearInterval(timer); document.removeEventListener("visibilitychange", onVisible); };
  }, [name, runtimeStatus?.state]);

  useEffect(() => {
    if (runtimeStatus?.state !== "ready") return;
    let cancelled = false;
    setSkillsLoading(true);
    setSkillsLoadFailed(false);
    runtimeFetch(skillModelId ? `/api/v1/skills?modelId=${encodeURIComponent(skillModelId)}` : "/api/v1/skills", { credentials: "include" }).then(async (initialResponse) => {
      const response = skillModelId && initialResponse.status === 400
        ? await runtimeFetch("/api/v1/skills", { credentials: "include" })
        : initialResponse;
      if (!response.ok) throw new Error("skills unavailable");
      const data = await response.json();
      if (!cancelled) { setSkills(Array.isArray(data.skills) ? data.skills.map((skill: InstalledSkillWire) => normalizeInstalledSkill(skill, brand.name)) : []); setPopularityAvailable(data.popularityAvailable === true); setSkillImportPolicy(data.personalSkillImportPolicy || null); }
    }).catch(() => {
      if (!cancelled) { setSkillImportPolicy(null); setSkills([]); setSkillsLoadFailed(true); }
    }).finally(() => {
      if (!cancelled) setSkillsLoading(false);
    });
    return () => { cancelled = true; };
  }, [brand.name, runtimeStatus?.state, skillModelId]);

  useEffect(() => {
    if (!dingTalkView || !dingTalkAuth || !["starting", "pending", "persisting"].includes(dingTalkAuth.state)) return;
    const timer = window.setInterval(() => {
      authenticatedFetch("/api/v1/settings/dingtalk", { credentials: "include" }).then(async (response) => {
        if (!response.ok) throw new Error("无法读取钉钉授权状态");
        setDingTalkAuth(await response.json());
      }).catch(() => setDingTalkAuth({ state: "failed", error: "authorization_status_unavailable" }));
    }, 2000);
    return () => window.clearInterval(timer);
  }, [dingTalkView, dingTalkAuth?.state]);

  useEffect(() => {
    if (!weComView || weComAuth?.state !== "pending") return;
    const refresh = () => authenticatedFetch("/api/v1/settings/wecom", { credentials: "include" }).then(async (response) => {
      if (!response.ok) throw new Error("unavailable");
      const next = await response.json() as WeComAuth;
      if (next.state === "authorized") setWeComAuth(next);
    }).catch(() => undefined);
    const timer = window.setInterval(refresh, 1500);
    return () => window.clearInterval(timer);
  }, [weComView, weComAuth?.state]);

  useEffect(() => {
    if (!dingTalkView || dingTalkBotAuth?.state !== "pending") return;
    const refresh = () => authenticatedFetch("/api/v1/settings/dingtalk/bot", { credentials: "include" }).then(async (response) => {
      if (!response.ok) throw new Error("unavailable");
      const next = await response.json() as DingTalkBotAuth;
      if (next.state === "authorized") setDingTalkBotAuth(next);
    }).catch(() => undefined);
    const timer = window.setInterval(refresh, 2000);
    return () => window.clearInterval(timer);
  }, [dingTalkView, dingTalkBotAuth?.state]);

  useEffect(() => {
    if (!xiaohongshuView || xiaohongshuLoading || !xiaohongshuAuth || xiaohongshuAuth.statusUnavailable || !["starting", "pending", "scanned", "confirming", "persisting"].includes(xiaohongshuAuth.state)) return;
    let disposed = false;
    const generation = xiaohongshuGeneration.current;
    let timer: number;
    const poll = async () => {
      try {
        const response = await authenticatedFetch("/api/v1/settings/xiaohongshu", { credentials: "include" });
        if (!response.ok) throw new Error("无法读取小红书授权状态");
        const status = await response.json();
        if (disposed || generation !== xiaohongshuGeneration.current) return;
        setXiaohongshuAuth(status);
        timer = window.setTimeout(poll, 2000);
      } catch {
        if (!disposed && generation === xiaohongshuGeneration.current) setXiaohongshuAuth(xiaohongshuStatusUnavailable);
      }
    };
    timer = window.setTimeout(poll, 2000);
    return () => { disposed = true; window.clearTimeout(timer); };
  }, [xiaohongshuView, xiaohongshuLoading, xiaohongshuAuth?.state, xiaohongshuAuth?.statusUnavailable]);

  function openNewProject() {
    if (!selectedTaskIdRef.current && (creationNeedsCheck || creationBusyRef.current)) return;
    setTaskView();
    setAccountMenuOpen(false); setOpenProjectMenuId(null); setOpenTaskMenuId(null); setProfileView(false); setHelpView(false); setScheduledTasksView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setSettingsView(false); setPermissionsView(false);
    setNewProjectName(""); setNewProjectFromGitea(false); setNewProjectGiteaOwner(""); setNewProjectGiteaRepository(""); setNewProjectNotice(""); setCreatingProject(true); setSidebarOpen(false);
  }

  function closeNewProject() {
    setCreatingProject(false); setNewProjectName(""); setNewProjectFromGitea(false); setNewProjectGiteaOwner(""); setNewProjectGiteaRepository(""); setNewProjectNotice("");
    requestAnimationFrame(() => inputRef.current?.focus());
  }

  async function selectTask(task: WorkspaceTask, activeRuntimeEngine: RuntimeEngine = runtimeEngine, forceHistoryReload = false) {
    setTaskView();
    setCreatingProject(false); setHelpView(false); setScheduledTasksView(false);
    historyAbortControllerRef.current?.abort();
    setCompletedTaskIds((current) => {
      if (!current.has(task.id)) return current;
      const next = new Set(current); next.delete(task.id); return next;
    });
    setUpdatedSharedTaskIds((current) => {
      if (!current.has(task.id)) return current;
      const next = new Set(current); next.delete(task.id); return next;
    });
    if (!forceHistoryReload && selectedTask?.id === task.id && Object.prototype.hasOwnProperty.call(taskMessages, task.id)) {
      setUpdatedSharedTaskIds((current) => {
        if (!current.has(task.id)) return current;
        const next = new Set(current); next.delete(task.id); return next;
      });
      setSidebarOpen(false);
      void resumeActiveTaskRun(task);
      requestAnimationFrame(() => inputRef.current?.focus());
      return;
    }
    const request = ++historyRequestRef.current;
    inputHistoryIndexRef.current = -1; inputHistoryDraftRef.current = "";
    pendingHistoryScrollRef.current = true;
    pendingTaskFocusRef.current = true;
    if (selectedTaskIdRef.current) setInput("");
    setTaskCreationError(""); setCreationNeedsCheck(false);
    selectedTaskIdRef.current = task.id;
    setSelectedTask(task); setEditingLatest(false); setError(""); setSidebarOpen(false);
    if (task.engine !== activeRuntimeEngine) {
      pendingHistoryScrollRef.current = false;
      pendingTaskFocusRef.current = false;
      setHistoryLoading(false);
      return;
    }
    if (!forceHistoryReload && Object.prototype.hasOwnProperty.call(taskMessages, task.id)) {
      setUpdatedSharedTaskIds((current) => {
        if (!current.has(task.id)) return current;
        const next = new Set(current); next.delete(task.id); return next;
      });
      setHistoryLoading(false);
      void resumeActiveTaskRun(task);
      return;
    }
    setHistoryLoading(true);
    const historyVersion = advanceTaskRecovery(task.id);
    const controller = beginHistoryRequest();
    try {
      const history = await fetchTaskHistory(task.id, runtimeFetch, controller.signal, "", task.engine, { retryInitialSnapshot: true });
      if (historyRequestRef.current === request && isTaskRecoveryCurrent(task.id, historyVersion)) {
        updateTaskMessages(task.id, history.messages);
        storeHistoryPage(task.id, history);
        setUpdatedSharedTaskIds((current) => {
          if (!current.has(task.id)) return current;
          const next = new Set(current); next.delete(task.id); return next;
        });
      }
    }
    catch (reason) { if (!isAbortError(reason) && historyRequestRef.current === request && isTaskRecoveryCurrent(task.id, historyVersion)) setError((reason as Error).message); }
    finally {
      finishHistoryRequest(controller);
      if (historyRequestRef.current === request) {
        setHistoryLoading(false);
        void resumeActiveTaskRun(task);
      }
    }
  }

  function requestCreationCheck(returnToComposer: boolean, message = "") {
    setCreationNeedsCheck(true);
    if (!returnToComposer) return;
    setTaskCreationError(message);
    closeNewProject();
    setTaskCreationProject(null);
    setTaskView();
  }

  async function checkCreationResult() {
    if (creationBusyRef.current) return;
    creationBusyRef.current = true;
    const navigation = creationNavigationRef.current;
    setCheckingCreation(true);
    setTaskCreationError("");
    try {
      const [personal, shared] = await Promise.all([
        runtimeFetch("/api/v1/workspace", { cache: "no-store" }),
        authenticatedFetch("/api/v1/shared-tasks", { cache: "no-store" }),
      ]);
      if (!personal.ok || !shared.ok) throw new Error();
      const [workspace, members] = await Promise.all([personal.json(), shared.json()]);
      const nextProjects = readWorkspaceProjects<WorkspaceProject>(workspace);
      const nextShared = readSharedTasks<WorkspaceTask>(members);
      if (navigation !== creationNavigationRef.current || selectedTaskIdRef.current) return;
      setProjects(nextProjects);
      setSharedTasks(nextShared);
      setCreationNeedsCheck(false);
    } catch {
      if (navigation === creationNavigationRef.current) setTaskCreationError("未能读取任务列表，草稿已保留，请再次核对。");
    } finally {
      creationBusyRef.current = false;
      setCheckingCreation(false);
    }
  }

  async function createProject(event: FormEvent) {
    event.preventDefault(); const name = (newProjectFromGitea ? newProjectGiteaRepository : newProjectName).trim();
    const previousTask = selectedTaskIdRef.current;
    if (!name || creationBusyRef.current || (!previousTask && creationNeedsCheck)) return;
    creationBusyRef.current = true;
    const navigation = creationNavigationRef.current;
    setNewProjectLoading(true); setNewProjectNotice(""); setNavigationNotice("");
    try {
      const result = await createWorkspaceProject<WorkspaceProject>(runtimeFetch, {
        name,
        giteaOwner: newProjectFromGitea ? newProjectGiteaOwner.trim() : undefined,
        giteaRepository: newProjectFromGitea ? newProjectGiteaRepository.trim() : undefined,
      });
      if (result.state === "project_failed") {
        if (navigation === creationNavigationRef.current) setNewProjectNotice(projectCreationErrorMessage(result.error));
        return;
      }
      const project = result.project;
      if (!project?.id || !Array.isArray(project.tasks)) throw new Error();
      const task = project.tasks[0];
      setProjects((all) => all.some(item => item.id === project.id) ? all : [...all, project]);
      if (navigation !== creationNavigationRef.current || previousTask !== selectedTaskIdRef.current) return;
      setCollapsedProjects((current) => { const next = new Set(current); next.delete(project.id); return next; });
      historyRequestRef.current++; inputHistoryIndexRef.current = -1; inputHistoryDraftRef.current = "";
      selectedTaskIdRef.current = task?.id || null; setSelectedTask(task || null);
      if (task) { updateTaskMessages(task.id, []); storeHistoryPage(task.id, { messages: [], nextCursor: "", hasMore: false }); }
      if (previousTask) setInput("");
      setTaskCreationError(""); setEditingLatest(false); closeNewProject();
      setNavigationNotice(result.state === "connected" ? "项目已创建，Gitea develop 分支代码已拉取到项目目录。" : "");
    } catch {
      if (!previousTask && !selectedTaskIdRef.current) requestCreationCheck(navigation === creationNavigationRef.current);
      else if (navigation === creationNavigationRef.current) setNewProjectNotice("无法确认项目创建结果，请先核对项目列表。");
    } finally {
      creationBusyRef.current = false;
      setNewProjectLoading(false);
    }
  }

  function openCreateTask(project: WorkspaceProject) {
    if (creationBusyRef.current || (!selectedTaskIdRef.current && creationNeedsCheck)) return;
    setTaskCreationProject(projects.find((item) => item.id === project.id) ?? project); setTaskCreationError(""); setCreatingProject(false); setCreateTaskView(); setSidebarOpen(false); setOpenProjectMenuId(null); setOpenTaskMenuId(null);
  }

  async function createTask(project: WorkspaceProject, draft: TaskDraft) {
    const previousTask = selectedTaskIdRef.current;
    if (creationBusyRef.current || (!previousTask && creationNeedsCheck)) return;
    creationBusyRef.current = true;
    const navigation = creationNavigationRef.current;
    setCreatingProject(false); setCreatingTaskProjectId(project.id); setNavigationNotice("");
    try {
      setTaskCreationError("");
      const response = await runtimeFetch(`/api/v1/projects/${project.id}/tasks`, { method: "POST", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify(draft) });
      if (response.status >= 500) throw new Error();
      if (!response.ok) {
        const result = await response.json();
        if (navigation !== creationNavigationRef.current) return;
        const message = result.error === "invalid_task_object" ? "请检查对象类型与 ID。" :
          response.status === 403 ? "当前账号没有在该项目创建任务的权限。" :
          response.status === 404 ? "项目已不可用，请重新选择项目。" : "任务创建失败，请稍后重试。";
        if (!previousTask && response.status === 404) requestCreationCheck(true, message);
        else setTaskCreationError(message);
        return;
      }
      const task: WorkspaceTask = await response.json();
      if (!task?.id || task.projectId !== project.id) throw new Error();
      setProjects((all) => all.map((item) => item.id === project.id && !item.tasks.some(existing => existing.id === task.id) ? { ...item, tasks: [...item.tasks, task] } : item));
      if (navigation !== creationNavigationRef.current || previousTask !== selectedTaskIdRef.current) return;
      setTaskView(); setTaskCreationProject(null);
      setCollapsedProjects((current) => { const next = new Set(current); next.delete(project.id); return next; });
      historyRequestRef.current++; inputHistoryIndexRef.current = -1; inputHistoryDraftRef.current = "";
      selectedTaskIdRef.current = task.id; setSelectedTask(task); updateTaskMessages(task.id, []); storeHistoryPage(task.id, { messages: [], nextCursor: "", hasMore: false });
      if (previousTask) setInput("");
      setEditingLatest(false); setError(""); setSidebarOpen(false);
      setProfileView(false); setHelpView(false); setSettingsView(false);
      requestAnimationFrame(() => inputRef.current?.focus());
    } catch {
      if (!previousTask && !selectedTaskIdRef.current) requestCreationCheck(navigation === creationNavigationRef.current);
      else if (navigation === creationNavigationRef.current) setTaskCreationError("无法确认创建结果，请刷新任务列表后检查，避免重复创建。");
    } finally {
      creationBusyRef.current = false;
      setCreatingTaskProjectId(null);
    }
  }

  async function archiveTask(task: WorkspaceTask) {
    if (runningTaskIds.has(task.id) || taskMutationId) return;
    if (task.shared) { setNavigationNotice("请先移除所有共享成员并解除群聊绑定，再归档任务。"); return; }
    setTaskMutationId(task.id); setNavigationNotice("");
    try {
      let confirmWeComUnbind = false;
      let response: Response;
      for (;;) {
        response = await runtimeFetch(`/api/v1/tasks/${task.id}/archive`, {
          method: "POST", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ confirmWeComUnbind }),
        });
        if (response.status !== 409) break;
        const result = await response.clone().json().catch(() => ({}));
        if (result.error !== "task_bound_to_wecom") break;
        if (!window.confirm(`任务“${task.name}”已接入企业微信。确认归档后，将解除该任务的企微消息接入；企微身份绑定会保留。是否继续？`)) return;
        confirmWeComUnbind = true;
      }
      if (!response.ok) {
        const result = await response.json().catch(() => ({}));
        setNavigationNotice(result.error === "task_still_shared" ? "请先移除所有共享成员并解除群聊绑定，再归档任务。" : response.status === 409 ? "任务正在运行，暂时不能归档。" : "任务归档失败，请稍后重试。");
        return;
      }
      const nextProjects = projects.map((project) => project.id === task.projectId ? { ...project, tasks: project.tasks.filter((item) => item.id !== task.id) } : project);
      setProjects(nextProjects);
      setCompletedTaskIds((current) => {
        if (!current.has(task.id)) return current;
        const next = new Set(current); next.delete(task.id); return next;
      });
      setTaskMessages((all) => { const next = { ...all }; delete next[task.id]; return next; });
      if (selectedTask?.id === task.id) {
        const fallback = nextProjects.flatMap((project) => project.tasks)[0] || null;
        if (fallback) await selectTask(fallback);
        else { historyRequestRef.current++; selectedTaskIdRef.current = null; setSelectedTask(null); setInput(""); setGoalMode(false); setEditingLatest(false); }
      }
    } catch { setNavigationNotice("任务归档失败，请稍后重试。"); }
    finally { setTaskMutationId(null); }
  }

  async function archiveProject(project: WorkspaceProject) {
    if (taskMutationId || project.tasks.some((task) => runningTaskIds.has(task.id))) return;
    if (project.tasks.some((task) => task.shared)) { setNavigationNotice("项目中有共享任务，请先移除共享成员并解除群聊绑定。"); return; }
    setCreatingProject(false); setOpenProjectMenuId(null); setTaskMutationId(project.id); setNavigationNotice("");
    try {
      const response = await runtimeFetch(`/api/v1/projects/${project.id}/archive`, { method: "POST", credentials: "include" });
      if (!response.ok) {
        const result = await response.json().catch(() => ({}));
        setNavigationNotice(result.error === "project_contains_shared_tasks" ? "项目中有共享任务，请先移除共享成员并解除群聊绑定。" : response.status === 409 ? "项目中有任务正在运行，暂时不能归档。" : "项目归档失败，请稍后重试。");
        return;
      }
      const nextProjects = projects.filter((item) => item.id !== project.id);
      setProjects(nextProjects);
      setCompletedTaskIds((current) => { const next = new Set(current); project.tasks.forEach((task) => next.delete(task.id)); return next; });
      setTaskMessages((all) => { const next = { ...all }; project.tasks.forEach((task) => delete next[task.id]); return next; });
      if (selectedTask?.projectId === project.id) {
        const fallback = nextProjects.flatMap((item) => item.tasks)[0] || null;
        if (fallback) await selectTask(fallback);
        else { historyRequestRef.current++; selectedTaskIdRef.current = null; setSelectedTask(null); setInput(""); setGoalMode(false); setEditingLatest(false); }
      }
    } catch { setNavigationNotice("项目归档失败，请稍后重试。"); }
    finally { setTaskMutationId(null); }
  }

  async function syncTask(task: WorkspaceTask, direction: "push" | "pull") {
    if (runningTaskIds.has(task.id) || taskMutationId) return;
    setTaskMutationId(task.id); setProfileView(false); setHelpView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setSettingsView(false); setNavigationNotice("");
    try {
      if (selectedTask?.id !== task.id) await selectTask(task);
      const prompt = direction === "push"
        ? "将当前任务分支合并到项目权威分支。请先运行 git config --get tugantry.projectBranch 获取项目权威分支；只有该配置缺失的旧项目才使用 main，不要猜测或硬编码分支。请先检查并提交当前任务中的文本文件变更，不要将二进制文件加入 Git；如果存在冲突，请结合双方内容解决冲突，完成合并后检查 Git 状态并报告结果。"
        : "将项目权威分支的最新内容合并到当前任务分支。请先运行 git config --get tugantry.projectBranch 获取项目权威分支；只有该配置缺失的旧项目才使用 main，不要猜测或硬编码分支。请先检查并提交当前任务中的文本文件变更，不要将二进制文件加入 Git；如果存在冲突，请结合双方内容解决冲突，完成后检查 Git 状态并报告结果。";
      await runPrompt(prompt, task);
    } finally { setTaskMutationId(null); }
  }

  async function openProjectFiles(project: WorkspaceProject) {
    if (!fileBrowserEnabled) return;
    setOpenProjectMenuId(null);
    const path = `/api/v1/files/files/${project.id}/`;
    const tab = window.open("about:blank", "_blank");
    if (tab) {
      tab.opener = null;
      tab.document.title = `${brand.name} 文件`;
      tab.document.body.textContent = "正在准备项目文件…";
    }
    try {
      const response = await runtimeFetch(path, { method: "HEAD", credentials: "include" });
      if (response.status === 507) {
        tab?.close();
        setNavigationNotice("个人存储空间已满，暂时无法准备项目文件；请先在「查看归档」或「个人资料 → 存储使用」清理空间（不会影响 Skills）。");
        void refreshWorkspaceStorageSummary();
        return;
      }
      if (!response.ok) throw new Error("file browser unavailable");
      if (tab) tab.location.replace(path);
      else setNavigationNotice("项目文件已准备完成，请允许浏览器弹出新窗口后重试。");
    } catch {
      tab?.close();
      setNavigationNotice("项目文件打开失败，请稍后重试。");
    }
  }

  async function openArchive() {
    setCreatingProject(false); setAccountMenuOpen(false); setProfileView(false); setHelpView(false); setScheduledTasksView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setSettingsView(false); setArchiveView(true); setArchiveLoading(true); setNavigationNotice(""); setSidebarOpen(false);
    try {
      const response = await runtimeFetch("/api/v1/archived-tasks", { credentials: "include" });
      if (!response.ok) throw new Error("archive unavailable");
      const data = await response.json();
      setArchivedProjects(data.projects || []);
      setArchivedTasks(data.tasks || []);
    } catch { setNavigationNotice("归档内容加载失败，请稍后重试。"); }
    finally { setArchiveLoading(false); }
  }

  function openLocalComputerConfiguration() {
    setCreatingProject(false); setAccountMenuOpen(false); setOpenProjectMenuId(null); setOpenTaskMenuId(null);
    setConnectorView(true); setNavigationNotice(""); setSidebarOpen(false);
  }

  function openHelp(anchor = "", returnToSkills = false) {
    setCreatingProject(false); setAccountMenuOpen(false); setOpenProjectMenuId(null); setOpenTaskMenuId(null);
    setProfileView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setSettingsView(false); setScheduledTasksView(false); setPermissionsView(false);
    setHelpAnchor(anchor); setHelpReturnToSkills(returnToSkills); setHelpView(true); setNavigationNotice(""); setSidebarOpen(false);
  }

  async function loadScheduledTasks() {
    setScheduledTasksLoading(true);
    try {
      const response = await authenticatedFetch("/api/v1/scheduled-tasks", { credentials: "include", cache: "no-store" });
      if (!response.ok) throw new Error("scheduled tasks unavailable");
      const body = await response.json() as { schedules?: ScheduledTaskOverview[] };
      setScheduledTasks(Array.isArray(body.schedules) ? body.schedules : []);
      setScheduledTasksNotice("");
    } catch {
      setScheduledTasksNotice("定时任务加载失败，请稍后重试。");
    } finally {
      setScheduledTasksLoading(false);
    }
  }

  async function openScheduledTasks() {
    setCreatingProject(false); setAccountMenuOpen(false); setOpenProjectMenuId(null); setOpenTaskMenuId(null);
    setProfileView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setSettingsView(false); setHelpView(false); setPermissionsView(false);
    setScheduledTasksView(true); setScheduledTasksNotice(""); setSidebarOpen(false);
    await loadScheduledTasks();
  }

  async function applyScheduledTaskAction(schedule: ScheduledTaskOverview, action: "pause" | "resume" | "delete") {
    if (scheduledTaskActionID) return;
    setScheduledTaskActionID(schedule.id); setScheduledTasksNotice("");
    try {
      const response = await authenticatedFetch(`/api/v1/scheduled-tasks/${schedule.id}/actions/${action}`, { method: "POST", credentials: "include" });
      if (!response.ok) {
        const body = await response.json().catch(() => null) as { error?: string } | null;
        throw new Error(typeof body?.error === "string" ? body.error : "scheduled task action unavailable");
      }
      await loadScheduledTasks();
    } catch (error) {
      await loadScheduledTasks();
      setScheduledTasksNotice(scheduledTaskActionErrorMessage(error instanceof Error ? error.message : ""));
    } finally {
      setScheduledTaskActionID(null);
    }
  }

  async function openScheduledTaskSource(schedule: ScheduledTaskOverview) {
    const task = projects.flatMap((project) => project.tasks).find((item) => item.id === schedule.taskId);
    if (!task) {
      setScheduledTasksNotice("原任务当前不在活动任务列表中，可能已经归档。");
      return;
    }
    await selectTask(task);
  }

  function closeHelp() {
    setHelpView(false); setHelpAnchor("");
    if (helpReturnToSkills) {
      setHelpReturnToSkills(false); setSkillsView(true);
      return;
    }
    requestAnimationFrame(() => inputRef.current?.focus());
  }

  async function openProfile() {
    setCreatingProject(false); setAccountMenuOpen(false); setHelpView(false); setScheduledTasksView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setSettingsView(false); setPermissionsView(false); setProfileView(true); setProfileLoading(true); setProfileError(""); setLiteLLMKeyNotice(""); setDevelopmentCacheNotice(""); setSidebarOpen(false);
    try {
      const response = await runtimeFetch("/api/v1/profile", { credentials: "include" });
      if (!response.ok) throw new Error("profile unavailable");
      const loaded = await response.json() as UserProfile;
      setProfile(loaded);
      const synced = normalizeWorkspaceStorageSummary({
        available: true,
        usedBytes: loaded.storage.usedBytes,
        availableBytes: typeof loaded.storage.availableBytes === "number" ? loaded.storage.availableBytes : Math.max(0, loaded.storage.totalBytes - loaded.storage.usedBytes),
        totalBytes: loaded.storage.totalBytes,
        minFreeBytes: loaded.storage.minFreeBytes,
        usageRatio: loaded.storage.usageRatio,
        level: loaded.storage.level,
      });
      if (synced) {
        setWorkspaceStorageSummary(synced);
        if (synced.level === "ok") setStorageBannerDismissedLevel("");
      }
    } catch {
      setProfileError("个人资料加载失败，请稍后重试。");
    } finally {
      setProfileLoading(false);
    }
  }

  async function clearDevelopmentCache() {
    if (!profile || developmentCacheClearing || developmentCacheBytes <= 0) return;
    if (!window.confirm(`清理 ${formatStorageBytes(developmentCacheBytes)} 开发缓存？下次 Go 构建可能需要重新编译或下载依赖。`)) return;
    setDevelopmentCacheClearing(true);
    setDevelopmentCacheNotice("");
    try {
      const response = await authenticatedFetch("/api/v1/profile/development-cache/clear", {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ confirmed: true }),
      });
      if (response.status === 409) {
        setDevelopmentCacheNotice("当前 Runtime 正在执行任务，请等待全部任务结束后再清理。");
        return;
      }
      const storage = await response.json().catch(() => null) as UserProfile["storage"] | null;
      if (!response.ok || !storage) throw new Error("cleanup unavailable");
      setProfile((current) => current ? { ...current, storage } : current);
      setDevelopmentCacheNotice("开发缓存已清理；下次 Go 构建会按需重新生成缓存。");
      void refreshWorkspaceStorageSummary();
    } catch {
      setDevelopmentCacheNotice("开发缓存清理失败，请稍后重试。");
    } finally {
      setDevelopmentCacheClearing(false);
    }
  }

  async function rotateAndCopyLiteLLMKey() {
    if (!window.confirm("更新后原 Virtual Key 将立即失效，正在使用旧 Key 的其他 Agent 会停止工作。确认更新？")) return;
    setLiteLLMKeyAction("rotate");
    setLiteLLMKeyNotice("");
    let key = "";
    try {
      const response = await authenticatedFetch("/api/v1/profile/litellm-key/rotate", {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ confirmed: true }),
      });
      if (response.status === 409) {
        setLiteLLMKeyNotice("当前 Runtime 正在执行任务，请等待任务结束后再更新。");
        return;
      }
      const data = await response.json().catch(() => ({})) as { key?: string };
      if (!response.ok || !data.key) throw new Error("rotation unavailable");
      key = data.key;
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(key);
      } else {
        const input = document.createElement("textarea");
        input.value = key;
        input.setAttribute("readonly", "");
        input.style.position = "fixed";
        input.style.opacity = "0";
        document.body.appendChild(input);
        input.select();
        const copied = document.execCommand("copy");
        input.remove();
        if (!copied) throw new Error("clipboard unavailable");
      }
      setLiteLLMKeyNotice("Virtual Key 已更新并复制，原 Key 已失效。请只粘贴到你信任的 Agent。");
    } catch {
      setLiteLLMKeyNotice("更新或复制失败。若 Key 已更新，原 Key 可能已经失效；请确认剪贴板权限后重试。");
    } finally {
      key = "";
      setLiteLLMKeyAction("");
    }
  }

  async function openDingTalkAuthorization() {
    setCreatingProject(false); setAccountMenuOpen(false); setProfileView(false); setHelpView(false); setArchiveView(false); setSkillsView(false); setSettingsView(false); setXiaohongshuView(false); setDingTalkView(true); setDingTalkLoading(true); setSidebarOpen(false);
	setDingTalkBotCopyState("");
    try {
	  const [authorization, botAuthorization] = await Promise.all([
		authenticatedFetch("/api/v1/settings/dingtalk", { credentials: "include" }),
		authenticatedFetch("/api/v1/settings/dingtalk/bot", { credentials: "include" }),
	  ]);
	  setDingTalkAuth(authorization.ok ? await authorization.json() : { state: "unavailable" });
	  setDingTalkBotAuth(botAuthorization.ok ? await botAuthorization.json() : { state: "unavailable" });
    } catch { setDingTalkAuth({ state: "unavailable" }); setDingTalkBotAuth({ state: "unavailable" }); }
    finally { setDingTalkLoading(false); }
  }

  async function openWeComAuthorization() {
    setCreatingProject(false); setAccountMenuOpen(false); setSkillsView(false); setWeComView(true); setWeComLoading(true); setWeComCopyState(""); setSidebarOpen(false);
    try {
      const response = await authenticatedFetch("/api/v1/settings/wecom", { credentials: "include" });
      if (!response.ok) throw new Error("authorization unavailable");
      setWeComAuth(await response.json());
    } catch { setWeComAuth({ state: "unavailable" }); }
    finally { setWeComLoading(false); }
  }

  async function openXiaohongshuAuthorization() {
    const generation = ++xiaohongshuGeneration.current;
    setCreatingProject(false); setAccountMenuOpen(false); setProfileView(false); setHelpView(false); setArchiveView(false); setSkillsView(false); setSettingsView(false); setDingTalkView(false); setXiaohongshuView(true); setXiaohongshuLoading(true); setSidebarOpen(false);
    try {
      const response = await authenticatedFetch("/api/v1/settings/xiaohongshu", { credentials: "include" });
      if (response.status === 503) {
        if (generation === xiaohongshuGeneration.current) setXiaohongshuAuth({ state: "unavailable" });
        return;
      }
      if (!response.ok) throw new Error("authorization unavailable");
      const status = await response.json();
      if (generation === xiaohongshuGeneration.current) setXiaohongshuAuth(status);
    } catch { if (generation === xiaohongshuGeneration.current) setXiaohongshuAuth(xiaohongshuStatusUnavailable); }
    finally { if (generation === xiaohongshuGeneration.current) setXiaohongshuLoading(false); }
  }

  async function loadGitCommitAuthor(fillEmptyOnly = false) {
    setGitAuthorLoading(true); setGitAuthorNotice("");
    try {
      const response = await authenticatedFetch("/api/v1/settings/gitea/commit-author", { credentials: "include", cache: "no-store" });
      if (!response.ok) throw new Error("无法读取提交作者配置，请稍后重新打开此页。");
      const body = await response.json();
      setGitAuthorName((current) => fillEmptyOnly && current ? current : body.name || ""); setGitAuthorEmail((current) => fillEmptyOnly && current ? current : body.email || "");
      if (body.notice) setGitAuthorNotice(body.notice);
    } catch (reason) { setGitAuthorNotice((reason as Error).message); }
    finally { setGitAuthorLoading(false); }
  }

  async function saveGitCommitAuthor(event: FormEvent) {
    event.preventDefault();
    if (gitAuthorLoading) return;
    setGitAuthorLoading(true); setGitAuthorNotice("");
    try {
      const response = await authenticatedFetch("/api/v1/settings/gitea/commit-author", { method: "PUT", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ name: gitAuthorName.trim(), email: gitAuthorEmail.trim() }) });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) throw new Error(body.error === "invalid_git_author" ? "请填写有效的作者姓名和邮箱，不能包含换行或特殊控制字符。" : "提交作者保存失败，请稍后重试。");
      setGitAuthorName(body.name); setGitAuthorEmail(body.email);
      setGitAuthorNotice("已保存，运行环境同步后用于后续提交，通常需要 1～2 分钟。");
    } catch (reason) { setGitAuthorNotice((reason as Error).message); }
    finally { setGitAuthorLoading(false); }
  }

  async function openGiteaAuthorization() {
    void loadGitCommitAuthor();
    setCreatingProject(false); setAccountMenuOpen(false); setGiteaView(true); setSidebarOpen(false);
    setGiteaLoading(true); setGiteaToken(""); setGiteaNotice("");
    try {
      const response = await authenticatedFetch("/api/v1/settings/gitea", { credentials: "include" });
      if (!response.ok) throw new Error("authorization unavailable");
      const body = await response.json() as GiteaAuth;
      setGiteaAuth(body); setGiteaUsername(body.username || username);
    } catch { setGiteaAuth({ state: "unavailable" }); }
    finally { setGiteaLoading(false); }
  }

  async function saveGiteaAuthorization(event: FormEvent) {
    event.preventDefault();
    if (giteaLoading || !giteaUsername || giteaToken.length < 8) return;
    setGiteaLoading(true); setGiteaNotice("");
    try {
      const response = await authenticatedFetch("/api/v1/settings/gitea", { method: "PUT", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ username: giteaUsername, token: giteaToken }) });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) throw new Error(body.error || "authorization failed");
      setGiteaAuth(body); setSkills((current) => current.map((skill) => skill.id === "scm-git" ? { ...skill, authorizationState: body.state } : skill)); setGiteaToken(""); setGiteaNotice("Gitea 授权已保存并通过验证。");
      void loadGitCommitAuthor(true);
    } catch (reason) { setGiteaNotice(reason instanceof Error && reason.message === "invalid_gitea_credentials" ? "用户名或个人访问令牌无效。" : "Gitea 授权失败，请稍后重试。"); }
    finally { setGiteaLoading(false); }
  }

  async function openIntegrationAuthorization(provider: string) {
    setCreatingProject(false); setAccountMenuOpen(false); setActiveIntegrationProvider(provider); setIntegrationAuthView(true); setSidebarOpen(false);
    try {
      const response = await authenticatedFetch("/api/v1/settings/integrations", { credentials: "include", cache: "no-store" });
      if (!response.ok) return;
      const body = await response.json();
      const items = Array.isArray(body?.integrations) ? body.integrations as IntegrationStatusItem[] : [];
      setIntegrationItems(items);
      setSkills((current) => applyIntegrationStatuses(current, items) as InstalledSkill[]);
    } catch {
      // Keep cached integration items and allow retry inside component.
    }
  }

  async function openSkills() {
    setGiteaToken(""); setGiteaNotice("");
    setCreatingProject(false); setAccountMenuOpen(false); setProfileView(false); setHelpView(false); setScheduledTasksView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSettingsView(false); setSkillsView(true); setSkillsLoading(true); setSkillsLoadFailed(false); setNavigationNotice(""); setSidebarOpen(false);
    try {
      const [skillsResponse, dingTalkResponse, weComResponse, xiaohongshuResponse, giteaResponse, integrationsResponse, connectorsResponse] = await Promise.all([
        (async () => {
          const initialResponse = await runtimeFetch(skillModelId ? `/api/v1/skills?modelId=${encodeURIComponent(skillModelId)}` : "/api/v1/skills", { credentials: "include" });
          return skillModelId && initialResponse.status === 400
            ? runtimeFetch("/api/v1/skills", { credentials: "include" })
            : initialResponse;
        })(),
        authenticatedFetch("/api/v1/settings/dingtalk", { credentials: "include" }).catch(() => null),
        authenticatedFetch("/api/v1/settings/wecom", { credentials: "include" }).catch(() => null),
        authenticatedFetch("/api/v1/settings/xiaohongshu", { credentials: "include" }).catch(() => null),
        authenticatedFetch("/api/v1/settings/gitea", { credentials: "include" }).catch(() => null),
        authenticatedFetch("/api/v1/settings/integrations", { credentials: "include", cache: "no-store" }).catch(() => null),
        authenticatedFetch("/api/v1/settings/connectors", { credentials: "include", cache: "no-store" }).catch(() => null),
      ]);
      if (!skillsResponse.ok) throw new Error("skills unavailable");
      const data = await skillsResponse.json();
      const dingTalk = dingTalkResponse?.ok ? await dingTalkResponse.json() as DingTalkAuth : { state: "unavailable" };
      const weCom = weComResponse?.ok ? await weComResponse.json() as WeComAuth : { state: "unavailable" };
      const xiaohongshu = xiaohongshuResponse?.ok ? await xiaohongshuResponse.json() as XiaohongshuAuth : { state: "unavailable" };
      const gitea = giteaResponse?.ok ? await giteaResponse.json() as GiteaAuth : { state: "unavailable" };
      const integrationsBody = integrationsResponse?.ok ? await integrationsResponse.json().catch(() => ({})) : {};
      const integrationsList = Array.isArray(integrationsBody?.integrations) ? integrationsBody.integrations as IntegrationStatusItem[] : [];
      const connectors = connectorsResponse?.ok ? await connectorsResponse.json().catch(() => null) as { enabled?: boolean; devices?: Array<{ connected?: boolean }> } | null : null;
      const localComputerState = !connectors ? "unavailable" : !connectors.enabled ? "unconfigured" : (connectors.devices || []).some((device) => device.connected) ? "connected" : (connectors.devices || []).length > 0 ? "offline" : "not_connected";
      setGiteaAuth(gitea); setGiteaUsername(gitea.username || username);
      setDingTalkAuth(dingTalk); setWeComAuth(weCom); setXiaohongshuAuth(xiaohongshu);
      setIntegrationItems(integrationsList);
      setSkillsLoadFailed(false);
      setPopularityAvailable(data.popularityAvailable === true); setSkillImportPolicy(data.personalSkillImportPolicy || null);
      const baseSkills = (data.skills || []).map((value: InstalledSkillWire) => {
        const skill = normalizeInstalledSkill(value, brand.name);
        return skill.id === "scm-git" ? { ...skill, authorizationKind: "gitea" as const, authorizationState: gitea.state } : skill.available && skill.id === "dws"
          ? { ...skill, authorizationKind: "dingtalk" as const, authorizationState: dingTalk.state }
          : skill.id === "wecom-cli" ? { ...skill, authorizationKind: "wecom" as const, authorizationState: weCom.state }
          : skill.id === "xiaohongshu-cli" ? { ...skill, authorizationKind: "xiaohongshu" as const, authorizationState: xiaohongshu.state }
          : skill.available && skill.id === "local-computer" ? { ...skill, authorizationKind: "local-computer" as const, authorizationState: localComputerState } : skill;
      });
      setSkills(applyIntegrationStatuses(baseSkills, integrationsList) as InstalledSkill[]);
    } catch { setSkillImportPolicy(null); setSkillsLoadFailed(true); setNavigationNotice("SKILLS 加载失败，请稍后重试。"); }
    finally { setSkillsLoading(false); }
  }

  async function importSkill(file: File) {
    if (skillTransferBusy) return;
    setSkillTransferBusy(true); setSkillTransferNotice("");
    try {
      if (!skillImportPolicy?.available || !skillImportPolicy.limits) throw new SkillTransferFailure({ error: "skill_policy_unavailable" });
      const markdown = file.name.toLowerCase().endsWith(".md");
      const limit = markdown ? skillImportPolicy.limits.documentBytes : skillImportPolicy.limits.zipBytes;
      if (file.size > limit) throw new SkillTransferFailure({ error: "skill_package_too_large", reason: markdown ? "document_too_large" : "zip_too_large", details: { limit } }, skillImportPolicy);
      const response = await runtimeFetch("/api/v1/skills/import", { method: "POST", credentials: "include", headers: { "Content-Type": file.name.toLowerCase().endsWith(".md") ? "text/markdown" : "application/zip" }, body: file });
      const data = await response.json();
      if (!response.ok) throw new SkillTransferFailure(data, skillImportPolicy);
      await openSkills();
      setSkillTransferNotice(`已导入 ${data.name}${Number.isInteger(data.fileCount) && Number.isInteger(data.contentBytes) ? `（${data.fileCount} 个文件，${skillSize(data.contentBytes)}）` : ""}，从下次任务执行开始生效。`);
    } catch (reason) { setSkillTransferNotice(reason instanceof SkillTransferFailure ? reason.message : skillTransferMessage("skill_transfer_failed", skillImportPolicy)); }
    finally { setSkillTransferBusy(false); }
  }
  async function exportSkill(skill: InstalledSkill) {
    if (skillTransferBusy || skill.origin !== "personal") return;
    setSkillTransferBusy(true); setSkillTransferNotice("");
    try {
      const response = await runtimeFetch(`/api/v1/skills/export/${encodeURIComponent(skill.name)}`, { credentials: "include" });
      if (!response.ok) { const data = await response.json(); throw new SkillTransferFailure(data, skillImportPolicy); }
      const url = URL.createObjectURL(await response.blob());
      const link = document.createElement("a"); link.href = url; link.download = `${skill.name}.zip`; document.body.appendChild(link); link.click(); link.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 60000);
      setSkillTransferNotice(`已导出 ${skill.name}。`);
    } catch (reason) { setSkillTransferNotice(reason instanceof SkillTransferFailure ? reason.message : skillTransferMessage("skill_transfer_failed", skillImportPolicy)); }
    finally { setSkillTransferBusy(false); }
  }

  async function deleteSkill(skill: InstalledSkill) {
    if (skillTransferBusy || skill.origin !== "personal") return;
    setSkillTransferBusy(true); setSkillTransferNotice("");
    try {
      const response = await runtimeFetch(`/api/v1/skills/personal/${encodeURIComponent(skill.name)}`, { method: "DELETE", credentials: "include" });
      const data = await response.json();
      if (!response.ok) throw new SkillTransferFailure(data, skillImportPolicy);
      setSkills(current => current.filter(item => item.id !== skill.id));
      setSkillTransferNotice(`已删除 ${skill.name} 及其辅助文件，从下次任务执行开始不再加载。`);
      await openSkills();
    } catch (reason) { setSkillTransferNotice(reason instanceof SkillTransferFailure ? reason.message : skillTransferMessage("skill_transfer_failed", skillImportPolicy)); }
    finally { setSkillTransferBusy(false); }
  }

  async function toggleSkill(skill: InstalledSkill) {
    if (skillSavingID) return;
    const nextEnabled = !skill.userEnabled;
    setSkillSavingID(skill.id);
    setNavigationNotice("");
    try {
      const response = await authenticatedFetch(`/api/v1/skills/${encodeURIComponent(skill.id)}`, {
        method: "PUT",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ enabled: nextEnabled }),
      });
      if (!response.ok) throw new Error("skill setting unavailable");
      setSkills((current) => current.map((item) => item.id === skill.id
        ? { ...item, userEnabled: nextEnabled, enabled: item.available && nextEnabled }
        : item));
    } catch {
      setNavigationNotice("Skill 设置保存失败，请稍后重试。");
    } finally {
      setSkillSavingID(null);
    }
  }

  async function submitBuiltinAuth(event: FormEvent) {
    event.preventDefault();
    if (authSubmitting) return;
    setError("");
    setAuthSubmitting(true);
    try {
      const endpoint = authNeedsSetup ? "/api/v1/auth/setup" : "/api/v1/auth/login";
      const payload = authNeedsSetup
        ? { username: authUsername.trim(), password: authPassword, displayName: authDisplayName.trim() }
        : { username: authUsername.trim(), password: authPassword };
      const response = await fetch(endpoint, {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      const body = await response.json().catch(() => ({})) as { error?: string };
      if (!response.ok) {
        if (body.error === "user_disabled") throw new Error("该账号已被停用，请联系管理员。");
        if (body.error === "already_initialized") {
          setAuthNeedsSetup(false);
          throw new Error("管理员已存在，请直接登录。");
        }
        if (body.error === "invalid_admin_credentials") throw new Error("用户名需为 2-64 位字母数字，密码至少 8 位。");
        if (body.error === "login_provisioning_unavailable") throw new Error("模型配置初始化失败，请检查后端 LLM 配置。");
        throw new Error("用户名或密码错误。");
      }
      const meResponse = await authenticatedFetch("/api/v1/me", { credentials: "include" });
      if (!meResponse.ok) throw new Error("获取登录会话失败，请重试。");
      const me = await meResponse.json();
      activeAuthMode = me.authMode || "builtin";
      setAuthMode((me.authMode || "builtin") as "builtin");
      setIsAdmin(me.isAdmin === true);
      setAuthNeedsSetup(false);
      setAuthPassword("");
      await enterAuthenticatedWorkspace(me);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "登录失败，请稍后重试。");
    } finally {
      setAuthSubmitting(false);
    }
  }

  async function openSettings() {
    setCreatingProject(false); setAccountMenuOpen(false); setProfileView(false); setHelpView(false); setScheduledTasksView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setPermissionsView(false); setSettingsView(true); setAgentSettingsNotice(""); setAutomationTokenSecret(""); setAutomationTokenNotice(""); setSidebarOpen(false);
    const loadAgentSettings = async () => {
      try {
        const response = await authenticatedFetch("/api/v1/settings/agent", { credentials: "include" });
        if (!response.ok) throw new Error("settings unavailable");
        const body = await response.json();
        const engine = parseRuntimeEngine(body.engine);
        setAgentEngine(engine); setAgentDraft(engine);
        setAgentModel(body.modelId || "deepseek-flash"); setAgentModelDraft(body.modelId || "deepseek-flash");
        setRuntimeEngine(parseRuntimeEngine(body.runtimeEngine));
        setOpenAIModels(body.openAIModels || {});
      } catch { setAgentSettingsNotice("Agent 设置加载失败，请稍后重试。"); }
    };
    const loadPlatformModels = async () => {
      try {
        const response = await authenticatedFetch("/api/v1/models/catalog", { credentials: "include" });
        if (!response.ok) return;
        const body = await response.json() as { providers?: Array<{ id?: string; models?: CatalogPlatformModel[] }> };
        const platform = (body.providers || []).find((provider) => provider.id === "litellm");
        if (platform && Array.isArray(platform.models)) setPlatformModels(platform.models);
      } catch { /* Catalog lookup failure keeps current model selection usable. */ }
    };
    const loadAutomationTokens = async () => {
      try {
        const response = await authenticatedFetch("/api/v1/settings/automation-tokens", { credentials: "include" });
        if (!response.ok) { setAutomationAPIEnabled(false); return; }
        const body = await response.json() as { enabled?: boolean; tokens?: AutomationToken[] };
        setAutomationAPIEnabled(body.enabled === true); setAutomationTokens(Array.isArray(body.tokens) ? body.tokens : []);
      } catch { setAutomationAPIEnabled(false); }
    };
    await Promise.all([
      loadAgentSettings(),
      loadPlatformModels(),
      loadAutomationTokens(),
    ]);
  }

  async function createAutomationToken(event: FormEvent) {
    event.preventDefault();
    if (automationTokenLoading || !automationTokenName.trim()) return;
    setAutomationTokenLoading(true); setAutomationTokenNotice(""); setAutomationTokenSecret("");
    try {
      const response = await authenticatedFetch("/api/v1/settings/automation-tokens", { method: "POST", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ name: automationTokenName.trim() }) });
      const body = await response.json().catch(() => ({})) as { token?: AutomationToken; secret?: string };
      if (!response.ok || !body.token || !body.secret) throw new Error("automation token unavailable");
      setAutomationTokens((current) => [body.token!, ...current]); setAutomationTokenSecret(body.secret); setAutomationTokenNotice("Token 只显示这一次，请立即复制并妥善保存。");
    } catch { setAutomationTokenNotice("Automation Token 创建失败，请稍后重试。"); }
    finally { setAutomationTokenLoading(false); }
  }

  async function copyAutomationToken() {
    if (!automationTokenSecret) return;
    try { await navigator.clipboard.writeText(automationTokenSecret); setAutomationTokenNotice("已复制。离开设置页后将不再显示此 Token。"); }
    catch { setAutomationTokenNotice("复制失败，请手工复制后妥善保存。"); }
  }

  async function revokeAutomationToken(token: AutomationToken) {
    if (automationTokenLoading) return;
    setAutomationTokenLoading(true); setAutomationTokenNotice("");
    try {
      const response = await authenticatedFetch(`/api/v1/settings/automation-tokens/${token.id}`, { method: "DELETE", credentials: "include" });
      if (!response.ok) throw new Error("automation token unavailable");
      setAutomationTokens((current) => current.filter((item) => item.id !== token.id)); setAutomationTokenNotice("Automation Token 已撤销。");
    } catch { setAutomationTokenNotice("Automation Token 撤销失败，请稍后重试。"); }
    finally { setAutomationTokenLoading(false); }
  }

  async function openTaskPermissions(task: WorkspaceTask) {
    setCreatingProject(false); setOpenTaskMenuId(null); setHelpView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setSettingsView(false);
    setProfileView(false); setPermissionsView(true); setPermissionTask(task); setPermissionsLoading(true); setPermissionsNotice(""); setInviteUsername(""); setSidebarOpen(false);
    try {
      const [response, bindingResponse] = await Promise.all([
        authenticatedFetch(`/api/v1/tasks/${task.id}/members`, { credentials: "include" }),
        authenticatedFetch(`/api/v1/tasks/${task.id}/dingtalk-binding`, { credentials: "include" }),
      ]);
      if (!response.ok || !bindingResponse.ok) throw new Error("members unavailable");
      const body = await response.json();
      const bindingBody = await bindingResponse.json();
      const binding = bindingBody.binding || null;
      setTaskOwner(body.owner || null); setTaskMembers(Array.isArray(body.members) ? body.members : []);
      setDingTalkTaskBinding(binding); setDingTalkConversationID(binding?.openConversationId || ""); setDingTalkConversationTitle(binding?.conversationTitle || "");
    } catch { setPermissionsNotice("权限信息加载失败，请稍后重试。"); }
    finally { setPermissionsLoading(false); }
  }

  async function saveDingTalkTaskBinding(event: FormEvent) {
    event.preventDefault();
    if (!permissionTask || permissionsLoading || !dingTalkConversationID.trim()) return;
    setPermissionsLoading(true); setPermissionsNotice("");
    try {
      const response = await authenticatedFetch(`/api/v1/tasks/${permissionTask.id}/dingtalk-binding`, {
        method: "PUT", credentials: "include", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ openConversationId: dingTalkConversationID.trim(), conversationTitle: dingTalkConversationTitle.trim() }),
      });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) throw new Error(body.error === "dingtalk_group_already_bound" ? "该钉钉群已绑定其他任务。" : "绑定失败，请稍后重试。");
      setDingTalkTaskBinding(body.binding);
      setProjects((current) => current.map((project) => ({ ...project, tasks: project.tasks.map((task) => task.id === permissionTask.id ? { ...task, shared: true } : task) })));
      setSelectedTask((current) => current?.id === permissionTask.id ? { ...current, shared: true } : current);
      setPermissionTask((current) => current?.id === permissionTask.id ? { ...current, shared: true } : current);
      setPermissionsNotice("已绑定钉钉群。");
    } catch (reason) { setPermissionsNotice((reason as Error).message); }
    finally { setPermissionsLoading(false); }
  }

  async function removeDingTalkTaskBinding() {
    if (!permissionTask || permissionsLoading) return;
    setPermissionsLoading(true); setPermissionsNotice("");
    try {
      const response = await authenticatedFetch(`/api/v1/tasks/${permissionTask.id}/dingtalk-binding`, { method: "DELETE", credentials: "include" });
      if (!response.ok) throw new Error("解除绑定失败，请稍后重试。");
      setDingTalkTaskBinding(null); setDingTalkConversationID(""); setDingTalkConversationTitle("");
      if (taskMembers.length === 0) {
        setProjects((current) => current.map((project) => ({ ...project, tasks: project.tasks.map((task) => task.id === permissionTask.id ? { ...task, shared: false } : task) })));
        setSelectedTask((current) => current?.id === permissionTask.id ? { ...current, shared: false } : current);
        setPermissionTask((current) => current?.id === permissionTask.id ? { ...current, shared: false } : current);
      }
      setPermissionsNotice("已解除钉钉群绑定。");
    } catch (reason) { setPermissionsNotice((reason as Error).message); }
    finally { setPermissionsLoading(false); }
  }

  async function loadMentionParticipants(taskID: string) {
    try {
      const response = await authenticatedFetch(`/api/v1/tasks/${taskID}/participants`, { credentials: "include" });
      if (!response.ok) return;
      const body = await response.json();
      if (selectedTaskIdRef.current === taskID) setMentionParticipants(Array.isArray(body.participants) ? body.participants : []);
    } catch {
      // Sending remains Backend-validated even when mention suggestions cannot load.
    }
  }

  function updateComposerInput(value: string) {
    const openingMentions = leadingMentionQuery(value) !== null && leadingMentionQuery(input) === null;
    setInput(value);
    inputHistoryIndexRef.current = -1;
    inputHistoryDraftRef.current = value;
    setMentionSelection(0);
    setMentionDismissed(false);
    if (openingMentions && selectedTask?.shared) void loadMentionParticipants(selectedTask.id);
  }

  function selectMention(username: string) {
    const value = `@${username} `;
    setInput(value);
    inputHistoryIndexRef.current = -1;
    inputHistoryDraftRef.current = value;
    setMentionDismissed(true);
    requestAnimationFrame(() => {
      inputRef.current?.focus();
      inputRef.current?.setSelectionRange(value.length, value.length);
    });
  }

  async function inviteTaskMember(event: FormEvent) {
    event.preventDefault();
    const domainUsername = inviteUsername.trim();
    if (!permissionTask || !domainUsername || permissionsLoading) return;
    setPermissionsLoading(true); setPermissionsNotice("");
    try {
      const response = await authenticatedFetch(`/api/v1/tasks/${permissionTask.id}/members`, { method: "POST", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ domainUsername }) });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) throw new Error(body.error === "domain_user_not_found" ? `未找到该用户，请确认对方至少登录过一次 ${brand.name}。` : body.error === "cannot_share_with_self" ? "不能把任务分享给自己。" : body.error === "gitea_member_authorization_required" ? "该用户尚未使用自己的账号完成 Gitea 授权，请先在 Skills 的 Gitea 代码协作中授权。" : body.error === "gitea_repository_read_required" ? "该用户没有此 Gitea 代码库的读取权限，无法加入任务。" : body.error === "gitea_permission_check_unavailable" ? "暂时无法验证该用户的 Gitea 权限，请稍后重试。" : "邀请失败，请稍后重试。");
      setTaskMembers((current) => current.some((member) => member.id === body.id) ? current : [...current, body]);
      setMentionParticipants((current) => current.some((participant) => participant.username === body.username) ? current : [...current, { username: body.username, displayName: body.displayName, role: "member" }]);
      setProjects((current) => current.map((project) => ({ ...project, tasks: project.tasks.map((task) => task.id === permissionTask.id ? { ...task, shared: true } : task) })));
      setSelectedTask((current) => current?.id === permissionTask.id ? { ...current, shared: true } : current);
      setPermissionTask((current) => current?.id === permissionTask.id ? { ...current, shared: true } : current);
      setInviteUsername(""); setPermissionsNotice(`已邀请 ${body.displayName || body.username}。`);
    } catch (reason) { setPermissionsNotice((reason as Error).message); }
    finally { setPermissionsLoading(false); }
  }

  async function removeTaskMember(member: TaskMember) {
    if (!permissionTask || permissionsLoading) return;
    setPermissionsLoading(true); setPermissionsNotice("");
    try {
      const response = await authenticatedFetch(`/api/v1/tasks/${permissionTask.id}/members/${member.id}`, { method: "DELETE", credentials: "include" });
      if (!response.ok) throw new Error("移除失败，请稍后重试。");
      const remainingMembers = taskMembers.filter((item) => item.id !== member.id);
      setTaskMembers(remainingMembers);
      setMentionParticipants((current) => current.filter((participant) => participant.username !== member.username));
      if (remainingMembers.length === 0 && !dingTalkTaskBinding) {
        setProjects((current) => current.map((project) => ({ ...project, tasks: project.tasks.map((task) => task.id === permissionTask.id ? { ...task, shared: false } : task) })));
        setSelectedTask((current) => current?.id === permissionTask.id ? { ...current, shared: false } : current);
        setPermissionTask((current) => current?.id === permissionTask.id ? { ...current, shared: false } : current);
        setUpdatedSharedTaskIds((current) => {
          if (!current.has(permissionTask.id)) return current;
          const next = new Set(current); next.delete(permissionTask.id); return next;
        });
      }
      setPermissionsNotice(`已移除 ${member.displayName || member.username}。`);
    } catch (reason) { setPermissionsNotice((reason as Error).message); }
    finally { setPermissionsLoading(false); }
  }

  async function checkRuntimeUpdate() {
    if (agentSettingsSaving || runtimeUpdateChecking) return;
    setRuntimeUpdateChecking(true);
    setRuntimeUpdateNotice("正在检查更新；如有新版本，将自动加载…");
    let updateAccepted = false;
    let showingProgress = false;
    const progressController = new AbortController();
    const progressResult = monitorRuntimeSwitch(runtimeEngine, progressController.signal, () => updateAccepted, (status) => {
      showingProgress = true;
      setRuntimeStatus(status);
    }).then(() => null).catch((reason) => reason as Error);
    try {
      const response = await authenticatedFetch("/api/v1/settings/agent/check-update", { method: "POST", credentials: "include", signal: AbortSignal.timeout(6 * 60 * 1000) });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) {
        if (body.error === "runtime_busy") throw new Error("当前 Agent 或 Open Design 正在工作，请结束后再检查更新。");
        if (body.error === "runtime_update_unavailable") throw new Error("当前环境暂不支持检查运行环境更新。");
        throw new Error("运行环境更新未完成，请检查运行环境状态后再试。");
      }
      if (body.updated) {
        updateAccepted = true;
        const progressError = await progressResult;
        if (progressError) throw progressError;
      }
      setRuntimeUpdateNotice(body.updated ? "已加载最新运行环境，现有任务和文件已保留。" : "已是最新版本，无需更新。");
    } catch (reason) {
      const message = reason instanceof Error && reason.name !== "TimeoutError" ? reason.message : "无法确认更新结果，请检查运行环境状态后再试。";
      setRuntimeUpdateNotice(message);
      if (showingProgress) setRuntimeStatus((current) => current?.state === "ready" ? current : { state: "failed", progress: 0, message });
    } finally {
      progressController.abort();
      setRuntimeUpdateChecking(false);
    }
  }

  async function saveAgentSettings(event: FormEvent) {
    event.preventDefault();
    if (agentSettingsSaving || runtimeUpdateChecking) return;
    const runtimeChanging = agentDraft !== runtimeEngine;
    const targetEngine = agentDraft;
    const defaultPlatformModel = platformModels[0]?.id || "deepseek-flash";
    const targetModel = platformModels.length > 0 && !platformModels.some((item) => item.id === agentModelDraft)
      ? defaultPlatformModel
      : (Object.hasOwn(openAIModels, agentModelDraft) ? defaultPlatformModel : (agentModelDraft || defaultPlatformModel));
    setAgentSettingsSaving(true); setAgentSettingsNotice("");
    let switchAccepted = false;
    const progressController = new AbortController();
    const progressResult = runtimeChanging
      ? monitorRuntimeSwitch(targetEngine, progressController.signal, () => switchAccepted).then(() => null).catch((reason) => reason as Error)
      : Promise.resolve(null);
    if (runtimeChanging) setAgentRuntimeTransition({ phase: "switching", target: targetEngine, progress: 10, stage: runtimeSwitchStage(10) });
    try {
      const response = await authenticatedFetch("/api/v1/settings/agent", { method: "PUT", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ engine: targetEngine, modelId: targetModel, reasoningEffort: "high" }) });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) {
        if (body.error === "runtime_busy") throw new Error("当前 Runtime 仍有任务运行，请等待任务完成后再切换。");
        throw new Error("Agent Runtime 切换失败，请稍后重试。");
      }
      const nextRuntimeEngine = parseRuntimeEngine(body.runtimeEngine);
      switchAccepted = true;
      if (runtimeChanging) {
        const progressError = await progressResult;
        if (progressError) throw progressError;
      }
      setAgentEngine(targetEngine); setAgentModel(targetModel); setAgentModelDraft(targetModel); setRuntimeEngine(nextRuntimeEngine);

      const taskToRestore = null;
      if (taskToRestore) {
        if (runtimeChanging) setAgentRuntimeTransition((current) => current ? { ...current, progress: 96, stage: "正在恢复当前任务" } : current);
        setSettingsView(false);
        await selectTask(taskToRestore, nextRuntimeEngine, true);
        requestAnimationFrame(() => inputRef.current?.focus());
      } else {
        setAgentSettingsNotice("设置已保存，当前 Agent Runtime 已完成切换。");
      }
      if (runtimeChanging) setAgentRuntimeTransition({ phase: "completed", target: nextRuntimeEngine, progress: 100, stage: runtimeSwitchStage(100) });
    } catch (reason) {
      progressController.abort();
      await progressResult;
      if (runtimeChanging) setAgentRuntimeTransition(null);
      setAgentSettingsNotice((reason as Error).message);
    }
    finally { setAgentSettingsSaving(false); }
  }

  async function monitorRuntimeSwitch(target: RuntimeEngine, signal: AbortSignal, switchAccepted: () => boolean, onStatus?: (status: RuntimeStatus) => void) {
    const deadline = Date.now() + 5 * 60 * 1000;
    let failures = 0;
    let observedSwitch = false;
    while (Date.now() < deadline) {
      if (signal.aborted) return;
      let response: Response;
      try {
        response = await authenticatedFetch("/api/v1/runtime/status", { credentials: "include", cache: "no-store", signal });
      } catch (reason) {
        if (signal.aborted) return;
        throw reason;
      }
      if (!response.ok) {
        failures += 1;
        if (failures >= 3) throw new Error("无法读取 Agent Runtime 切换进度。");
      } else {
        failures = 0;
        const status = await response.json() as RuntimeStatus;
        if (status.state === "switching") observedSwitch = true;
        if (observedSwitch || switchAccepted()) onStatus?.(status);
        if (status.state === "failed" && (observedSwitch || switchAccepted())) throw new Error("Agent Runtime 切换失败，请稍后重试。");
        if (status.state === "ready" && (observedSwitch || switchAccepted())) return;
        if (!observedSwitch) {
          await new Promise((resolve) => window.setTimeout(resolve, 500));
          continue;
        }
        const progress = Math.min(95, Math.max(20, Number.isFinite(status.progress) ? status.progress : 20));
        setAgentRuntimeTransition((current) => {
          if (current?.phase !== "switching" || current.target !== target) return current;
          const nextProgress = Math.max(current.progress, progress);
          return { ...current, progress: nextProgress, stage: runtimeSwitchStage(nextProgress) };
        });
      }
      await new Promise((resolve) => window.setTimeout(resolve, 750));
    }
    throw new Error("Agent Runtime 切换超时，请稍后重试。");
  }

  async function startDingTalkAuthorization() {
    setDingTalkLoading(true);
    try {
      const response = await runtimeFetch("/api/v1/settings/dingtalk/authorize", { method: "POST", credentials: "include" });
      const body = await response.json().catch(() => ({ state: "failed" }));
      if (!response.ok) throw new Error("authorization failed");
      setDingTalkAuth(body);
    } catch { setDingTalkAuth({ state: "failed", error: "authorization_start_failed" }); }
    finally { setDingTalkLoading(false); }
  }

  async function startDingTalkBotAuthorization() {
    setDingTalkLoading(true); setDingTalkBotCopyState("");
    try {
      const response = await authenticatedFetch("/api/v1/settings/dingtalk/bot/authorize", { method: "POST", credentials: "include" });
      const body = await response.json().catch(() => ({ state: "failed" })) as DingTalkBotAuth;
      if (!response.ok || !body.pairingCode) throw new Error("authorization failed");
      setDingTalkBotAuth(body);
    } catch { setDingTalkBotAuth({ state: "failed", error: "authorization_start_failed" }); }
    finally { setDingTalkLoading(false); }
  }

  async function copyDingTalkBotPairingCommand() {
    if (!dingTalkBotAuth?.pairingCode) return;
    try { await navigator.clipboard.writeText(`绑定 ${dingTalkBotAuth.pairingCode}`); setDingTalkBotCopyState("copied"); }
    catch { setDingTalkBotCopyState("failed"); }
  }

  async function revokeDingTalkBotAuthorization() {
    setDingTalkLoading(true);
    try {
      const response = await authenticatedFetch("/api/v1/settings/dingtalk/bot", { method: "DELETE", credentials: "include" });
      if (!response.ok) throw new Error("unlink failed");
      setDingTalkBotAuth({ state: "not_authorized" });
    } catch { setDingTalkBotAuth((current) => ({ ...(current || { state: "authorized" }), error: "unlink_failed" })); }
    finally { setDingTalkLoading(false); }
  }

  async function startWeComAuthorization() {
    setWeComLoading(true);
    setWeComCopyState("");
    try {
      const response = await authenticatedFetch("/api/v1/settings/wecom/authorize", { method: "POST", credentials: "include" });
      const body = await response.json().catch(() => ({ state: "failed" })) as WeComAuth;
      if (!response.ok || !body.pairingCode) throw new Error("authorization failed");
      setWeComAuth(body);
    } catch { setWeComAuth({ state: "failed", error: "authorization_start_failed" }); }
    finally { setWeComLoading(false); }
  }

  async function copyWeComPairingCommand() {
    if (!weComAuth?.pairingCode) return;
    try {
      await navigator.clipboard.writeText(`绑定 ${weComAuth.pairingCode}`);
      setWeComCopyState("copied");
    } catch {
      setWeComCopyState("failed");
    }
  }

  async function revokeWeComAuthorization() {
    setWeComLoading(true);
    try {
      const response = await authenticatedFetch("/api/v1/settings/wecom", { method: "DELETE", credentials: "include" });
      if (!response.ok) throw new Error("unlink failed");
      setWeComAuth({ state: "not_authorized" });
    } catch { setWeComAuth((current) => ({ ...(current || { state: "authorized" }), error: "unlink_failed" })); }
    finally { setWeComLoading(false); }
  }

  async function startXiaohongshuAuthorization() {
    const generation = ++xiaohongshuGeneration.current;
    setXiaohongshuLoading(true);
    try {
      const response = await runtimeFetch("/api/v1/settings/xiaohongshu/authorize", { method: "POST", credentials: "include" });
      const body = await response.json().catch(() => ({ state: "failed" }));
      if (generation !== xiaohongshuGeneration.current) return;
      setXiaohongshuAuth(response.ok ? body : xiaohongshuStartFailure(response.status, body.error));
    } catch { if (generation === xiaohongshuGeneration.current) setXiaohongshuAuth(xiaohongshuStatusUnavailable); }
    finally { if (generation === xiaohongshuGeneration.current) setXiaohongshuLoading(false); }
  }

  async function restoreProject(project: ArchivedProject) {
    if (taskMutationId) return;
    setTaskMutationId(project.id); setNavigationNotice("");
    try {
      const response = await runtimeFetch(`/api/v1/archived-projects/${project.id}/restore`, { method: "POST", credentials: "include" });
      if (!response.ok) { setNavigationNotice("项目恢复失败，请稍后重试。"); return; }
      const restored: WorkspaceProject = await response.json();
      setProjects((all) => [...all, restored]);
      setArchivedProjects((all) => all.filter((item) => item.id !== project.id));
      setArchivedTasks((all) => all.map((task) => task.projectId === project.id ? { ...task, projectArchived: false } : task));
    } catch { setNavigationNotice("项目恢复失败，请稍后重试。"); }
    finally { setTaskMutationId(null); }
  }

  async function restoreTask(task: ArchivedTask) {
    if (taskMutationId || task.projectArchived) return;
    setTaskMutationId(task.id); setNavigationNotice("");
    try {
      const response = await runtimeFetch(`/api/v1/archived-tasks/${task.id}/restore`, { method: "POST", credentials: "include" });
      if (!response.ok) { setNavigationNotice(response.status === 409 ? "请先恢复任务所属项目。" : "任务恢复失败，请稍后重试。"); return; }
      const restored: WorkspaceTask = await response.json();
      setProjects((all) => all.map((project) => project.id === restored.projectId ? { ...project, tasks: [...project.tasks, restored] } : project));
      setArchivedTasks((all) => all.filter((item) => item.id !== task.id));
      void refreshWorkspaceStorageSummary();
      setCollapsedProjects((current) => { const next = new Set(current); next.delete(restored.projectId); return next; });
    } catch { setNavigationNotice("任务恢复失败，请稍后重试。"); }
    finally { setTaskMutationId(null); }
  }

  async function deleteArchivedProject(project: ArchivedProject) {
    if (taskMutationId || !window.confirm(`永久删除归档项目“${project.name}”及其中全部文件？此操作无法撤销。`)) return;
    setTaskMutationId(project.id); setNavigationNotice("");
    try {
      const response = await runtimeFetch(`/api/v1/archived-projects/${project.id}`, {
        method: "DELETE", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ confirmed: true }),
      });
      if (!response.ok) { setNavigationNotice("项目删除失败，请稍后重试。"); return; }
      setArchivedProjects((all) => all.filter((item) => item.id !== project.id));
      setArchivedTasks((all) => all.filter((task) => task.projectId !== project.id));
      void refreshWorkspaceStorageSummary();
    } catch { setNavigationNotice("项目删除失败，请稍后重试。"); }
    finally { setTaskMutationId(null); }
  }

  async function deleteArchivedTask(task: ArchivedTask) {
    if (taskMutationId || !window.confirm(`永久删除归档任务“${task.name}”及其全部文件？此操作无法撤销。`)) return;
    setTaskMutationId(task.id); setNavigationNotice("");
    try {
      const response = await runtimeFetch(`/api/v1/archived-tasks/${task.id}`, {
        method: "DELETE", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ confirmed: true }),
      });
      if (!response.ok) { setNavigationNotice("任务删除失败，请稍后重试。"); return; }
      setArchivedTasks((all) => all.filter((item) => item.id !== task.id));
      void refreshWorkspaceStorageSummary();
    } catch { setNavigationNotice("任务删除失败，请稍后重试。"); }
    finally { setTaskMutationId(null); }
  }

  function beginNameEdit(kind: NameEdit["kind"], id: string, value: string) {
    cancelNameEditRef.current = false;
    setNameEdit({ kind, id, value });
    requestAnimationFrame(() => nameInputRef.current?.focus());
  }

  async function saveNameEdit() {
    if (!nameEdit) return;
    const edit = nameEdit; const value = edit.value.trim();
    if (!value) { setNameEdit(null); return; }
    const path = edit.kind === "project" ? `/api/v1/projects/${edit.id}` : `/api/v1/tasks/${edit.id}`;
    try {
      const response = await runtimeFetch(path, { method: "PATCH", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ name: value }) });
      if (!response.ok) throw new Error("rename failed");
      if (edit.kind === "project") setProjects((all) => all.map((project) => project.id === edit.id ? { ...project, name: value } : project));
      else {
        setProjects((all) => all.map((project) => ({ ...project, tasks: project.tasks.map((task) => task.id === edit.id ? { ...task, name: value } : task) })));
        setSelectedTask((task) => task?.id === edit.id ? { ...task, name: value } : task);
      }
      setNameEdit(null); setNavigationNotice("");
    } catch { setNavigationNotice("名称修改失败，请稍后重试。"); }
  }

  async function copyRenderedMessage(event: ReactMouseEvent<HTMLButtonElement>, message: Message, index: number) {
    const article = event.currentTarget.closest("article");
    if (!article) return;
    let text = "";
    if (message.role === "user") text = message.text;
    else {
      const timeline = article.querySelector(".process-timeline");
      if (timeline) text = Array.from(timeline.querySelectorAll<HTMLElement>(".process-step")).filter((step) => step.classList.contains("answer") || (step instanceof HTMLDetailsElement && step.open)).map((step) => step.innerText.trim()).filter(Boolean).join("\n\n");
      else text = article.querySelector<HTMLElement>(".markdown")?.innerText || message.text;
    }
    const ok = await copyTextToClipboard(text.trim());
    if (ok) {
      setCopyFailedMessage((current) => current === index ? null : current);
      setCopiedMessage(index);
      window.setTimeout(() => setCopiedMessage((current) => current === index ? null : current), 1400);
    } else {
      setCopiedMessage((current) => current === index ? null : current);
      setCopyFailedMessage(index);
      window.setTimeout(() => setCopyFailedMessage((current) => current === index ? null : current), 2200);
    }
  }

  function applyLlmSettingsResponse(next: SystemLLMSettings | null) {
    setLlmSettings(next);
    if (!next) return;
    setLlmProviderDraft(next.provider || "deepseek");
    setLlmBaseUrlDraft(next.baseUrl || "https://api.deepseek.com/v1");
    setLlmModelIdDraft(next.modelId || "deepseek-flash");
    setLlmModelsDraft(Array.isArray(next.models) && next.models.length > 0 ? next.models.join(", ") : (next.modelId || "deepseek-flash"));
    setLlmApiKeyDraft("");
  }

  async function enterAuthenticatedWorkspace(data: {
    isAdmin?: boolean;
    displayName?: string;
    username?: string;
    fileBrowserEnabled?: boolean;
    asrEnabled?: boolean;
  }) {
    setIsAdmin(data.isAdmin === true);
    setName(data.displayName || "同事");
    setUsername(data.username || "");
    setFileBrowserEnabled(data.fileBrowserEnabled === true);
    setAsrEnabled(data.asrEnabled === true);
    let preflightLlm: SystemLLMSettings | null = null;
    try {
      const llmResponse = await authenticatedFetch("/api/v1/settings/llm", { credentials: "include", cache: "no-store" });
      if (llmResponse.ok) {
        preflightLlm = await llmResponse.json() as SystemLLMSettings;
        applyLlmSettingsResponse(preflightLlm);
      }
    } catch { /* Fall back to initializeRuntime and let initial control data load LLM settings. */ }
    if (preflightLlm && preflightLlm.configured === false) {
      setHistoryLoading(false);
      return;
    }
    setRuntimeStatus({ state: "creating", progress: 5 });
    await initializeRuntime();
  }

  async function recheckOnboardingLLM() {
    if (llmSaving) return;
    setLlmSaving(true);
    setLlmError("");
    try {
      const llmResponse = await authenticatedFetch("/api/v1/settings/llm", { credentials: "include", cache: "no-store" });
      if (!llmResponse.ok) throw new Error("暂时无法读取模型配置状态，请稍后重试。");
      const next = await llmResponse.json() as SystemLLMSettings;
      applyLlmSettingsResponse(next);
      if (next.configured && !workspaceLoaded && !runtimeStatus) {
        await initializeRuntime();
      }
    } catch (reason) {
      setLlmError(reason instanceof Error ? reason.message : "暂时无法读取模型配置状态，请稍后重试。");
    } finally {
      setLlmSaving(false);
    }
  }

  function handleLlmProviderChange(nextProvider: string) {
    const prevDefaults: Record<string, { baseUrl: string; modelId: string; models: string }> = {
      deepseek: { baseUrl: "https://api.deepseek.com/v1", modelId: "deepseek-flash", models: "deepseek-flash" },
      litellm: { baseUrl: "", modelId: "deepseek-flash", models: "deepseek-flash" },
      "openai-compatible": { baseUrl: "", modelId: "deepseek-chat", models: "deepseek-chat" },
    };
    const prevDefault = prevDefaults[llmProviderDraft] || prevDefaults.deepseek;
    const targetDefault = prevDefaults[nextProvider] || prevDefaults.deepseek;
    setLlmProviderDraft(nextProvider);
    if (!llmBaseUrlDraft.trim() || llmBaseUrlDraft.trim() === prevDefault.baseUrl) {
      setLlmBaseUrlDraft(targetDefault.baseUrl);
    }
    if (!llmModelIdDraft.trim() || llmModelIdDraft.trim() === prevDefault.modelId) {
      setLlmModelIdDraft(targetDefault.modelId);
    }
    if (!llmModelsDraft.trim() || llmModelsDraft.trim() === prevDefault.models) {
      setLlmModelsDraft(targetDefault.models);
    }
  }

  async function saveSystemLLM(event: FormEvent) {
    event.preventDefault();
    if (llmSaving) return;
    setLlmSaving(true);
    setLlmNotice("");
    setLlmError("");
    try {
      const models = llmModelsDraft.split(",").map((item) => item.trim()).filter(Boolean);
      const response = await authenticatedFetch("/api/v1/settings/llm", {
        method: "PUT",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          provider: llmProviderDraft,
          baseUrl: llmBaseUrlDraft.trim(),
          modelId: llmModelIdDraft.trim(),
          models,
          apiKey: llmApiKeyDraft.trim(),
        }),
      });
      const body = await response.json().catch(() => ({})) as SystemLLMSettings & { error?: string; runtimeSynced?: boolean };
      if (!response.ok) {
        const messageMap: Record<string, string> = {
          admin_required: "仅管理员可修改平台 LLM API 配置。",
          managed_by_litellm_proxy: "当前部署由 LiteLLM Admin Gateway 统一托管。",
          litellm_sync_failed: "同步模型配置到 LiteLLM 网关失败，请确认 LiteLLM 已就绪且参数有效。",
          api_key_required: "请输入有效的 API Key。",
          invalid_api_key: "API Key 格式无效（至少 8 个字符）。",
          private_endpoint_not_allowed: "当前环境禁止配置内网或本机私有模型地址。",
          invalid_base_url: "请输入有效的 http:// 或 https:// API Endpoint。",
          invalid_model_id: "请输入有效的模型 ID。",
          unsupported_llm_provider: "不支持的模型服务商。",
        };
        throw new Error(messageMap[body.error || ""] || "保存 LLM 配置失败，请检查参数后重试。");
      }
      applyLlmSettingsResponse(body);
      setLlmSetupSkipped(false);
      setLlmNotice(body.runtimeSynced === false ? "LLM 配置已保存到后端；将在启动或运行任务时自动同步。" : "LLM API 配置已保存并生效。");
      if (!workspaceLoaded && !runtimeStatus) {
        await initializeRuntime();
        return;
      }
      initialControlDataRef.current = null;
      const [catalogResponse, agentResponse] = await Promise.all([
        authenticatedFetch("/api/v1/models/catalog", { credentials: "include" }).catch(() => null),
        authenticatedFetch("/api/v1/settings/agent", { credentials: "include" }).catch(() => null),
      ]);
      if (catalogResponse?.ok) {
        const catalog = await catalogResponse.json().catch(() => null) as { models?: CatalogPlatformModel[] } | null;
        if (catalog && Array.isArray(catalog.models)) setPlatformModels(catalog.models);
      }
      if (agentResponse?.ok) {
        const agent = await agentResponse.json().catch(() => null) as { modelId?: string } | null;
        if (agent?.modelId) {
          setAgentModel(agent.modelId);
          setAgentModelDraft(agent.modelId);
        }
      }
    } catch (reason) {
      setLlmError(reason instanceof Error ? reason.message : "保存失败，请稍后重试。");
    } finally {
      setLlmSaving(false);
    }
  }

  async function saveModel(event: FormEvent) {
    event.preventDefault(); setError("");
    const provider = llmSettings?.provider === "deepseek" || llmSettings?.provider === "litellm" ? llmSettings.provider : "litellm";
    const defaultModelId = llmSettings?.modelId || platformModels[0]?.id || "deepseek-flash";
    const response = await authenticatedFetch("/api/v1/settings/model", { method: "PUT", credentials: "include", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ provider, modelId: defaultModelId }) });
    if (!response.ok) { const body = await response.json().catch(() => ({})); throw new Error(body.error === "runtime_busy" ? "Agent 正在运行，请稍后再初始化" : "默认模型初始化失败"); }
    setModelReady(true);
  }

  async function initializeRuntime(resetWorkspaceBootstrap = true) {
    const version = ++runtimeInitializationVersionRef.current;
    runtimePollFailuresRef.current = 0;
    if (resetWorkspaceBootstrap) {
      workspaceBootstrapStartedRef.current = false;
      setWorkspaceLoaded(false);
      const initialControlData = fetchInitialControlData();
      void initialControlData.catch(() => undefined);
      initialControlDataRef.current = initialControlData;
    }
    setRuntimeStatus({ state: "creating", progress: 5 });
    try {
      const response = await authenticatedFetch("/api/v1/runtime/initialize", { method: "POST", credentials: "include" });
      const body = response.ok ? await response.json() : await response.json().catch(() => ({}));
      if (version !== runtimeInitializationVersionRef.current) return;
      if (!response.ok) {
        const detail = typeof body.message === "string" ? body.message : "Agent 运行环境启动失败，请稍后重试。";
        const message = detail + (typeof body.traceId === "string" && /^[a-f0-9]{32}$/.test(body.traceId) ? `（排查编号：${body.traceId}）` : "");
        setRuntimeStatus({ state: "failed", progress: 0, message });
        throw new Error(message);
      }
      setRuntimeStatus(body);
    } catch (reason) {
      if (version !== runtimeInitializationVersionRef.current) return;
      throw reason;
    }
  }

  async function reportRuntimeInitialization(outcome: "ready" | "degraded" | "failed") {
    await authenticatedFetch("/api/v1/runtime/initialization/complete", {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ outcome }),
    }).catch(() => undefined);
  }

  async function recoverRuntime(initialStatus: RuntimeGateStatus) {
    if (runtimeRecoveryPromiseRef.current) return runtimeRecoveryPromiseRef.current;
    const recovery = (async () => {
      setRuntimeRecoveryActive(true);
      setRuntimeStatus({
        state: initialStatus.state || "idle",
        progress: Number.isFinite(initialStatus.progress) ? initialStatus.progress : 0,
      });
      try {
        await initializeRuntime(false);
        const deadline = Date.now() + 5 * 60 * 1000;
        let failures = 0;
        while (Date.now() < deadline) {
          await new Promise((resolve) => window.setTimeout(resolve, 1000));
          const response = await authenticatedFetch("/api/v1/runtime/status", { credentials: "include" });
          if (!response.ok) {
            failures += 1;
            if (failures >= 3) throw new Error("运行环境状态暂时不可用");
            continue;
          }
          failures = 0;
          const status = await response.json() as RuntimeStatus;
          setRuntimeStatus(status);
          if (status.state === "ready") return;
          if (status.state === "failed") throw new Error("运行环境重新加载失败");
        }
        throw new Error("运行环境重新加载超时");
      } catch (reason) {
        setRuntimeStatus((previous) => ({ state: "failed", progress: 0, message: previous?.message || (reason instanceof Error ? reason.message : "运行环境重新加载失败") }));
        throw reason;
      } finally {
        setRuntimeRecoveryActive(false);
      }
    })();
    runtimeRecoveryPromiseRef.current = recovery;
    try {
      await recovery;
    } finally {
      if (runtimeRecoveryPromiseRef.current === recovery) runtimeRecoveryPromiseRef.current = null;
    }
  }

  function releaseVoiceCapture() {
    voiceProcessorRef.current?.disconnect();
    voiceSourceRef.current?.disconnect();
    voiceStreamRef.current?.getTracks().forEach((track) => track.stop());
    void voiceContextRef.current?.close();
    voiceProcessorRef.current = null;
    voiceSourceRef.current = null;
    voiceStreamRef.current = null;
    voiceContextRef.current = null;
    if (voiceTimerRef.current !== null) window.clearInterval(voiceTimerRef.current);
    if (voiceLimitTimerRef.current !== null) window.clearTimeout(voiceLimitTimerRef.current);
    voiceTimerRef.current = null;
    voiceLimitTimerRef.current = null;
  }

  function cleanupVoiceInput(closeSocket = true) {
    releaseVoiceCapture();
    const socket = voiceSocketRef.current;
    voiceSocketRef.current = null;
    if (closeSocket && socket && socket.readyState < WebSocket.CLOSING) socket.close();
  }

  function updateVoiceDraft(text: string) {
    const transcript = text.trim();
    if (!transcript) return;
    voiceLatestTranscriptRef.current = transcript;
    const next = appendVoiceText(voiceBaseInputRef.current, transcript);
    inputHistoryIndexRef.current = -1;
    inputHistoryDraftRef.current = next;
    setInput(next);
  }

  function finishVoiceTranscript(text: string) {
    const transcript = text.trim();
    if (transcript) updateVoiceDraft(transcript);
    cleanupVoiceInput();
    voiceStateRef.current = "idle";
    setVoiceState("idle");
    setVoiceElapsed(0);
    voiceLevelRef.current = 0;
    setVoiceWaveform(emptyVoiceWaveform());
    requestAnimationFrame(() => {
      inputRef.current?.focus();
      const length = inputRef.current?.value.length || 0;
      inputRef.current?.setSelectionRange(length, length);
    });
  }

  function handleVoiceFailure(message: string) {
    voiceCompletedRef.current = true;
    cleanupVoiceInput();
    voiceStateRef.current = "idle";
    setVoiceState("idle");
    setVoiceElapsed(0);
    voiceLevelRef.current = 0;
    setVoiceWaveform(emptyVoiceWaveform());
    setError(message);
    requestAnimationFrame(() => inputRef.current?.focus());
  }

  async function startVoiceInput() {
    if (!asrEnabled || voiceStateRef.current !== "idle" || historyLoading || !selectedTask) return;
    setError("");
    voiceStateRef.current = "starting";
    setVoiceState("starting");
    setVoiceElapsed(0);
    voiceLevelRef.current = 0;
    voiceLevelUpdatedAtRef.current = 0;
    setVoiceWaveform(emptyVoiceWaveform());
    voiceCompletedRef.current = false;
    voiceBaseInputRef.current = input;
    voiceLatestTranscriptRef.current = "";
    try {
      if (!window.isSecureContext) {
        throw new Error("麦克风语音输入需要 HTTPS 安全连接，请使用手机测试地址重新打开");
      }
      if (!navigator.mediaDevices?.getUserMedia || typeof AudioContext === "undefined") {
        throw new Error("当前浏览器不支持麦克风语音输入");
      }
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true },
      });
      voiceStreamRef.current = stream;
      const context = new AudioContext();
      voiceContextRef.current = context;
      await context.resume();
      const source = context.createMediaStreamSource(stream);
      const processor = context.createScriptProcessor(4096, 1, 1);
      const silentGain = context.createGain();
      silentGain.gain.value = 0;
      source.connect(processor);
      processor.connect(silentGain);
      silentGain.connect(context.destination);
      voiceSourceRef.current = source;
      voiceProcessorRef.current = processor;

      const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
      const socket = new WebSocket(`${protocol}//${window.location.host}/api/v1/asr/stream`);
      voiceSocketRef.current = socket;
      socket.binaryType = "arraybuffer";
      processor.onaudioprocess = (event) => {
        if (socket.readyState !== WebSocket.OPEN) return;
        const samples = event.inputBuffer.getChannelData(0);
        const smoothedLevel = calculateVoiceLevel(samples, voiceLevelRef.current);
        voiceLevelRef.current = smoothedLevel;
        const now = performance.now();
        if (now - voiceLevelUpdatedAtRef.current >= 50) {
          voiceLevelUpdatedAtRef.current = now;
          setVoiceWaveform((levels) => appendVoiceLevel(levels, smoothedLevel, voiceWaveformSize));
        }
        socket.send(samples.slice().buffer);
      };
      socket.addEventListener("open", () => {
        socket.send(JSON.stringify({ type: "start", sampleRate: context.sampleRate }));
      });
      socket.addEventListener("message", (event) => {
        let message: VoiceEvent;
        try {
          message = JSON.parse(String(event.data)) as VoiceEvent;
        } catch {
          handleVoiceFailure("语音识别返回了无效数据");
          return;
        }
        if (message.type === "listening") {
          voiceStateRef.current = "listening";
          setVoiceState("listening");
          const maxDuration = Number.isFinite(message.maxDurationSeconds)
            ? Math.min(1800, Math.max(60, Math.floor(message.maxDurationSeconds || 300)))
            : 300;
          const startedAt = Date.now();
          voiceTimerRef.current = window.setInterval(() => setVoiceElapsed(Math.min(maxDuration, Math.floor((Date.now() - startedAt) / 1000))), 250);
          voiceLimitTimerRef.current = window.setTimeout(() => stopVoiceInput(), maxDuration * 1000);
        } else if (message.type === "partial") {
          const transcript = message.fullText || message.text || "";
          updateVoiceDraft(transcript);
        } else if (message.type === "final") {
          voiceCompletedRef.current = true;
          finishVoiceTranscript(message.fullText || message.text || voiceLatestTranscriptRef.current);
        } else if (message.type === "error") {
          handleVoiceFailure(message.message || "语音识别失败，请重试");
        }
      });
      socket.addEventListener("error", () => {
        if (!voiceCompletedRef.current) handleVoiceFailure("无法连接语音识别服务");
      });
      socket.addEventListener("close", () => {
        if (!voiceCompletedRef.current && voiceSocketRef.current === socket) handleVoiceFailure("语音识别连接已断开，请重试");
      });
    } catch (reason) {
      const permissionDenied = reason instanceof DOMException && ["NotAllowedError", "SecurityError"].includes(reason.name);
      handleVoiceFailure(permissionDenied ? "麦克风权限未开启，请在浏览器设置中允许访问" : reason instanceof Error ? reason.message : "麦克风启动失败");
    }
  }

  function stopVoiceInput() {
    if (voiceStateRef.current !== "listening") return;
    voiceStateRef.current = "transcribing";
    setVoiceState("transcribing");
    releaseVoiceCapture();
    const socket = voiceSocketRef.current;
    if (!socket || socket.readyState !== WebSocket.OPEN) {
      handleVoiceFailure("语音识别连接已断开，请重试");
      return;
    }
    socket.send(JSON.stringify({ type: "stop" }));
  }

  async function runtimeFetch(input: RequestInfo | URL, init?: RequestInit) {
    const response = await authenticatedFetch(input, init);
    if (response.status !== 425) return response;
    const status = await response.json().catch(() => ({ state: "idle", progress: 0 })) as RuntimeGateStatus;
    if (status.error && status.error !== "runtime_initializing") return response;
    await recoverRuntime(status);
    if (init?.signal?.aborted) throw new DOMException("The operation was aborted.", "AbortError");
    return authenticatedFetch(input, init);
  }

  async function logout() {
    setAccountMenuOpen(false);
    setError("");
    abortControllersRef.current.forEach((controller) => controller.abort());
    try {
      const response = await authenticatedFetch("/api/v1/auth/logout", { method: "POST", credentials: "include" });
      if (!response.ok) throw new Error("logout_failed");
      const result = await response.json() as { redirectUrl?: string };
      window.location.assign(result.redirectUrl || "/");
    } catch {
      setError("退出登录失败，请稍后重试");
    }
  }

  function updateTaskDraftAttachments(taskId: string, update: (current: ComposerAttachment[]) => ComposerAttachment[]) {
    const current = taskDraftAttachmentsRef.current;
    const next = { ...current, [taskId]: update(current[taskId] || []) };
    taskDraftAttachmentsRef.current = next;
    setTaskDraftAttachments(next);
  }

  function discardPromptAttachments(task: WorkspaceTask, attachments: ComposerAttachment[]) {
    for (const attachment of attachments) {
      if (attachment.localUrl.startsWith("blob:")) URL.revokeObjectURL(attachment.localUrl);
      if (attachment.status === "ready" && !attachment.persisted) {
        void runtimeFetch(`/api/v1/tasks/${task.id}/attachments/${attachment.id}`, { method: "DELETE", credentials: "include" });
      }
    }
  }

  function restoreQueueDraft(taskId: string, draft: QueueDraft<ComposerAttachment>) {
    if (selectedTaskIdRef.current !== taskId || !inputRef.current || inputRef.current.value ||
        taskDraftAttachmentsRef.current[taskId]?.length) return false;
    updateTaskDraftAttachments(taskId, () => draft.attachments);
    setInput(draft.text);
    return true;
  }

  function queueCallbacks(task: WorkspaceTask) {
    return {
      detach(draft: QueueDraft<ComposerAttachment>) {
        const ids = draft.attachments.map(item => item.id);
        updateTaskDraftAttachments(task.id, current => consumeSubmittedAttachments({ [task.id]: current }, task.id, ids)[task.id]);
        inputHistoryIndexRef.current = -1;
        inputHistoryDraftRef.current = "";
        pendingSubmitFocusTaskRef.current = null;
        setInput("");
        setEditingLatest(false);
        setGoalMode(false);
        setMentionDismissed(true);
        setError("");
        inputRef.current?.focus();
      },
      accepted(receipt: { id: string }, draft?: QueueDraft<ComposerAttachment>) {
        for (const file of draft?.attachments || []) if (file.localUrl.startsWith("blob:")) URL.revokeObjectURL(file.localUrl);
        if (queueUsernameRef.current !== username) return;
        const known = knownQueueRunIdsRef.current.get(task.id) || new Set<string>();
        known.add(receipt.id);
        knownQueueRunIdsRef.current.set(task.id, known);
        setQueuesAwaitingSnapshot(current => current.has(task.id) ? current : new Set(current).add(task.id));
        if (selectedTaskIdRef.current === task.id) void loadAndAttachQueuedPrompt(task);
      },
      rejected(code: string, draft: QueueDraft<ComposerAttachment>, id: string) {
        if (queueUsernameRef.current !== username) return;
        const reasons: Record<string, string> = {
          task_queue_full: "当前任务最多等待 10 条请求，请先取消一条后再添加。",
          task_not_busy: "当前任务已经空闲。如需执行，请重新点击发送。",
          queue_submission_unsupported: "当前服务版本暂不支持确认入队，草稿已保留。刷新前请先复制原文并保留附件。",
          idempotency_key_conflict: "原编号已有其他内容，请核对等待队列和当前草稿。",
          task_not_found: "当前任务不可访问，请检查任务权限。",
        };
        const reason = reasons[code] || (isAttachmentFailureReason(code) ? attachmentFailureMessage(code) : "这条请求未能加入等待队列。");
        if (selectedTaskIdRef.current === task.id && ["task_not_busy", "task_queue_full", "idempotency_key_conflict"].includes(code)) {
          void loadAndAttachQueuedPrompt(task);
        }
        if (restoreQueueDraft(task.id, draft)) { setError(reason); return; }
        const key = JSON.stringify([username, task.id]);
        setRejectedQueueDrafts(current => ({ ...current, [key]: [...(current[key] || []), { id, reason, draft }] }));
      },
    };
  }

  function queueTaskPrompt(task: WorkspaceTask, text: string, attachments: ComposerAttachment[], retry = false) {
    const scope = { username, taskId: task.id };
    const callbacks = queueCallbacks(task);
    if (retry && queueSubmissions.current(scope)?.draft) return queueSubmissions.retry(scope, undefined, callbacks);
    if (!text.trim() && attachments.length === 0) return;
    const error = attachmentBudgetError(attachments, effectiveAttachmentPolicy(attachmentCapabilities[task.id]));
    if (error) { setError(error); return; }
    const draft = { text, attachments };
    return retry ? queueSubmissions.retry(scope, draft, callbacks) : queueSubmissions.start(scope, draft, callbacks);
  }

  async function restoreAttachmentPrompt(task: WorkspaceTask, item: RecoverableAttachmentPrompt) {
    if ((taskDraftAttachmentsRef.current[task.id] || []).length || input.trim()) return;
    try {
      const attachments = await Promise.all(item.attachmentIds.map(async id => {
        const response = await runtimeFetch(`/api/v1/tasks/${task.id}/attachments/${id}?metadata=1`, { credentials: "include" });
        if (!response.ok) throw new Error("附件暂时无法读取，请稍后恢复；原请求仍保留。");
        const file = await response.json() as ImageAttachment;
        return { ...file, localUrl: file.url, status: "ready" as const };
      }));
      // Re-check after asynchronous reads; never overwrite a newly typed draft.
      if ((taskDraftAttachmentsRef.current[task.id] || []).length || selectedTaskIdRef.current !== task.id || inputRef.current?.value.trim()) return;
      updateTaskDraftAttachments(task.id, () => attachments);
      if (selectedTaskIdRef.current === task.id) { setInput(current => current || item.message); setAttachmentPolicyRetry(value => value + 1); }
      await deleteTaskQueuedPrompt(task, item.id);
    } catch (error) { if (selectedTaskIdRef.current === task.id) setError((error as Error).message); }
  }

  async function loadAndAttachQueuedPrompt(task: WorkspaceTask) {
    const previous = queueSnapshotsRef.current.get(task.id);
    const version = (previous?.version || 0) + 1;
    queueSnapshotsRef.current.set(task.id, { version, busy: previous?.busy });
    try {
      const response = await authenticatedFetch(`/api/v1/tasks/${task.id}/queue`, { credentials: "include" });
      if (!response.ok) return false;
      const snapshot = await response.json() as TaskQueueSnapshot;
      const latest = queueSnapshotsRef.current.get(task.id);
      if (!Array.isArray(snapshot.items)) return false;
      if (latest && latest.version !== version) return latest.busy ?? snapshot.items.some(item => item.source === "manual" || item.source === "background_wakeup");
      return applyTaskQueueSnapshot(task, snapshot);
    } catch {
      return false;
    }
  }

  async function applyTaskQueueSnapshot(task: WorkspaceTask, body: TaskQueueSnapshot) {
    setRecoverableAttachmentPrompts(current => ({ ...current, [task.id]: Array.isArray(body.recoverableAttachments) ? body.recoverableAttachments : [] }));
    const allItems = Array.isArray(body.items) ? body.items : [];
    const rawItems = allItems.filter((item) => item.source === "manual");
    const rawWakeupItems = allItems.filter((item) => item.source === "background_wakeup");
    const trackedItems = [...rawItems, ...rawWakeupItems];
    const hasBackgroundWatch = rawWakeupItems.length > 0 || Number(body.pendingWakeupTimers || 0) > 0 || Boolean(body.backgroundActive);
    setTaskBackgroundWatch((current) => current[task.id] === hasBackgroundWatch ? current : { ...current, [task.id]: hasBackgroundWatch });
    const version = (queueSnapshotsRef.current.get(task.id)?.version || 0) + 1;
    queueSnapshotsRef.current.set(task.id, { version, busy: trackedItems.length > 0 });
    setQueuesAwaitingSnapshot(current => {
      if (!current.has(task.id)) return current;
      const next = new Set(current);
      next.delete(task.id);
      return next;
    });
    const activeIDs = new Set(trackedItems.map((item) => item.id));
    const known = knownQueueRunIdsRef.current.get(task.id) || new Set<string>();
    const finishedKnown = [...known].filter((id) => !activeIDs.has(id) && !completedQueueRunIdsRef.current.has(id) && !steeringQueueRunIdsRef.current.has(id));
    for (const item of trackedItems) known.add(item.id);
    for (const id of finishedKnown) known.delete(id);
    knownQueueRunIdsRef.current.set(task.id, known);
    const items = rawItems
      .filter((item) => !completedQueueRunIdsRef.current.has(item.id))
      .map((item) => ({ ...item, text: item.text || item.message || "" } as QueuedPrompt));
    const wakeupItems = rawWakeupItems
      .filter((item) => !completedQueueRunIdsRef.current.has(item.id))
      .map((item) => ({ ...item, text: item.text || item.message || "" } as QueuedPrompt));
    setTaskPromptQueues((current) => ({ ...current, [task.id]: items }));
    if (finishedKnown.length > 0 && !abortControllersRef.current.has(task.id)) {
      await refreshTaskRunHistory(task, advanceTaskRecovery(task.id));
    }
    if (abortControllersRef.current.has(task.id)) return items.length > 0 || wakeupItems.length > 0;
    const runningItem = (items[0]?.status === "running" ? items[0] : undefined)
      || wakeupItems.find((item) => item.status === "running");
    if (!runningItem) return items.length > 0 || wakeupItems.length > 0;
    await attachQueuedTaskRun(task, runningItem, []);
    return true;
  }

  async function watchTaskTurnQueue(task: WorkspaceTask, signal: AbortSignal) {
    let reconnects = 0;
    while (!signal.aborted) {
      try {
        const response = await authenticatedFetch(`/api/v1/tasks/${task.id}/queue/events`, { credentials: "include", signal });
        if (response.status >= 500) throw new Error("queue_stream_unavailable");
        if (!response.ok || !response.body) return;
        reconnects = 0;
        const reader = response.body.getReader();
        const decoder = new TextDecoder();
        let buffer = "";
        while (!signal.aborted) {
          const { value, done } = await reader.read();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });
          const frames = buffer.split("\n\n");
          buffer = frames.pop() || "";
          for (const frame of frames) {
            const eventType = frame.split("\n").find((line) => line.startsWith("event:"))?.slice(6).trim();
            if (eventType !== "snapshot") continue;
            const raw = frame.split("\n").filter((line) => line.startsWith("data:")).map((line) => line.slice(5).trim()).join("\n");
            if (raw && !signal.aborted) {
              const snapshot = JSON.parse(raw) as TaskQueueSnapshot;
              if (!Array.isArray(snapshot.items)) throw new Error("invalid_queue_snapshot");
              await applyTaskQueueSnapshot(task, snapshot);
            }
          }
        }
      } catch (reason) {
        if ((reason as Error).name === "AbortError" || signal.aborted) return;
      }
      if (signal.aborted) return;
      reconnects += 1;
      await new Promise<void>((resolve) => {
        const timer = window.setTimeout(resolve, Math.min(10000, 500 * 2 ** Math.min(reconnects, 5)));
        signal.addEventListener("abort", () => { window.clearTimeout(timer); resolve(); }, { once: true });
      });
    }
  }

  async function attachQueuedTaskRun(task: WorkspaceTask, queued: QueuedPrompt, attachments: ComposerAttachment[]) {
    if (abortControllersRef.current.has(task.id) || attachedQueueRunIds.has(queued.id)) return;
    const recoveryVersion = advanceTaskRecovery(task.id);
    const submittedAt = queued.queuedAt || new Date().toISOString();
    const submittedAttachments = attachments.map(({ id, name, mimeType, width, height, size, url }) => ({ id, name, mimeType, width, height, size, url }));
    const userMessage: Message = { id: `${queued.id}:user`, role: "user", kind: "agent", text: queued.text, attachments: submittedAttachments, createdAt: submittedAt, engine: task.engine, actorUsername: task.shared ? username : undefined };
    const assistantMessage: Message = { id: `${queued.id}:assistant`, role: "assistant", kind: "agent", text: "", createdAt: submittedAt, engine: task.engine };
    updateTaskMessages(task.id, (current) => [...current, userMessage, assistantMessage]);
    setRunningTaskIds((current) => new Set(current).add(task.id));
    setAttachedQueueRunIds((current) => new Set(current).add(queued.id));
    const controller = new AbortController();
    abortControllersRef.current.set(task.id, controller);
    try {
      await consumeTaskRun(task, controller, (after, signal) => runtimeFetch(`/api/v1/tasks/${task.id}/active-run/events?runId=${encodeURIComponent(queued.id)}&after=${after}`, { credentials: "include", signal }), true);
    } catch (reason) {
      if ((reason as Error).name !== "AbortError" && isTaskRecoveryCurrent(task.id, recoveryVersion) && selectedTaskIdRef.current === task.id) setError((reason as Error).message);
    } finally {
      completedQueueRunIdsRef.current.add(queued.id);
      knownQueueRunIdsRef.current.get(task.id)?.delete(queued.id);
      setTaskPromptQueues((current) => {
        const items = current[task.id];
        if (!items || !items.some((item) => item.id === queued.id)) return current;
        return { ...current, [task.id]: items.filter((item) => item.id !== queued.id) };
      });
      setAttachedQueueRunIds((current) => { const next = new Set(current); next.delete(queued.id); return next; });
      if (abortControllersRef.current.get(task.id) === controller) {
        updateTaskMessages(task.id, (all) => finishProcess(all, new Date().toISOString()));
        setRunningTaskIds((current) => { const next = new Set(current); next.delete(task.id); return next; });
        setStoppingTaskIds((current) => { const next = new Set(current); next.delete(task.id); return next; });
        abortControllersRef.current.delete(task.id);
      }
      await refreshTaskRunHistory(task, recoveryVersion);
      if (selectedTaskIdRef.current === task.id) {
        void loadAndAttachQueuedPrompt(task);
      }
    }
  }

  async function deleteTaskQueuedPrompt(task: WorkspaceTask, promptId: string) {
    const response = await authenticatedFetch(`/api/v1/tasks/${task.id}/queue/${promptId}`, { method: "DELETE", credentials: "include" });
    if (!response.ok) {
      setError("该请求已经开始执行或无法取消。");
      return;
    }
    knownQueueRunIdsRef.current.get(task.id)?.delete(promptId);
    setRecoverableAttachmentPrompts(current => ({ ...current, [task.id]: (current[task.id] || []).filter(item => item.id !== promptId) }));
    void loadAndAttachQueuedPrompt(task);
    setTaskPromptQueues((current) => ({ ...current, [task.id]: (current[task.id] || []).filter((item) => item.id !== promptId) }));
  }

  async function steerTaskQueuedPrompt(task: WorkspaceTask, queued: QueuedPrompt) {
    if (!["waiting", "steering"].includes(queued.status) || queueActionIds.has(queued.id)) return;
    steeringQueueRunIdsRef.current.add(queued.id);
    updateTaskMessages(task.id, (current) => appendTurnGuidance(current, {
      id: queued.id,
      message: queued.text,
      actorUsername: queued.actorUsername || "",
      createdAt: queued.queuedAt,
    }, task.engine, task.id, true));
    setQueueActionIds((current) => new Set(current).add(queued.id));
    try {
      const response = await runtimeFetch(`/api/v1/tasks/${task.id}/queue/${queued.id}/steer`, { method: "POST", credentials: "include" });
      const body = await response.json().catch(() => ({})) as { error?: string };
      if (!response.ok) {
        updateTaskMessages(task.id, (current) => removePendingTurnGuidance(current, queued.id));
        setError(body.error === "task_not_running"
          ? "当前 Turn 已经结束，该请求仍保留在等待队列中。"
          : body.error === "steer_turn_changed"
            ? "原 Turn 已经结束，引导结果无法继续确认；可删除该等待项。"
          : body.error === "queue_item_not_waiting"
            ? "该请求已经开始执行或不再等待。"
            : "引导失败，请稍后重试。");
        return;
      }
      updateTaskMessages(task.id, (current) => appendTurnGuidance(current, {
        id: queued.id,
        message: queued.text,
        actorUsername: queued.actorUsername || "",
        createdAt: queued.queuedAt,
      }, task.engine, task.id));
      knownQueueRunIdsRef.current.get(task.id)?.delete(queued.id);
      setTaskPromptQueues((current) => ({ ...current, [task.id]: (current[task.id] || []).filter((item) => item.id !== queued.id) }));
      setError("");
    } catch {
      updateTaskMessages(task.id, (current) => removePendingTurnGuidance(current, queued.id));
      setError("引导失败，请稍后重试。");
    } finally {
      steeringQueueRunIdsRef.current.delete(queued.id);
      setQueueActionIds((current) => { const next = new Set(current); next.delete(queued.id); return next; });
    }
  }

  async function persistTaskQueueOrder(task: WorkspaceTask, ids: string[], previous: QueuedPrompt[]) {
    const response = await authenticatedFetch(`/api/v1/tasks/${task.id}/queue/order`, {
      method: "PUT",
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ids }),
    });
    if (response.ok) return;
    setTaskPromptQueues((current) => ({ ...current, [task.id]: previous }));
    setError(response.status === 403 ? "共享任务中只能调整自己提交的等待请求。" : "等待队列已经变化，请重新拖动排序。");
    void loadAndAttachQueuedPrompt(task);
  }

  function reorderTaskQueuedPrompt(task: WorkspaceTask, draggedID: string, targetID: string, after: boolean) {
    const previous = taskPromptQueues[task.id] || [];
    const waiting = previous.filter((item) => item.source === "manual" && item.status === "waiting" && (!task.sharedAsCollaborator || item.actorUsername === username));
    const dragged = waiting.find((item) => item.id === draggedID);
    if (!dragged || draggedID === targetID) return;
    const ordered = waiting.filter((item) => item.id !== draggedID);
    const targetIndex = ordered.findIndex((item) => item.id === targetID);
    if (targetIndex < 0) return;
    ordered.splice(targetIndex + (after ? 1 : 0), 0, dragged);
    const waitingByID = new Map(ordered.map((item) => [item.id, item]));
    let cursor = 0;
    const next = previous.map((item) => waitingByID.has(item.id) ? ordered[cursor++] : item);
    setTaskPromptQueues((current) => ({ ...current, [task.id]: next }));
    void persistTaskQueueOrder(task, ordered.map((item) => item.id), previous);
  }

  function queueDragOver(event: ReactDragEvent<HTMLLIElement>, queued: QueuedPrompt) {
    if (!draggingQueuedPromptId || queued.status !== "waiting" || draggingQueuedPromptId === queued.id) return;
    event.preventDefault();
    event.dataTransfer.dropEffect = "move";
  }

  function queueDrop(event: ReactDragEvent<HTMLLIElement>, task: WorkspaceTask, queued: QueuedPrompt) {
    event.preventDefault();
    const draggedID = draggingQueuedPromptId || event.dataTransfer.getData("text/plain");
    const bounds = event.currentTarget.getBoundingClientRect();
    reorderTaskQueuedPrompt(task, draggedID, queued.id, event.clientY >= bounds.top + bounds.height / 2);
    setDraggingQueuedPromptId(null);
  }

  function queueHandleKeyDown(event: ReactKeyboardEvent<HTMLButtonElement>, task: WorkspaceTask, queued: QueuedPrompt) {
    if (!["ArrowUp", "ArrowDown"].includes(event.key)) return;
    const waiting = (taskPromptQueues[task.id] || []).filter((item) => item.source === "manual" && item.status === "waiting" && (!task.sharedAsCollaborator || item.actorUsername === username));
    const index = waiting.findIndex((item) => item.id === queued.id);
    const target = waiting[index + (event.key === "ArrowUp" ? -1 : 1)];
    if (!target) return;
    event.preventDefault();
    reorderTaskQueuedPrompt(task, queued.id, target.id, event.key === "ArrowDown");
  }

  function clearGoalRun(taskId: string, queueId: string) {
    goalRunsRef.current.delete(queueId);
    if (activeGoalIdsRef.current.get(taskId) === queueId) activeGoalIdsRef.current.delete(taskId);
  }

  async function evaluateGoal(task: WorkspaceTask, goal: GoalRun, answer: string): Promise<GoalStatus> {
    const response = await authenticatedFetch(`/api/v1/tasks/${task.id}/goal/evaluate`, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ id: goal.id, goal: goal.text, answer, attempt: goal.attempt }),
    });
    const body = await response.json().catch(() => ({}));
    if (!response.ok || body.id !== goal.id || body.attempt !== goal.attempt || !["continue", "complete", "blocked"].includes(body.status)) {
      throw new Error("goal_evaluation_failed");
    }
    return body.status as GoalStatus;
  }

  async function finishGoalRun(task: WorkspaceTask, queueId: string, answer: string) {
    const goal = goalRunsRef.current.get(queueId);
    if (!goal) return;
    clearGoalRun(task.id, queueId);
    let status: GoalStatus;
    try {
      status = await evaluateGoal(task, goal, answer);
    } catch {
      if (selectedTaskIdRef.current === task.id) setError("目标状态判断暂时不可用，已停止自动继续。Agent 本轮结果不受影响。");
      return;
    }
    if (status !== "continue") return;
    if (goal.attempt >= maximumGoalAttempts) {
      if (selectedTaskIdRef.current === task.id) setError(`目标已连续执行 ${maximumGoalAttempts} 轮，为避免失控消耗已停止。请检查结果后重新创建目标。`);
      return;
    }
    await runPrompt(goal.text, task, false, [], true, { ...goal, attempt: goal.attempt + 1 });
  }

  async function uploadPastedImage(task: WorkspaceTask, attachment: ComposerAttachment, signal: AbortSignal) {
    if (!attachment.file || signal.aborted) return;
    const temporaryId = attachment.id;
    const setUploadProgress = (progress: number | null, stage: "uploading" | "verifying" = "uploading") => {
      updateTaskDraftAttachments(task.id, current => current.map(item => item.id === temporaryId ? { ...item, status: "uploading", error: "", progress, stage } : item));
    };
    setUploadProgress(0, "uploading");
    const uploadHeaders: Record<string, string> = attachment.uploadPolicy && attachment.uploadPolicy.version >= 2 ? { "X-TuGantry-Attachment-Policy": "2" } : {};
    const sendOnce = () => {
      const form = new FormData();
      form.append("file", attachment.file as File, attachment.name);
      return uploadAttachmentWithProgress({
        url: `/api/v1/tasks/${task.id}/attachments`,
        formData: form,
        headers: uploadHeaders,
        signal,
        onProgress: percent => setUploadProgress(percent, "uploading"),
        onVerifying: () => setUploadProgress(100, "verifying"),
      });
    };
    try {
      let response = await sendOnce();
      if (response.status === 401) {
        handleUnauthorizedResponse(typeof response.body?.error === "string" ? response.body.error : undefined);
        return;
      }
      if (response.status === 425) {
        const status = (response.body || { state: "idle", progress: 0 }) as unknown as RuntimeGateStatus;
        if (!status.error || status.error === "runtime_initializing") {
          await recoverRuntime(status);
          if (signal.aborted) return;
          setUploadProgress(0, "uploading");
          response = await sendOnce();
          if (response.status === 401) {
            handleUnauthorizedResponse(typeof response.body?.error === "string" ? response.body.error : undefined);
            return;
          }
        }
      }
      const body = response.body || {};
      if (response.policyHeader === "1") {
        attachmentPolicySequenceRef.current[task.id] = (attachmentPolicySequenceRef.current[task.id] || 0) + 1;
        setAttachmentCapabilities(current => ({ ...current, [task.id]: { state: "failed", policy: legacyAttachmentPolicy } }));
      }
      if (!response.ok) throw new Error(attachmentFailureMessage(String(body.reason || body.error || ""), body.details as Record<string, unknown> | undefined));
      const current = taskDraftAttachmentsRef.current[task.id] || [];
      if (!current.some(item => item.id === temporaryId)) {
        // The user removed this unfinished upload. The Backend protects any
        // references that may meanwhile have reached a message or queue.
        void runtimeFetch(`/api/v1/tasks/${task.id}/attachments/${String(body.id || "")}`, { method: "DELETE", credentials: "include" });
        return;
      }
      updateTaskDraftAttachments(task.id, items => items.map(item => item.id === temporaryId ? { ...(body as unknown as ImageAttachment), localUrl: attachment.localUrl, notice: item.notice, status: "ready", progress: 100, stage: undefined } : item));
    } catch (reason) {
      if (signal.aborted) return;
      updateTaskDraftAttachments(task.id, current => current.map(item => item.id === temporaryId ? { ...item, status: "failed", error: (reason as Error).message, progress: null, stage: undefined } : item));
    }
  }

  function scheduleAttachmentUpload(task: WorkspaceTask, attachment: ComposerAttachment) {
    uploadQueueRef.current?.add(attachment.id, signal => uploadPastedImage(task, attachment, signal));
  }

  async function prepareAndUploadImage(task: WorkspaceTask, placeholder: ComposerAttachment, policy: AttachmentPolicy) {
    const file = placeholder.file;
    if (!file) return;
    const controller = new AbortController();
    imagePreprocessControllersRef.current.set(placeholder.id, controller);
    try {
      const currentBefore = taskDraftAttachmentsRef.current[task.id] || [];
      if (!currentBefore.some(item => item.id === placeholder.id)) return;
      const otherCount = currentBefore.filter(item => item.id !== placeholder.id).length;
      const availableSlots = Math.max(0, policy.maxCount - otherCount);
      const result = await preprocessComposerImage(file, {
        maxPixels: policy.imagePixels,
        maxDimension: policy.imageDimension,
        maxImageBytes: policy.imageBytes,
        availableSlots,
      }, controller.signal);
      if (controller.signal.aborted) return;
      const latest = taskDraftAttachmentsRef.current[task.id] || [];
      const idx = latest.findIndex(item => item.id === placeholder.id);
      if (idx === -1) return;

      if (result.outcome === "passthrough") {
        const queued: ComposerAttachment = { ...latest[idx], status: "queued", error: "", uploadPolicy: policy };
        updateTaskDraftAttachments(task.id, items => items.map(item => item.id === placeholder.id ? queued : item));
        scheduleAttachmentUpload(task, queued);
        return;
      }

      if (result.outcome === "rejected") {
        let message = attachmentFailureMessage(result.reason, result.details);
        if (result.requiredSlots && result.requiredSlots > 1 && availableSlots < result.requiredSlots && result.requiredSlots <= policy.maxCount) {
          message += `（自动分段需要 ${result.requiredSlots} 个附件空位，请先移除部分附件后点击重试）`;
        }
        updateTaskDraftAttachments(task.id, items => items.map(item => item.id === placeholder.id ? { ...item, status: "failed", error: message, progress: null, stage: undefined } : item));
        return;
      }

      const generated: ComposerAttachment[] = result.files.map((outFile, index) => {
        const localUrl = URL.createObjectURL(outFile);
        return {
          id: `upload-${createRandomUUID()}`,
          name: outFile.name,
          mimeType: outFile.type || "image/jpeg",
          width: 0,
          height: 0,
          size: outFile.size,
          url: localUrl,
          localUrl,
          status: "queued",
          notice: index === 0 ? result.notice : undefined,
          file: outFile,
          uploadPolicy: policy,
          progress: null,
        };
      });
      const candidate = [...latest.slice(0, idx), ...generated, ...latest.slice(idx + 1)];
      const budgetErr = attachmentBudgetError(candidate, policy);
      if (budgetErr) {
        for (const item of generated) {
          if (item.localUrl.startsWith("blob:")) URL.revokeObjectURL(item.localUrl);
        }
        updateTaskDraftAttachments(task.id, items => items.map(item => item.id === placeholder.id ? { ...item, status: "failed", error: budgetErr, progress: null, stage: undefined } : item));
        return;
      }
      if (placeholder.localUrl.startsWith("blob:")) URL.revokeObjectURL(placeholder.localUrl);
      updateTaskDraftAttachments(task.id, items => {
        const currentIdx = items.findIndex(item => item.id === placeholder.id);
        if (currentIdx === -1) return items;
        return [...items.slice(0, currentIdx), ...generated, ...items.slice(currentIdx + 1)];
      });
      for (const item of generated) scheduleAttachmentUpload(task, item);
    } catch (reason) {
      if (controller.signal.aborted || (reason as { name?: string })?.name === "AbortError") return;
      const fallback: ComposerAttachment = { ...placeholder, status: "queued", error: "", uploadPolicy: policy };
      updateTaskDraftAttachments(task.id, items => items.map(item => item.id === placeholder.id ? fallback : item));
      scheduleAttachmentUpload(task, fallback);
    } finally {
      if (imagePreprocessControllersRef.current.get(placeholder.id) === controller) {
        imagePreprocessControllersRef.current.delete(placeholder.id);
      }
    }
  }

  function retryAttachment(task: WorkspaceTask, attachment: ComposerAttachment) {
    if (!attachment.file) return;
    const notice = attachmentPolicyNotice(attachmentCapabilities[task.id]);
    if (notice?.blocked) { setError(notice.message); return; }
    const policy = effectiveAttachmentPolicy(attachmentCapabilities[task.id]);
    const current = taskDraftAttachmentsRef.current[task.id] || [];
    const error = attachmentBudgetError(current, policy);
    if (error) { updateTaskDraftAttachments(task.id, items => items.map(item => item.id === attachment.id ? { ...item, error } : item)); return; }
    if (isComposerImage(attachment.file)) {
      const preparing: ComposerAttachment = { ...attachment, status: "preparing", error: "", uploadPolicy: policy, progress: null, stage: undefined };
      updateTaskDraftAttachments(task.id, items => items.map(item => item.id === attachment.id ? preparing : item));
      void prepareAndUploadImage(task, preparing, policy);
      return;
    }
    const pending: ComposerAttachment = { ...attachment, status: "queued", error: "", uploadPolicy: policy };
    updateTaskDraftAttachments(task.id, items => items.map(item => item.id === attachment.id ? pending : item));
    scheduleAttachmentUpload(task, pending);
  }

  function pasteImages(event: ReactClipboardEvent<HTMLTextAreaElement>) {
    if (!selectedTask || historyLoading) return;
    const files = Array.from(event.clipboardData.items)
      .filter((item) => item.kind === "file" && item.type.startsWith("image/"))
      .map((item) => item.getAsFile())
      .filter((file): file is File => Boolean(file));
    if (files.length === 0) return;
    event.preventDefault();
    const pastedText = event.clipboardData.getData("text/plain");
    if (pastedText) {
      const start = event.currentTarget.selectionStart;
      const end = event.currentTarget.selectionEnd;
      updateComposerInput(input.slice(0, start) + pastedText + input.slice(end));
    }
    addComposerFiles(files);
  }

  function addComposerFiles(files: File[]) {
    if (!selectedTask || historyLoading || memberChatDraft) return;
    if (attachmentNotice?.blocked) { setError(attachmentNotice.message); return; }
    const task = selectedTask;
    const current = [...(taskDraftAttachmentsRef.current[task.id] || [])];
    const accepted: ComposerAttachment[] = [];
    const rejected: string[] = [];
    for (const file of files) {
      const extensionError = unsupportedAttachmentExtensionError(file, attachmentCapability?.extensions);
      if (extensionError) { rejected.push(`${file.name || "未命名文件"}：${extensionError}`); continue; }
      const reason = attachmentBudgetError([...current, file], composerPolicy);
      if (reason) { rejected.push(`${file.name || "未命名文件"}：${reason}`); continue; }
      const imageFile = isComposerImage(file);
      const localUrl = imageFile ? URL.createObjectURL(file) : "";
      const pending: ComposerAttachment = { id: `upload-${createRandomUUID()}`, name: file.name || "clipboard.png", mimeType: file.type || (imageFile ? "image/jpeg" : ""), width: 0, height: 0, size: file.size, url: localUrl, localUrl, status: imageFile ? "preparing" : "queued", file, uploadPolicy: composerPolicy, progress: null };
      current.push(pending); accepted.push(pending);
    }
    updateTaskDraftAttachments(task.id, () => current);
    setError(rejected.join("；"));
    for (const attachment of accepted) {
      if (attachment.status === "preparing") void prepareAndUploadImage(task, attachment, composerPolicy);
      else scheduleAttachmentUpload(task, attachment);
    }
  }

  function removeDraftAttachment(task: WorkspaceTask, attachment: ComposerAttachment) {
    imagePreprocessControllersRef.current.get(attachment.id)?.abort();
    imagePreprocessControllersRef.current.delete(attachment.id);
    uploadQueueRef.current?.cancel(attachment.id);
    updateTaskDraftAttachments(task.id, (current) => current.filter((item) => item.id !== attachment.id));
    discardPromptAttachments(task, [attachment]);
  }

  async function consumeTaskRun(
    task: WorkspaceTask,
    controller: AbortController,
    connect: (after: number, signal: AbortSignal) => Promise<Response>,
    observing = false,
    recovering?: { runId: string; startedAt: string },
  ): Promise<TaskRunStreamResult> {
    let after = 0; let terminal = false; let reconnects = 0; let resumable = observing;
    let processFolded = false;
    let terminalError: TerminalTaskRunError | null = null;
    let answerText = "";
    let pendingDeltaKind: "text" | "thinking" | "" = "";
    let pendingDeltaText = "";
    let pendingDeltaFrame: number | null = null;
    const cancelScheduledDeltaFlush = () => {
      if (pendingDeltaFrame !== null) {
        if (typeof cancelAnimationFrame === "function") cancelAnimationFrame(pendingDeltaFrame);
        pendingDeltaFrame = null;
      }
    };
    const flushPendingDeltas = () => {
      cancelScheduledDeltaFlush();
      if (!pendingDeltaKind || !pendingDeltaText) {
        pendingDeltaKind = "";
        pendingDeltaText = "";
        return;
      }
      const kind = pendingDeltaKind;
      const delta = pendingDeltaText;
      pendingDeltaKind = "";
      pendingDeltaText = "";
      if (kind === "text") {
        updateTaskMessages(task.id, (all) => appendAnswer(applyModelProgress(all, { type: "text_delta", data: delta }), delta));
      } else {
        updateTaskMessages(task.id, (all) => appendThinking(applyModelProgress(all, { type: "thinking_delta", data: delta }), delta));
      }
    };
    const queuePendingDelta = (kind: "text" | "thinking", delta: string) => {
      if (!delta) return;
      if (pendingDeltaKind && pendingDeltaKind !== kind) flushPendingDeltas();
      pendingDeltaKind = kind;
      pendingDeltaText += delta;
      if (pendingDeltaFrame === null) {
        const frame = requestAnimationFrame(() => {
          pendingDeltaFrame = null;
          flushPendingDeltas();
        });
        pendingDeltaFrame = typeof frame === "number" ? frame : null;
      }
    };
    const waitToReconnect = () => new Promise<void>((resolve, reject) => {
      const aborted = () => { window.clearTimeout(timer); reject(new DOMException("Aborted", "AbortError")); };
      const timer = window.setTimeout(() => {
        controller.signal.removeEventListener("abort", aborted);
        resolve();
      }, Math.min(3000, 250 * 2 ** Math.min(reconnects, 4)));
      controller.signal.addEventListener("abort", aborted, { once: true });
    });
    try {
    while (!terminal) {
      let response: Response;
      try {
        response = await connect(after, controller.signal);
      } catch (reason) {
        if ((reason as Error).name === "AbortError") throw reason;
        const failureMessage = taskRunTransportFailureMessage(resumable, reconnects);
        if (failureMessage) throw new Error(failureMessage);
        reconnects += 1;
        await waitToReconnect();
        continue;
      }
      if (response.status === 401) { setName(null); throw new Error("登录已失效，请重新登录"); }
      if (!response.ok || !response.body) {
        if (resumable && [425, 502, 503, 504].includes(response.status) && reconnects < 20) {
          reconnects += 1;
          await waitToReconnect();
          continue;
        }
        const body = await response.json().catch(() => ({}));
        if (taskRunNeedsHistory(response.status, body.error, observing)) return { status: "history_required", answerText };
        if (isAttachmentFailureReason(body.error)) {
          const rejection = new Error(body.error === "model_image_input_unsupported" ? "当前任务模型不支持图片输入，请使用支持图片的任务。" : attachmentFailureMessage(body.error));
          Object.assign(rejection, { attachmentRejected: true });
          throw rejection;
        }
        throw new Error(body.error === "model_image_input_unsupported" ? "当前任务模型不支持图片输入，请使用支持图片的任务。" : body.error === "shared_codex_unavailable" ? "共享参与者暂时不能运行 Codex 任务，请由任务所有者继续。" : body.error === "task_busy" ? "已有成员正在运行这个任务，请等待当前 Turn 完成。" : "Agent 暂时不可用");
      }
      const reader = response.body.getReader(); const decoder = new TextDecoder(); let buffer = ""; let streamReadFailed = false;
      while (true) {
        let chunk: ReadableStreamReadResult<Uint8Array>;
        try {
          chunk = await reader.read();
        } catch (reason) {
          flushPendingDeltas();
          if ((reason as Error).name === "AbortError") throw reason;
          const failureMessage = taskRunTransportFailureMessage(resumable, reconnects);
          if (failureMessage) throw new Error(failureMessage);
          streamReadFailed = true;
          break;
        }
        const { value, done } = chunk; if (done) { flushPendingDeltas(); break; } buffer += decoder.decode(value, { stream: true });
        const frames = buffer.split("\n\n"); buffer = frames.pop() ?? "";
        for (const frame of frames) {
          const eventType = frame.split("\n").find((x) => x.startsWith("event:"))?.slice(6).trim();
          const eventID = Number(frame.split("\n").find((x) => x.startsWith("id:"))?.slice(3).trim() || 0);
          if (eventID > 0 && eventID <= after) continue;
          const raw = frame.split("\n").filter((x) => x.startsWith("data:" )).map((x) => x.slice(5).trim()).join("\n");
          if (!raw) continue; const data = JSON.parse(raw);
          if (eventType !== "text_delta" && eventType !== "thinking_delta") flushPendingDeltas();
          if (eventType === "status" || eventType === "done" || eventType === "error") updateTaskMessages(task.id, all => applyModelProgress(all, { type: eventType, data }));
          if (eventID > 0) after = eventID;
          if (eventType === "stream_capability" && data?.resumable === true) resumable = true;
          if (isProcessFoldedEvent(eventType, data)) {
            processFolded = true;
            updateTaskMessages(task.id, markProcessFolded);
          }
          if (eventType === "turn_started" && typeof data?.message === "string") {
            const actorUsername = typeof data.actorUsername === "string" ? data.actorUsername : "";
            if (recovering) {
              const inputDigest = await historyInputDigest(data.message).catch(() => "");
              if (controller.signal.aborted) return { status: "history_required", answerText };
              updateTaskMessages(task.id, (all) => beginActiveRunReplay(all, {
                taskId: task.id,
                runId: recovering.runId,
                message: data.message,
                startedAt: recovering.startedAt,
                engine: task.engine,
                actorUsername,
                inputDigest,
              }));
            } else {
              updateTaskMessages(task.id, (all) => updateLastUser(all, (message) => ({ ...message, text: data.message, actorUsername: actorUsername || message.actorUsername })));
            }
          }
          if (eventType === "text_delta") {
            if (typeof data === "string") {
              queuePendingDelta("text", data);
              if (answerText.length < 32000) answerText = (answerText + data).slice(0, 32000);
            }
          }
          if (eventType === "turn_actor" && typeof data?.username === "string") updateTaskMessages(task.id, (all) => updateLastUser(all, (message) => ({ ...message, actorUsername: data.username })));
          if (eventType === "user_guidance") updateTaskMessages(task.id, (all) => appendTurnGuidance(all, data, task.engine, recovering?.runId || task.id));
          if (eventType === "thinking_start") updateTaskMessages(task.id, startThinking);
          if (eventType === "thinking_delta") {
            if (typeof data === "string") queuePendingDelta("thinking", data);
          }
          if (eventType === "thinking_end") updateTaskMessages(task.id, endThinking);
          if (eventType === "tool_start") updateTaskMessages(task.id, (all) => updateTool(applyModelProgress(all, { type: "tool_start" }), data, "running"));
          if (eventType === "tool_update") updateTaskMessages(task.id, (all) => updateTool(all, data));
          if (eventType === "tool_end") updateTaskMessages(task.id, (all) => updateTool(all, data, data?.state === "failed" ? "failed" : "completed"));
          if (eventType === "artifact") updateTaskMessages(task.id, (all) => appendArtifact(all, data));
          if (eventType === "context_compacted") updateTaskMessages(task.id, (all) => applyProcessEvent(all, { type: eventType, data }));
          if (eventType === "context_usage") {
            const parsedUsage = parseContextUsage(data);
            if (parsedUsage) storeTaskContextUsage(task.id, parsedUsage);
          }
          if ((eventType === "done" || eventType === "error") && typeof data?.scmAnswer === "string") {
            answerText = data.scmAnswer;
            updateTaskMessages(task.id, all => applyProcessEvent(all, { type: eventType, data }));
          }
          if (eventType === "done") {
            terminal = true;
            break;
          }
          if (eventType === "error") {
            terminal = true;
            const message = taskRunTerminalErrorMessage(data?.code, data, { shared: Boolean(task.sharedAsCollaborator) });
            if (message) {
              terminalError = new TerminalTaskRunError(message, typeof data?.code === "string" ? data.code : "agent_error");
              if (data?.inputRejected === true && isAttachmentFailureReason(data?.code)) Object.assign(terminalError, { attachmentRejected: true });
            }
            break;
          }
        }
        if (terminal) {
          // The terminal SSE event is the Run result. Do not keep the task in
          // a browser-only running state while a proxy delays the HTTP EOF.
          void reader.cancel().catch(() => undefined);
          break;
        }
      }
      if (streamReadFailed) {
        reconnects += 1;
        await waitToReconnect();
        continue;
      }
      if (!terminal && !resumable) throw new Error("实时连接已中断；当前 Runtime 不支持安全续传，请先检查任务结果，不要直接重复可能产生副作用的请求。");
      if (!terminal) reconnects += 1;
      if (!terminal && reconnects > 20) throw new Error("实时连接多次中断，请稍后重新打开任务查看结果。");
      if (!terminal) await waitToReconnect();
    }
    } finally {
      flushPendingDeltas();
    }
    if (terminalError) throw terminalError;
    return { status: "terminal", answerText, ...(processFolded ? { historyRequired: true } : {}) };
  }

  async function resumeActiveTaskRun(task: WorkspaceTask) {
    if (abortControllersRef.current.has(task.id)) return;
    const probeVersion = taskRecoveryVersionsRef.current.get(task.id) || 0;
    let response: Response;
    try {
      response = await authenticatedFetch(`/api/v1/tasks/${task.id}/active-run`, { credentials: "include" });
    } catch {
      return;
    }
    if (!response.ok) return;
    const active = await response.json().catch(() => ({ active: false })) as ActiveTaskRun;
    if (!isTaskRecoveryCurrent(task.id, probeVersion)) return;
    const hasLocalController = abortControllersRef.current.has(task.id);
    if (shouldClearStaleRunState(active, hasLocalController)) {
      setRunningTaskIds((current) => {
        if (!current.has(task.id)) return current;
        const next = new Set(current); next.delete(task.id); return next;
      });
      setStoppingTaskIds((current) => {
        if (!current.has(task.id)) return current;
        const next = new Set(current); next.delete(task.id); return next;
      });
      return;
    }
    if (!active.active || !active.runId || hasLocalController) return;
    const recoveryVersion = advanceTaskRecovery(task.id);
    if (selectedTaskIdRef.current === task.id) setError("");
    const startedAt = active.startedAt || new Date().toISOString();
    setRunningTaskIds((current) => new Set(current).add(task.id));
    const controller = new AbortController();
    abortControllersRef.current.set(task.id, controller);
    if (goalRunsRef.current.has(active.runId)) activeGoalIdsRef.current.set(task.id, active.runId);
    let answerText = "";
    let completed = false;
    try {
      const result = await consumeTaskRun(task, controller, (after, signal) => runtimeFetch(`/api/v1/tasks/${task.id}/active-run/events?runId=${encodeURIComponent(active.runId || "")}&after=${after}`, { credentials: "include", signal }), true, { runId: active.runId, startedAt });
      answerText = result.answerText;
      completed = result.status === "terminal";
    } catch (reason) {
      if ((reason as Error).name !== "AbortError" && isTaskRecoveryCurrent(task.id, recoveryVersion) && selectedTaskIdRef.current === task.id) setError((reason as Error).message);
    } finally {
      if (abortControllersRef.current.get(task.id) === controller) {
        updateTaskMessages(task.id, (all) => finishProcess(all, new Date().toISOString()));
        setRunningTaskIds((current) => { const next = new Set(current); next.delete(task.id); return next; });
        setStoppingTaskIds((current) => { const next = new Set(current); next.delete(task.id); return next; });
        abortControllersRef.current.delete(task.id);
      }
      await refreshTaskRunHistory(task, recoveryVersion);
      if (completed && isTaskRecoveryCurrent(task.id, recoveryVersion)) await finishGoalRun(task, active.runId, answerText);
      else clearGoalRun(task.id, active.runId);
    }
  }

  async function runPrompt(prompt: string, task: WorkspaceTask | null, replaceLatest = false, attachments: ComposerAttachment[] = [], preserveComposer = false, goal?: GoalRun) {
    if ((!prompt && attachments.length === 0) || !task || abortControllersRef.current.has(task.id) || (selectedTask?.id === task.id && historyLoading)) return;
    const attachmentError = attachmentBudgetError(attachments, effectiveAttachmentPolicy(attachmentCapabilities[task.id]));
    if (attachmentError) { setError(attachmentError); return; }
    const recoveryVersion = advanceTaskRecovery(task.id);
    if (selectedTaskIdRef.current === task.id) {
      conversationAutoFollowRef.current = true;
      requestAnimationFrame(scrollConversationToBottom);
    }
    if (!preserveComposer) {
      inputHistoryIndexRef.current = -1; inputHistoryDraftRef.current = "";
    }
    const previousMessages = taskMessages[task.id] || [];
    const submittedAt = new Date().toISOString();
    setCompletedTaskIds((current) => {
      if (!current.has(task.id)) return current;
      const next = new Set(current); next.delete(task.id); return next;
    });
    const submittedText = prompt || "请分析这些附件。";
    const submittedAttachments = attachments.map(({ id, name, mimeType, width, height, size, url }) => ({ id, name, mimeType, width, height, size, url }));
    if (!preserveComposer) {
      setInput(""); setEditingLatest(false);
      if (goal) setGoalMode(false);
    }
    if (selectedTaskIdRef.current === task.id) setError("");
    // Move uploaded images from the composer to the optimistic user message
    // before Runtime warm-up or response headers can delay the streaming POST.
    updateTaskDraftAttachments(task.id, (current) => consumeSubmittedAttachments({ [task.id]: current }, task.id, attachments.map((attachment) => attachment.id))[task.id]);
    setRunningTaskIds((current) => new Set(current).add(task.id));
    const userMessage: Message = { id: `${task.id}:${submittedAt}:user`, role: "user", kind: "agent", text: submittedText, attachments: submittedAttachments, createdAt: submittedAt, engine: task.engine, actorUsername: task.shared ? username : undefined };
    const assistantMessage: Message = { id: `${task.id}:${submittedAt}:assistant`, role: "assistant", kind: "agent", text: "", createdAt: submittedAt, engine: task.engine };
    updateTaskMessages(task.id, (current) => replaceLatest ? [...current.slice(0, -2), userMessage, assistantMessage] : [...current, userMessage, assistantMessage]);
    for (const attachment of attachments) if (attachment.localUrl.startsWith("blob:")) URL.revokeObjectURL(attachment.localUrl);
    const controller = new AbortController(); abortControllersRef.current.set(task.id, controller);
    const runId = createRandomHexId();
    if (goal) {
      goalRunsRef.current.set(runId, goal);
      activeGoalIdsRef.current.set(task.id, runId);
    }
    let answerText = "";
    let completed = false;
    let historyRequired = false;
    try {
      const result = await consumeTaskRun(task, controller, (after, signal) => runtimeFetch("/api/v1/chat/stream", {
        method: "POST", credentials: "include", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ message: submittedText, taskId: task.id, replaceLatest, attachmentIds: attachments.map((attachment) => attachment.id), runId, after }),
        signal,
      }));
      answerText = result.answerText;
      completed = result.status === "terminal";
      historyRequired = result.status === "history_required" || result.historyRequired === true;
    } catch (e) {
      if ((e as Error & { attachmentRejected?: boolean }).attachmentRejected) {
        updateTaskDraftAttachments(task.id, current => [...attachments.filter(item => !current.some(existing => existing.id === item.id)).map(item => ({ ...item, localUrl: item.url })), ...current]);
        updateTaskMessages(task.id, previousMessages);
        if (selectedTaskIdRef.current === task.id) { setInput(current => current || prompt); setEditingLatest(replaceLatest); }
      } else {
        updateTaskMessages(task.id, (current) => current.filter((message) => !(
          message.id === assistantMessage.id
          && !message.text
          && !(message.process && message.process.length > 0)
          && !(message.attachments && message.attachments.length > 0)
        )));
      }
      if ((e as Error).name !== "AbortError" && isTaskRecoveryCurrent(task.id, recoveryVersion) && selectedTaskIdRef.current === task.id) setError((e as Error).message);
    }
    finally {
      if (abortControllersRef.current.get(task.id) === controller) {
        updateTaskMessages(task.id, (all) => finishProcess(all, new Date().toISOString()));
        setRunningTaskIds((current) => { const next = new Set(current); next.delete(task.id); return next; });
        setStoppingTaskIds((current) => { const next = new Set(current); next.delete(task.id); return next; });
        abortControllersRef.current.delete(task.id);
      }
      if (task.shared) {
        setUpdatedSharedTaskIds((current) => new Set(current).add(task.id));
      } else if (completed) {
        setCompletedTaskIds((current) => new Set(current).add(task.id));
      }
      if (historyRequired) await refreshTaskRunHistory(task, recoveryVersion);
      const queuedFollowUp = await loadAndAttachQueuedPrompt(task);
      if (completed && goal && queuedFollowUp && isTaskRecoveryCurrent(task.id, recoveryVersion)) {
        clearGoalRun(task.id, runId);
        if (selectedTaskIdRef.current === task.id) setError("已有等待请求，目标自动续轮已停止；等待请求会继续执行。");
      } else if (completed && isTaskRecoveryCurrent(task.id, recoveryVersion)) await finishGoalRun(task, runId, answerText);
      else clearGoalRun(task.id, runId);
    }
  }

  async function stopTaskRun(task: WorkspaceTask) {
    const activeGoalID = activeGoalIdsRef.current.get(task.id);
    if (activeGoalID) {
      clearGoalRun(task.id, activeGoalID);
    }
    setStoppingTaskIds((current) => new Set(current).add(task.id));
    try {
      const response = await runtimeFetch(`/api/v1/tasks/${task.id}/abort`, { method: "POST", credentials: "include" });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) throw new Error("task_abort_failed");
      if (body.state === "finished") {
        abortControllersRef.current.get(task.id)?.abort();
        abortControllersRef.current.delete(task.id);
        setRunningTaskIds((current) => { const next = new Set(current); next.delete(task.id); return next; });
        setStoppingTaskIds((current) => { const next = new Set(current); next.delete(task.id); return next; });
        if (selectedTaskIdRef.current === task.id) {
          setError("");
          await selectTask(task, runtimeEngine, true);
        }
      }
    } catch {
      setStoppingTaskIds((current) => { const next = new Set(current); next.delete(task.id); return next; });
      if (selectedTaskIdRef.current === task.id) setError("停止请求未能确认，请稍后检查任务状态。");
    }
  }

  async function sendMemberMessage(message: string, task: WorkspaceTask) {
    if (!message || !task.shared || historyLoading) return;
    conversationAutoFollowRef.current = true;
    inputHistoryIndexRef.current = -1;
    inputHistoryDraftRef.current = "";
    setInput("");
    setMentionDismissed(true);
    setError("");
    try {
      const response = await runtimeFetch(`/api/v1/tasks/${task.id}/member-messages`, {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ message }),
      });
      const body = await response.json().catch(() => ({}));
      if (!response.ok) {
        throw new Error(body.error === "member_message_target_not_found"
          ? "被引用的用户已不在当前共享任务中，请重新输入 @ 选择。"
          : body.error === "task_not_shared"
            ? "该任务已解除共享，成员消息未发送。"
            : "成员消息发送失败，请稍后重试。");
      }
      const [saved] = replayHistory([body as HistoryTurn]);
      if (saved) updateTaskMessages(task.id, (current) => [...current, saved]);
      requestAnimationFrame(scrollConversationToBottom);
    } catch (reason) {
      setInput(message);
      setError((reason as Error).message);
    }
  }

  async function submit(event: FormEvent) {
    event.preventDefault(); const prompt = input.trim();
    if (selectedTask && queueSubmissions.blocked({ username, taskId: selectedTask.id })) return;
    if (!prompt && draftAttachments.length === 0) return;
    if (draftAttachments.length > 0 && attachmentNotice?.blocked) { setError(attachmentNotice.message); return; }
    if (selectedTask?.shared && prompt.startsWith("@")) {
      if (draftAttachments.length > 0) {
        setError("成员聊天暂不支持图片，请先移除图片或改为发送给 Agent。");
        return;
      }
      pendingSubmitFocusTaskRef.current = selectedTask.id;
      setGoalMode(false);
      await sendMemberMessage(prompt, selectedTask);
      return;
    }
    if (attachmentsUploading || attachmentsFailed) {
      setError(attachmentsUploading ? "图片仍在上传，请稍候。" : "有图片上传失败，请移除后重新粘贴。");
      return;
    }
    if (selectedTask) pendingSubmitFocusTaskRef.current = selectedTask.id;
    if (selectedTask && editingLatest && (runningTaskIds.has(selectedTask.id) || abortControllersRef.current.has(selectedTask.id))) {
      setError("当前任务仍在运行，结束后才能编辑并重新执行上一条输入。");
      return;
    }
    if (selectedTask && editingLatest && !selectedTask.shared) {
      await runPrompt(prompt, selectedTask, true, draftAttachments);
      return;
    }
    if (selectedTask && (runningTaskIds.has(selectedTask.id) || abortControllersRef.current.has(selectedTask.id) || (taskPromptQueues[selectedTask.id] || []).some((item) => item.source === "manual"))) {
      await queueTaskPrompt(selectedTask, input, draftAttachments);
      return;
    }
    if (selectedTask) {
      const goalText = prompt || "请分析这些附件。";
      const goal = goalMode ? { id: createRandomHexId(), text: goalText, attempt: 1 } : undefined;
      await runPrompt(prompt, selectedTask, false, draftAttachments, false, goal);
    }
  }

  const messageActionsRef = useRef({
    selectedTask,
    runPrompt,
    setProcessItemExpanded,
    runtimeFetch,
    historyAccessDenied,
    reportHistoryRead,
    appendHistoryContent,
    loadHistoryDetail,
    copyRenderedMessage,
    updateTaskDraftAttachments,
  });
  messageActionsRef.current = {
    selectedTask,
    runPrompt,
    setProcessItemExpanded,
    runtimeFetch,
    historyAccessDenied,
    reportHistoryRead,
    appendHistoryContent,
    loadHistoryDetail,
    copyRenderedMessage,
    updateTaskDraftAttachments,
  };
  const handleProcessItemExpanded = useCallback((taskId: string, itemKey: string, expanded: boolean) => {
    messageActionsRef.current.setProcessItemExpanded(taskId, itemKey, expanded);
  }, []);
  const stableRuntimeFetch = useCallback<typeof fetch>((input, init) => (
    messageActionsRef.current.runtimeFetch(input, init)
  ), []);
  const handleHistoryAccessDenied = useCallback((taskId: string, failure: HistoryReadError) => {
    messageActionsRef.current.historyAccessDenied(taskId, failure);
  }, []);
  const handleHistoryReadState = useCallback((taskId: string, id: symbol, state: HistoryReadState | null) => {
    messageActionsRef.current.reportHistoryRead(taskId, id, state);
  }, []);
  const handleAppendHistoryContent = useCallback((taskId: string, turnId: string, piece: HistoryTurn, cursor: string) => {
    messageActionsRef.current.appendHistoryContent(taskId, turnId, piece, cursor);
  }, []);
  const handleLoadHistoryDetail = useCallback((turn: HistoryTurn) => {
    const task = messageActionsRef.current.selectedTask;
    if (task) void messageActionsRef.current.loadHistoryDetail(task, turn);
  }, []);
  const handleCopyMessage = useCallback((event: ReactMouseEvent<HTMLButtonElement>, message: Message, index: number) => {
    void messageActionsRef.current.copyRenderedMessage(event, message, index);
  }, []);
  const handleEditMessage = useCallback((message: Message) => {
    setEditingLatest(true);
    setInput(message.text);
    const task = messageActionsRef.current.selectedTask;
    if (task) {
      messageActionsRef.current.updateTaskDraftAttachments(task.id, () => (message.attachments || []).map((attachment) => ({
        ...attachment,
        localUrl: attachment.url,
        status: "ready",
        persisted: true,
      })));
    }
    requestAnimationFrame(() => {
      inputRef.current?.focus();
      inputRef.current?.setSelectionRange(message.text.length, message.text.length);
    });
  }, []);
  const selectedExpandedItems = selectedTask ? expandedProcessItems[selectedTask.id] || EMPTY_EXPANDED_ITEMS : EMPTY_EXPANDED_ITEMS;
  const selectedTaskId = selectedTask?.id || "";
  const selectedTaskShared = Boolean(selectedTask?.shared);
  const selectedTaskCollaborator = Boolean(selectedTask?.sharedAsCollaborator);
  const selectedTaskOwner = selectedTask?.ownerUsername || username;
  const historyDetailBusy = Boolean(historyDetailLoading);

  const mentionQuery = leadingMentionQuery(input);
  const normalizedMentionQuery = mentionQuery?.toLowerCase() || "";
  const mentionOptions = [
    { username: "所有人", displayName: "所有共享成员", role: "all" },
    ...mentionParticipants,
  ].filter((participant, index) => index === 0 || !normalizedMentionQuery ||
    participant.username.toLowerCase().includes(normalizedMentionQuery) ||
    participant.displayName.toLowerCase().includes(normalizedMentionQuery));
  const mentionMenuVisible = Boolean(selectedTask?.shared && mentionQuery !== null && !mentionDismissed && mentionOptions.length > 0);
  const activeMentionSelection = Math.min(mentionSelection, Math.max(0, mentionOptions.length - 1));
  const memberChatDraft = Boolean(selectedTask?.shared && input.trim().startsWith("@"));

  if (!name) {
    if (authMode === "builtin") {
      return <main className="shell"><section className="welcome"><img className="mark" src={brand.logoSrc} width={58} height={58} alt={brand.name} /><p className="eyebrow">{brand.eyebrow}</p><h1>{authNeedsSetup ? `初始化 ${brand.name} 管理员` : brand.tagline}</h1><p className="lede">{authNeedsSetup ? "首次部署请创建管理员账号，创建后将自动登录工作空间。" : "使用团队账号登录，进入独立的 Agent 工作空间。"}</p><form className="provider-auth-card builtin-auth-form" onSubmit={submitBuiltinAuth}><label htmlFor="builtin-auth-username">用户名</label><input id="builtin-auth-username" value={authUsername} onChange={(e) => setAuthUsername(e.target.value)} placeholder={authNeedsSetup ? "例如 admin" : "请输入用户名"} autoComplete="username" maxLength={64} required />{authNeedsSetup && <><label htmlFor="builtin-auth-display">显示名称（可选）</label><input id="builtin-auth-display" value={authDisplayName} onChange={(e) => setAuthDisplayName(e.target.value)} placeholder="Administrator" maxLength={80} /></>}<label htmlFor="builtin-auth-password">密码</label><input id="builtin-auth-password" type="password" value={authPassword} onChange={(e) => setAuthPassword(e.target.value)} placeholder={authNeedsSetup ? "至少 8 位密码" : "请输入密码"} autoComplete={authNeedsSetup ? "new-password" : "current-password"} minLength={authNeedsSetup ? 8 : 1} required />{error && <p className="error">{error}</p>}<button type="submit" disabled={authSubmitting}>{authSubmitting ? "处理中…" : authNeedsSetup ? "创建管理员并登录" : "登录"}</button></form></section></main>;
    }
    return <main className="shell"><section className="welcome"><img className="mark" src={brand.logoSrc} width={58} height={58} alt={brand.name} /><p className="eyebrow">{brand.eyebrow}</p><h1>{brand.tagline}</h1><p className="lede">登录后，每位成员将使用独立的 Agent 工作空间。</p>{error && <p className="error">{error}</p>}<a className="primary" href={authMode === "dev" ? `/api/v1/auth/login?as=${localDevUser}` : "/api/v1/auth/login"}>立即登录</a></section></main>;
  }

  if (llmSettings && llmSettings.configured === false && !llmSetupSkipped) {
    return (
      <main className="shell">
        <section className="welcome model-setup llm-onboarding">
          <img className="mark" src={brand.logoSrc} width={58} height={58} alt={brand.name} />
          <p className="eyebrow">{`${brand.name} · FIRST-RUN SETUP`}</p>
          <h1>配置模型 API Key</h1>
          <p className="lede">默认接入 DeepSeek Flash 模型，仅需填写 API Key 即可启动工作台。凭据会加密保存在受控后端数据库中，不会进入工作区或前端源码。</p>
          {llmSettings.canConfigure ? (
            <form id="llm-onboarding-form" onSubmit={(event) => { void saveSystemLLM(event); }}>
              <div className="llm-field-group">
                <label htmlFor="onboarding-llm-provider">模型服务商</label>
                <LlmProviderSelect
                  id="onboarding-llm-provider"
                  value={llmProviderDraft}
                  disabled={llmSaving}
                  onChange={handleLlmProviderChange}
                />
              </div>
              <label htmlFor="onboarding-llm-api-key">
                API Key
                <input
                  id="onboarding-llm-api-key"
                  type="password"
                  placeholder="请输入 sk-..."
                  value={llmApiKeyDraft}
                  onChange={(event) => setLlmApiKeyDraft(event.target.value)}
                  autoComplete="off"
                  disabled={llmSaving}
                  required
                />
              </label>
              {(llmProviderDraft === "litellm" || llmProviderDraft === "openai-compatible") && (
                <label htmlFor="onboarding-llm-base-url">
                  API Base URL
                  <input
                    id="onboarding-llm-base-url"
                    type="url"
                    placeholder={llmProviderDraft === "litellm" ? "https://litellm.example.com/v1" : "http://localhost:11434/v1"}
                    value={llmBaseUrlDraft}
                    onChange={(event) => setLlmBaseUrlDraft(event.target.value)}
                    disabled={llmSaving}
                    required
                  />
                </label>
              )}
              <details className="llm-onboarding-advanced">
                <summary>{`高级参数（默认 ${llmModelIdDraft || "deepseek-flash"}）`}</summary>
                <div className="llm-onboarding-advanced-fields">
                  {llmProviderDraft !== "litellm" && llmProviderDraft !== "openai-compatible" && (
                    <label htmlFor="onboarding-llm-base-url">
                      API Base URL
                      <input
                        id="onboarding-llm-base-url"
                        type="url"
                        placeholder="https://api.deepseek.com/v1"
                        value={llmBaseUrlDraft}
                        onChange={(event) => setLlmBaseUrlDraft(event.target.value)}
                        disabled={llmSaving}
                      />
                    </label>
                  )}
                  <label htmlFor="onboarding-llm-model-id">
                    默认模型 ID
                    <input
                      id="onboarding-llm-model-id"
                      type="text"
                      placeholder="deepseek-flash"
                      value={llmModelIdDraft}
                      onChange={(event) => setLlmModelIdDraft(event.target.value)}
                      disabled={llmSaving}
                    />
                  </label>
                  <label htmlFor="onboarding-llm-models">
                    可选模型列表（逗号分隔）
                    <input
                      id="onboarding-llm-models"
                      type="text"
                      placeholder="deepseek-flash"
                      value={llmModelsDraft}
                      onChange={(event) => setLlmModelsDraft(event.target.value)}
                      disabled={llmSaving}
                    />
                  </label>
                </div>
              </details>
              <p className="llm-onboarding-hint">可在 platform.deepseek.com 获取 API Key；配置完成后也可随时在左侧「设置」中修改。</p>
              {llmError && <p className="error" role="alert">{llmError}</p>}
              {llmNotice && <p className="settings-notice" role="status">{llmNotice}</p>}
              <div className="llm-onboarding-actions">
                {llmSettings.runtimeMode === "echo" && (
                  <button
                    type="button"
                    className="llm-secondary-button"
                    disabled={llmSaving}
                    onClick={() => {
                      setLlmSetupSkipped(true);
                      setLlmError("");
                      if (!workspaceLoaded && !runtimeStatus) {
                        void initializeRuntime().catch((reason) => {
                          setError(reason instanceof Error ? reason.message : "运行环境启动失败，请重试。");
                        });
                      }
                    }}
                  >
                    暂不配置，进入本地演示模式
                  </button>
                )}
                <button type="submit" disabled={llmSaving || !llmApiKeyDraft.trim()}>
                  {llmSaving ? "正在保存并启用…" : "保存并开始使用"}
                </button>
              </div>
            </form>
          ) : (
            <div className="llm-onboarding-actions">
              <p className="error" role="alert">当前工作空间尚未配置平台 LLM API Key，请联系管理员在「设置」中完成配置。</p>
              {llmError && <p className="error" role="alert">{llmError}</p>}
              <button type="button" className="llm-secondary-button" disabled={llmSaving} onClick={() => { void recheckOnboardingLLM(); }}>
                {llmSaving ? "正在检查…" : "重新检查配置"}
              </button>
              {llmSettings.runtimeMode === "echo" && (
                <button
                  type="button"
                  className="llm-secondary-button"
                  onClick={() => {
                    setLlmSetupSkipped(true);
                    if (!workspaceLoaded && !runtimeStatus) {
                      void initializeRuntime().catch((reason) => {
                        setError(reason instanceof Error ? reason.message : "运行环境启动失败，请重试。");
                      });
                    }
                  }}
                >
                  进入本地演示模式
                </button>
              )}
            </div>
          )}
        </section>
      </main>
    );
  }

  if (runtimeStatus && (runtimeStatus.state !== "ready" || runtimeRecoveryActive)) {
    const progress = Math.max(0, Math.min(100, runtimeStatus.progress));
    const stageIndex = runtimeStageOrder.indexOf(runtimeStatus.state);
    const storageRecoveryActive = ["archived", "storage_restoring", "storage_verifying"].includes(runtimeStatus.state);
    return <main className="shell"><section className="welcome runtime-initialization" aria-live="polite"><img className="mark" src={brand.logoSrc} width={58} height={58} alt={brand.name} /><p className="eyebrow">{`${brand.eyebrow} · RUNTIME`}</p><h1>{runtimeStatus.state === "failed" ? "启动没有完成" : storageRecoveryActive ? "正在恢复个人工作空间" : runtimeRecoveryActive ? "正在重新加载 Agent 运行环境" : "正在初始化 Agent 运行环境"}</h1><p className="lede">{runtimeStatus.message || runtimeStageText[runtimeStatus.state]}</p><div className="runtime-progress" role="progressbar" aria-label="Agent 运行环境初始化进度" aria-valuemin={0} aria-valuemax={100} aria-valuenow={progress}><span style={{ width: `${progress}%` }} /></div><small>{stageIndex >= 0 ? `阶段 ${stageIndex + 1}/${runtimeStageOrder.length} · ` : ""}{progress}%</small>{runtimeStatus.state === "failed" && !runtimeRecoveryActive && <button type="button" onClick={() => { initializeRuntime().catch(() => undefined); }}>重新启动</button>}</section></main>;
  }
  if (modelReady === false) {
    return <main className="shell"><section className="welcome model-setup"><img className="mark" src={brand.logoSrc} width={58} height={58} alt={brand.name} /><p className="eyebrow">{`${brand.name} · MODEL SETUP`}</p><h1>初始化默认模型</h1><p className="lede">{`${brand.name} 默认使用平台配置的 LLM 模型，模型凭证保存在受控后端，不会进入工作区。`}</p><form onSubmit={(event) => { saveModel(event).catch((reason) => setError(reason.message)); }}><button type="submit">初始化并启动 Agent</button>{error && <p className="error">{error}</p>}</form></section></main>;
  }

  return <main className={`workspace-shell ${selectedTask?.sharedAsCollaborator ? "shared-selected" : ""}`} data-frontend-version={frontendVersion} onTouchStart={beginSidebarSwipe} onTouchEnd={finishSidebarSwipe} onTouchCancel={() => { sidebarSwipeStartRef.current = null; }}>
    <span className="mobile-status-area" aria-hidden="true" />
    {agentRuntimeTransition && <div className={`runtime-switch-overlay ${agentRuntimeTransition.phase}`} role="status" aria-live="assertive" aria-busy={agentRuntimeTransition.phase === "switching"}>
      <section>
        <span className="runtime-switch-symbol" aria-hidden="true">{agentRuntimeTransition.phase === "switching" ? "" : "✓"}</span>
        <p className="eyebrow">AGENT RUNTIME</p>
        <h1>{agentRuntimeTransition.phase === "switching" ? <>现在正在切换 Agent 到 <strong>{agentDisplayName(agentRuntimeTransition.target)}</strong></> : <>Agent 已切换到 <strong>{agentDisplayName(agentRuntimeTransition.target)}</strong></>}</h1>
        <div className="runtime-switch-progress" role="progressbar" aria-label="Agent Runtime 切换进度" aria-valuemin={0} aria-valuemax={100} aria-valuenow={agentRuntimeTransition.progress}><span style={{ width: `${agentRuntimeTransition.progress}%` }} /></div>
        <p className="runtime-switch-stage">{agentRuntimeTransition.stage} · {agentRuntimeTransition.progress}%</p>
        <p className="runtime-switch-caution">{agentRuntimeTransition.phase === "switching" ? "请不要中断或者刷新页面" : "现在可以继续使用"}</p>
      </section>
    </div>}
    <nav className={`primary-navigation ${sidebarOpen ? "open" : ""}`} aria-label="顶层导航">
      <div className="primary-navigation-top">
        <button className={`primary-nav-button ${!scheduledTasksView ? "active" : ""}`} type="button" aria-label={unreadCompletedTaskCount > 0 ? `首页，${unreadCompletedTaskCount} 个已完成待查看任务` : "首页"} aria-current={!scheduledTasksView ? "page" : undefined} onClick={() => { setTaskView(); setCreatingProject(false); setAccountMenuOpen(false); setSidebarOpen(false); }}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="m3 10 9-7 9 7v10a1 1 0 0 1-1 1h-5v-7H9v7H4a1 1 0 0 1-1-1Z" /></svg>{unreadCompletedTaskCount > 0 && <span className="reminder-badge" aria-hidden="true">{unreadCompletedTaskCount}</span>}<span className="primary-nav-tooltip" aria-hidden="true">首页</span>
        </button>
        <button className={`primary-nav-button ${scheduledTasksView ? "active" : ""}`} type="button" aria-label="定时任务" aria-current={scheduledTasksView ? "page" : undefined} onClick={() => { void openScheduledTasks(); }}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9" /><path d="M12 6v6l4 2" /></svg><span className="primary-nav-tooltip" aria-hidden="true">定时任务</span>
        </button>
      </div>
      <div className="primary-navigation-bottom">
        <button className="help-circle" type="button" aria-label="帮助" onClick={() => { openHelp(); }}>?</button>
        <div className="account-area" ref={accountAreaRef}>{accountMenuOpen && <div className="account-menu"><button className="profile-menu-button" type="button" onClick={() => { void openProfile(); }}><span>{name.slice(0, 1).toUpperCase()}</span><span><strong>{name}</strong><small>@{username} · 查看个人资料</small></span></button><button type="button" onClick={() => { openSkills(); }}>SKILLS 配置</button><button type="button" onClick={() => { openArchive(); }}>查看归档</button><button type="button" onClick={() => { openSettings(); }}>设置</button><button type="button" onClick={() => { openHelp(); }}>帮助</button><button className="logout-button" type="button" onClick={() => { logout(); }}>退出登录</button></div>}<div className="account-bar"><button className="sidebar-user" type="button" aria-label={`${name}，系统菜单`} title={`${name} · ${agentDisplayName(agentEngine)}`} aria-expanded={accountMenuOpen} onClick={() => setAccountMenuOpen((open) => !open)}><span>{name.slice(0, 1).toUpperCase()}</span></button></div></div>
      </div>
    </nav>
    <aside className={`sidebar ${sidebarOpen ? "open" : ""}`} aria-label="项目和任务导航">
      <div className="sidebar-brand"><img className="mark small" src={brand.logoSrc} width={34} height={34} alt="" /><strong>{brand.name}</strong></div>
      <button className={`new-project-button ${creatingProject ? "active" : ""}`} type="button" aria-current={creatingProject ? "page" : undefined} onClick={openNewProject}>＋ 新建项目</button>
      <nav className="workspace-navigation">
        {projects.map((project) => { const collapsed = collapsedProjects.has(project.id); const editingProject = nameEdit?.kind === "project" && nameEdit.id === project.id; return <section className="project-group" key={project.id}>
          <div className="project-header">{editingProject ? <form className="project-rename-form" onSubmit={(event) => { event.preventDefault(); saveNameEdit(); }}><input ref={nameInputRef} autoFocus value={nameEdit.value} maxLength={80} aria-label="项目名称" onChange={(event) => setNameEdit({ ...nameEdit, value: event.target.value })} onBlur={() => { if (cancelNameEditRef.current) cancelNameEditRef.current = false; else saveNameEdit(); }} onKeyDown={(event) => { if (event.key === "Escape") { event.preventDefault(); cancelNameEditRef.current = true; setNameEdit(null); } }} /></form> : <button className="project-row" type="button" aria-expanded={!collapsed} onClick={() => { setCollapsedProjects((current) => { const next = new Set(current); if (next.has(project.id)) next.delete(project.id); else next.add(project.id); return next; }); }}><ProjectFolderIcon expanded={!collapsed} /><strong>{project.name}</strong></button>}<div className="project-menu-container"><button className="project-menu-trigger" type="button" aria-label={`${project.name}项目菜单`} aria-expanded={openProjectMenuId === project.id} onClick={() => { setOpenTaskMenuId(null); setOpenProjectMenuId((current) => current === project.id ? null : project.id); }}>…</button>{openProjectMenuId === project.id && <div className="project-menu">{fileBrowserEnabled && <button type="button" onClick={() => { void openProjectFiles(project); }}>查看文件</button>}<button type="button" disabled={creatingTaskProjectId !== null} onClick={() => { setOpenProjectMenuId(null); openCreateTask(project); }}>新建任务（{agentDisplayName(agentEngine)}）</button><button type="button" onClick={() => { setOpenProjectMenuId(null); beginNameEdit("project", project.id, project.name); }}>修改名称</button><button className="archive-project-button" type="button" disabled={taskMutationId !== null || project.tasks.some((task) => runningTaskIds.has(task.id))} onClick={() => archiveProject(project)}>归档项目</button></div>}</div></div>
          {!collapsed && project.tasks.map((task) => { const editingTask = nameEdit?.kind === "task" && nameEdit.id === task.id; const taskRunning = runningTaskIds.has(task.id); return <div className={`task-entry ${taskNavigationActive && selectedTask?.id === task.id ? "active" : ""}`} key={task.id}>{editingTask ? <form className="task-row task-rename-form" onSubmit={(event) => { event.preventDefault(); saveNameEdit(); }}><span className={`task-status object-${task.objectType || "direct"} ${task.shared ? "shared" : ""} ${updatedSharedTaskIds.has(task.id) ? "updated" : ""} idle`} aria-hidden="true" /><input ref={nameInputRef} autoFocus value={nameEdit.value} maxLength={80} aria-label="任务名称" onChange={(event) => setNameEdit({ ...nameEdit, value: event.target.value })} onBlur={() => { if (cancelNameEditRef.current) cancelNameEditRef.current = false; else saveNameEdit(); }} onKeyDown={(event) => { if (event.key === "Escape") { event.preventDefault(); cancelNameEditRef.current = true; setNameEdit(null); } }} /></form> : <button className="task-row" type="button" aria-current={taskNavigationActive && selectedTask?.id === task.id ? "page" : undefined} onClick={() => { setProfileView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setSettingsView(false); setPermissionsView(false); selectTask(task); }}>
            <span className={`task-status object-${task.objectType || "direct"} ${task.shared ? "shared" : ""} ${updatedSharedTaskIds.has(task.id) ? "updated" : ""} ${taskRunning ? "running" : completedTaskIds.has(task.id) ? "completed" : "idle"}`} aria-hidden="true" />
            <span className="task-name-with-binding"><strong>{task.name}</strong>{task.dingTalkBound && <span className="task-dingtalk-badge" role="img" aria-label="已绑定钉钉" title="已绑定钉钉">钉</span>}{task.weComBound && <span className="task-wecom-badge" role="img" aria-label="已绑定企微" title="已绑定企微">微</span>}</span>
          </button>}<div className="task-menu-container"><button className="task-menu-trigger" type="button" aria-label={`${task.name}任务菜单`} aria-expanded={openTaskMenuId === task.id} onClick={() => { setOpenProjectMenuId(null); setOpenTaskMenuId((current) => current === task.id ? null : task.id); }}>…</button>{openTaskMenuId === task.id && <div className="task-menu"><div className="task-agent"><span>Agent</span><strong>{agentDisplayName(task.engine)}</strong></div><button type="button" onClick={() => { void openTaskPermissions(task); }}>权限管理</button><button type="button" disabled={taskRunning || taskMutationId !== null || editingTask} onClick={() => { setOpenTaskMenuId(null); beginNameEdit("task", task.id, task.name); }}>修改名称</button><button type="button" title="上推到项目" disabled={taskRunning || taskMutationId !== null || editingTask} onClick={() => { setOpenTaskMenuId(null); syncTask(task, "push"); }}>上推</button><button type="button" title="从项目下拉" disabled={taskRunning || taskMutationId !== null || editingTask} onClick={() => { setOpenTaskMenuId(null); syncTask(task, "pull"); }}>下拉</button><button className="archive-task-button" type="button" aria-label={`归档${task.name}`} title="归档任务" disabled={taskRunning || taskMutationId !== null || editingTask} onClick={() => { setOpenTaskMenuId(null); archiveTask(task); }}>{taskMutationId === task.id ? "处理中" : "归档任务"}</button></div>}</div></div>; })}
        </section>; })}
        {sharedTasks.length > 0 && <section className="shared-task-group"><h2>共享任务</h2>{sharedTasks.map((task) => <button className={`shared-task-row ${taskNavigationActive && selectedTask?.id === task.id ? "active" : ""}`} type="button" aria-current={taskNavigationActive && selectedTask?.id === task.id ? "page" : undefined} key={task.id} onClick={() => { setProfileView(false); setArchiveView(false); setDingTalkView(false); setXiaohongshuView(false); setSkillsView(false); setSettingsView(false); setPermissionsView(false); void selectTask(task); }}><span className={`task-status object-${task.objectType || "direct"} shared ${updatedSharedTaskIds.has(task.id) ? "updated" : ""} ${runningTaskIds.has(task.id) ? "running" : completedTaskIds.has(task.id) ? "completed" : "idle"}`} aria-hidden="true" /><span><span className="task-name-with-binding"><strong>{task.name}</strong>{task.dingTalkBound && <span className="task-dingtalk-badge" role="img" aria-label="已绑定钉钉" title="已绑定钉钉">钉</span>}{task.weComBound && <span className="task-wecom-badge" role="img" aria-label="已绑定企微" title="已绑定企微">微</span>}</span><small>{task.ownerDisplayName || task.ownerUsername} · {task.projectName}</small></span></button>)}</section>}
      </nav>
      {navigationNotice && <div className="navigation-notice" role="status"><p>{navigationNotice}</p><button type="button" onClick={() => setNavigationNotice("")} aria-label="关闭提示">×</button></div>}
    </aside>
    {sidebarOpen && <button className="sidebar-backdrop" type="button" aria-label="关闭导航" onClick={() => setSidebarOpen(false)} />}
    <section className="app" onPointerDownCapture={markSelectedTaskViewed} onWheelCapture={markSelectedTaskViewed} onTouchStartCapture={markSelectedTaskViewed} onKeyDownCapture={markSelectedTaskViewed} onFocusCapture={markSelectedTaskViewed}>
      <header>
        <div className="header-title"><button className="sidebar-toggle" type="button" aria-label="打开项目和任务导航" onClick={() => setSidebarOpen(true)}>☰</button><div><strong>{selectedTask?.name || "当前任务"}</strong><small>{taskHeaderSubtitle(selectedTask, projects)}</small></div></div>
        <span className="identity">{running ? stoppingTaskIds.has(selectedTask?.id || "") ? "Agent 正在停止" : "Agent 正在运行" : name}</span>
      </header>
      {storageBannerVisible && workspaceStorageSummary && !profileView && !archiveView && (
        <div className={`workspace-storage-banner level-${workspaceStorageSummary.level}`} role={workspaceStorageSummary.level === "warning" ? "status" : "alert"}>
          <p>{workspaceStorageBannerText(workspaceStorageSummary, formatStorageBytes)}</p>
          <div className="workspace-storage-banner-actions">
            <button type="button" onClick={() => { void openProfile(); }}>管理存储</button>
            <button type="button" onClick={() => { void openArchive(); }}>查看归档</button>
            {workspaceStorageSummary.level === "warning" && <button className="banner-dismiss" type="button" aria-label="暂时收起存储提醒" onClick={() => setStorageBannerDismissedLevel("warning")}>×</button>}
          </div>
        </div>
      )}
      {weComView && <section className="dingtalk-workspace"><div className="archive-heading"><div><p className="eyebrow">WECOM</p><h1>企业微信绑定</h1><p>{`生成一次性绑定码，并发送给企业微信中的 ${brand.name} 机器人。`}</p></div><button type="button" onClick={() => { setWeComView(false); requestAnimationFrame(() => inputRef.current?.focus()); }}>返回任务</button></div><div className="dingtalk-auth-card">{weComLoading && !weComAuth ? <p>正在读取绑定状态…</p> : weComAuth?.state === "pending" ? <><h2>等待企微单聊确认</h2>{weComAuth.pairingCode ? <><p>{`在 ${brand.name} 机器人单聊中发送：`}</p><div className="wecom-pairing-code"><strong>绑定 {weComAuth.pairingCode}</strong><button type="button" onClick={() => { void copyWeComPairingCommand(); }}>{weComCopyState === "copied" ? "已复制" : "复制"}</button></div>{weComCopyState && <small className={weComCopyState === "failed" ? "error" : "wecom-copy-notice"} role={weComCopyState === "failed" ? "alert" : "status"}>{weComCopyState === "failed" ? "复制失败，请检查浏览器剪贴板权限或手工复制。" : "绑定指令已复制，可以粘贴到企业微信机器人单聊。"}</small>}</> : <p>页面刷新后不会再次显示原绑定码，请重新生成一个绑定码。</p>}{weComAuth.expiresAt && <small>绑定码有效至 {new Date(weComAuth.expiresAt).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })}，只能使用一次。</small>}<button type="button" disabled={weComLoading} onClick={() => { void startWeComAuthorization(); }}>重新生成绑定码</button></> : weComAuth?.state === "authorized" ? <><h2>已绑定本人企业微信</h2><p>{weComAuth.taskName ? `当前接入任务：${weComAuth.taskName}` : "现在可在任务中输入“将当前任务绑定到我的企微”。"}</p><small>企微 UserId 经加密和盲索引保存在 Backend，不会进入浏览器、Runtime、PVC 或 Agent 会话。</small>{weComAuth.error && <p className="error" role="alert">解除绑定失败，请稍后重试。</p>}<div className="settings-actions"><button type="button" disabled={weComLoading} onClick={() => { void revokeWeComAuthorization(); }}>解除企微身份绑定</button><button type="button" disabled={weComLoading} onClick={() => { void startWeComAuthorization(); }}>重新绑定</button></div></> : <><h2>{weComAuth?.state === "unavailable" ? "企微绑定暂不可用" : "尚未绑定企业微信"}</h2><p>{weComAuth?.state === "failed" ? "本次绑定未完成，请重新生成。" : `绑定只建立企微身份映射，${brand.name} 仍使用主账号会话登录。`}</p><button type="button" disabled={weComLoading || weComAuth?.state === "unavailable"} onClick={() => { void startWeComAuthorization(); }}>{weComLoading ? "正在生成…" : "生成一次性绑定码"}</button></>}</div></section>}
      {dingTalkView && <section className="dingtalk-workspace"><div className="archive-heading"><div><p className="eyebrow">DINGTALK</p><h1>钉钉授权与单聊</h1><p>工作能力授权和机器人单聊身份绑定彼此独立，均与当前账号绑定。</p></div><button type="button" onClick={() => { setDingTalkView(false); requestAnimationFrame(() => inputRef.current?.focus()); }}>返回任务</button></div><div className="dingtalk-auth-grid"><div className="dingtalk-auth-card"><p className="eyebrow">WORKSPACE</p>{dingTalkLoading && !dingTalkAuth ? <p>正在连接运行环境…</p> : dingTalkAuth?.state === "pending" ? <><h2>等待钉钉工作授权</h2><p>在新窗口打开钉钉授权页面，并确认当前登录身份。</p>{dingTalkAuth.verificationUri && <a className="primary" href={dingTalkAuth.verificationUri} target="_blank" rel="noreferrer noopener">打开钉钉授权</a>}<div className="dingtalk-code"><small>授权码</small><strong>{dingTalkAuth.userCode}</strong></div>{dingTalkAuth.expiresAt && <small>有效至 {new Date(dingTalkAuth.expiresAt).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })}</small>}</> : ["starting", "persisting"].includes(dingTalkAuth?.state || "") ? <><h2>{dingTalkAuth?.state === "persisting" ? "正在安全保存授权" : "正在发起设备授权"}</h2><p>请保持当前页面打开，完成后会自动更新。</p></> : dingTalkAuth?.state === "authorized" ? <><h2>已完成工作授权</h2><p>{dingTalkAuth.corpName || "钉钉组织"}{dingTalkAuth.userName ? ` · ${dingTalkAuth.userName}` : ""}</p><small>用于钉钉文档、日历、待办等权限内的工作能力。</small><button type="button" onClick={startDingTalkAuthorization} disabled={dingTalkLoading}>重新授权</button></> : <><h2>{dingTalkAuth?.state === "unavailable" ? "钉钉工作授权暂不可用" : "尚未授权钉钉工作能力"}</h2><p>{dingTalkAuth?.state === "failed" ? "本次授权未完成，请重新发起。" : "授权后可在权限范围内使用钉钉工作能力。"}</p><button type="button" onClick={startDingTalkAuthorization} disabled={dingTalkLoading}>{dingTalkLoading ? "正在启动…" : "开始授权"}</button></>}</div><div className="dingtalk-auth-card"><p className="eyebrow">BOT SINGLE CHAT</p>{dingTalkLoading && !dingTalkBotAuth ? <p>正在读取单聊绑定状态…</p> : dingTalkBotAuth?.state === "pending" ? <><h2>等待机器人单聊确认</h2>{dingTalkBotAuth.pairingCode ? <><p>{`在钉钉中搜索并打开 ${brand.name} 机器人单聊，然后发送：`}</p><div className="wecom-pairing-code"><strong>绑定 {dingTalkBotAuth.pairingCode}</strong><button type="button" onClick={() => { void copyDingTalkBotPairingCommand(); }}>{dingTalkBotCopyState === "copied" ? "已复制" : "复制"}</button></div>{dingTalkBotCopyState && <small className={dingTalkBotCopyState === "failed" ? "error" : "wecom-copy-notice"} role={dingTalkBotCopyState === "failed" ? "alert" : "status"}>{dingTalkBotCopyState === "failed" ? "复制失败，请手工复制。" : "绑定指令已复制，可以粘贴到钉钉机器人单聊。"}</small>}</> : <p>页面刷新后不会再次显示原绑定码，请重新生成。</p>}{dingTalkBotAuth.expiresAt && <small>绑定码有效至 {new Date(dingTalkBotAuth.expiresAt).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })}，只能使用一次。</small>}<button type="button" disabled={dingTalkLoading} onClick={() => { void startDingTalkBotAuthorization(); }}>重新生成绑定码</button></> : dingTalkBotAuth?.state === "authorized" ? <><h2>已绑定本人钉钉单聊</h2><p>{dingTalkBotAuth.taskName ? `当前接入任务：${dingTalkBotAuth.taskName}` : "现在可在任务中输入“将当前任务绑定到我的钉钉”。"}</p><small>钉钉成员标识经加密和盲索引保存在 Backend，不进入 Runtime、PVC 或 Agent 会话。</small>{dingTalkBotAuth.error && <p className="error" role="alert">解除绑定失败，请稍后重试。</p>}<div className="settings-actions"><button type="button" disabled={dingTalkLoading} onClick={() => { void revokeDingTalkBotAuthorization(); }}>解除单聊身份绑定</button><button type="button" disabled={dingTalkLoading} onClick={() => { void startDingTalkBotAuthorization(); }}>重新绑定</button></div></> : <><h2>{dingTalkBotAuth?.state === "unavailable" ? "机器人单聊绑定暂不可用" : "尚未绑定钉钉机器人单聊"}</h2><p>{dingTalkBotAuth?.state === "failed" ? "本次绑定未完成，请重新生成。" : `绑定只建立可信身份映射，不替代 ${brand.name} 主登录。`}</p><button type="button" disabled={dingTalkLoading || dingTalkBotAuth?.state === "unavailable"} onClick={() => { void startDingTalkBotAuthorization(); }}>{dingTalkLoading ? "正在生成…" : "生成一次性绑定码"}</button></>}</div></div></section>}
      {xiaohongshuView && <section className="xiaohongshu-workspace"><div className="archive-heading"><div><p className="eyebrow">XIAOHONGSHU</p><h1>小红书授权</h1><p>连接后可在任务中使用你的小红书账号。</p></div><button type="button" onClick={() => { setXiaohongshuView(false); requestAnimationFrame(() => inputRef.current?.focus()); }}>返回任务</button></div><div className="xiaohongshu-auth-card">{xiaohongshuLoading && !xiaohongshuAuth ? <p>正在连接运行环境…</p> : xiaohongshuAuth?.statusUnavailable ? <><h2>暂时无法读取授权状态</h2><p>手机端如已确认，请先重新读取状态，不必重复扫码。</p><button type="button" onClick={() => { void openXiaohongshuAuthorization(); }} disabled={xiaohongshuLoading}>{xiaohongshuLoading ? "正在读取…" : "重新读取状态"}</button></> : ["pending", "scanned"].includes(xiaohongshuAuth?.state || "") ? <><h2>{xiaohongshuAuth?.state === "scanned" ? "已扫码，请在手机上确认" : "请使用小红书 App 扫码"}</h2>{xiaohongshuAuth?.qrImage && <img src={xiaohongshuAuth.qrImage} alt="小红书登录二维码" width="240" height="240" />}{xiaohongshuAuth?.expiresAt && <small>二维码有效至 {new Date(xiaohongshuAuth.expiresAt).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" })}</small>}</> : ["starting", "confirming", "persisting"].includes(xiaohongshuAuth?.state || "") ? <>{xiaohongshuAuth?.stage === "awaiting_verification" && xiaohongshuAuth.authorizationId ? <XiaohongshuVerificationObservation key={xiaohongshuAuth.authorizationId} authorizationId={xiaohongshuAuth.authorizationId} smsDispatch={xiaohongshuAuth.smsDispatch} expiresAt={xiaohongshuAuth.expiresAt} fetcher={authenticatedFetch} /> : <><h2>{xiaohongshuProgressTitle(xiaohongshuAuth)}</h2><p>{xiaohongshuProgressText(xiaohongshuAuth)}</p></>}</> : xiaohongshuAuth?.state === "authorized" ? <><h2>已完成授权</h2><p>Agent 可以在你的帐号权限范围内使用小红书能力。</p><small>{`授权仅用于你当前的 ${brand.name} 账号。`}</small><button type="button" onClick={startXiaohongshuAuthorization} disabled={xiaohongshuLoading}>重新授权</button></> : <><h2>{xiaohongshuAuth?.state === "unavailable" ? "小红书授权暂不可用" : xiaohongshuAuth?.state === "failed" ? "小红书授权失败" : "尚未授权小红书"}</h2><p>{xiaohongshuAuth?.state === "failed" ? xiaohongshuFailureText(xiaohongshuAuth.error, xiaohongshuAuth.smsDispatch) : "授权后可以搜索、阅读和管理你的小红书内容。"}</p>{normalizeSMSDispatch(xiaohongshuAuth?.smsDispatch)?.reason !== "daily_limit" && <button type="button" onClick={startXiaohongshuAuthorization} disabled={xiaohongshuLoading}>{xiaohongshuLoading ? "正在生成…" : xiaohongshuAuth?.state === "failed" ? "重新生成二维码" : "生成登录二维码"}</button>}</>}</div></section>}
      {giteaView && <section className="provider-auth-workspace"><div className="archive-heading"><div><p className="eyebrow">GITEA</p><h1>Gitea 授权配置</h1><p>使用个人凭证访问你有权限的代码仓库。</p></div><button type="button" onClick={() => { void openSkills(); }}>返回 Skills</button></div><form className="provider-auth-card" onSubmit={saveGiteaAuthorization}><div><p className="eyebrow">GITEA</p><h2>Gitea 代码仓库授权</h2></div><p>{giteaLoading && !giteaAuth ? "正在读取授权状态…" : giteaAuth?.state === "authorized" ? `已授权 · ${giteaAuth.username}` : giteaAuth?.state === "unavailable" ? "授权状态暂不可用，可以重新填写凭证。" : "填写个人凭证后，可以在创建项目时从 Gitea 拉取代码。"}</p><label htmlFor="gitea-username">Gitea 用户名</label><input id="gitea-username" value={giteaUsername} onChange={(event) => setGiteaUsername(event.target.value)} pattern="[A-Za-z0-9][A-Za-z0-9._-]{0,63}" maxLength={64} autoComplete="username" disabled={giteaLoading} required /><label htmlFor="gitea-token">个人访问令牌</label><input id="gitea-token" type="password" value={giteaToken} onChange={(event) => setGiteaToken(event.target.value)} minLength={8} maxLength={4096} autoComplete="off" placeholder={giteaAuth?.state === "authorized" ? "输入新令牌以更新授权" : "请输入 Gitea Personal Access Token"} disabled={giteaLoading} required /><small>Token 只保存在 Backend 管理的个人 Secret，通过 Gitea Git 网关注入，不写入 Runtime、PVC、Git remote、Agent 会话或浏览器存储。</small>{giteaNotice && <p className="settings-notice" role="status">{giteaNotice}</p>}<button type="submit" disabled={giteaLoading || !giteaUsername || giteaToken.length < 8}>{giteaLoading ? "正在验证…" : giteaAuth?.state === "authorized" ? "更新 Gitea 授权" : "验证并保存 Gitea 授权"}</button></form><form className="provider-auth-card" onSubmit={saveGitCommitAuthor}><h2>Git 提交作者</h2><p>记录在后续 Git 提交中的姓名和邮箱，不修改历史提交，也不影响 Gitea 登录与仓库权限。</p><label htmlFor="git-author-name">作者姓名</label><input id="git-author-name" value={gitAuthorName} onChange={(event) => setGitAuthorName(event.target.value)} maxLength={128} autoComplete="name" placeholder="例如 张三" disabled={gitAuthorLoading} required /><label htmlFor="git-author-email">作者邮箱</label><input id="git-author-email" type="email" value={gitAuthorEmail} onChange={(event) => setGitAuthorEmail(event.target.value)} maxLength={254} autoComplete="email" placeholder="例如 zhangsan@example.com" disabled={gitAuthorLoading} required /><small>默认填入 Gitea 姓名和邮箱，未设置姓名时使用用户名，点击保存后生效；已保存的配置优先。若账号未提供邮箱，请手动填写。首次使用此功能，请先在设置中检查运行环境更新。</small>{gitAuthorNotice && <p className="settings-notice" role="status">{gitAuthorNotice}</p>}<button type="submit" disabled={gitAuthorLoading || !gitAuthorName.trim() || !gitAuthorEmail.trim()}>{gitAuthorLoading ? "正在处理…" : "保存提交作者"}</button></form></section>}
      {connectorView && <ConnectorPanel embedded onClose={() => { void openSkills(); }} />}
      {integrationAuthView && <SkillIntegrationAuthorization provider={activeIntegrationProvider} initialItems={integrationItems} fetcher={authenticatedFetch} onSelectProvider={(nextProvider) => { setActiveIntegrationProvider(nextProvider); }} onStatusUpdated={(_updated, allItems) => { setIntegrationItems(allItems); setSkills((current) => applyIntegrationStatuses(current, allItems) as InstalledSkill[]); }} onBack={() => { void openSkills(); }} />}
      {workspaceView === "create-task" && taskCreationProject ? <TaskCreation key={taskCreationProject.id} projectName={taskCreationProject.name} defaultName={`任务 ${taskCreationProject.tasks.length + 1}`} busy={creatingTaskProjectId !== null} error={taskCreationError} onCancel={setTaskView} onCreate={draft => { void createTask(taskCreationProject, draft); }} /> : creatingProject ? (
        <section className="new-project-workspace" aria-labelledby="new-project-title">
          <div className="archive-heading"><div><p className="eyebrow">NEW PROJECT</p><h1 id="new-project-title">创建项目</h1><p>创建空项目，或从已授权的 Gitea 仓库创建代码项目。</p></div><button type="button" disabled={newProjectLoading} onClick={closeNewProject}>返回任务</button></div>
          <form className="project-form-card new-project-card" onSubmit={createProject}>
            <h2>项目内容</h2>
            <label className="new-project-source-option"><input type="checkbox" checked={newProjectFromGitea} onChange={(event) => { setNewProjectFromGitea(event.target.checked); }} disabled={newProjectLoading} /><span><strong>从 Gitea 仓库创建项目</strong><small>从已配置的 Gitea 实例分支初始化。</small></span></label>
            {newProjectFromGitea ? <><label htmlFor="new-project-gitea-owner">Gitea 所有者或组织</label><input id="new-project-gitea-owner" autoFocus value={newProjectGiteaOwner} onChange={(event) => setNewProjectGiteaOwner(event.target.value)} placeholder="例如 acme" pattern="[A-Za-z0-9][A-Za-z0-9._-]{0,127}" maxLength={128} disabled={newProjectLoading} required /><label htmlFor="new-project-gitea-repository">代码库名</label><input id="new-project-gitea-repository" value={newProjectGiteaRepository} onChange={(event) => setNewProjectGiteaRepository(event.target.value)} placeholder="例如 my-repo（不含 .git）" pattern="[A-Za-z0-9][A-Za-z0-9._-]{0,127}" maxLength={128} disabled={newProjectLoading} required /><small>{`${brand.name} 只允许访问已配置的 Gitea 域名并自动组装 Clone 地址。需要先在“Skills → Gitea 代码协作 → 授权配置”中完成 Gitea 授权；Token 不进入 Runtime、项目目录、Git remote 或 Agent 会话。`}</small></> : <><label htmlFor="new-project-name">项目名称</label><input id="new-project-name" autoFocus value={newProjectName} onChange={(event) => setNewProjectName(event.target.value)} maxLength={80} placeholder="例如 示例项目" disabled={newProjectLoading} required /></>}
            {newProjectNotice && <p className="new-project-notice" role="alert">{newProjectNotice}</p>}
            <div className="new-project-actions"><button type="button" disabled={newProjectLoading} onClick={closeNewProject}>取消</button><button type="submit" disabled={newProjectLoading || (newProjectFromGitea ? !newProjectGiteaOwner.trim() || !newProjectGiteaRepository.trim() : !newProjectName.trim())}>{newProjectLoading ? newProjectFromGitea ? "正在创建并拉取…" : "正在创建…" : "创建项目"}</button></div>
          </form>
        </section>
      ) : scheduledTasksView ? (
        <section className="scheduled-tasks-workspace" aria-labelledby="scheduled-tasks-title">
          <div className="archive-heading"><div><p className="eyebrow">SCHEDULED TASKS</p><h1 id="scheduled-tasks-title">定时任务</h1><p>查看当前账号在所有项目和任务中创建的计划，以及最近一次执行状态。</p></div><button type="button" onClick={() => { setScheduledTasksView(false); requestAnimationFrame(() => inputRef.current?.focus()); }}>返回任务</button></div>
          {scheduledTasksNotice && <p className="scheduled-tasks-notice" role="status">{scheduledTasksNotice}</p>}
          {scheduledTasksLoading ? <p className="archive-empty">正在加载定时任务…</p> : scheduledTasks.length === 0 ? <p className="archive-empty">{`还没有已创建的定时任务。在任务对话中告诉 ${brand.assistantLabel} 执行时间和内容，确认创建后就会显示在这里。`}</p> : <div className="scheduled-task-list">{scheduledTasks.map((schedule) => <article key={schedule.id}>
            <div className="scheduled-task-heading"><div><span className={`scheduled-task-status ${schedule.status}`}>{scheduledTaskStatusLabel(schedule)}</span><h2>{schedule.name}</h2></div><small>{schedule.projectName} / {schedule.taskName}</small></div>
            <p>{schedule.prompt}</p>
            <dl><div><dt>执行规则</dt><dd>{schedule.scheduleType === "once" ? <>一次性 · <code>{formatScheduledDateTime(schedule.runAt)}</code> · {schedule.timezone}</> : <>周期 · <code>{schedule.cron}</code> · {schedule.timezone}</>}</dd></div><div><dt>下次执行</dt><dd>{schedule.status === "active" && schedule.nextRunAt ? formatScheduledDateTime(schedule.nextRunAt) : schedule.status === "completed" ? "不再重复" : schedule.status === "paused" && schedule.scheduleType === "once" && schedule.runAt && Date.parse(schedule.runAt) <= Date.now() ? "—（原定时间已过）" : "—"}</dd></div><div><dt>最近执行</dt><dd>{schedule.lastRunStatus ? `${schedule.lastRunStatus}${schedule.lastRunAt ? ` · ${formatScheduledDateTime(schedule.lastRunAt)}` : ""}` : "尚未执行"}{schedule.lastErrorCode ? ` · ${schedule.lastErrorCode}` : ""}</dd></div></dl>
            <div className="scheduled-task-actions"><button type="button" onClick={() => { void openScheduledTaskSource(schedule); }}>查看原任务</button>{schedule.status === "active" ? <button type="button" disabled={scheduledTaskActionID !== null} onClick={() => { void applyScheduledTaskAction(schedule, "pause"); }}>暂停</button> : schedule.status === "paused" ? <button type="button" disabled={scheduledTaskActionID !== null} onClick={() => { void applyScheduledTaskAction(schedule, "resume"); }}>恢复</button> : null}<button className="danger" type="button" disabled={scheduledTaskActionID !== null} onClick={() => { void applyScheduledTaskAction(schedule, "delete"); }}>删除</button></div>
          </article>)}</div>}
        </section>
      ) : helpView ? (
        <HelpDocument initialAnchor={helpAnchor} closeLabel={helpReturnToSkills ? "返回 Skills" : "返回任务"} onClose={closeHelp} />
      ) : profileView ? (
        <section className="profile-workspace" aria-labelledby="profile-title">
          <div className="archive-heading"><div><p className="eyebrow">PROFILE</p><h1 id="profile-title">个人资料</h1><p>查看当前账号身份、专属工作空间与模型使用情况。</p></div><button type="button" onClick={() => { setProfileView(false); requestAnimationFrame(() => inputRef.current?.focus()); }}>返回任务</button></div>
          {profileLoading ? <p className="archive-empty">正在读取个人资料、存储和模型用量…</p> : profileError ? <div className="profile-error" role="alert"><p>{profileError}</p><button type="button" onClick={() => { void openProfile(); }}>重新加载</button></div> : profile && (
            <div className="profile-card">
              <section className="profile-identity"><span aria-hidden="true">{profile.displayName.slice(0, 1).toUpperCase()}</span><div><h2>{profile.displayName}</h2><p>@{profile.username}</p><small>{profile.email || "未提供邮箱"}</small></div></section>
              <dl className="profile-details"><div><dt>姓名</dt><dd>{profile.displayName}</dd></div><div><dt>用户名</dt><dd>{profile.username}</dd></div><div><dt>邮箱</dt><dd>{profile.email || "—"}</dd></div><div><dt>默认 Agent</dt><dd>{agentDisplayName(agentEngine)}</dd></div></dl>
              <section className="litellm-usage-card" aria-labelledby="litellm-usage-title">
                <div className="litellm-usage-heading"><div><p className="eyebrow">LITELLM</p><h2 id="litellm-usage-title">模型使用统计</h2></div>{profile.litellm?.available && <small>{profile.litellm.periodStart} 至 {profile.litellm.periodEnd}</small>}</div>
                {profile.litellm?.available ? <>
                  <div className="litellm-metrics">
                    <div><span>请求次数</span><strong>{formatCompactNumber(profile.litellm.total.apiRequests)}</strong></div>
                    <div><span>总 Token</span><strong>{formatCompactNumber(profile.litellm.total.totalTokens)}</strong></div>
                    <div><span>输入 / 输出</span><strong>{formatCompactNumber(profile.litellm.total.promptTokens)} / {formatCompactNumber(profile.litellm.total.completionTokens)}</strong></div>
                    <div><span>费用（USD）</span><strong>{formatUSDCost(profile.litellm.total.spend)}</strong></div>
                    <div><span>输入缓存命中率</span><strong>{formatInputCacheHitRate(profile.litellm.total.cacheReadInputTokens, profile.litellm.total.promptTokens)}</strong></div>
                    <div><span>缓存读取 Token</span><strong>{profile.litellm.total.cacheReadInputTokens != null && profile.litellm.total.cacheReadInputTokens >= 0 ? formatCompactNumber(profile.litellm.total.cacheReadInputTokens) : "—"}</strong></div>
                  </div>
                  <div className="litellm-daily-chart" aria-label="最近 30 天每日 Token 使用量">
                    {(profile.litellm.daily || []).length ? profile.litellm.daily.map((day) => <div key={day.date} title={`${day.date} · ${day.totalTokens.toLocaleString("zh-CN")} Token · ${day.apiRequests} 次请求`}><span style={{ height: `${Math.max(day.totalTokens > 0 ? 4 : 0, (day.totalTokens / liteLLMMaxDailyTokens) * 100)}%` }} /></div>) : <p>最近 30 天暂无模型调用。</p>}
                  </div>
                  <small>统计来自你的专属 LiteLLM Virtual Key；费用按 Gateway 模型价格以美元估算。</small>
                  <small>输入缓存命中率 = 同期缓存读取 Token ÷ 输入 Token；不是整条响应缓存的请求命中率。未提供数据、无输入或数据异常时显示“—”。</small>
                </> : <p className="litellm-unavailable">{profile.litellmKeyRotationAvailable === false ? "当前环境未启用 LiteLLM 个人配额管理，模型用量统计暂不可用。" : "模型用量统计暂不可用。"}</p>}
                {profile.litellmKeyRotationAvailable !== false && <div className="litellm-key-management">
                  <div><strong>Virtual Key</strong><small>等同个人模型凭证，只能复制到你信任的 Agent，不要发送给他人。</small></div>
                  <div className="litellm-key-actions">
                    <button className="danger" type="button" onClick={() => { void rotateAndCopyLiteLLMKey(); }} disabled={liteLLMKeyAction !== ""}>{liteLLMKeyAction === "rotate" ? "正在更新并复制…" : "更新 Virtual Key 并复制"}</button>
                  </div>
                  {liteLLMKeyNotice && <p role="status">{liteLLMKeyNotice}</p>}
                </div>}
              </section>
              {profile.qichacha && showQichachaUsage(profile.qichacha) && <section className="litellm-usage-card" aria-labelledby="qichacha-usage-title">
                <div className="litellm-usage-heading"><div><p className="eyebrow">QICHACHA</p><h2 id="qichacha-usage-title">企查查使用统计</h2></div><small>{profile.qichacha.periodStart} 至 {profile.qichacha.periodEnd}</small></div>
                <div className="litellm-metrics">
                  <div><span>调用次数</span><strong>{formatCompactNumber(profile.qichacha.requests)}</strong></div>
                  <div><span>成功 / 失败</span><strong>{formatCompactNumber(profile.qichacha.succeeded)} / {formatCompactNumber(profile.qichacha.failed)}</strong></div>
                  <div><span>进行中或结果未确认</span><strong>{formatCompactNumber(profile.qichacha.unknown)}</strong></div>
                  <div><span>参考费用（人民币）{profile.qichacha.unpricedRequests > 0 ? " · 部分计价" : ""}</span><strong>{formatQichachaCost(profile.qichacha)}</strong></div>
                </div>
                <small>成功调用中，已计价 {formatCompactNumber(profile.qichacha.pricedRequests)} 次，未确认单价 {formatCompactNumber(profile.qichacha.unpricedRequests)} 次。失败和结果未确认的调用不纳入估算，不代表免费。</small>
                <small>按 CLI/MCP 工具积分单价快照折算（10 积分 = 1 元），未扣除赠送积分或应用主体月度封顶，不是实际账单。新调用保留调用时单价。</small>
                {(profile.qichacha.backfilledRequests ?? 0) > 0 && <small>其中 {formatCompactNumber(profile.qichacha.backfilledRequests ?? 0)} 次来自历史日志回补，费用按回补时的公开单价估算，不是历史实际扣费。</small>}
                <small><a href="https://agent.qcc.com/credits" target="_blank" rel="noopener noreferrer">企查查积分计费说明</a></small>
              </section>}
              {profile.qichacha?.available === false && <p className="litellm-unavailable" role="status">企查查用量统计暂不可用。</p>}
              <section className={`storage-card level-${storageLevel}`} aria-labelledby="storage-title"><div><div><p id="storage-title">存储使用</p><strong>{formatStorageBytes(profile.storage.usedBytes)} / {formatStorageBytes(profile.storage.totalBytes)}</strong><small className="storage-available-line">剩余可用 {formatStorageBytes(storageAvailableBytes)}{storageLevel === "full" ? " · 已满，请先清理空间" : storageLevel === "critical" ? " · 空间紧张，建议尽快清理" : ""}</small></div><span>{storagePercent.toFixed(storagePercent < 10 ? 1 : 0)}%</span></div><div className="storage-progress" role="progressbar" aria-label="个人存储使用率" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(storagePercent)}><span style={{ width: `${storagePercent}%` }} /></div><div className="development-cache-row"><span><strong>开发缓存</strong><small>{formatStorageBytes(developmentCacheBytes)} · Go 编译与依赖缓存</small></span><button type="button" onClick={() => { void clearDevelopmentCache(); }} disabled={developmentCacheClearing || developmentCacheBytes <= 0}>{developmentCacheClearing ? "正在清理…" : developmentCacheBytes > 0 ? "清理开发缓存" : "暂无缓存"}</button></div>{developmentCacheNotice && <p className="development-cache-notice" role="status">{developmentCacheNotice}</p>}{storageProjects.length > 0 && <div className="storage-project-breakdown"><div className="storage-breakdown-heading"><strong>项目空间占用</strong><button type="button" onClick={() => { void openArchive(); }}>前往查看归档</button></div><ul className="storage-project-list">{storageProjects.slice(0, 12).map((item) => { const matched = !item.archived ? projects.find((project) => (item.id && project.id === item.id) || project.name === item.name) : undefined; return <li key={`${item.key}-${item.archived ? "a" : "l"}`}><span><strong>{item.name}</strong><small>{item.archived ? "已归档" : "活跃"} · {formatStorageBytes(item.bytes)}</small></span>{item.archived ? <button type="button" onClick={() => { void openArchive(); }}>去归档清理</button> : fileBrowserEnabled && matched ? <button type="button" onClick={() => { void openProjectFiles(matched); }}>查看文件</button> : null}</li>; })}</ul>{profile.storage.scanTruncated && <small>文件数量较多，明细已按耗时预算展示主要目录；顶部总占用仍以文件系统实时数据为准。</small>}</div>}<small>个人 Skills 独立保存{typeof profile.storage.skillsBytes === "number" && profile.storage.skillsBytes > 0 ? `（当前 ${formatStorageBytes(profile.storage.skillsBytes)}）` : ""}，清理旧项目、旧任务或开发缓存不会删除 Skills。存储统计包含项目文件、任务历史、Agent 状态和开发缓存；清理开发缓存不会删除已安装工具、项目文件或会话。</small></section>
            </div>
          )}
        </section>
      ) : permissionsView ? (
        <section className="permissions-workspace" aria-labelledby="permissions-title">
          <div className="archive-heading"><div><p className="eyebrow">TASK ACCESS</p><h1 id="permissions-title">权限管理</h1><p>{permissionTask?.name} · 共享参与者可以修改任务文件，但不能使用所有者身份 Skill 或提交代码。</p></div><button type="button" onClick={() => { setPermissionsView(false); requestAnimationFrame(() => inputRef.current?.focus()); }}>返回任务</button></div>
          <div className="permissions-card"><section><h2>邀请域用户</h2><form onSubmit={inviteTaskMember}><input aria-label="域用户名" value={inviteUsername} onChange={(event) => setInviteUsername(event.target.value)} placeholder="例如 bob" maxLength={64} pattern="[A-Za-z0-9][A-Za-z0-9._-]{0,63}" required /><button type="submit" disabled={permissionsLoading || !inviteUsername.trim()}>邀请</button></form><small>使用对方的域用户名；本地测试可填写 alice 或 bob。</small></section><section><h2>当前权限</h2>{taskOwner && <article className="permission-member owner"><span><strong>{taskOwner.displayName}</strong><small>@{taskOwner.username}</small></span><em>所有者</em></article>}{taskMembers.map((member) => <article className="permission-member" key={member.id}><span><strong>{member.displayName}</strong><small>@{member.username}</small></span><button type="button" disabled={permissionsLoading} onClick={() => { void removeTaskMember(member); }}>移除</button></article>)}{!permissionsLoading && taskMembers.length === 0 && <p className="permissions-empty">尚未分享给其他人</p>}</section><section><h2>绑定钉钉群</h2><form onSubmit={saveDingTalkTaskBinding}><input aria-label="钉钉群会话 ID" value={dingTalkConversationID} onChange={(event) => setDingTalkConversationID(event.target.value)} placeholder="openConversationId" maxLength={256} required /><input aria-label="钉钉群名称" value={dingTalkConversationTitle} onChange={(event) => setDingTalkConversationTitle(event.target.value)} placeholder="群名称（可选）" maxLength={200} /><button type="submit" disabled={permissionsLoading || !dingTalkConversationID.trim()}>绑定</button></form><small>群成员仍需是任务所有者或已邀请的共享成员；移除最后一位共享成员会自动解除绑定。</small>{dingTalkTaskBinding && <button type="button" disabled={permissionsLoading} onClick={() => { void removeDingTalkTaskBinding(); }}>解除群绑定</button>}</section>{permissionsNotice && <p className="settings-notice" role="status">{permissionsNotice}</p>}</div>
        </section>
      ) : settingsView ? (
        <section className="settings-workspace">
          <div className="archive-heading"><div><h1>设置</h1><p>管理工作助手、模型偏好与服务授权。</p></div><button type="button" onClick={() => { setSettingsView(false); requestAnimationFrame(() => inputRef.current?.focus()); }}>返回任务</button></div>
          <div className="settings-panels">
            <form id="agent-settings-form" className="agent-settings-card" onSubmit={saveAgentSettings}><fieldset><legend>Agent Runtime</legend><label className={agentDraft === "pi" ? "selected" : ""}><input type="radio" name="agent-engine" value="pi" checked={agentDraft === "pi"} onChange={() => { setAgentDraft("pi"); if (Object.hasOwn(openAIModels, agentModelDraft)) setAgentModelDraft(platformModels[0]?.id || "deepseek-flash"); }} /><span><strong>Pi Agent</strong><small>适合通用工作、脚本工具和日常任务。</small></span></label><label className={agentDraft === "codex" ? "selected" : ""}><input type="radio" name="agent-engine" value="codex" checked={agentDraft === "codex"} onChange={() => { setAgentDraft("codex"); if (Object.hasOwn(openAIModels, agentModelDraft)) setAgentModelDraft(platformModels[0]?.id || "deepseek-flash"); }} /><span><strong>Codex</strong><small>适合代码分析、修改、测试和工程任务，使用平台已配置模型。</small></span></label></fieldset>{platformModels.length > 0 && <fieldset><legend>平台默认模型</legend><div className="personal-model-field"><label htmlFor="platform-model">新任务默认模型</label><select id="platform-model" className="platform-model-select" value={platformModels.some((item) => item.id === agentModelDraft) ? agentModelDraft : platformModels[0].id} onChange={(event) => setAgentModelDraft(event.target.value)}>{platformModels.map((model) => <option key={model.id} value={model.id}>{model.name && model.name !== model.id ? `${model.name} (${model.id})` : model.id}</option>)}</select></div></fieldset>}<div className="agent-settings-actions"><div><p className="settings-help">Agent 类型仅影响新任务。</p>{agentSettingsNotice && <p className="settings-notice" role="status">{agentSettingsNotice}</p>}</div>{agentSettingsUnchanged && !agentSettingsSaving ? <span className="settings-saved-label">设置已保存</span> : <button type="submit" disabled={agentSettingsSaving || runtimeUpdateChecking}>{agentSettingsSaving ? "正在保存设置…" : "保存 Agent 设置"}</button>}</div>
              <section className="settings-runtime-update" aria-labelledby="runtime-update-title"><div className="settings-runtime-update-row"><div><h3 id="runtime-update-title">运行环境更新</h3><p className="settings-help">检查当前 Agent 的版本，有更新时自动加载。请先结束任务中的工作。</p></div><button type="button" disabled={agentSettingsSaving || runtimeUpdateChecking} onClick={() => { void checkRuntimeUpdate(); }}>{runtimeUpdateChecking ? "正在检查更新…" : "检查更新"}</button></div>{runtimeUpdateNotice && <p className="settings-notice" role="status">{runtimeUpdateNotice}</p>}</section></form>
            {llmSettings && (
              <form className="provider-auth-card llm-settings-card" onSubmit={(event) => { void saveSystemLLM(event); }}>
                <div>
                  <p className="eyebrow">LLM API</p>
                  <h2>模型与 DeepSeek API 配置</h2>
                </div>
                <div className="llm-settings-status">
                  <span className={`llm-settings-badge ${llmSettings.configured ? "" : "unconfigured"}`}>
                    {llmSettings.managedByProxy
                      ? "LiteLLM Admin Gateway 托管"
                      : llmSettings.source === "database"
                        ? "Web 控制台已加密持久化"
                        : llmSettings.source === "env"
                          ? "环境变量提供默认值"
                          : "尚未配置 API Key"}
                  </span>
                  {!llmSettings.managedByProxy && llmSettings.maskedApiKey && <span>当前密钥：{llmSettings.maskedApiKey}</span>}
                  {llmSettings.updatedAt && <small>更新于 {new Date(llmSettings.updatedAt).toLocaleString("zh-CN")}</small>}
                </div>
                {llmSettings.managedByProxy ? (
                  <small>
                    当前平台由 LiteLLM Admin Gateway（{llmSettings.baseUrl || "http://tugantry-litellm:4000/v1"}，默认模型：{llmSettings.modelId}）统一托管上游密钥，不可在 Web 控制台覆盖。请通过个人资料页管理专属 Virtual Key 与用量统计。
                  </small>
                ) : llmSettings.canConfigure ? (
                  <>
                    <div className="llm-settings-grid">
                      <div className="llm-settings-field">
                        <label htmlFor="settings-llm-provider">模型服务商</label>
                        <LlmProviderSelect
                          id="settings-llm-provider"
                          value={llmProviderDraft}
                          disabled={llmSaving}
                          onChange={handleLlmProviderChange}
                        />
                      </div>
                      <label className="llm-settings-field" htmlFor="settings-llm-model-id">
                        默认模型 ID
                        <input id="settings-llm-model-id" value={llmModelIdDraft} onChange={(event) => setLlmModelIdDraft(event.target.value)} placeholder="deepseek-flash" disabled={llmSaving} required />
                      </label>
                    </div>
                    <label className="llm-settings-field" htmlFor="settings-llm-base-url">
                      API Endpoint (Base URL)
                      <input id="settings-llm-base-url" type="url" value={llmBaseUrlDraft} onChange={(event) => setLlmBaseUrlDraft(event.target.value)} placeholder="https://api.deepseek.com/v1" disabled={llmSaving} required />
                    </label>
                    <label className="llm-settings-field" htmlFor="settings-llm-models">
                      可用模型列表（逗号分隔）
                      <input id="settings-llm-models" value={llmModelsDraft} onChange={(event) => setLlmModelsDraft(event.target.value)} placeholder="deepseek-flash" disabled={llmSaving} />
                    </label>
                    <label className="llm-settings-field" htmlFor="settings-llm-api-key">
                      API Key
                      <input
                        id="settings-llm-api-key"
                        type="password"
                        value={llmApiKeyDraft}
                        onChange={(event) => setLlmApiKeyDraft(event.target.value)}
                        placeholder={llmSettings.source === "database" && llmSettings.maskedApiKey ? `已保存 ${llmSettings.maskedApiKey}（留空保持原密钥不变）` : "请输入 sk-..."}
                        autoComplete="off"
                        disabled={llmSaving}
                      />
                    </label>
                    <small>API Key 采用 AES-256-GCM 加密保存并动态同步到后端与运行时；保存在控制台的配置优先于环境变量默认值。</small>
                    {llmError && <p className="error" role="alert">{llmError}</p>}
                    {llmNotice && <p className="settings-notice" role="status">{llmNotice}</p>}
                    <button type="submit" disabled={llmSaving || (!llmApiKeyDraft.trim() && llmSettings.source !== "database")}>
                      {llmSaving ? "正在保存…" : "保存 LLM 配置"}
                    </button>
                  </>
                ) : (
                  <small>仅管理员可修改平台级 LLM API 配置；当前服务商：{llmSettings.provider}（{llmSettings.modelId}）。</small>
                )}
              </form>
            )}
            <MobileClientPanel request={authenticatedFetch} />
            {automationAPIEnabled && <form className="provider-auth-card automation-token-card" onSubmit={createAutomationToken}><div><p className="eyebrow">AUTOMATION API</p><h2>个人自动化 Token</h2></div><p>通过 API 操作你自己的项目、任务、Turn、等待队列和实时事件。Token 不能指定或冒充其他用户。</p><label htmlFor="automation-token-name">Token 名称</label><input id="automation-token-name" value={automationTokenName} onChange={(event) => setAutomationTokenName(event.target.value)} maxLength={80} autoComplete="off" disabled={automationTokenLoading} required />{automationTokenSecret && <div className="automation-token-secret"><code>{automationTokenSecret}</code><button type="button" onClick={() => { void copyAutomationToken(); }}>复制</button></div>}<small>有效期 14 天，Backend 只保存 SHA-256 哈希；明文仅创建时显示。默认授予当前用户 Automation API 的全部已启用 scope，所有请求均审计。</small>{automationTokenNotice && <p className="settings-notice" role="status">{automationTokenNotice}</p>}<button type="submit" disabled={automationTokenLoading || !automationTokenName.trim()}>{automationTokenLoading ? "处理中…" : "创建 Token"}</button>{automationTokens.length > 0 && <div className="automation-token-list">{automationTokens.map((token) => <article key={token.id}><span><strong>{token.name}</strong><small>有效至 {new Date(token.expiresAt).toLocaleString("zh-CN", { hour12: false })}{token.lastUsedAt ? ` · 最近使用 ${new Date(token.lastUsedAt).toLocaleString("zh-CN", { hour12: false })}` : ""}</small>{token.scopes && <small>{token.scopes.join(" · ")}</small>}</span><button className="danger" type="button" disabled={automationTokenLoading} onClick={() => { void revokeAutomationToken(token); }}>撤销</button></article>)}</div>}</form>}
          </div>
        </section>
      ) : skillsView ? (
        <section className="skills-workspace">
          <div className="archive-heading skills-heading"><div className="skills-heading-copy"><p className="eyebrow">SKILLS</p><h1>已安装的 Skills</h1><p>{`开关默认开启，修改从下次任务执行开始生效。可让 ${brand.assistantLabel} 将流程保存为个人 Skill，或导入 SKILL.md / ZIP。`}</p></div><div className="skills-heading-actions"><input ref={skillImportRef} type="file" accept=".zip,.md" hidden onChange={(event) => { const file = event.target.files?.[0]; event.target.value = ""; if (file) void importSkill(file); }} /><button type="button" disabled={skillTransferBusy || skillsLoading || !skillImportPolicy?.available} onClick={() => skillImportRef.current?.click()}>导入 Skill</button><button type="button" disabled={skillsLoading || skillTransferBusy} onClick={() => { void openSkills(); }}>刷新列表</button><button type="button" onClick={() => { setSkillsView(false); requestAnimationFrame(() => inputRef.current?.focus()); }}>返回任务</button></div></div>
          <p>{skillPolicyText(skillImportPolicy)}</p>
          {skillImportPolicy?.version === 1 && <p>当前运行环境版本较旧，更新后可支持更多素材和常见头部字段。<button type="button" onClick={() => { void openSettings(); }}>前往设置检查更新</button></p>}
          {skillTransferNotice && <p className="skill-transfer-notice" role="status">{skillTransferNotice}</p>}
          {skillsLoading ? <p className="archive-empty">正在读取 Runtime Skills 和授权状态…</p> : skills.length === 0 ? <p className="archive-empty">当前 Runtime 没有可展示的 Skill</p> : (
            <>{(["personal", "platform"] as const).map((origin) => <section key={origin}><h2>{origin === "personal" ? "我的 Skills" : "平台 Skills"}</h2>{origin === "personal" && !skills.some(skill => skill.origin === "personal") && <p>还没有个人 Skill。将成功执行的工作流程保存为 Skill 后，会显示在这里。</p>}<div className="skill-list">{skills.filter(skill => origin === "personal" ? skill.origin === "personal" : skill.origin !== "personal").map((skill) => (
              <article key={skill.id} className={!skill.userEnabled ? "disabled" : ""}>
                <div className="skill-title">
                  <h2>{skill.name}<small>（{skill.cli}）</small></h2>
                  <label className="skill-switch">
                    <input type="checkbox" checked={skill.userEnabled} disabled={skillSavingID !== null} onChange={() => { void toggleSkill(skill); }} aria-label={`${skill.userEnabled ? "关闭" : "开启"} ${skill.name}`} />
                    <span aria-hidden="true" />
                  </label>
                </div>
                <div className="skill-version"><strong>{skill.version.startsWith("v") || skill.version.startsWith("版本") ? skill.version : `v${skill.version}`}</strong><span>{skill.versionSource === "skill" ? "Skill 自身版本" : skill.versionSource === "tugantry" ? `${brand.name} 管理` : "版本来源暂不可用"}</span></div>
                <p>{skill.description}</p>
                {skill.origin !== "personal" && <button className="skill-help-link" type="button" onClick={() => { openHelp(`help-skill-${skill.id}`, true); }}>查看使用帮助</button>}
                {skill.origin === "personal" && <div className="skill-package-actions">
                  <button className="skill-help-link" type="button" disabled={skillTransferBusy} onClick={() => { void exportSkill(skill); }}>导出 ZIP</button>
                  <button className="skill-help-link" type="button" disabled={skillTransferBusy} title="删除此个人 Skill 及其辅助文件；如需保留，请先导出 ZIP" onClick={() => { void deleteSkill(skill); }}>删除 Skill</button>
                </div>}
                {skill.authorizationKind && <div className="skill-authorization"><span className={`authorization-${skill.authorizationState || "not_authorized"}`}>{skillAuthorizationLabel(skill.authorizationState, skill.authorizationKind, skill.effectiveSource)}</span><button type="button" onClick={() => { if (skill.authorizationKind === "gitea") { void openGiteaAuthorization(); } else if (skill.authorizationKind === "local-computer") openLocalComputerConfiguration(); else if (skill.authorizationKind === "integration" && skill.integrationProvider) { void openIntegrationAuthorization(skill.integrationProvider); } else if (skill.authorizationKind === "dingtalk") openDingTalkAuthorization(); else if (skill.authorizationKind === "wecom") openWeComAuthorization(); else if (skill.authorizationKind === "xiaohongshu") openXiaohongshuAuthorization(); }}>{skill.authorizationKind === "gitea" || skill.authorizationKind === "integration" ? "授权配置" : skill.authorizationKind === "local-computer" ? "配置" : ["authorized", "forbidden"].includes(skill.authorizationState || "") ? "查看授权" : "前往授权"}</button></div>}

                <div className="skill-status"><span className={skill.enabled && !["unavailable", "unconfigured", "not_authorized"].includes(skill.authorizationState || "") ? "enabled" : skill.userEnabled ? "installed" : "disabled"}>{!skill.userEnabled ? "已关闭" : !skill.enabled ? "当前模型不可用" : skill.authorizationState === "unavailable" ? "服务未部署" : ["unconfigured", "not_authorized"].includes(skill.authorizationState || "") ? "待配置" : "当前可用"}</span><small>{skillAvailabilityLabel(skill.availability)}</small></div>
              </article>
            ))}</div></section>)}</>
          )}
        </section>
      ) : archiveView ? (
        <section className="archive-workspace"><div className="archive-heading"><div><p className="eyebrow">ARCHIVE</p><h1>归档</h1><p>归档内容可以恢复，也可以从个人存储中永久删除。</p></div><button type="button" onClick={() => { setArchiveView(false); requestAnimationFrame(() => inputRef.current?.focus()); }}>返回任务</button></div>{archiveLoading ? <p className="archive-empty">正在加载归档内容…</p> : <div className="archive-columns"><section><h2>项目归档</h2>{archivedProjects.length === 0 ? <p className="archive-column-empty">暂无归档项目</p> : <div className="archived-task-list">{archivedProjects.map((project) => <article key={project.id}><div><strong>{project.name}</strong><small>{project.tasks.length} 个任务</small><time>{new Date(project.archivedAt).toLocaleString("zh-CN")}</time></div><div className="archive-actions"><button type="button" disabled={taskMutationId !== null} onClick={() => { restoreProject(project); }}>{taskMutationId === project.id ? "处理中" : "恢复"}</button><button className="danger" type="button" disabled={taskMutationId !== null} onClick={() => { deleteArchivedProject(project); }}>{taskMutationId === project.id ? "处理中" : "删除"}</button></div></article>)}</div>}</section><section><h2>任务归档</h2>{archivedTasks.length === 0 ? <p className="archive-column-empty">暂无归档任务</p> : <div className="archived-task-list">{archivedTasks.map((task) => <article key={task.id}><div><small>{task.projectName}</small><strong>{task.name}</strong><time>{new Date(task.archivedAt).toLocaleString("zh-CN")}</time>{task.projectArchived && <em>请先恢复所属项目</em>}</div><div className="archive-actions"><button type="button" disabled={taskMutationId !== null || task.projectArchived} onClick={() => { restoreTask(task); }}>{task.projectArchived ? "项目已归档" : taskMutationId === task.id ? "处理中" : "恢复"}</button><button className="danger" type="button" disabled={taskMutationId !== null} onClick={() => { deleteArchivedTask(task); }}>{taskMutationId === task.id ? "处理中" : "删除"}</button></div></article>)}</div>}</section></div>}</section>
      ) : !taskWorkspaceVisible ? null : runtimeEngineMismatch ? (
        <section className="runtime-engine-mismatch"><p className="eyebrow">AGENT RUNTIME</p><h1>当前任务 Agent 与当前 Agent Runtime 不一致</h1><p>当前任务使用 <strong>{selectedTask ? agentDisplayName(selectedTask.engine) : "Pi Agent"}</strong>，当前 Agent Runtime 是 <strong>{agentDisplayName(runtimeEngine)}</strong>。如果需要加载此任务，请在设置中更改 Agent Runtime。</p><button type="button" onClick={() => { void openSettings(); }}>前往设置</button></section>
      ) : taskWorkspaceVisible ? <><section className="conversation" ref={conversationRef}>
        {historyLoading && <div className="empty"><p className="eyebrow">LOADING</p><h1>正在加载任务历史…</h1></div>}
        {!historyLoading && selectedTask && (taskHistoryPages[selectedTask.id]?.hasMore || historyReadLoading) && <button type="button" className="history-page-status" disabled={historyReadLoading || taskHistoryPages[selectedTask.id]?.loadingOlder || running} onClick={() => { void loadOlderHistory(); }} aria-live="polite">{historyReadLoading ? "正在加载任务历史…" : taskHistoryPages[selectedTask.id]?.loadingOlder ? "正在加载更早记录…" : running ? "任务执行结束后可加载更早记录" : "点击加载更早记录"}</button>}
        {!historyLoading && messages.length === 0 && (!selectedTask || (taskHistoryPages[selectedTask.id] && !taskHistoryPages[selectedTask.id].hasMore)) && <PopularSkillsPanel skills={skills} loading={skillsLoading} unavailable={skillsLoadFailed || !popularityAvailable} />}
        {!historyLoading && selectedTask && !running && (historyReadError || error.startsWith("历史记录") || error === "无法读取任务历史会话" || !taskHistoryPages[selectedTask.id] && messages.length === 0) && <button type="button" className="history-page-status" onClick={() => retryVisibleHistory(selectedTask)}>重新读取历史</button>}
          {(!historyLoading || messages.length > 0) && messages.map((m, i) => (
            <ConversationMessageItem
              key={m.id}
              message={m}
              index={i}
              isLatest={i === messages.length - 1}
              hasNextSameHistoryTurn={messages[i + 1]?.historyTurnId === m.historyTurnId}
              canEdit={m.role === "user" && !m.guidance && !m.historyDetail?.detailCursor && !m.historyContent?.inputCursor && m.kind !== "chat" && m.engine === selectedTask?.engine && i === messages.length - 2 && !running}
              isCopied={copiedMessage === i}
              isCopyFailed={copyFailedMessage === i}
              running={running}
              historyLoading={historyLoading}
              historyDetailBusy={historyDetailBusy}
              fileBrowserEnabled={fileBrowserEnabled}
              taskId={selectedTaskId}
              shared={selectedTaskShared}
              sharedAsCollaborator={selectedTaskCollaborator}
              ownerUsername={selectedTaskOwner}
              expandedItems={selectedExpandedItems}
              onExpandedChange={handleProcessItemExpanded}
              historyFetcher={stableRuntimeFetch}
              onHistoryAccessDenied={handleHistoryAccessDenied}
              onHistoryReadState={handleHistoryReadState}
              onAppendHistoryContent={handleAppendHistoryContent}
              onLoadHistoryDetail={handleLoadHistoryDetail}
              onCopyMessage={handleCopyMessage}
              onEditMessage={handleEditMessage}
              onImagePreview={setImagePreview}
            />
          ))}
      </section>
      <form
        className={`composer ${voiceState !== "idle" ? "voice-active" : ""} ${goalMode ? "goal-active" : ""} ${composerFileDragActive ? "file-drag-active" : ""}`}
        onSubmit={submit}
        onDragEnter={(event) => {
          if (!selectedTask || composerInputDisabled || memberChatDraft || attachmentNotice?.blocked || !hasDraggedFiles(event.dataTransfer)) return;
          event.preventDefault();
          composerDragDepthRef.current += 1;
          setComposerFileDragActive(true);
        }}
        onDragOver={(event) => {
          if (!selectedTask || composerInputDisabled || memberChatDraft || attachmentNotice?.blocked || !hasDraggedFiles(event.dataTransfer)) return;
          event.preventDefault();
          event.dataTransfer.dropEffect = "copy";
        }}
        onDragLeave={(event) => {
          if (!hasDraggedFiles(event.dataTransfer)) return;
          composerDragDepthRef.current = Math.max(0, composerDragDepthRef.current - 1);
          if (composerDragDepthRef.current === 0) setComposerFileDragActive(false);
        }}
        onDrop={(event) => {
          if (!hasDraggedFiles(event.dataTransfer)) return;
          event.preventDefault();
          composerDragDepthRef.current = 0;
          setComposerFileDragActive(false);
          if (!selectedTask || composerInputDisabled || memberChatDraft || attachmentNotice?.blocked) return;
          const files = Array.from(event.dataTransfer.files || []);
          if (files.length > 0) addComposerFiles(files);
        }}
      >
        {composerFileDragActive && <div className="composer-drop-hint" role="status">松开鼠标上传文件（文档最大 {formatAttachmentBytes(composerPolicy.documentBytes)}，图片最大 {formatAttachmentBytes(composerPolicy.imageBytes)}）</div>}
        {conversationAwayFromBottom && !historyLoading && messages.length > 0 && <button className="conversation-jump-button" type="button" aria-label="滚动到最新消息" title="滚动到最新消息" onClick={jumpToLatestMessage}><ScrollToLatestIcon /></button>}
        {mentionMenuVisible && <div className="mention-menu" role="listbox" aria-label="选择聊天对象">{mentionOptions.map((participant, index) => <button key={`${participant.role}:${participant.username}`} type="button" role="option" aria-selected={index === activeMentionSelection} className={index === activeMentionSelection ? "active" : ""} onMouseDown={(event) => { event.preventDefault(); selectMention(participant.username); }}><span><strong>@{participant.username}</strong><small>{participant.displayName}</small></span>{participant.role === "owner" && <em>所有者</em>}</button>)}</div>}
        {pendingQueue && selectedTask && <div className="composer-recoverable-request" role="status">
          <span>{pendingQueue.phase === "writing" ? "正在加入等待…" : pendingQueue.phase === "checking" ? "正在查询入队结果…" : pendingQueue.notice}</span>
          {pendingQueue.draft && <details>
            <summary>查看本次提交{pendingQueue.draft.attachments.length > 0 && `（${pendingQueue.draft.attachments.length} 个附件）`}</summary>
            {pendingQueue.draft.text && <p>{pendingQueue.draft.text}</p>}
            {pendingQueue.draft.attachments.map(file => <small key={file.id}>{file.name}</small>)}
          </details>}
          {pendingQueue.phase === "unknown" && <>
            {!pendingQueue.draft && <small>如需重试，请先重新输入原文并选择原附件。</small>}
            <button type="button" onClick={() => { void queueSubmissions.recheck(queueScope, queueCallbacks(selectedTask)); }}>查询结果</button>
            <button type="button" disabled={!pendingQueue.draft && ((!input.trim() && !draftAttachments.length) || attachmentsUploading || attachmentsFailed || Boolean(attachmentCapacityError) || (draftAttachments.length > 0 && Boolean(attachmentNotice?.blocked)))} onClick={() => { void queueTaskPrompt(selectedTask, input, draftAttachments, true); }}>用原编号重试</button>
          </>}
        </div>}
        {(rejectedQueueDrafts[rejectedQueueKey] || []).map(({ id, draft, reason }) => <div className="composer-recoverable-request" role="status" key={id}>
          <span>{draft.text}{draft.attachments.length > 0 && ` · ${draft.attachments.length} 个附件`}</span><small>{reason}</small>
          <button type="button" disabled={!!input || draftAttachments.length > 0} onClick={() => {
            if (selectedTask && restoreQueueDraft(selectedTask.id, draft)) setRejectedQueueDrafts(current => ({ ...current, [rejectedQueueKey]: current[rejectedQueueKey].filter(item => item.id !== id) }));
          }}>恢复草稿</button>
        </div>)}
        {visibleQueuedPrompts.length > 0 && <ol className="prompt-queue" aria-label="等待执行的请求">{visibleQueuedPrompts.map((queued) => {
          const canManage = !selectedTask?.sharedAsCollaborator || queued.actorUsername === username;
          return <li key={queued.id} className={draggingQueuedPromptId === queued.id ? "dragging" : ""} onDragOver={(event) => queueDragOver(event, queued)} onDrop={(event) => { if (selectedTask && canManage) queueDrop(event, selectedTask, queued); }}>
            {queued.status === "waiting" && canManage ? <button className="queue-drag-handle" type="button" draggable aria-label={`拖动排序：${queued.text}`} title="拖动排序；也可用上下方向键" onDragStart={(event) => { setDraggingQueuedPromptId(queued.id); event.dataTransfer.effectAllowed = "move"; event.dataTransfer.setData("text/plain", queued.id); }} onDragEnd={() => setDraggingQueuedPromptId(null)} onKeyDown={(event) => { if (selectedTask) queueHandleKeyDown(event, selectedTask, queued); }}><QueueDragIcon /></button> : <span className="queue-status-icon"><QueueIcon /></span>}
            <span className="queue-prompt-text">{queued.text}<small>{queued.status === "waiting" ? "等待执行" : queued.status === "steering" ? "引导结果待确认" : queued.status === "dispatching" ? "正在启动" : "正在执行"}</small>{(queued.attachmentIds?.length || 0) > 0 && <small>{queued.attachmentIds?.length} 个附件</small>}</span>
            {["waiting", "steering"].includes(queued.status) && canManage && <span className="queue-item-actions">{running && <button className="queue-steer" type="button" disabled={queueActionIds.has(queued.id)} aria-label={`调整方向：${queued.text}`} title={queued.status === "steering" ? "重新调整方向" : "调整方向"} onClick={() => { if (selectedTask) void steerTaskQueuedPrompt(selectedTask, queued); }}><SteerIcon /><span>调整方向</span></button>}<button className="queue-delete" type="button" disabled={queueActionIds.has(queued.id)} aria-label={`取消等待：${queued.text}`} title="取消等待" onClick={() => { if (selectedTask) void deleteTaskQueuedPrompt(selectedTask, queued.id); }}><TrashIcon /></button></span>}
          </li>;
        })}</ol>}
        {(selectedTask ? recoverableAttachmentPrompts[selectedTask.id] || [] : []).map(item => <div className="composer-recoverable-request" key={item.id} role="status"><span>{item.message} · {item.attachmentIds.length} 个附件</span><small>{attachmentFailureMessage(item.errorCode)}，原请求和附件已保留。</small>{(!selectedTask?.shared || item.actorUsername === username) && <><button type="button" disabled={Boolean(input.trim()) || draftAttachments.length > 0} title="请先发送或清空当前草稿" onClick={() => { if (selectedTask) void restoreAttachmentPrompt(selectedTask, item); }}>恢复到输入框</button><button type="button" onClick={() => { if (selectedTask) void deleteTaskQueuedPrompt(selectedTask, item.id); }}>放弃这次请求</button></>}</div>)}
        {(attachmentCapability?.state === "legacy" || attachmentCapability?.reason === "runtime_update_required") && !memberChatDraft && <div className="composer-attachment-upgrade" role="status">
          <p>{selectedTask?.sharedAsCollaborator ? "请任务所有者更新运行环境。" : "建议更新运行环境。"}更新后每条消息最多上传 10 个附件，文档单个最大 50 MiB，图片单张最大 15 MiB。</p>
          <p>更新前仍可按当前规则上传：最多 {composerPolicy.maxCount} 个附件，文档单个 {formatAttachmentBytes(composerPolicy.documentBytes)}，图片单张 {formatAttachmentBytes(composerPolicy.imageBytes)}。</p>
          {selectedTask?.sharedAsCollaborator
            ? <button type="button" onClick={() => setAttachmentPolicyRetry(value => value + 1)}>重新检查额度</button>
            : <button type="button" onClick={() => { void openSettings(); }}>前往设置更新</button>}
        </div>}
        {draftAttachments.length > 0 && <div className="composer-media-row">
          <div className="composer-attachments" aria-label="待发送附件">{draftAttachments.map((attachment) => <figure className={attachment.status} key={attachment.id}><button className="attachment-preview-button" type="button" aria-label={`查看附件 ${attachment.name || "待发送附件"}`} onClick={() => { if (attachment.mimeType.startsWith("image/")) setImagePreview({ src: attachment.localUrl || attachment.url, name: attachment.name || "待发送图片" }); }} title={attachment.name}>{attachment.mimeType.startsWith("image/") ? <img src={attachment.localUrl || attachment.url} alt={attachment.name || "待发送图片"} /> : <span className="composer-file-name">📄<br />{attachment.name}</span>}</button><button className="attachment-remove" type="button" aria-label={`移除附件 ${attachment.name}`} onClick={() => { if (selectedTask) removeDraftAttachment(selectedTask, attachment); }}>×</button>{attachment.status !== "ready" && <figcaption>{attachment.status === "preparing" ? "处理中…" : attachment.status === "queued" ? "等待上传" : attachment.status === "uploading" ? (attachment.stage === "verifying" ? "校验中…" : typeof attachment.progress === "number" ? `上传中 ${attachment.progress}%` : "上传中…") : "上传失败"}</figcaption>}{attachment.status === "uploading" && typeof attachment.progress === "number" && <div className="composer-upload-progress" aria-hidden="true"><div className="composer-upload-progress-bar" style={{ width: `${attachment.progress}%` }} /></div>}</figure>)}</div>
        </div>}
        <div className="composer-attachment-details" aria-live="polite">
          {draftAttachments.map(attachment => <div key={attachment.id}><span className="composer-full-filename">{attachment.name}</span>{attachment.error && <span className="error">{attachment.error}</span>}{attachment.status === "failed" && attachment.file && <button type="button" onClick={() => { if (selectedTask) retryAttachment(selectedTask, attachment); }}>重试</button>}</div>)}
          {Array.from(new Set(draftAttachments.map(item => item.notice).filter((text): text is string => Boolean(text)))).map((text, index) => <p key={index} className="composer-attachment-notice" role="status">{text}</p>)}
          {draftAttachments.length > 0 && <small>{draftAttachments.length}/{composerPolicy.maxCount} 个 · {formatAttachmentBytes(draftAttachments.reduce((total, item) => total + item.size, 0))}{composerPolicy.version < 3 ? `/${formatAttachmentBytes(composerPolicy.totalBytes)}` : ""}{composerPolicy.version === 2 ? ` · 图片合计最多 ${formatAttachmentBytes(composerPolicy.imageTotalBytes)}` : ""}</small>}
          {attachmentCapacityError && <p className="error">{attachmentCapacityError}；已选文件保留，请移除部分附件或重新检查额度。</p>}
          {!attachmentCapacityError && attachmentImageWarning && <p className="composer-attachment-warning" role="status">{attachmentImageWarning}</p>}
          {attachmentNotice && draftAttachments.length > 0 && <small aria-busy={attachmentNotice.loading}>{attachmentNotice.message}{attachmentNotice.retry && <button type="button" onClick={() => setAttachmentPolicyRetry(value => value + 1)}>重新检查额度</button>}</small>}
        </div>
        <textarea ref={inputRef} aria-describedby={unassignedComposer ? "unassigned-task-hint" : undefined} rows={2} value={input} onPaste={pasteImages} onChange={(e) => { updateComposerInput(e.target.value); }} onKeyDown={(e) => {
        // Some IMEs report the confirming Enter only through keyCode 229.
        if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return;
        if (!selectedTask) return;
        if (mentionMenuVisible) {
          if (e.key === "ArrowDown") { e.preventDefault(); setMentionSelection((current) => (current + 1) % mentionOptions.length); return; }
          if (e.key === "ArrowUp") { e.preventDefault(); setMentionSelection((current) => (current - 1 + mentionOptions.length) % mentionOptions.length); return; }
          if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); selectMention(mentionOptions[activeMentionSelection].username); return; }
          if (e.key === "Escape") { e.preventDefault(); setMentionDismissed(true); return; }
        }
        const recent = messages.filter((message) => message.role === "user").map((message) => message.text).slice(-10);
        if (editingLatest && (e.key === "ArrowUp" || e.key === "ArrowDown")) return;
        if (e.key === "ArrowUp" && recent.length > 0 && (e.currentTarget.selectionStart === 0 || !input.includes("\n"))) {
          e.preventDefault(); if (inputHistoryIndexRef.current < 0) inputHistoryDraftRef.current = input;
          inputHistoryIndexRef.current = (inputHistoryIndexRef.current + 1) % recent.length;
          setInput(recent[recent.length - 1 - inputHistoryIndexRef.current]); return;
        }
        if (e.key === "ArrowDown" && inputHistoryIndexRef.current >= 0 && !input.includes("\n")) {
          e.preventDefault(); inputHistoryIndexRef.current--;
          setInput(inputHistoryIndexRef.current < 0 ? inputHistoryDraftRef.current : recent[recent.length - 1 - inputHistoryIndexRef.current]); return;
        }
        if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); e.currentTarget.form?.requestSubmit(); }
        }} placeholder={editingLatest ? "编辑最新一条工作请求…" : goalMode ? "输入希望持续完成的目标…" : selectedTask?.shared ? "输入工作请求，或输入 @ 发起成员聊天…" : "输入工作请求…"} maxLength={32000} disabled={composerInputDisabled}/>
        {unassignedComposer ? <UnassignedTaskActions
          projects={projects} sharedTasks={sharedTasks} needsCheck={creationNeedsCheck}
          busy={Boolean(creatingTaskProjectId || newProjectLoading || checkingCreation)}
          onSelect={task => { void selectTask(task); }} onNewProject={openNewProject}
          onCheck={() => { void checkCreationResult(); }}
          onCreate={project => { void createTask(project, { name: `任务 ${project.tasks.length + 1}`, objectType: "", objectId: "" }); }}
        /> : voiceState === "idle" ? <div className="composer-actions"><span className="composer-mode-controls"><input ref={composerFileRef} type="file" multiple hidden accept=".png,.jpg,.jpeg,.pdf,.doc,.docx,.xls,.xlsx,.ppt,.pptx,.txt,.md,.csv,.json,.zip" onChange={(event) => { const files = Array.from(event.target.files || []); event.target.value = ""; addComposerFiles(files); }} /><button className="composer-upload-button" type="button" aria-label="上传文件" title={`最多 ${composerPolicy.maxCount} 个附件；文档单个 ${formatAttachmentBytes(composerPolicy.documentBytes)}，图片单张 ${formatAttachmentBytes(composerPolicy.imageBytes)}`} disabled={composerInputDisabled || memberChatDraft || attachmentNotice?.blocked || draftAttachments.length >= composerPolicy.maxCount} onClick={() => composerFileRef.current?.click()}><svg className="composer-upload-icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M12 5v14M5 12h14" /></svg></button><button className={`goal-mode-button ${goalMode ? "active" : ""}`} type="button" aria-label={goalMode ? "取消目标模式" : "开启目标模式"} aria-pressed={goalMode} title={goalMode ? "取消目标模式" : "将这次输入设为持续目标"} disabled={historyLoading || !selectedTask || memberChatDraft || queueing} onClick={() => { setGoalMode((current) => !current); setEditingLatest(false); requestAnimationFrame(() => inputRef.current?.focus()); }}><GoalIcon /><span>目标</span></button><small>{pendingQueue ? "可继续写下一条，上一条确认后可提交" : memberChatDraft ? "成员聊天 · 不会发送给 Agent" : queueing ? "Enter 加入等待队列 · Shift+Enter 换行" : goalMode ? "目标模式 · 完成或阻塞前自动继续" : editingLatest ? "提交后将重新运行并覆盖最新回答" : "Enter 发送 · Shift+Enter 换行 · ↑ 最近请求"}</small></span><span className="composer-submit-controls">{selectedTask && !memberChatDraft && <ContextUsageIndicator taskId={selectedTask.id} usage={taskContextUsageById[selectedTask.id]} />}{asrEnabled && <button className="voice-button" type="button" aria-label="开启语音输入" title="语音输入" disabled={historyLoading || !selectedTask} onClick={() => { void startVoiceInput(); }}><MicrophoneIcon /></button>}{running && <button type="button" className="stop" onClick={() => { if (selectedTask) void stopTaskRun(selectedTask); }}>停止</button>}<button
          type="submit"
          onPointerDown={event => {
            // Firefox can blur the textarea on a second press after this button becomes disabled.
            if (event.currentTarget.disabled && event.button === 0 && document.activeElement === inputRef.current) {
              event.preventDefault();
            }
          }}
          disabled={Boolean(pendingQueue) || (!input.trim() && draftAttachments.length === 0) || attachmentsUploading || attachmentsFailed || Boolean(attachmentCapacityError) || (draftAttachments.length > 0 && Boolean(attachmentNotice?.blocked)) || historyLoading || !selectedTask}
        >{pendingQueue ? "等待确认" : memberChatDraft ? "发送消息" : queueing ? "加入等待" : goalMode ? "开始目标" : editingLatest ? "重新运行" : "发送"}</button></span></div> : <div className="voice-input" role="status" aria-live="polite" aria-label={voiceState === "starting" ? "正在连接语音识别服务" : voiceState === "transcribing" ? "正在完成语音识别" : "正在录音"}><span className={`voice-waveform ${voiceState === "listening" ? "recording" : "pending"}`} aria-hidden="true">{voiceWaveform.map((level, index) => <span key={index} style={{ height: level > 0.015 ? `${Math.max(3, Math.round(level * 34))}px` : 0 }} />)}</span><time>{voiceDuration(voiceElapsed)}</time><button className="voice-stop" type="button" aria-label="停止并识别语音" title="停止并识别" disabled={voiceState !== "listening"} onClick={stopVoiceInput}><span aria-hidden="true" /></button></div>}
        {unassignedComposer && taskCreationError && <p className="error" role="alert">{taskCreationError}</p>}
        {visibleError && <div className="composer-error-row" role="alert"><p className="error">{visibleError}</p>{visibleError.includes("个人存储空间已满") && !selectedTask?.sharedAsCollaborator && <span className="composer-error-actions"><button type="button" onClick={() => { void openProfile(); }}>去清理空间</button><button type="button" onClick={() => { void openArchive(); }}>查看归档</button></span>}</div>}
      </form></> : null}
    </section>
    {imagePreview && <div className="image-lightbox" role="dialog" aria-modal="true" aria-label={`查看图片 ${imagePreview.name}`} onClick={() => setImagePreview(null)} onKeyDown={(event) => { if (event.key === "Escape") setImagePreview(null); }}><div className="image-lightbox-content" onClick={(event) => event.stopPropagation()}><img src={imagePreview.src} alt={imagePreview.name} onClick={() => setImagePreview(null)} /><button type="button" autoFocus aria-label="关闭图片预览" onClick={() => setImagePreview(null)}>×</button></div></div>}
  </main>;
}
