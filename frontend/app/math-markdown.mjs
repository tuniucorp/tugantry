import { unified } from "unified";
import remarkParse from "remark-parse";
import remarkMath from "remark-math";
import remarkGfm from "remark-gfm";
import rehypeKatex from "rehype-katex";

export const mathRemarkPlugins = [remarkGfm, remarkMath, remarkSpacedStrong];
export const mathRehypePlugins = [[rehypeKatex, { trust: false, strict: "ignore", maxExpand: 1000, maxSize: 20 }]];
const parser = unified().use(remarkParse).use(remarkMath);
const protectedTypes = new Set(["code", "inlineCode", "link", "image", "linkReference", "imageReference", "definition", "html", "math", "inlineMath"]);

// Display-only tolerance for plain prose such as ** text **. Work on parsed
// text, never raw Markdown replacement, so code, URLs and math remain intact.
function remarkSpacedStrong() {
  return (tree, file) => {
    const source = String(file);
    function visit(parent) {
      if (protectedTypes.has(parent.type) || ['strong', 'emphasis'].includes(parent.type) || !parent.children) return;
      parent.children = parent.children.flatMap(node => {
        if (node.type !== 'text') { visit(node); return [node]; }
        const start = node.position?.start.offset, end = node.position?.end.offset;
        // Escapes and entities are intentional literal text, not delimiters.
        if (start === undefined || end === undefined || source.slice(start, end) !== node.value) return [node];
        const parts = []; let cursor = 0;
        for (const match of node.value.matchAll(/(?<![\\*])\*\*([^*\r\n]{1,1000})\*\*(?!\*)/gu)) {
          const body = match[1];
          if (!/^[ \t]|[ \t]$/.test(body) || !/\p{L}/u.test(body) || /[`\\<>\[\]$_]/.test(body)) continue;
          parts.push({ type: 'text', value: node.value.slice(cursor, match.index) });
          parts.push({ type: 'strong', children: [{ type: 'text', value: body.trim() }] });
          cursor = match.index + match[0].length;
        }
        if (!cursor) return [node];
        parts.push({ type: 'text', value: node.value.slice(cursor) });
        return parts;
      });
    }
    visit(tree);
  };
}

// CommonMark consumes escaped parentheses/brackets before math plugins see them.
// Normalize only paired TeX delimiters in prose, preserving code, URLs and existing math.
export function normalizeMathDelimiters(source) {
  if (!source.includes("\\(") && !source.includes("\\[")) return source;
  const ranges = [];
  function visit(node) {
    if (protectedTypes.has(node.type) && node.position) {
      ranges.push([node.position.start.offset, node.position.end.offset]);
      return;
    }
    for (const child of node.children || []) visit(child);
  }
  visit(parser.parse(source));
  const escaped = (at) => {
    let count = 0;
    while (at > 0 && source[--at] === "\\") count++;
    return count % 2 === 1;
  };
  function convert(start, end) {
    let result = "", cursor = start;
    for (let i = start; i < end - 1; i++) {
      if (source[i] !== "\\" || escaped(i) || !["(", "["].includes(source[i + 1])) continue;
      const display = source[i + 1] === "[", closing = display ? "\\]" : "\\)";
      let close = source.indexOf(closing, i + 2);
      while (close >= 0 && close < end && escaped(close)) close = source.indexOf(closing, close + 2);
      if (close < 0 || close >= end) continue;
      const formula = source.slice(i + 2, close);
      if (!formula.trim() || (!display && formula.includes("\n"))) continue;
      result += source.slice(cursor, i) + (display ? `\n\n$$\n${formula.trim()}\n$$\n\n` : `$${formula}$`);
      cursor = close + 2;
      i = cursor - 1;
    }
    return result + source.slice(cursor, end);
  }
  let result = "", cursor = 0;
  for (const [start, end] of ranges) {
    result += convert(cursor, start) + source.slice(start, end);
    cursor = end;
  }
  return result + convert(cursor, source.length);
}
