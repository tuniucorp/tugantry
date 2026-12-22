// Real pinned SDK against an isolated loopback WebSocket peer. No bot account,
// supplier request, employee message or global transport override is involved.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import { setTimeout as delay } from 'node:timers/promises';
import { WebSocketServer } from 'ws';
import AiBot from '@wecom/aibot-node-sdk';
import { wecomGatewayOptions } from './gateway.mjs';
import { createWeComStream } from './stream.mjs';

const key = 'synthetic-gateway-key-'.repeat(3);
const quiet = { debug() {}, info() {}, warn() {}, error() {} };
async function until(predicate) {
  const deadline = Date.now() + 4000;
  while (!predicate()) {
    assert.ok(Date.now() < deadline, 'wire condition timed out');
    await delay(10);
  }
}
async function peer(t, status = 101) {
  const http = createServer();
  const ws = new WebSocketServer({ noServer: true });
  const requests = [], frames = [], sockets = [];
  http.on('upgrade', (req, socket, head) => {
    requests.push(req);
    if (status !== 101 || req.headers.apikey !== key) {
      socket.end(`HTTP/1.1 ${status === 101 ? 401 : status} Denied\r\nLocation: http://127.0.0.1:1/forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n`);
      return;
    }
    ws.handleUpgrade(req, socket, head, s => ws.emit('connection', s));
  });
  ws.on('connection', socket => {
    sockets.push(socket);
    socket.on('message', data => {
      const frame = JSON.parse(data);
      frames.push(frame);
      let body;
      if (frame.cmd === 'aibot_upload_media_init') body = { upload_id: 'synthetic-upload' };
      if (frame.cmd === 'aibot_upload_media_finish') body = { media_id: 'synthetic-media', type: 'file' };
      socket.send(JSON.stringify({ headers: frame.headers, errcode: 0, errmsg: 'ok', ...(body ? { body } : {}) }));
    });
  });
  http.listen(0, '127.0.0.1');
  await once(http, 'listening');
  t.after(async () => {
    for (const socket of sockets) socket.terminate();
    await new Promise(resolve => ws.close(resolve));
    await new Promise(resolve => http.close(resolve));
  });
  return { url: `ws://127.0.0.1:${http.address().port}/tugantry/vat/wecom/ws`, requests, frames, sockets };
}
function sdk(p, extra = {}) {
  const gateway = wecomGatewayOptions({ transport: 'gateway', gatewayURL: 'wss://gateway.example.com/wecom/ws', gatewayKey: key });
  return new AiBot.WSClient({ ...gateway, wsUrl: p.url, botId: 'synthetic-bot', secret: 'synthetic-secret',
    heartbeatInterval: 40, reconnectInterval: 30, maxReconnectAttempts: 3, logger: quiet, ...extra });
}

test('gateway SDK authenticates, heartbeats, replies, uploads files and reauthenticates after disconnect', { timeout: 10_000 }, async t => {
  const p = await peer(t);
  const client = sdk(p);
  const delivered = [];
  const stream = createWeComStream({ client, logger: quiet, onMessage: message => delivered.push(message) });
  t.after(() => stream.close());
  stream.connect();
  await until(() => stream.health().authenticated && p.frames.some(f => f.cmd === 'ping'));
  assert.equal(p.requests[0].headers.apikey, key);
  assert.equal(p.requests[0].url, '/tugantry/vat/wecom/ws');
  assert.equal(p.requests[0].headers.authorization, undefined);
  assert.deepEqual(p.frames[0].body, { bot_id: 'synthetic-bot', secret: 'synthetic-secret' });
  assert.ok(p.frames.every(f => !JSON.stringify(f).includes(key)), 'gateway key must not enter native frames');
  p.sockets[0].send(JSON.stringify({ cmd: 'aibot_msg_callback', headers: { req_id: 'callback-1' },
    body: { msgid: 'message-1', msgtype: 'text', chattype: 'single', from: { userid: 'synthetic-user' }, text: { content: 'hello' } } }));
  await until(() => delivered.length === 1);
  await stream.reply('message-1', 'stream-1', 'done', true);
  const reply = p.frames.find(f => f.cmd === 'aibot_respond_msg');
  assert.equal(reply.headers.req_id, 'callback-1');
  assert.equal(reply.body.stream.finish, true);
  const data = Buffer.from('synthetic file contents');
  const media = await stream.uploadFile(data, 'test.txt');
  assert.equal(media.media_id, 'synthetic-media');
  const chunks = p.frames.filter(f => f.cmd === 'aibot_upload_media_chunk');
  assert.equal(Buffer.from(chunks[0].body.base64_data, 'base64').toString(), data.toString());
  await stream.sendFile('synthetic-user', media.media_id);
  assert.equal(p.frames.find(f => f.cmd === 'aibot_send_msg').body.file.media_id, media.media_id);
  p.sockets[0].terminate();
  await until(() => p.requests.length === 2 && stream.health().authenticated);
  assert.equal(p.frames.filter(f => f.cmd === 'aibot_subscribe').length, 2);
  assert.ok(p.requests.every(r => r.headers.apikey === key));
  assert.equal(p.frames.filter(f => f.cmd === 'aibot_send_msg').length, 1, 'reconnect must not replay file send');
  stream.close();
  await delay(100);
  assert.equal(p.requests.length, 2);
});

for (const status of [401, 302]) {
  test(`gateway ${status} never authenticates or follows redirect`, { timeout: 5000 }, async t => {
    const p = await peer(t, status);
    const client = sdk(p, { maxReconnectAttempts: 0 });
    const stream = createWeComStream({ client, logger: quiet });
    t.after(() => stream.close());
    stream.connect();
    await until(() => p.requests.length === 1);
    await delay(100);
    assert.equal(stream.health().authenticated, false);
    assert.equal(p.frames.length, 0);
    await assert.rejects(stream.sendFile('synthetic-user', 'synthetic-media'), /wecom_stream_unavailable/);
    assert.equal(p.requests.length, 1);
  });
}
