import { useState, type FormEvent } from "react";

export const taskTypes = { direct: "直接填写任务名称" };
export type TaskDraft = { name: string; objectType: string; objectId: string };
export function TaskCreation({ projectName, defaultName, busy, error, onCreate, onCancel }: { projectName: string; defaultName: string; busy: boolean; error: string; onCreate: (draft: TaskDraft) => void; onCancel: () => void }) {
  const [name, setName] = useState(defaultName);
  const taskName = name.trim();
  const valid = taskName.length > 0 && [...taskName].length <= 80;
  function submit(event: FormEvent) { event.preventDefault(); if (valid && !busy) onCreate({ name: taskName, objectType: "", objectId: "" }); }
  return <section className="new-project-workspace task-creation" aria-labelledby="create-task-title">
    <div className="archive-heading"><div><p className="eyebrow">NEW TASK</p><h1 id="create-task-title">创建任务</h1><p>所属项目：{projectName}</p></div><button type="button" disabled={busy} onClick={onCancel}>返回任务</button></div>
    <form className="project-form-card new-project-card" onSubmit={submit}>
      <label>任务名称<input autoFocus value={name} maxLength={80} disabled={busy} required onChange={event => setName(event.target.value)} /></label>
      {error && <p role="alert" className="error">{error}</p>}
      <div className="settings-actions"><button type="button" disabled={busy} onClick={onCancel}>取消</button><button type="submit" disabled={busy || !valid}>{busy ? "正在创建…" : "创建任务"}</button></div>
    </form>
  </section>;
}
