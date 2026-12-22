import test from "node:test";
import assert from "node:assert/strict";
import { createStreamReplyPublisher } from "./stream-reply.mjs";

test("acknowledges immediately, sends the first content, and throttles later cumulative updates", async () => {
  let currentTime = 1000;
  const replies = [];
  const publisher = createStreamReplyPublisher({
    now: () => currentTime,
    updateIntervalMs: 250,
    reply: async (content, finish) => replies.push({ content, finish }),
  });

  await publisher.start();
  await publisher.progress("第一个片段");
  currentTime += 100;
  await publisher.progress("第一个片段，第二个片段");
  currentTime += 150;
  await publisher.progress("第一个片段，第二个片段，第三个片段");
  await publisher.finish("最终回答");

  assert.deepEqual(replies, [
    { content: "正在处理…", finish: false },
    { content: "第一个片段", finish: false },
    { content: "第一个片段，第二个片段，第三个片段", finish: false },
    { content: "最终回答", finish: true },
  ]);
});

test("finishes a response even when the backend produced no text delta", async () => {
  const replies = [];
  const publisher = createStreamReplyPublisher({
    reply: async (content, finish) => replies.push({ content, finish }),
  });

  await publisher.start();
  await publisher.finish("");

  assert.deepEqual(replies, [
    { content: "正在处理…", finish: false },
    { content: "任务已完成。", finish: true },
  ]);
});
