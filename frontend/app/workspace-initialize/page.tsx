"use client";

import { useEffect, useRef, useState } from "react";
import { useBrand } from "../brand-provider";
import { EmptyWorkspaceRecovery, WorkspaceInitializationFrame, WorkspaceSymbol } from "../empty-workspace-recovery";
import { createInitializationFlow, type InitializationFlow, type InitializationState } from "./flow.mjs";

export default function WorkspaceInitializePage() {
  const brand = useBrand();
  const [state, setState] = useState<InitializationState>({ phase: "loading" });
  const flow = useRef<InitializationFlow | null>(null);
  useEffect(() => {
    const current = createInitializationFlow(fetch, setState, brand.name);
    flow.current = current;
    void current.check();
    return () => { current.dispose(); if (flow.current === current) flow.current = null; };
  }, [brand.name]);

  if ((state.phase === "eligible" || state.phase === "initializing") && state.attemptId) {
    return <EmptyWorkspaceRecovery key={state.attemptId} attemptId={state.attemptId} account={state.account || ""}
      initializing={state.phase === "initializing"}
      onInitialize={(attempt) => { void flow.current?.initialize(attempt); }}
      onCheck={() => { void flow.current?.check(); }} />;
  }
  const title = state.phase === "loading" ? "正在读取工作空间状态"
    : state.phase === "login" ? `请先登录你的 ${brand.name} 账号`
    : state.phase === "ready" ? "工作空间已就绪"
    : state.phase === "unknown" ? "初始化结果待确认"
    : state.phase === "blocked" ? "暂不能在这里初始化" : "暂时无法读取状态";
  return <WorkspaceInitializationFrame>
    <section className="empty-restore-card" aria-labelledby="empty-restore-title" aria-busy={state.phase === "loading"}>
      <div className="empty-restore-symbol"><WorkspaceSymbol /></div>
      <p className={`empty-restore-status${state.phase === "loading" ? " initializing" : ""}`} role="status"><span />工作空间初始化</p>
      <h1 id="empty-restore-title">{title}</h1>
      {state.account && <p className="empty-restore-account">当前账号：{state.account}</p>}
      <p className="empty-restore-description">{state.phase === "loading" ? "正在读取本人工作空间状态，此步骤不会触发初始化。"
        : state.phase === "login" ? "请在新标签页完成登录，再回到本页重新检查。此入口只处理当前登录账号的工作空间。"
        : state.message}</p>
      <div className="empty-restore-actions">
        {state.phase === "login" && <a className="empty-restore-primary" href={state.loginPath} target="_blank" rel="noopener noreferrer">{`登录 ${brand.name}`}<span aria-hidden="true">↗</span></a>}
        {state.phase === "ready" && <a className="empty-restore-primary" href="/">进入工作空间<span aria-hidden="true">→</span></a>}
        {state.phase !== "loading" && state.phase !== "ready" && <button type="button" className="empty-restore-secondary" onClick={() => { void flow.current?.check(); }}>{state.phase === "unknown" ? "重新查询状态" : "重新检查"}</button>}
        {state.phase !== "login" && state.phase !== "ready" && <a className="empty-restore-secondary" href="/">{`返回 ${brand.name}`}</a>}
      </div>
    </section>
  </WorkspaceInitializationFrame>;
}
