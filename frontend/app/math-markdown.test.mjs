import assert from "node:assert/strict";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ReactMarkdown from "react-markdown";
import { mathRemarkPlugins, mathRehypePlugins, normalizeMathDelimiters } from "./math-markdown.mjs";
const render = (source) => renderToStaticMarkup(React.createElement(ReactMarkdown, { remarkPlugins: mathRemarkPlugins, rehypePlugins: mathRehypePlugins, skipHtml: true }, normalizeMathDelimiters(source)));
test('tolerates paired strong delimiters with inner spaces in plain prose', () => {
 for (const source of ['** 文字 **', '**文字 **', '** 文字**', '**\t文字\t**', '**文字**']) {
  assert.match(render(source), /<strong>文字<\/strong>/);
 }
 assert.equal(render('**重新安装无法解决这个服务端授权问题。 **下一步核对配置。'), '<p><strong>重新安装无法解决这个服务端授权问题。</strong>下一步核对配置。</p>');
 assert.equal(render('前文 ** 第一段 **，后文 ** 第二段 **。'), '<p>前文 <strong>第一段</strong>，后文 <strong>第二段</strong>。</p>');
});
test('strong tolerance leaves code, links, escapes, math and incomplete input alone', () => {
 for (const source of ['`** 文字 **`', '```text\n** 文字 **\n```', '    ** 文字 **', '[** 文字 **](https://example.com)', '![** 文字 **](https://example.com/a.png)', String.raw`\*\* 文字 \*\*`, '&#42;&#42; 文字 &#42;&#42;', '** 文字', '** 第一行\n第二行 **', '*** 文字 ***', '**   **', '2 ** 3 ** 4', '$\\text{** 文字 **}$']) {
  assert.doesNotMatch(render(source), /<strong>/, source);
 }
 assert.match(render('** <script>alert(1)</script> **'), /alert/);
 assert.doesNotMatch(render('** <script>alert(1)</script> **'), /<script|<strong>/);
});
test("renders geometry and aligned display math", () => {
 const html = render(String.raw`按图，\(AB\perp BC\)，\(\angle BCD=135^\circ\)。
\[
\begin{aligned}
S_{ABCD}&=\frac12\times17\times12-\frac12\times6\times6\\
&=102-18\\
&=\boxed{84\text{ 平方厘米}}
\end{aligned}
\]`);
 assert.match(html, /class="katex"/);assert.match(html, /katex-display/);assert.match(html, /<math/);assert.match(html, /平方厘米/);assert.doesNotMatch(html, /katex-error/);
});
test("supports dollar math and ordinary Markdown", () => {
 const html=render('**结果** $x^2$\n\n$$\n\\frac{1}{2}\n$$\n\n| 项目 | 值 |\n| --- | --- |\n| A | 1 |');
 assert.match(html, /<strong>结果<\/strong>/);assert.match(html, /katex-display/);assert.match(html, /<table>/);
});
test("preserves code, escaped delimiters, links and existing math", () => {
 for (const source of ['代码 `\\(x\\)`', '```latex\n\\[x\\]\n```', '    \\[x\\]\n', String.raw`[示例](https://example.com/\(x\))`, String.raw`\\(x\\)`, String.raw`$\text{\(x\)}$`]) assert.equal(normalizeMathDelimiters(source),source);
 assert.match(render('```mermaid\ngraph LR; A-->B\n```'),/language-mermaid/);
});
test("handles streaming partial input and malformed formulas", () => {
 assert.equal(normalizeMathDelimiters(String.raw`公式 \[x^2`),String.raw`公式 \[x^2`);
 assert.match(render(String.raw`公式 \[x^2\]`),/katex-display/);
 assert.match(render('$\\badcommand{x}$'),/badcommand/);
});
test("untrusted commands cannot create links, images or raw HTML", () => {
 for(const formula of [String.raw`\href{javascript:alert(1)}{x}`,String.raw`\includegraphics{https://example.com/leak}`,String.raw`\htmlClass{evil}{x}`]) assert.doesNotMatch(render(`$${formula}$`),/<a\b|<img\b|class="evil"/);
 assert.doesNotMatch(render('<script>alert(1)</script>'),/<script/);
 assert.match(render(String.raw`$\def\a{\a}\a$`),/katex-error/);
});
test("trims CJK punctuation and prose tails from bare GFM autolinks without breaking explicit links", () => {
 assert.equal(
  render("访问 https://example.com，页面标题为示例。"),
  '<p>访问 <a href="https://example.com">https://example.com</a>，页面标题为示例。</p>',
 );
 assert.equal(
  render("打开 https://example.com页面标题"),
  '<p>打开 <a href="https://example.com">https://example.com</a>页面标题</p>',
 );
 assert.equal(
  render("查看 https://example.com/docs/指南，请核对。"),
  '<p>查看 <a href="https://example.com/docs/%E6%8C%87%E5%8D%97">https://example.com/docs/指南</a>，请核对。</p>',
 );
 assert.equal(
  render("访问 www.example.com，点击进入"),
  '<p>访问 <a href="http://www.example.com">www.example.com</a>，点击进入</p>',
 );
 assert.equal(
  render("显式链接 [查看文档](https://example.com/path)，后文。"),
  '<p>显式链接 <a href="https://example.com/path">查看文档</a>，后文。</p>',
 );
});
