import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { appendVoiceLevel, appendVoiceText, voiceDuration, voiceLevel } from "./voice-input.mjs";

test("voice input button stays hidden unless ASR is enabled by backend", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /const \[asrEnabled, setAsrEnabled\] = useState\(false\)/);
  assert.match(page, /\{asrEnabled && <button className="voice-button"/);
});

test("recognized speech is appended without replacing the typed draft", () => {
  assert.equal(appendVoiceText("", "  你好  "), "你好");
  assert.equal(appendVoiceText("请查询", "南京到北京"), "请查询 南京到北京");
  assert.equal(appendVoiceText("第一行\n", "第二行"), "第一行\n第二行");
});

test("real-time revisions replace the current recognition instead of accumulating it", () => {
  const base = "已有内容";
  assert.equal(appendVoiceText(base, "帮我查"), "已有内容 帮我查");
  assert.equal(appendVoiceText(base, "帮我查询明天的机票"), "已有内容 帮我查询明天的机票");
});

test("voice text respects the composer length limit", () => {
  assert.equal(appendVoiceText("1234", "56", 6), "1234 5");
  assert.equal(appendVoiceText("1234", "56", 5), "1234");
});

test("voice duration uses minute and zero-padded second fields", () => {
  assert.equal(voiceDuration(5), "0:05");
  assert.equal(voiceDuration(60), "1:00");
});

test("voice level reflects PCM energy and decays smoothly", () => {
  assert.equal(voiceLevel(new Float32Array([0, 0, 0])), 0);
  assert.equal(voiceLevel(new Float32Array([1, -1])), 1);
  assert.equal(voiceLevel(new Float32Array([0, 0]), 0.5), 0.36);
  assert.equal(voiceLevel(new Float32Array(), 0.5), 0);
});

test("voice waveform retains the newest bounded level samples", () => {
  assert.deepEqual(appendVoiceLevel([0.1, 0.2], 0.3, 3), [0.1, 0.2, 0.3]);
  assert.deepEqual(appendVoiceLevel([0.1, 0.2, 0.3], 0.4, 3), [0.2, 0.3, 0.4]);
  assert.deepEqual(appendVoiceLevel([], 2, 3), [1]);
  assert.deepEqual(appendVoiceLevel([], -1, 3), [0]);
});
