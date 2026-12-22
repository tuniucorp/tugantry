import { useEffect, useMemo, useRef, useState } from "react";
import { buildHelpSections, buildSkillHelp } from "./help-content.mjs";
import { workflowCases } from "./workflow-cases.mjs";
import { buildHelpSearchEntries, searchHelp, type HelpSearchEntry } from "./help-search.mjs";
import { useBrand } from "./brand-provider";

export function HelpNavigation({ selectedCaseId, onNavigate, activeAnchor }: {
  selectedCaseId: string | null; activeAnchor: string;
  onNavigate: (entry: Pick<HelpSearchEntry, "anchor" | "caseId">) => void;
}) {
  const navRef = useRef<HTMLElement>(null);
  useEffect(() => {
    const nav = navRef.current;
    if (!nav) return;
    const current = nav.querySelector<HTMLElement>('[aria-current="location"]');
    const group = current?.closest("details");
    if (group) group.open = true;
    // Scroll only the desktop directory, never the document or mobile page.
    if (!current || getComputedStyle(nav).position !== "sticky") return;
    const bounds = nav.getBoundingClientRect();
    const item = current.getBoundingClientRect();
    if (item.top < bounds.top) nav.scrollTop += item.top - bounds.top;
    else if (item.bottom > bounds.bottom) nav.scrollTop += item.bottom - bounds.bottom;
  }, [activeAnchor]);
  const [query, setQuery] = useState("");
  const [mobileTocOpen, setMobileTocOpen] = useState(false);
  const brand = useBrand();
  const helpSections = useMemo(() => buildHelpSections(brand.name), [brand.name]);
  const skillHelp = useMemo(() => buildSkillHelp(brand.name), [brand.name]);
  const searchEntries = useMemo(() => buildHelpSearchEntries(brand.name), [brand.name]);
  const results = searchHelp(query, searchEntries);
  const navigateTo = (entry: Pick<HelpSearchEntry, "anchor" | "caseId">) => {
    setMobileTocOpen(false);
    onNavigate(entry);
  };
  return <nav ref={navRef} className={`help-toc${mobileTocOpen ? " toc-open" : ""}`} aria-label="帮助目录">
    <div className="help-search">
      <label htmlFor="help-search-input">搜索帮助文档</label>
      <div className="help-search-field"><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="10.5" cy="10.5" r="6.5" /><path d="m16 16 4 4" /></svg><input id="help-search-input" type="search" placeholder="搜索问题、教程或案例" value={query} onChange={event => setQuery(event.target.value)} onKeyDown={event => { if (event.key === "Escape") setQuery(""); }} />{query && <button type="button" aria-label="清空帮助搜索" onClick={() => setQuery("")}>×</button>}</div>
    </div>
    {query.trim() && <section className="help-search-results" aria-label="帮助搜索结果">
      <p role="status">{results.length ? `找到 ${results.length} 项内容` : "没有找到相关内容，试试更短的关键词。"}</p>
      <div>{results.map(result => <a key={`${result.anchor}-${result.caseId || ""}`} href={`#${result.anchor}`} onClick={event => { event.preventDefault(); navigateTo(result); }}><small>{result.group}</small><strong>{result.title}</strong><span>{result.snippet}</span></a>)}</div>
    </section>}
    <button type="button" className="help-toc-toggle" aria-expanded={mobileTocOpen} onClick={() => setMobileTocOpen((value) => !value)}>
      <span>帮助目录</span>
      <span aria-hidden="true">{mobileTocOpen ? "收起 ⌃" : "展开 ⌄"}</span>
    </button>
    <strong>帮助目录</strong>
    <div className="help-nav-original">{helpSections.map((section, index) => <a key={section.id} href={`#help-${section.id}`} aria-current={activeAnchor === `help-${section.id}` || activeAnchor.startsWith(`help-topic-${section.id}-`) ? "location" : undefined} onClick={event => { event.preventDefault(); navigateTo({ anchor: `help-${section.id}` }); }}><span>{String(index + 1).padStart(2, "0")}</span>{section.title}</a>)}</div>
    <details className="help-nav-group">
      <summary><span className="help-nav-number">{String(helpSections.length + 1).padStart(2, "0")}</span>使用案例<span className="help-nav-chevron" aria-hidden="true">⌄</span></summary>
      <div>{workflowCases.map(item => <a key={item.id} href={`#help-case-${item.id}`} aria-current={activeAnchor === `help-case-${item.id}` || (activeAnchor === "help-case-showcase" && selectedCaseId === item.id) ? "location" : undefined} onClick={event => { event.preventDefault(); navigateTo({ anchor: `help-case-${item.id}`, caseId: item.id }); }}>{item.title}</a>)}</div>
    </details>
    <details className="help-nav-group">
      <summary><span className="help-nav-number">{String(helpSections.length + 2).padStart(2, "0")}</span>Skills 详细介绍<span className="help-nav-chevron" aria-hidden="true">⌄</span></summary>
      <div><a href="#help-skills-reference" aria-current={activeAnchor === "help-skills-reference" ? "location" : undefined} onClick={event => { event.preventDefault(); navigateTo({ anchor: "help-skills-reference" }); }}>全部 Skill 教程</a>{skillHelp.map(skill => <a key={skill.id} href={`#help-skill-${skill.id}`} aria-current={activeAnchor === `help-skill-${skill.id}` ? "location" : undefined} onClick={event => { event.preventDefault(); navigateTo({ anchor: `help-skill-${skill.id}` }); }}>{skill.name}</a>)}</div>
    </details>
  </nav>;
}
