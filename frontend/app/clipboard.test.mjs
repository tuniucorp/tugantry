import assert from "node:assert/strict";
import test from "node:test";
import { copyTextToClipboard } from "./clipboard.mjs";

test("uses navigator.clipboard.writeText when available", async () => {
  let written = "";
  const ok = await copyTextToClipboard("hello", {
    navigator: { clipboard: { writeText: async (v) => { written = v; } } },
    document: null,
  });
  assert.equal(ok, true);
  assert.equal(written, "hello");
});

test("falls back to hidden textarea + execCommand when Clipboard API fails on HTTP", async () => {
  let removed = false;
  let selected = false;
  const appended = [];
  const fakeTextarea = {
    value: "",
    style: {},
    setAttribute() {},
    focus() {},
    select() { selected = true; },
    setSelectionRange() {},
    remove() { removed = true; },
  };
  const ok = await copyTextToClipboard("lan text", {
    navigator: { clipboard: { writeText: async () => { throw new Error("NotAllowedError"); } } },
    document: {
      body: { appendChild(el) { appended.push(el); } },
      createElement(tag) { assert.equal(tag, "textarea"); return fakeTextarea; },
      execCommand(cmd) { assert.equal(cmd, "copy"); return true; },
    },
  });
  assert.equal(ok, true);
  assert.equal(appended.length, 1);
  assert.equal(fakeTextarea.value, "lan text");
  assert.equal(selected, true);
  assert.equal(removed, true);
});

test("returns false cleanly without throwing when both clipboard APIs are unavailable", async () => {
  const ok = await copyTextToClipboard("nope", { navigator: {}, document: null });
  assert.equal(ok, false);
});
