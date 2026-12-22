import assert from "node:assert/strict";
import test from "node:test";

import { helpSections, skillHelp } from "./help-content.mjs";
import { skillExamples } from "./skill-examples.mjs";
import { workflowCases } from "./workflow-cases.mjs";
import { searchHelp } from "./help-search.mjs";

test("help search finds body text, collapsed examples and combined cases", () => {
  assert.deepEqual(searchHelp("   "), []);
  assert.deepEqual(searchHelp("不存在的帮助关键词-987654321"), []);
  assert.ok(searchHelp("文件浏览器").some(item => item.anchor.startsWith("help-topic-")));
  assert.ok(searchHelp("公开主题").some(item => item.caseId === "research-brief"));
  assert.ok(searchHelp("ppt 培训").some(item => item.caseId === "training-deck"));
  assert.ok(searchHelp("excel").some(item => item.anchor.startsWith("help-skill-")));
  assert.ok(searchHelp("预算").every(item => item.snippet.length <= 92));
  assert.deepEqual(searchHelp("预算 不存在的帮助关键词-987654321"), []);
});

test("combined cases reference existing tutorials without implying live acceptance", () => {
  const skillIds = new Set(skillHelp.map(skill => skill.id));
  assert.equal(new Set(workflowCases.map(item => item.id)).size, workflowCases.length);
  for (const item of workflowCases) {
    assert.ok(new Set(item.stages.map(stage => stage.skillId)).size >= 2, item.id);
    for (const stage of item.stages) assert.ok(skillIds.has(stage.skillId), `${item.id}: ${stage.skillId}`);
    assert.equal(item.validation, "pending");
    const prompts = typeof item.prompt === "string" ? [item.prompt] : item.prompt.map(step => {
      assert.ok(step.title.trim(), item.id);
      return step.text;
    });
    assert.ok(prompts.length > 0, item.id);
    for (const prompt of [...prompts, item.followUp]) {
      assert.ok(prompt.trim(), item.id);
      assert.equal((prompt.match(/【/g) || []).length, (prompt.match(/】/g) || []).length, item.id);
    }
  }
});

test("every help Skill has complete, uniquely identified examples", () => {
  // The frontend image only contains frontend/. Cross-repository catalog
  // coverage is checked in runtime/test/skill-catalog.test.mjs at source level.
  const ids = skillHelp.map(skill => skill.id).sort();
  assert.deepEqual(Object.keys(skillExamples).sort(), ids);
  for (const [skillId, examples] of Object.entries(skillExamples)) {
    assert.ok(examples.length > 0, skillId);
    assert.equal(new Set(examples.map(example => example.id)).size, examples.length, skillId);
    for (const example of examples) {
      assert.match(example.id, /^[a-z0-9-]+$/);
      for (const key of ["title", "description", "prompt"]) assert.ok(typeof example[key] === "string" && example[key].trim(), `${skillId}/${example.id}: ${key}`);
      for (const key of ["preparation", "steps", "followUps", "expectedResult"]) {
        assert.ok(Array.isArray(example[key]) && example[key].length > 0, `${skillId}/${example.id}: ${key}`);
        assert.ok(example[key].every(item => typeof item === "string" && item.trim()), key);
      }
      for (const prompt of [example.prompt, ...example.followUps]) {
        assert.equal((prompt.match(/【/g) || []).length, (prompt.match(/】/g) || []).length, `${skillId}: incomplete placeholder`);
      }
    }
  }
});

test("personal Skills help explains PVC content, management and next-Turn activation", () => {
  const text = JSON.stringify(helpSections);
  assert.match(text, /我的 Skills/);
  assert.match(text, /SKILL.md/);
  assert.match(text, /数据库只保存/);
  assert.match(text, /后续 Turn 生效/);
  assert.match(text, /协作者安全模式不加载/);
});

test("help document has unique linkable sections with useful content", () => {
  assert.ok(helpSections.length >= 8);
  assert.equal(new Set(helpSections.map((section) => section.id)).size, helpSections.length);
  for (const section of helpSections) {
    assert.match(section.id, /^[a-z0-9-]+$/);
    assert.ok(section.title.length > 0);
    assert.ok(section.intro.length > 0);
    assert.ok(section.topics.length > 0);
    for (const topic of section.topics) {
      assert.ok(topic.title.length > 0);
      assert.ok((topic.paragraphs?.length || 0) + (topic.steps?.length || 0) + (topic.bullets?.length || 0) > 0);
    }
  }
});

test("help covers core workflows and security boundaries", () => {
  const ids = new Set(helpSections.map((section) => section.id));
  for (const id of ["get-started", "projects-and-tasks", "conversation", "code-development", "agent-model-skills", "collaboration", "runtime-and-troubleshooting", "safety"]) {
    assert.ok(ids.has(id), `missing help section: ${id}`);
  }
  const text = JSON.stringify(helpSections);
  assert.match(text, /创建后不能替换/);
  assert.match(text, /凭证只由后台使用.*无需将令牌发给 Agent/);
  assert.match(text, /Skills → Gitea 代码协作 → 授权配置/);
  assert.match(text, /创建到 develop 的 PR/);
  assert.match(text, /任务菜单中的“上推”.*feature\/<用户名>/);
  assert.match(text, /任务菜单中的“下拉”.*不是从 Gitea 远端拉取 develop/);
  assert.match(text, /从 Gitea 创建的项目使用 feature\/<用户名>.*旧项目.*main/);
  assert.doesNotMatch(text, /项目 Main/);
  assert.match(text, /不要.*Token/);
  assert.match(text, /副作用/);
  assert.match(text, /任务空闲时.*普通输入会直接启动.*不经过等待队列/);
  assert.match(text, /当前任务运行时仍可提交.*持久等待队列/);
  assert.match(text, /点击输入框底部“目标”.*每轮 Turn 明确结束后.*下一轮/);
  assert.match(text, /目标只由当前浏览器继续驱动.*刷新后不会恢复/);
  assert.match(text, /独立目标判断器.*Agent 本身仍收到原始请求.*不会被要求输出调度标记/);
  assert.match(text, /目标判断不可用.*20 轮.*停止自动续轮/);
  assert.match(text, /DeepSeek Flash.*原生图片/);
  assert.match(text, /OpenAI 兼容网关及 DeepSeek/);
  assert.match(text, /联网搜索或隔离浏览器/);
  assert.equal(helpSections.find((section) => section.id === "agent-model-skills")?.topics.some((topic) => topic.title === "DeepSeek Responses 联网搜索"), false);
  assert.match(text, /钉钉群.*图片/);
  assert.match(text, /完成钉钉授权/);
  assert.match(text, /将当前任务绑定到.*钉钉聊天群名/);
  assert.match(text, /群成员首次.*校验.*协作权限/);
  for (const model of ["DeepSeek"]) {
    assert.match(text, new RegExp(model.replace(/[.-]/g, "\\$&")), `missing model guidance: ${model}`);
  }
  assert.match(text, /通过网关接入模型时.*费用/);
  assert.match(text, /查看个人资料.*最近 30 天.*费用/);
  assert.match(text, /图片.*原生视觉输入/);
  assert.doesNotMatch(text, /GLM-5\.2/);
  assert.doesNotMatch(text, /Kimi K3/);
  const pricing = helpSections.find((section) => section.id === "agent-model-skills")?.topics.find((topic) => topic.title === "模型费用怎么比较")?.paragraphs?.join(" ") || "";
  assert.match(pricing, /网关接入模型/);
});

test("MiniMax help exposes the reviewed public price estimate and billing caveat", () => {
  const minimax = skillHelp.find((skill) => skill.id === "minimax-h3");
  assert.ok(minimax);
  const content = JSON.stringify(minimax);
  assert.match(content, /image-01.*0\.025 元\/张/);
  assert.match(content, /2K 0\.80 元\/秒/);
  assert.match(content, /768P 0\.50 元\/秒/);
  assert.match(content, /输入图片前 5 张免费.*0\.20 元\/张/);
  assert.match(content, /total_tokens.*不能据此计算费用/);
  assert.match(content, /最终以 MiniMax 账单为准/);
});

test("Hunyuan 3D help documents confirmation, durable retrieval, and credential isolation", () => {
  const skill = skillHelp.find((item) => item.id === "hunyuan-3d");
  assert.ok(skill);
  const content = JSON.stringify(skill);
  assert.match(content, /当前仅支持 Pro，不支持 Rapid/);
  assert.match(content, /聊天中说明输入和参数.*明确确认/);
  assert.match(content, /24 小时/);
  assert.match(content, /generated\/hunyuan-3d/);
  assert.match(content, /由后端加密托管并只在直连上游或 APISIX 出口网关时注入/);
});

test("help Skills have unique detailed anchors", () => {
  const helpIDs = skillHelp.map((skill) => skill.id).sort();
  assert.equal(new Set(helpIDs).size, helpIDs.length);
  for (const skill of skillHelp) {
    assert.match(skill.id, /^[a-z0-9-]+$/);
    assert.ok(skill.summary.length > 0);
    assert.ok(skill.useCases.length >= 2);
    assert.ok(skill.notes.length >= 2);
  }
});

test("patent disclosure help states confidentiality and professional review boundaries", () => {
  const patent = skillHelp.find((skill) => skill.id === "patent-disclosure");
  assert.ok(patent);
  const text = JSON.stringify(patent);
  assert.match(text, /发明、实用新型和外观设计/);
  assert.match(text, /发明人和专利代理师复核/);
  assert.match(text, /未公开方案默认只在当前任务本地分析/);
  assert.match(text, /明确要求查新、公开专利读取或政策研究时才联网/);
  assert.match(text, /不包含上游 CNIPA 自动抓取.*CAD\/STEP.*OA 向量案例库/);
});

test("video library help covers explicit project import without PVC scanning", () => {
  const video = skillHelp.find((skill) => skill.id === "video-library");
  assert.ok(video);
  assert.match(JSON.stringify(video), /当前项目根目录或当前任务工作区/u);
  assert.ok(video.useCases.some((item) => item.includes("generated/minimax")));
  assert.ok(video.notes.some((item) => item.includes("不会自动扫描")));
  assert.ok(video.notes.some((item) => item.includes("不挂个人 PVC") || item.includes("不挂用户 PVC")));
  assert.ok(video.notes.some((item) => item.includes("不提供独立页面")));
  assert.ok(video.notes.some((item) => item.includes("直接让 Agent")));
});

test("image library help covers protected semantic import and viewing", () => {
  const image = skillHelp.find((skill) => skill.id === "image-library");
  assert.ok(image);
  assert.match(image.summary, /JPEG.*PNG.*WebP/u);
  assert.ok(image.notes.some((item) => item.includes("不会自动扫描")));
  assert.ok(image.notes.some((item) => item.includes("复用同一对象存储")));
  assert.ok(image.notes.some((item) => item.includes("受保护")));
});

test("Flint Chart help explains its chart families, interaction and data responsibilities", () => {
  const flint = skillHelp.find((skill) => skill.id === "flint-chart");
  assert.ok(flint);
  const content = `${flint.summary} ${flint.useCases.join(" ")} ${flint.notes.join(" ")}`;
  assert.match(content, /交互图表和 PNG 快照/);
  assert.match(content, /条形图.*折线图.*散点图/);
  assert.match(content, /桑基图.*网络图.*雷达图/);
  assert.match(content, /Tooltip.*图例.*响应式缩放/);
  assert.match(content, /Top N.*占比.*移动平均/);
  assert.match(content, /10,000 行.*2 MiB.*2,000 px/);
  assert.match(content, /任务 ACL.*PNG/);
});

test("Mermaid help explains inline rendering, supported relationships and safe fallback", () => {
  const mermaid = skillHelp.find((skill) => skill.id === "mermaid-diagrams");
  const text = JSON.stringify(mermaid);
  assert.match(text, /流程.*时序.*状态/);
  assert.match(text, /源码通过图表按钮查看或复制/);
  assert.match(text, /失败时回退显示源码/);
  assert.match(text, /Flint Chart/);
});
