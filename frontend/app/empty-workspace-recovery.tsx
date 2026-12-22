"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { useBrand } from "./brand-provider";

type Props = {
  attemptId: string;
  account: string;
  initializing?: boolean;
  onInitialize: (attemptId: string) => void;
  onCheck: () => void;
};

export function WorkspaceSymbol() {
  return <svg viewBox="0 0 48 48" fill="none" aria-hidden="true">
    <path d="M8 14a4 4 0 0 1 4-4h8l5 5h11a4 4 0 0 1 4 4v16a4 4 0 0 1-4 4H12a4 4 0 0 1-4-4V14Z" stroke="currentColor" strokeWidth="2" strokeLinejoin="round" />
    <path d="M17 25h14M17 31h8" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
  </svg>;
}

export function WorkspaceInitializationFrame({ children }: { children: ReactNode }) {
  const brand = useBrand();
  return <main className="empty-restore-shell"><div className="empty-restore-layout">
    <div className="empty-restore-brand"><img src={brand.logoSrc} width={36} height={36} alt="" /><span>{brand.name}<span className="empty-restore-brand-divider" />个人工作空间</span></div>
    {children}
    <p className="empty-restore-help">需要找回历史项目或任务？请联系管理员协助恢复。</p>
  </div></main>;
}

export function EmptyWorkspaceRecovery({ attemptId, account, initializing = false, onInitialize, onCheck }: Props) {
  const [confirming, setConfirming] = useState(false);
  const [acknowledged, setAcknowledged] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  const initializeButton = useRef<HTMLButtonElement>(null);
  const dialogTitle = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    const element = dialog.current;
    if (!confirming || !element) return;
    element.showModal();
    dialogTitle.current?.focus();
    return () => {
      element.close();
      initializeButton.current?.focus();
    };
  }, [confirming]);

  return <WorkspaceInitializationFrame>
      <section className="empty-restore-card" aria-labelledby="empty-restore-title" aria-busy={initializing}>
        <div className="empty-restore-symbol"><WorkspaceSymbol /></div>
        <p className={`empty-restore-status${initializing ? " initializing" : ""}`} role="status"><span />{initializing ? "正在检查并初始化" : "等待本人确认"}</p>
        <h1 id="empty-restore-title">{initializing ? "正在准备你的工作空间" : "工作空间初始化"}</h1>
        <p className="empty-restore-account">当前账号：{account}</p>
        <p className="empty-restore-description">{initializing ? <>正在检查工作空间，符合条件后补齐默认项目和任务。<br />完成后即可进入工作空间，请稍候。</> : <>工作空间缺少必要的初始化信息。<br />检查通过后，可补齐默认项目和任务。</>}</p>
        <div className="empty-restore-assurance">
          <svg viewBox="0 0 24 24" fill="none" aria-hidden="true"><path d="m12 3 7 3v5c0 5-7 9-7 9s-7-4-7-9V6l7-3Z" stroke="currentColor" strokeWidth="1.6" /><path d="m8.5 11.5 2.5 2.5 4.5-5" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" /></svg>
          <span>检查通过后才会初始化，现有文件和备份会保留。</span>
        </div>
        <div className="empty-restore-actions">
          <button ref={initializeButton} type="button" className="empty-restore-primary" disabled={initializing} onClick={() => { setAcknowledged(false); setConfirming(true); }}>{initializing ? "正在处理…" : <>检查并初始化<span aria-hidden="true">→</span></>}</button>
          <button type="button" className="empty-restore-secondary" disabled={initializing} onClick={onCheck}>重新检查</button>
        </div>
      </section>
    {confirming && <dialog ref={dialog} className="empty-restore-dialog" aria-labelledby="empty-restore-confirm-title" aria-describedby="empty-restore-confirm-description empty-restore-confirm-note" onCancel={() => setConfirming(false)}>
      <div className="empty-restore-dialog-body">
        <div className="empty-restore-dialog-heading"><div className="empty-restore-symbol small"><WorkspaceSymbol /></div><button type="button" className="empty-restore-close" aria-label="取消初始化" onClick={() => setConfirming(false)}>×</button></div>
        <h2 ref={dialogTitle} tabIndex={-1} id="empty-restore-confirm-title">初始化这个工作空间？</h2>
        <div id="empty-restore-confirm-note" className="empty-restore-note">
          <svg viewBox="0 0 24 24" fill="none" aria-hidden="true"><path d="m12 3 10 18H2L12 3Z" stroke="currentColor" strokeWidth="1.7" strokeLinejoin="round" /><path d="M12 9v5m0 3h.01" stroke="currentColor" strokeWidth="2" strokeLinecap="round" /></svg>
          <div><strong>初始化不会找回历史项目和任务</strong><p>如果需要恢复以前的项目、任务或对话，请取消并联系管理员。</p></div>
        </div>
        <p id="empty-restore-confirm-description" className="empty-restore-dialog-description">系统会先检查工作空间。只有确认符合条件，才会进行下面的操作。</p>
        <div className="empty-restore-outcomes">
          <div><span aria-hidden="true">01</span><p><strong>创建默认项目和任务</strong><small>创建“项目 1”和“任务 1”。</small></p></div>
          <div><span aria-hidden="true">02</span><p><strong>保留现有文件与备份</strong><small>不会覆盖已有内容；检查未通过时会停止。</small></p></div>
        </div>
      </div>
      <footer className="empty-restore-dialog-footer">
        <label className="empty-restore-acknowledgement"><input type="checkbox" checked={acknowledged} onChange={(event) => setAcknowledged(event.target.checked)} /><span>我已了解，初始化不会找回历史记录。</span></label>
        <div className="empty-restore-dialog-actions">
          <button type="button" className="empty-restore-secondary" onClick={() => setConfirming(false)}>取消</button>
          <button type="button" className="empty-restore-primary" disabled={!acknowledged || initializing} onClick={() => { if (!acknowledged || initializing) return; setConfirming(false); onInitialize(attemptId); }}>确认并初始化</button>
        </div>
      </footer>
    </dialog>}
  </WorkspaceInitializationFrame>;
}
