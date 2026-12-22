import { useState } from "react";

type TaskOption = { id: string; name: string; projectName?: string; ownerDisplayName?: string; ownerUsername?: string };
type ProjectOption<T> = { id: string; name: string; tasks: T[] };

export function UnassignedTaskActions<T extends TaskOption, P extends ProjectOption<T>>({
  projects, sharedTasks, busy, needsCheck, onCheck, onSelect, onCreate, onNewProject,
}: {
  projects: P[]; sharedTasks: T[]; busy: boolean; needsCheck: boolean;
  onCheck: () => void; onSelect: (task: T) => void; onCreate: (project: P) => void; onNewProject: () => void;
}) {
  const [projectId, setProjectId] = useState("");
  const [taskId, setTaskId] = useState("");
  const options = projects.flatMap(project => project.tasks.map(task => ({ task, label: project.name + " · " + task.name })));
  for (const task of sharedTasks) {
    const owner = task.ownerDisplayName || task.ownerUsername || "共享成员";
    options.push({ task, label: [owner + "共享", task.projectName, task.name].filter(Boolean).join(" · ") });
  }
  const project = projects.length === 1 ? projects[0] : projects.find(item => item.id === projectId);
  const chosen = options.find(option => option.task.id === taskId);
  let controls;
  let hint;
  if (needsCheck) {
    hint = "创建结果待确认，请先核对任务列表。";
    controls = <button type="button" disabled={busy} onClick={onCheck}>{busy ? "正在核对…" : "核对任务列表"}</button>;
  } else if (options.length) {
    hint = "请选择接收这段内容的任务。";
    controls = <>
      <select aria-label="接收内容的任务" value={chosen?.task.id || ""} onChange={event => setTaskId(event.target.value)}>
        <option value="">请选择任务</option>
        {options.map(({ task, label }) => <option key={task.id} value={task.id}>{label}</option>)}
      </select>
      <button type="button" disabled={!chosen} onClick={() => chosen && onSelect(chosen.task)}>选择任务</button>
    </>;
  } else if (projects.length) {
    hint = "先新建任务，即可发送这段内容。";
    controls = <>
      {projects.length > 1 && <select aria-label="新任务所属项目" disabled={busy} value={project?.id || ""} onChange={event => setProjectId(event.target.value)}>
        <option value="">请选择项目</option>
        {projects.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select>}
      <button type="button" disabled={busy || !project} onClick={() => project && onCreate(project)}>{busy ? "正在创建…" : "新建任务"}</button>
    </>;
  } else {
    hint = "先新建项目，即可在项目的第一个任务中发送。";
    controls = <button type="button" disabled={busy} onClick={onNewProject}>新建项目</button>;
  }
  return <div className="composer-actions unassigned-task-actions">
    <small id="unassigned-task-hint">{hint}</small>
    <span className="composer-submit-controls">{controls}</span>
  </div>;
}
