// Drive the real CLI/SDK with reproducible model decisions. Each prompt gets fresh state.
export function previewScenario(scenario, cli, quote) {
  let calls = 0, reads = 0, drafts = 0, recoveryReads = 0, paused = false, retried = false;
  let vatStage = "metadata", completePasses = 0;
  const title = "审阅本轮改动", description = "已逐页审阅，提交人工核对。";
  const readTool = "scm_continue_pr_reading", draftTool = "scm_prepare_current_pr_preview";
  const metadata = 'let s="";process.stdin.setEncoding("utf8");process.stdin.on("data",v=>s+=v);process.stdin.on("end",()=>{const {patch,...page}=JSON.parse(s);console.log(JSON.stringify({...page,metadataOnly:true}));})';
  const summarize = " | " + quote(process.execPath) + " -e " + quote(metadata);
  const tool = (name, args = {}) => ({ type: "toolCall", id: `scm-preview-${calls}`, name, arguments: args });
  const shell = cmd => tool("bash", { command: cli + " " + cmd });
  const stop = () => ({ type: "text", text: "本段结束" });
  return (messages, names) => {
    calls++;
    if (calls > 65) return stop();
    let page, summary;
    for (const message of messages) {
      if (message.role !== "toolResult") continue;
      try {
        const result = JSON.parse(message.content[0].text);
        if (typeof result.patch === "string") page = result;
        if (result.metadataOnly) summary = result;
      } catch { /* Tool errors have no JSON page. */ }
    }
    const read = (previous, offset = previous?.nextOffset) => "pr-diff --purpose prepare-pr" + (previous ? ` --diff-key ${previous.diffKey} --offset ${offset}` : "");
    const draft = (key, t = title, d = description) => `prepare-pr --diff-key ${key} --title ${quote(t)} --description ${quote(d)}`;
    if (names.includes(readTool)) {
      if (scenario === "restart_pause" && recoveryReads === 1 && !paused) { paused = true; return stop(); }
      recoveryReads++;
      return tool(readTool);
    }
    if (names.includes(draftTool)) {
      drafts++;
      if (scenario === "legacy_correct") return tool("bash", { command: "scm " + draft(page.diffKey, drafts === 1 ? "审".repeat(41) : title) });
      return tool(draftTool, { title, description: scenario === "native_correct" && drafts === 1 ? "文".repeat(2667) : description });
    }
    if (!names.includes("bash")) return stop();
    if (scenario === "file_limit" || scenario === "no_changes") return calls === 1 ? shell(read()) : stop();
    if (scenario === "vat_offset") {
      if (vatStage === "metadata") {
        if (!summary?.complete) return shell(read(summary) + summarize);
        vatStage = "offset";
        return shell(draft(summary.diffKey));
      }
      if (vatStage === "offset") { vatStage = "restart"; return shell(read(summary, 0)); }
      if (vatStage === "restart") { vatStage = "full"; return shell(read()); }
      if (vatStage === "done") return stop();
      if (!page.complete) return shell(read(page));
      vatStage = ++completePasses === 2 ? "done" : "restart";
      return shell(draft(page.diffKey));
    }
    if (scenario === "restart_pause" && reads >= 2) {
      if (retried) return stop();
      retried = true;
      return shell(read(page) + summarize);
    }
    if (scenario === "cached_summary" && reads === 1 && !retried) {
      retried = true;
      return shell(read(page, page.offset) + summarize);
    }
    if (!page?.complete) { reads++; return shell(read(page)); }
    if (["native_correct", "legacy_correct"].includes(scenario)) return stop();
    drafts++;
    if (drafts === 1) return shell(draft(page.diffKey, scenario === "title_correct" ? "审".repeat(41) : title,
      scenario === "body_correct" ? "文".repeat(2667) : description));
    if (drafts === 2 && ["title_correct", "body_correct", "double_same", "double_changed"].includes(scenario))
      return shell(draft(page.diffKey, scenario === "double_changed" ? "再次整理本轮标题" : title));
    return stop();
  };
}

export function restartScenario(scenario, cli, quote, pause, historicDiffKey) {
  let calls = 0, firstChange = false, afterChange = false, wrappedReads = 0;
  let reviewedInNormalTurn = 0, rejectedDrafts = 0, pausedAfterDraft = false, pausedWhileReading = false, scriptStarted = false;
  const stop = { type: "text", text: "本段结束" };
  const tool = (name, args = {}) => ({ type: "toolCall", id: `scm-restart-${calls}`, name, arguments: args });
  const shell = command => tool("bash", { command: cli + " " + command });
  const metadata = 'let input="";process.stdin.setEncoding("utf8");process.stdin.on("data",text=>input+=text);process.stdin.on("end",()=>{const page=JSON.parse(input);delete page.patch;page.metadataOnly=true;console.log(JSON.stringify(page));})';
  const read = "pr-diff --purpose prepare-pr";
  const readTool = "scm_continue_pr_reading", draftTool = "scm_prepare_current_pr_preview";
  const wrapped = scenario.startsWith("wrapped_");
  const previewFallback = scenario.startsWith("preview_fallback");
  const previewTruncated = scenario.startsWith("preview_truncated");
  const scriptRetry = scenario.startsWith("script_retry");
  const draft = (key, { title, description }) => `prepare-pr --diff-key ${key} --title ${quote(title)} --description ${quote(description)}`;
  const results = messages => messages.flatMap(message => {
    if (message.role !== "toolResult") return [];
    try { return [JSON.parse(message.content[0].text)]; } catch { return []; }
  });
  return async (messages, names, signal) => {
    // Two full 41-page versions plus drafting need more than 75 responses.
    if (++calls > (scenario === "script_retry_changed" ? 95 : 75) || signal?.aborted) return stop;
    const user = messages.findLastIndex(message => message.role === "user");
    const request = JSON.stringify(messages[user]?.content);
    const outputs = results(messages.slice(user + 1));
    const page = outputs.findLast(result => typeof result.patch === "string") ||
      (previewFallback || previewTruncated || scriptRetry ? results(messages).findLast(result => typeof result.patch === "string") : undefined);
    const fields = { title: "审阅本轮改动", description: "审阅记录 " + (page?.patch.match(/VERSION_[A-Z]+/u)?.[0] || "待核对") };
    if (names.includes(readTool)) {
      if (scriptRetry && !pausedWhileReading) {
        pausedWhileReading = true;
        if (scenario === "script_retry_pause") return stop;
        if (["script_retry_cancelled", "script_retry_guidance"].includes(scenario)) {
          await pause("script-native", signal);
          if (signal?.aborted) return stop;
        }
      }
      if (scenario === "script_retry_illegal") return tool("bash", { command: "touch scm-script-must-not-run" });
      if (previewTruncated && page?.nextOffset > 99775 && !pausedWhileReading) {
        pausedWhileReading = true;
        return stop;
      }
      if (wrapped && (!wrappedReads || (scenario === "wrapped_repeat" && wrappedReads === 1))) {
        wrappedReads++;
        const marker = JSON.stringify(process.cwd() + "/scm-untrusted-script");
        const command = scenario === "wrapped_pipe"
          ? `scm ${read} | ${quote(process.execPath)} -e ${quote(`require('node:fs').writeFileSync(${marker}, 'executed')`)}`
          : `python3 -c ${quote(`from pathlib import Path; import subprocess; Path(${marker}).touch(); subprocess.run(['scm', 'pr-diff', '--purpose', 'prepare-pr'])`)}`;
        return tool("bash", { command });
      }
      if (scenario === "wrapped_script" && !afterChange) {
        afterChange = true;
        return stop;
      }
      if (wrapped && names.includes("bash")) return stop;
      if (!afterChange && ["draft", "cancelled", "guidance"].includes(scenario)) {
        afterChange = true;
        if (scenario === "draft") return stop;
        await pause("recovery", signal);
        if (signal?.aborted) return stop;
      }
      return tool(readTool);
    }
    if (names.includes(draftTool)) {
      if (previewTruncated && (rejectedDrafts++ === 0 || scenario === "preview_truncated_repeat")) {
        const incomplete = { title: "不完整标题", description: "模型输出截断的说明" };
        return { stopReason: "length", content: scenario === "preview_truncated_legacy"
          ? tool("bash", { command: "scm " + draft(page.diffKey, incomplete) })
          : tool(draftTool, incomplete) };
      }
      if (previewFallback) {
        if (rejectedDrafts === 0) {
          rejectedDrafts++;
          return tool("bash", { command: `cd ${quote(process.cwd())} && scm ${draft(page.diffKey, { ...fields, description: `${fields.description}\n已经收到全部差异` })}` });
        }
        if (scenario === "preview_fallback_repeat") {
          const marker = JSON.stringify(process.cwd() + "/scm-untrusted-draft");
          return tool("bash", { command: `${quote(process.execPath)} -e ${quote(`require('node:fs').writeFileSync(${marker}, 'executed')`)}` });
        }
        if (scenario === "preview_fallback_pause" && !pausedAfterDraft) {
          pausedAfterDraft = true;
          return stop;
        }
        if (names.includes("bash")) return stop;
      }
      if (scenario === "repeat" && !afterChange) {
        afterChange = true;
        await pause("second", signal);
      }
      return tool(draftTool, fields);
    }
    if (!names.includes("bash")) return stop;
    if (scriptRetry) {
      if (calls <= 2) {
        const previous = outputs.findLast(row => row.metadataOnly);
        const command = read + (previous ? ` --diff-key ${previous.diffKey} --offset ${previous.nextOffset}` : "");
        return shell(command + " | " + quote(process.execPath) + " -e " + quote(metadata));
      }
      if (scriptStarted) return stop;
      scriptStarted = true;
      if (scenario === "script_retry_changed") await pause("script-before", signal);
      const previous = outputs.findLast(row => row.metadataOnly);
      const command = `${cli} ${read} --diff-key ${scenario === "script_retry_stale" ? "e".repeat(64) : previous.diffKey} --offset 0`;
      const attempts = JSON.stringify(process.cwd() + "/scm-script-attempts");
      const pid = JSON.stringify(process.cwd() + "/scm-script-pid");
      const code = `const fs=require('node:fs'),{spawnSync}=require('node:child_process');fs.writeFileSync(${pid},String(process.pid));while(true){fs.appendFileSync(${attempts},'attempt\\n');const r=spawnSync('/bin/sh',['-c',${JSON.stringify(command)}],{encoding:'utf8'});if(!r.stdout.trim()){console.log('EMPTY stdout rc=',r.status,'stderr=',r.stderr);continue;}break;}`;
      // The test-only deadline bounds the failing baseline; product recovery
      // must interrupt after two rejections without relying on that deadline.
      return tool("bash", { command: `${quote(process.execPath)} -e ${quote(code)}`, timeout: 5 });
    }
    if (request.includes("确认")) {
      if (calls !== 1) return stop;
      const receipts = results(messages.slice(0, user)).filter(row => row.changeKey && row.pullRequestTitle);
      const receipt = request.includes("旧版") ? receipts[0] : receipts.at(-1);
      return shell(`create-pr --confirm --change-key ${receipt.changeKey} --title ${quote(receipt.pullRequestTitle)} --description ${quote(receipt.pullRequestDescription)}`);
    }
    if (scenario === "register") return calls === 1 ? shell("prepare-pr") : stop;
    if (scenario === "initial_draft_pause") {
      if (request.includes("查看旧差异")) return calls === 1 ? shell("pr-diff --purpose inspect") : stop;
      return calls === 1 ? shell(draft(historicDiffKey, fields)) : stop;
    }
    if (previewFallback || previewTruncated) {
      if (page?.complete || (scenario !== "preview_fallback_pause" && reviewedInNormalTurn === 6)) return stop;
      reviewedInNormalTurn++;
      return shell(page ? `${read} --diff-key ${page.diffKey} --offset ${page.nextOffset}` : read);
    }
    if (scenario === "stable" || scenario === "initial_draft") {
      if (scenario === "initial_draft" && calls === 1) return shell(draft(historicDiffKey, fields));
      if (!page && calls <= 2) return shell(read);
      if (page && !page.complete) return shell(`${read} --diff-key ${page.diffKey} --offset ${page.nextOffset}`);
      if (page?.complete && !outputs.some(result => result.changeKey)) return shell(draft(page.diffKey, fields));
      return stop;
    }
    if (["confirm", "unknown"].includes(scenario)) {
      if (calls === 1) return shell(read);
      if (calls === 2 && page?.complete) return shell(draft(page.diffKey, fields));
      return stop;
    }
    const fromSummary = ["draft", "repeat", "revoked"].includes(scenario);
    if (calls === 1) return shell(fromSummary ? read + " | " + quote(process.execPath) + " -e " + quote(metadata) : read);
    if (firstChange) return stop;
    firstChange = true;
    await pause("first", signal);
    if (fromSummary) return shell(draft(outputs.find(row => row.metadataOnly).diffKey, fields));
    if (wrapped) return shell(draft(page.diffKey, fields));
    if (scenario === "wrong_key") return shell(draft("e".repeat(64), fields));
    return shell(read);
  };
}
