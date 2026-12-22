import { useEffect, useMemo, useRef, useState } from "react";

import { buildHelpSections, buildSkillHelp } from "./help-content.mjs";
import { buildSkillExamples, type SkillExample } from "./skill-examples.mjs";
import { CopyExample } from "./copy-example";
import { CaseShowcase } from "./case-showcase";
import { HelpNavigation } from "./help-navigation";
import { workflowCases } from "./workflow-cases.mjs";
import { useBrand } from "./brand-provider";
import type { HelpSearchEntry } from "./help-search.mjs";

function ExampleCard({ example, anchor, firstOpen, assistantLabel }: { example: SkillExample; anchor: string; firstOpen: boolean; assistantLabel: string }) {
  return (
    <details className="skill-example" id={anchor} open={firstOpen}>
      <summary><span><strong>{example.title}</strong><small>{example.description}</small></span><span className="skill-example-chevron" aria-hidden="true">⌄</span></summary>
      <div className="skill-example-body">
        <div className="skill-example-instructions">
          <section><h5>开始前准备</h5><ul>{example.preparation.map(item => <li key={item}>{item}</li>)}</ul></section>
          <section><h5>怎么操作</h5><ol>{example.steps.map(item => <li key={item}>{item}</li>)}</ol></section>
        </div>
        <section className="skill-example-prompt"><h5>{`可以这样问 ${assistantLabel}`}</h5><CopyExample text={example.prompt} /><p>{example.prompt}</p></section>
        <section><h5>还可以继续问</h5><ul className="skill-example-followups">{example.followUps.map(item => <li key={item}>{item}</li>)}</ul></section>
        <section className="skill-example-result"><h5>预期得到</h5><ul>{example.expectedResult.map(item => <li key={item}>{item}</li>)}</ul></section>
      </div>
    </details>
  );
}

export function HelpDocument({ initialAnchor, closeLabel = "返回任务", onClose }: { initialAnchor?: string; closeLabel?: string; onClose: () => void }) {
  const brand = useBrand();
  const helpSections = useMemo(() => buildHelpSections(brand.name), [brand.name]);
  const skillHelp = useMemo(() => buildSkillHelp(brand.name), [brand.name]);
  const skillExamples = useMemo(() => buildSkillExamples(brand.name), [brand.name]);
  const workspaceRef = useRef<HTMLElement>(null);
  const resolvedInitialAnchor = useMemo(() => {
    if (!initialAnchor) return undefined;
    if (initialAnchor.startsWith("help-skill-")) {
      const skillId = initialAnchor.slice("help-skill-".length);
      if (!skillHelp.some((item) => item.id === skillId)) return "help-skills-reference";
    }
    return initialAnchor;
  }, [initialAnchor]);
  const [activeAnchor, setActiveAnchor] = useState(resolvedInitialAnchor || `help-${helpSections[0]?.id || "get-started"}`);
  const [selectedCaseId, setSelectedCaseId] = useState<string | null>(workflowCases[0]?.id ?? null);
  const activeSkillId = resolvedInitialAnchor?.startsWith("help-skill-") ? resolvedInitialAnchor.slice("help-skill-".length) : "";
  function navigateHelp(entry: Pick<HelpSearchEntry, "anchor" | "caseId">) {
    if (entry.caseId) {
      const item = workflowCases.find(item => item.id === entry.caseId);
      if (item) { setSelectedCaseId(item.id); }
    }
    setActiveAnchor(entry.caseId ? "help-case-showcase" : entry.anchor);
    // Skill 样例仍可折叠，搜索命中时展开；组合案例已全部展示，目录只定位独立锚点。
    requestAnimationFrame(() => {
      const target = document.getElementById(entry.anchor);
      if (!target) return;
      if (target instanceof HTMLDetailsElement) target.open = true;
      target.scrollIntoView({ block: "start" });
      if (!target.hasAttribute("tabindex")) target.setAttribute("tabindex", "-1");
      target.focus({ preventScroll: true });
      window.history.replaceState(null, "", `#${entry.anchor}`);
    });
  }
  useEffect(() => {
    if (!resolvedInitialAnchor) return;
    setActiveAnchor(resolvedInitialAnchor);
    const frame = requestAnimationFrame(() => document.getElementById(resolvedInitialAnchor)?.scrollIntoView({ block: "start" }));
    return () => cancelAnimationFrame(frame);
  }, [resolvedInitialAnchor]);

  useEffect(() => {
    const workspace = workspaceRef.current;
    const layout = workspace?.querySelector(".help-layout");
    if (!workspace || !layout) return;
    const sections = Array.from(layout.querySelectorAll<HTMLElement>(
      ".help-section[id], .case-detail[id], .skill-help-list > section[id]",
    ));
    let frame = 0;
    const update = () => {
      frame = 0;
      const readingTop = workspace.getBoundingClientRect().top + 32;
      let current: HTMLElement | undefined = sections[0];
      for (const section of sections) {
        if (section.getBoundingClientRect().top > readingTop) break;
        current = section;
      }
      // The last short section may never reach the top of the viewport.
      if (workspace.scrollTop > 0 && workspace.scrollHeight - workspace.scrollTop - workspace.clientHeight <= 2) {
        current = sections.at(-1);
      }
      if (current) setActiveAnchor(current.id);
    };
    const schedule = () => { if (!frame) frame = requestAnimationFrame(update); };
    workspace.addEventListener("scroll", schedule, { passive: true });
    const resize = new ResizeObserver(schedule);
    resize.observe(workspace);
    resize.observe(layout);
    schedule();
    return () => {
      workspace.removeEventListener("scroll", schedule);
      resize.disconnect();
      cancelAnimationFrame(frame);
    };
  }, []);

  return (
    <section ref={workspaceRef} className="help-workspace" aria-labelledby="help-title">
      <div className="archive-heading">
        <div>
          <p className="eyebrow">HELP CENTER</p>
          <h1 id="help-title">
            {`${brand.name} · `}<span style={{ whiteSpace: "nowrap" }}>使用帮助</span>
          </h1>
          <p>第一次使用可先看“快速开始”和“文件放在哪里，怎样打开”；遇到问题可直接查“常见问题问答”。</p>
        </div>
        <button type="button" onClick={onClose}>{closeLabel}</button>
      </div>
      <div className="help-layout">
        <HelpNavigation selectedCaseId={selectedCaseId} activeAnchor={activeAnchor} onNavigate={navigateHelp} />
        <article className="help-document">
          <section className="help-overview" aria-label={`${brand.name} 简介`}>
            <p className="eyebrow">{brand.eyebrow}</p>
            <h2>{brand.tagline}</h2>
            <p>{`${brand.name} 把对话、项目文件、代码任务和经过审核的工具能力放进同一个工作空间。你只需要说明目标，${brand.assistantLabel} 会协助检查信息、处理文件、修改代码和执行工作流程。`}</p>
            <div>
              <span><strong>项目</strong><small>保存长期资料与成果</small></span>
              <span><strong>任务</strong><small>一件工作的对话与草稿</small></span>
              <span><strong>Agent</strong><small>使用工具完成实际工作</small></span>
            </div>
          </section>
          {helpSections.map((section, index) => (
            <section className="help-section" id={`help-${section.id}`} key={section.id}>
              <header><span>{String(index + 1).padStart(2, "0")}</span><div><h2>{section.title}</h2><p>{section.intro}</p></div></header>
              <div className="help-topics">
                {section.topics.map((topic, topicIndex) => (
                  <section key={topic.title} id={`help-topic-${section.id}-${topicIndex}`}>
                    <h3>{topic.title}</h3>
                    {topic.paragraphs?.map((paragraph) => <p key={paragraph}>{paragraph}</p>)}
                    {topic.steps && <ol>{topic.steps.map((step) => <li key={step}>{step}</li>)}</ol>}
                    {topic.bullets && <ul>{topic.bullets.map((item) => <li key={item}>{item}</li>)}</ul>}
                  </section>
                ))}
              </div>
            </section>
          ))}
          <CaseShowcase sectionNumber={helpSections.length + 1} />
          <section className="help-section skill-reference" id="help-skills-reference">
            <header><span>{String(helpSections.length + 2).padStart(2, "0")}</span><div><h2>Skills 详细介绍</h2><p>选择要完成的工作，按使用须知准备资料，再复制案例中的需求。实际结果以本次执行为准。</p></div></header>
            <div className="skill-help-list">
              {skillHelp.map((skill) => (
                <section className={activeSkillId === skill.id ? "highlighted" : undefined} id={`help-skill-${skill.id}`} key={skill.id}>
                  <header><div><h3>{skill.name}</h3><p>{skill.summary}</p></div><span>{skill.availability}</span></header>
                  <div className="skill-help-intro"><section className="skill-help-notice"><h4>使用须知</h4><ul>{skill.notes.map((item) => <li key={item}>{item}</li>)}</ul>{skill.links?.map((link) => <a className="skill-help-external-link" href={link.href} target="_blank" rel="noreferrer noopener" key={link.href}>{link.label}</a>)}</section><section><h4>适合完成</h4><ul>{skill.useCases.map((item) => <li key={item}>{item}</li>)}</ul></section></div>
                  {skillExamples[skill.id]?.length > 0 && <section className="skill-examples" id={`help-examples-${skill.id}`} aria-labelledby={`help-examples-title-${skill.id}`}>
                    <div className="skill-examples-heading"><h4 id={`help-examples-title-${skill.id}`}>使用案例 <span>{skillExamples[skill.id].length}</span></h4><p>替换【占位内容】，在任务中发送。需要调整时，可以接着追问。</p></div>
                    {skillExamples[skill.id].map((example, index) => <ExampleCard key={example.id} example={example} anchor={`help-example-${skill.id}-${example.id}`} firstOpen={index === 0 && activeSkillId === skill.id} assistantLabel={brand.assistantLabel} />)}
                    <section className="skill-example-faq" id={`help-faq-${skill.id}`}>
                      <h4>常见问题</h4>
                      <details><summary>复制后怎么使用？</summary><p>把需求粘贴到任务输入框，替换【占位内容】，按“开始前准备”补充资料，再发送。没有占位内容的演示样例可以直接使用；追问请在同一任务中发送。</p></details>
                      <details><summary>为什么我的任务无法使用这项能力？</summary><p>先到 Skills 检查“{skill.name}”是否开启、当前模型是否支持，以及所需授权或连接是否就绪。具体限制见上方“使用须知”；复制样例不会开通权限。</p></details>
                    </section>
                  </section>}
                </section>
              ))}
            </div>
          </section>
        </article>
      </div>
    </section>
  );
}
