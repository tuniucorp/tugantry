import { unified } from "unified";
import remarkParse from "remark-parse";
import remarkMath from "remark-math";
import remarkGfm from "remark-gfm";
import rehypeKatex from "rehype-katex";

export const mathRemarkPlugins = [remarkGfm, remarkTrimCjkAutolinks, remarkMath, remarkSpacedStrong];
export const mathRehypePlugins = [[rehypeKatex, { trust: false, strict: "ignore", maxExpand: 1000, maxSize: 20 }]];
const parser = unified().use(remarkParse).use(remarkMath);
const protectedTypes = new Set(["code", "inlineCode", "link", "image", "linkReference", "imageReference", "definition", "html", "math", "inlineMath"]);

// GFM autolink literals greedily swallow trailing CJK punctuation and prose
// (e.g. "https://example.com，页面标题"). Split only bare autolinks while keeping
// explicit [label](url) / <url> links and valid CJK path segments intact.
const cjkStopPattern = /[，。、；：！？（）【】《》「」『』“”‘’\u3000-\u303f\uff00-\uffef]/u;
const hostNonAsciiPattern = /[^\x21-\x7e]/u;

function splitCjkAutolinkTail(label) {
  const schemeMatch = /^(https?:\/\/)?([^/?#]+)(.*)$/u.exec(label);
  if (!schemeMatch) return null;
  const [, scheme = "", host, rest] = schemeMatch;
  let cut = -1;
  const hostNonAscii = hostNonAsciiPattern.exec(host);
  if (hostNonAscii) {
    cut = scheme.length + hostNonAscii.index;
  } else if (rest) {
    const restStop = cjkStopPattern.exec(rest);
    if (restStop) cut = scheme.length + host.length + restStop.index;
  }
  if (cut <= scheme.length) return null;
  const cleanLabel = label.slice(0, cut);
  const tail = label.slice(cut);
  if (!cleanLabel || !tail) return null;
  // Require a valid-looking domain dot or localhost in the remaining host.
  const remainingHost = cleanLabel.slice(scheme.length).split(/[/?#]/, 1)[0];
  if (!remainingHost || (!remainingHost.includes(".") && remainingHost !== "localhost")) return null;
  return { cleanLabel, tail };
}

function remarkTrimCjkAutolinks() {
  return (tree, file) => {
    const source = String(file);
    function visit(parent) {
      if (!parent || !Array.isArray(parent.children)) return;
      parent.children = parent.children.flatMap((node) => {
        if (node.type === "link" && Array.isArray(node.children) && node.children.length === 1 && node.children[0].type === "text") {
          const start = node.position?.start?.offset;
          const end = node.position?.end?.offset;
          const raw = start !== undefined && end !== undefined ? source.slice(start, end) : "";
          const label = node.children[0].value;
          const isBareAutolink = raw === label && !raw.startsWith("[") && !raw.startsWith("<") && (node.url === label || node.url === `http://${label}`);
          if (isBareAutolink) {
            const split = splitCjkAutolinkTail(label);
            if (split) {
              const prefix = node.url.startsWith("http://") && !label.startsWith("http://") ? "http://" : "";
              return [
                { ...node, url: prefix + split.cleanLabel, children: [{ type: "text", value: split.cleanLabel }] },
                { type: "text", value: split.tail },
              ];
            }
          }
        }
        visit(node);
        return [node];
      });
    }
    visit(tree);
  };
}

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
