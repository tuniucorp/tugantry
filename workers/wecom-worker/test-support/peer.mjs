import { once } from "node:events";
import { WebSocketServer } from "ws";
import AiBot from "@wecom/aibot-node-sdk";

export const quiet = { debug() {}, info() {}, warn() {}, error() {} };

// Synthetic loopback peer; never connects to a real bot or uses credentials.
export async function createPeer(t, respond = (_frame, ack) => ack(), Client = AiBot.WSClient) {
  const server = new WebSocketServer({ port: 0, host: "127.0.0.1" });
  await once(server, "listening");
  const frames = [], timers = new Set();
  server.on("connection", socket => socket.on("message", data => {
    const frame = JSON.parse(data);
    frames.push(frame);
    const ack = (delay = 0, errcode = 0, override) => {
      const body = frame.cmd === "aibot_upload_media_init" ? { upload_id: "synthetic-upload" }
        : frame.cmd === "aibot_upload_media_finish" ? { media_id: "synthetic-media", type: "file" } : undefined;
      const send = () => {
        if (socket.readyState === 1) socket.send(JSON.stringify({ headers: frame.headers, errcode, body, ...override }));
      };
      if (!delay) return send();
      const timer = setTimeout(() => { timers.delete(timer); send(); }, delay);
      timers.add(timer);
    };
    if (["aibot_subscribe", "ping"].includes(frame.cmd)) ack();
    else respond(frame, ack, socket);
  }));
  const client = new Client({ botId: "synthetic-bot", secret: "synthetic-secret", logger: quiet,
    wsUrl: `ws://127.0.0.1:${server.address().port}`, maxReconnectAttempts: 0 });
  client.on("error", () => {});
  t.after(async () => {
    client.disconnect();
    for (const timer of timers) clearTimeout(timer);
    for (const socket of server.clients) socket.terminate();
    await new Promise(resolve => server.close(resolve));
  });
  const ready = once(client, "authenticated");
  client.connect();
  await ready;
  return { client, frames, server };
}
