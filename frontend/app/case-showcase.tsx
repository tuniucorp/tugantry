import { useMemo } from "react";
import { buildSkillHelp } from "./help-content.mjs";
import { workflowCases } from "./workflow-cases.mjs";
import { CopyExample } from "./copy-example";
import { useBrand } from "./brand-provider";

export function CaseShowcase({ sectionNumber }: { sectionNumber: number }) {
  const brand = useBrand();
  const skills = useMemo(() => new Map(buildSkillHelp(brand.name).map(skill => [skill.id, skill])), [brand.name]);
  return <section className="help-section case-showcase" id="help-case-showcase">
    <header><span>{String(sectionNumber).padStart(2, "0")}</span><div><h2>使用案例</h2><p>从资料整理、图片与视频创作到培训课件，选择一个场景，按示例完成工作。</p></div></header>
    <div className="case-showcase-intro">
      <div><p className="eyebrow">开始使用</p><h3>选好案例，准备资料，再发送需求</h3><p>先查看“你需要准备”，点击“复制需求”，粘贴到任务后将【占位内容】替换为实际信息。相关能力的设置方法可从步骤中的教程入口查看。</p></div>
      <span>查不到数据、资料不完整或权限未开通时，先查看缺少什么，不补写结果。收到文件后，核对关键数据与来源，再用于客户沟通或工作汇报。</span>
    </div>
    {/* 正文始终保留全部案例；目录折叠只影响导航，不能隐藏尚未点击的教程内容。 */}
    <div id="case-showcase-detail">{workflowCases.map(item => <section className="case-detail" id={`help-case-${item.id}`} aria-labelledby={`case-detail-title-${item.id}`} key={item.id} tabIndex={-1}>
      <header><div><p className="eyebrow">{item.audience}</p><h3 id={`case-detail-title-${item.id}`}>{item.title}</h3><p>{item.description}</p><p>交付形式：{item.output}</p></div></header>
      <div className="case-detail-columns"><section><h4>你需要准备</h4><ul>{item.preparation.map(item => <li key={item}>{item}</li>)}</ul></section><section><h4>{`${brand.assistantLabel} 会怎么做`}</h4><ol>{item.stages.map(stage => <li key={stage.skillId}><a href={`#help-skill-${stage.skillId}`}>{skills.get(stage.skillId)?.name}</a><p>{stage.text}</p></li>)}</ol></section></div>
      <section><h4>使用示例</h4>
        {typeof item.prompt === "string" ? <div className="skill-example-prompt"><CopyExample text={item.prompt} /><p>{item.prompt}</p></div> : <>
          {item.prompt.map((prompt, index) => <section className="skill-example-prompt" key={prompt.title} aria-label={prompt.title}><h5>{index + 1}. {prompt.title}</h5><CopyExample text={prompt.text} /><p>{prompt.text}</p></section>)}
        </>}
      </section>
      <div className="case-detail-columns"><section><h4>使用结果前，请核对</h4><ul>{item.checks.map(item => <li key={item}>{item}</li>)}</ul></section><section><h4>还可以接着问</h4><p>{item.followUp}</p></section></div>
    </section>)}</div>
  </section>;
}
