#!/usr/bin/env node

import { localBrowserResponseError, localBrowserTransportError, safeLocalBrowserError } from "./local-browser-errors.mjs";

const rawArguments = process.argv.slice(2);
const argv = rawArguments[0] === "--json" ? rawArguments.slice(1) : rawArguments;
if (argv.includes("--version") || argv[0] === "version") { process.stdout.write("local-browser version 2.4.0 (TuGantry Connector structured automation)\n"); process.exit(0); }
if (!argv.length || argv.includes("--help") || argv.includes("-h")) {
  process.stdout.write("Usage: local-browser [--json] open URL | snapshot | read | url | title | tabs | tab TAB_ID | click SELECTOR [--frame-ref @eN] [--frame-document HEX64] | dblclick|hover|focus|check|uncheck SELECTOR | click-option PANEL ROW_CSS EXACT_LABEL [--target TARGET_CSS] [--ancestor LABEL]... [--frame-ref @eN] [--frame-document HEX64] | set-option-state PANEL ROW_CSS EXACT_LABEL --state checked|unchecked [--target TARGET_CSS] [--checked-css CSS] [--unchecked-css CSS] [--indeterminate-css CSS] [--ancestor LABEL]... [--frame-ref @eN] [--frame-document HEX64] | fill|type SELECTOR TEXT | press KEY | select SELECTOR VALUE... | scroll DIRECTION PIXELS [--selector SELECTOR] [--frame-ref @eN] [--frame-document HEX64] | upload SELECTOR FILENAME... | download SELECTOR FILENAME | screenshot [--full] [--annotate] | cookies | cookies clear | devtools | get scroll-position|count|visible-text|text|html|value|href SELECTOR [--frame-ref @eN] [--frame-document HEX64]\n");
  process.stdout.write("默认返回完整 JSON；前置 --json 保留兼容，两种调用使用相同结构。\n");
  process.stdout.write("JSON 字段：get visible-text → result.data.visible_text；get text → result.data.text。字段缺失不是空正文，空字符串是合法结果。\n");
  process.stdout.write("get count → result.data.count（非负安全整数，0 合法）；只统计当前匹配元素，不代表虚拟列表全量。\n");
  process.stdout.write("scroll --selector 定向滚动容器；get scroll-position 返回 result.data.scroll_position 的有限数值 x/y，可在滚动前后读取实际位置。\n");
  process.stdout.write("set-option-state 先核验当前状态再单次点击并复读（已处于目标态零点击跳过），支持 --frame-ref 绑定子 iframe 文档。\n");
  process.stdout.write("失败时退出码为 2，stderr 仅返回固定错误码，stdout 不提供可解析结果。程序调用应先检查退出码，成功后才解析本次 stdout。\n");
  process.exit(0);
}

const command = argv[0];
const request = { cwd: process.cwd(), action: command };
if (command === "open" && argv.length === 2) request.url = validateURL(argv[1]);
else if (["snapshot", "read", "url", "title", "tabs", "devtools"].includes(command) && argv.length === 1) {}
else if (command === "tab" && argv.length === 2 && /^t[1-9][0-9]{0,3}$/u.test(argv[1])) request.tab = argv[1];
else if (command === "click") {
  const { rest, frameRef, frameDocument } = extractFrameFlags(argv.slice(1));
  if (rest.length !== 1) fail("invalid_local_browser_request");
  request.selector = selector(rest[0]);
  attachFrameFlags(request, frameRef, frameDocument);
}
else if (["dblclick", "hover", "focus", "check", "uncheck"].includes(command) && argv.length === 2) request.selector = selector(argv[1]);
else if (command === "click-option") {
  request.action = "click_option";
  parseClickOption(argv.slice(1), request);
}
else if (command === "set-option-state") {
  request.action = "set_option_state";
  parseSetOptionState(argv.slice(1), request);
}
else if (["fill", "type"].includes(command) && argv.length === 3) { request.selector = selector(argv[1]); request.text = text(argv[2]); }
else if (command === "press" && argv.length === 2 && /^[A-Za-z0-9+_-]{1,64}$/u.test(argv[1])) request.key = argv[1];
else if (command === "select" && argv.length >= 3 && argv.length <= 22) { request.selector = selector(argv[1]); request.values = argv.slice(2).map(option); }
else if (command === "scroll") {
  const { rest, frameRef, frameDocument } = extractFrameFlags(argv.slice(1));
  if (!((rest.length === 2 || (rest.length === 4 && rest[2] === "--selector")) && ["up", "down", "left", "right"].includes(rest[0]) && /^[1-9][0-9]{0,4}$/u.test(rest[1]) && Number(rest[1]) <= 10000)) {
    fail("invalid_local_browser_request");
  }
  request.direction = rest[0];
  request.pixels = Number(rest[1]);
  if (rest.length === 4) request.selector = selector(rest[3]);
  attachFrameFlags(request, frameRef, frameDocument);
}
else if (command === "upload" && argv.length >= 3 && argv.length <= 6) { request.selector = selector(argv[1]); request.files = argv.slice(2).map(transferID); }
else if (command === "download" && argv.length === 3) { request.selector = selector(argv[1]); request.filename = filename(argv[2]); }
else if (command === "screenshot" && argv.slice(1).every((value) => ["--full", "--annotate"].includes(value)) && new Set(argv.slice(1)).size === argv.length - 1) { request.full = argv.includes("--full"); request.annotate = argv.includes("--annotate"); }
else if (command === "cookies" && argv.length === 1) request.action = "cookies_metadata";
else if (command === "cookies" && argv.length === 2 && argv[1] === "clear") request.action = "cookies_clear";
else if (command === "get") {
  const { rest, frameRef, frameDocument } = extractFrameFlags(argv.slice(1));
  if (rest.length !== 2 || !["scroll-position", "count", "visible-text", "text", "html", "value", "href"].includes(rest[0])) {
    fail("invalid_local_browser_request");
  }
  request.action = "dom_get";
  request.property = rest[0].replaceAll("-", "_");
  request.selector = selector(rest[1]);
  attachFrameFlags(request, frameRef, frameDocument);
}
else fail("invalid_local_browser_request");

const response = await fetch(process.env.TUGANTRY_LOCAL_BROWSER_BROKER_URL || "http://127.0.0.1:8787/internal/v1/integrations/local-browser/agent", {
  method: "POST", headers: { "content-type": "application/json" }, body: JSON.stringify(request), signal: AbortSignal.timeout(70000),
}).catch((error) => fail(localBrowserTransportError(error)));
let body;
try { body = await response.json(); }
catch (error) { fail(localBrowserResponseError(error)); }
if (!body || typeof body !== "object" || Array.isArray(body)) fail("local_browser_invalid_response");
if (!response.ok || Object.hasOwn(body, "error")) fail(safeLocalBrowserError(body.error));
if (body.result?.success === false) fail("local_browser_command_failed");
const expectedOperation = ({ url: "get_url", title: "get_title", tab: "select_tab" })[request.action] || request.action;
if (body.operation !== expectedOperation || !validResult(body)) fail("local_browser_invalid_response");
// Keep page text inside the JSON envelope, including embedded newlines and
// artifact-like text. Default callers and explicit --json share one contract.
process.stdout.write(JSON.stringify(body) + "\n");

function readField() {
  return ({ snapshot: "snapshot", read: "content", url: "url", title: "title" })[request.action]
    || (request.action === "dom_get" ? ({ scroll_position: "scroll_position", count: "count", visible_text: "visible_text", text: "text", html: "html", value: "value", href: "value" })[request.property] : undefined);
}

function validResult(body) {
  const result = body.result;
  if (!result || typeof result !== "object" || Array.isArray(result)) return false;
  if (request.action === "screenshot") return typeof result.attachment?.id === "string" && Array.isArray(body.artifacts) && body.artifacts.length > 0;
  if (request.action === "cookies_clear") return result.cleared === true;
  if (request.action === "devtools") return result.opened === true;
  if (result.success !== true) return false;
  if (result.data?.frameDocument !== undefined && !/^[0-9a-f]{64}$/u.test(String(result.data.frameDocument))) return false;
  if (request.action === "click_option") return result.data?.clicked === true;
  if (request.action === "set_option_state") {
    const data = result.data;
    return data && typeof data === "object" && !Array.isArray(data)
      && typeof data.clicked === "boolean"
      && typeof data.changed === "boolean"
      && ["checked", "unchecked", "indeterminate"].includes(data.before)
      && ["checked", "unchecked", "indeterminate", "unknown"].includes(data.after)
      && typeof data.stateVerified === "boolean"
      && typeof data.panelClosedAfterClick === "boolean"
      && Number.isSafeInteger(data.checkedCount) && data.checkedCount >= 0
      && Array.isArray(data.checkedLabels) && data.checkedLabels.every(item => typeof item === "string")
      && typeof data.checkedTruncated === "boolean";
  }
  const field = readField();
  if (field === "scroll_position") {
    const value = result.data?.scroll_position;
    return value && typeof value === "object" && !Array.isArray(value)
      && Object.keys(value).length === 2 && ["x", "y"].every(key => typeof value[key] === "number" && Number.isFinite(value[key]) && Math.abs(value[key]) <= Number.MAX_SAFE_INTEGER);
  }
  if (field === "count") return Number.isSafeInteger(result.data?.count) && result.data.count >= 0;
  // agent-browser returns null when an attribute (such as href) is absent.
  if (field) return typeof result.data?.[field] === "string" || (field === "value" && result.data?.value === null);
  if (request.action === "tabs") return Array.isArray(result.data?.tabs);
  return true;
}

function extractFrameFlags(args) {
  const rest = [];
  let frameRef;
  let frameDocument;
  for (let i = 0; i < args.length; i++) {
    if (args[i] === "--frame-ref") {
      if (frameRef !== undefined || i + 1 >= args.length) fail("invalid_local_browser_request");
      frameRef = validateFrameRef(args[++i]);
    } else if (args[i] === "--frame-document") {
      if (frameDocument !== undefined || i + 1 >= args.length) fail("invalid_local_browser_request");
      frameDocument = validateFrameDocument(args[++i]);
    } else {
      rest.push(args[i]);
    }
  }
  if (frameDocument !== undefined && frameRef === undefined) fail("invalid_local_browser_request");
  return { rest, frameRef, frameDocument };
}

function attachFrameFlags(target, frameRef, frameDocument) {
  if (frameRef !== undefined) target.frameRef = frameRef;
  if (frameDocument !== undefined) target.frameDocument = frameDocument;
}

function parseClickOption(args, target) {
  const { rest, frameRef, frameDocument } = extractFrameFlags(args);
  const positional = [];
  const ancestors = [];
  let targetSelector;
  for (let i = 0; i < rest.length; i++) {
    if (rest[i] === "--target") {
      if (targetSelector !== undefined || i + 1 >= rest.length) fail("invalid_local_browser_request");
      targetSelector = optionSelector(rest[++i]);
    } else if (rest[i] === "--ancestor") {
      if (i + 1 >= rest.length || ancestors.length >= 6) fail("invalid_local_browser_request");
      ancestors.push(optionLabel(rest[++i]));
    } else if (rest[i].startsWith("--")) {
      fail("invalid_local_browser_request");
    } else {
      positional.push(rest[i]);
    }
  }
  if (positional.length !== 3) fail("invalid_local_browser_request");
  target.selector = optionSelector(positional[0]);
  target.rowSelector = optionSelector(positional[1]);
  target.text = optionLabel(positional[2]);
  if (targetSelector !== undefined) target.targetSelector = targetSelector;
  if (ancestors.length) target.ancestors = ancestors;
  attachFrameFlags(target, frameRef, frameDocument);
}

function parseSetOptionState(args, target) {
  const { rest, frameRef, frameDocument } = extractFrameFlags(args);
  const positional = [];
  const ancestors = [];
  let desiredState;
  let targetSelector;
  let checkedSelector;
  let uncheckedSelector;
  let indeterminateSelector;
  for (let i = 0; i < rest.length; i++) {
    const flag = rest[i];
    if (flag === "--state") {
      if (desiredState !== undefined || i + 1 >= rest.length) fail("invalid_local_browser_request");
      const val = rest[++i];
      if (val !== "checked" && val !== "unchecked") fail("invalid_local_browser_value");
      desiredState = val;
    } else if (flag === "--target") {
      if (targetSelector !== undefined || i + 1 >= rest.length) fail("invalid_local_browser_request");
      targetSelector = optionSelector(rest[++i]);
    } else if (flag === "--checked-css") {
      if (checkedSelector !== undefined || i + 1 >= rest.length) fail("invalid_local_browser_request");
      checkedSelector = optionSelector(rest[++i]);
    } else if (flag === "--unchecked-css") {
      if (uncheckedSelector !== undefined || i + 1 >= rest.length) fail("invalid_local_browser_request");
      uncheckedSelector = optionSelector(rest[++i]);
    } else if (flag === "--indeterminate-css") {
      if (indeterminateSelector !== undefined || i + 1 >= rest.length) fail("invalid_local_browser_request");
      indeterminateSelector = optionSelector(rest[++i]);
    } else if (flag === "--ancestor") {
      if (i + 1 >= rest.length || ancestors.length >= 6) fail("invalid_local_browser_request");
      ancestors.push(optionLabel(rest[++i]));
    } else if (flag.startsWith("--")) {
      fail("invalid_local_browser_request");
    } else {
      positional.push(rest[i]);
    }
  }
  if (positional.length !== 3 || !desiredState) fail("invalid_local_browser_request");
  target.selector = optionSelector(positional[0]);
  target.rowSelector = optionSelector(positional[1]);
  target.text = optionLabel(positional[2]);
  target.desiredState = desiredState;
  if (targetSelector !== undefined) target.targetSelector = targetSelector;
  if (checkedSelector !== undefined) target.checkedSelector = checkedSelector;
  if (uncheckedSelector !== undefined) target.uncheckedSelector = uncheckedSelector;
  if (indeterminateSelector !== undefined) target.indeterminateSelector = indeterminateSelector;
  if (ancestors.length) target.ancestors = ancestors;
  attachFrameFlags(target, frameRef, frameDocument);
}

function validateFrameRef(raw) {
  const value = String(raw || "").trim();
  if (!/^@e[1-9][0-9]{0,15}$/u.test(value)) fail("invalid_local_browser_selector");
  return value;
}
function validateFrameDocument(raw) {
  const value = String(raw || "").trim();
  if (!/^[0-9a-f]{64}$/u.test(value)) fail("invalid_local_browser_request");
  return value;
}
function optionSelector(raw) {
  const value = selector(raw);
  if (Buffer.byteLength(value) > 512 || /\p{Cc}/u.test(value)) fail("invalid_local_browser_selector");
  return value;
}
function optionLabel(raw) {
  const value = option(raw);
  if (!value.trim() || Buffer.byteLength(value) > 256 || /\p{Cc}/u.test(value)) fail("invalid_local_browser_value");
  return value;
}
function validateURL(raw) { if (typeof raw !== "string" || raw.length > 2048) fail("invalid_local_browser_url"); let parsed; try { parsed = new URL(raw); } catch { fail("invalid_local_browser_url"); } if (!["http:", "https:"].includes(parsed.protocol) || parsed.username || parsed.password || !parsed.hostname) fail("invalid_local_browser_url"); return parsed.toString(); }
function selector(value) { value = String(value || "").trim(); if (!value || value.length > 512 || /[\u0000-\u001f\u007f]/u.test(value)) fail("invalid_local_browser_selector"); return value; }
function text(value) { value = String(value ?? ""); if (value.length > 16 * 1024 || value.includes("\0")) fail("invalid_local_browser_text"); return value; }
function option(value) { value = String(value || ""); if (!value || value.length > 256 || /[\u0000\r\n]/u.test(value)) fail("invalid_local_browser_value"); return value; }
function filename(value) { value = String(value || "").trim(); if (!value || value.startsWith(".") || value.includes("/") || value.includes("\\") || value.length > 120 || /[\u0000-\u001f\u007f]/u.test(value)) fail("invalid_local_browser_filename"); return value; }
function transferID(value) { value = String(value || "").trim(); if (!/^tr_[a-f0-9]{32}$/u.test(value)) fail("invalid_local_computer_transfer_id"); return value; }
function fail(message) {
  process.stderr.write(message + "\n");
  process.exit(2);
}
