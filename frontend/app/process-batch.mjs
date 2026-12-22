const editTools = new Set(["apply_patch", "edit", "filechange", "write", "write_file"]);
const readTools = new Set(["read", "read_file", "view_image"]);
const commandTools = new Set(["bash", "commandexecution", "exec_command", "shell"]);

function normalizedToolName(value) {
  return typeof value === "string" ? value.trim().toLowerCase() : "";
}

function oneLine(value) {
  return typeof value === "string" ? value.replace(/\s+/g, " ").trim() : "";
}

export function processStepPreview(step, maxLength = 240) {
  const value = step?.type === "tool" ? step.summary : step?.text;
  const preview = oneLine(value);
  return preview.length > maxLength ? `${preview.slice(0, maxLength - 1)}…` : preview;
}

export function processBatchSummary(steps, running) {
  const processSteps = steps.filter((step) => step?.type === "thinking" || step?.type === "tool");
  const latest = processSteps.at(-1);
  const preview = processStepPreview(latest);

  if (running) {
    return {
      label: latest?.type === "tool" ? "正在执行" : "正在思考",
      preview,
    };
  }

  const names = new Set(processSteps.filter((step) => step.type === "tool").map((step) => normalizedToolName(step.name)));
  const labels = [];
  if ([...names].some((name) => editTools.has(name))) labels.push("编辑了文件");
  if ([...names].some((name) => readTools.has(name))) labels.push("读取了文件");
  if ([...names].some((name) => commandTools.has(name))) labels.push("执行了命令");
  if (names.size > 0 && labels.length === 0) labels.push("执行了工具");

  return {
    label: labels.length > 0 ? labels.join(" · ") : "思考完成",
    preview,
  };
}

export function groupProcessTimeline(steps) {
  const timeline = [];
  let currentProcess = null;

  for (const step of steps) {
    if (step?.type === "history-process") {
      currentProcess = null;
      timeline.push({ kind: "history-process", id: `process-${step.id}`, step });
      continue;
    }
    if (step?.type === "thinking" || step?.type === "tool") {
      if (!currentProcess) {
        currentProcess = { kind: "process", id: `process-${step.id}`, steps: [] };
        timeline.push(currentProcess);
      }
      currentProcess.steps.push(step);
      continue;
    }
    if (step?.type === "answer") {
      currentProcess = null;
      timeline.push({ kind: "answer", id: `answer-${step.id}`, step });
      continue;
    }
    if (step?.type === "artifact") {
      currentProcess = null;
      timeline.push({ kind: "artifact", id: `artifact-${step.kind}-${step.id}`, step });
      continue;
    }
    if (step?.type === "compaction") {
      currentProcess = null;
      timeline.push({ kind: "compaction", id: `compaction-${step.id}`, step });
    }
  }

  return timeline;
}
