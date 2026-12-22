import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import net from 'node:net';
import { startOpenAIEgress, usesOpenAIProxy, withoutProxyEnvironment } from '../openai-egress.mjs';
const listen = server => new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
function connect(url, authority, message = 'hello') {
  const u = new URL(url);
  return new Promise((resolve,reject) => {
    const socket = net.connect(Number(u.port),u.hostname); let data='';
    socket.setTimeout(3000,()=>socket.destroy(new Error('timeout')));
    socket.on('error',reject);
    socket.on('connect',()=>socket.write(`CONNECT ${authority} HTTP/1.1\r\nHost: ${authority}\r\nProxy-Authorization: Basic caller-secret\r\n\r\n${message}`));
    socket.on('data',chunk=>{data+=chunk; if(data.includes(message) || data.startsWith('HTTP/1.1 502') || data.startsWith('HTTP/1.1 400')){socket.destroy();resolve(data)}});
  });
}
test('exact OpenAI HTTPS allowlist; all other services use direct routing', () => {
  for(const host of ['auth.openai.com','api.openai.com','chatgpt.com']) assert.equal(usesOpenAIProxy(host,443),true);
  for(const host of ['tugantry-backend','new-worker','auth.openai.com.evil.test','foo.openai.com','openai.com','chatgpt.com.']) assert.equal(usesOpenAIProxy(host,443),false);
  assert.equal(usesOpenAIProxy('auth.openai.com',80),false);
  assert.deepEqual(withoutProxyEnvironment({HTTP_PROXY:'secret',NO_PROXY:'*',all_proxy:'secret',TUGANTRY_OPENAI_PROXY_PASSWORD:'secret',KEEP:'value'}),{KEEP:'value'});
});
test('allowlisted CONNECT uses upstream credentials; other TCP and HTTP remain direct', async () => {
  let hits=0; let receivedAuth=''; let target='';
  const proxy=http.createServer();proxy.on('connect',(req,socket,head)=>{hits++;receivedAuth=req.headers['proxy-authorization'];target=req.url;socket.write('HTTP/1.1 200 Connection Established\r\n\r\n');if(head.length)socket.write(head);socket.on('data',d=>socket.write(d));});
  const direct=net.createServer(s=>s.pipe(s));
  let leakedAuth;
  const web=http.createServer((req,res)=>{leakedAuth=req.headers['proxy-authorization'];res.end('direct')});
  await listen(proxy);await listen(direct);await listen(web);
  const egress=await startOpenAIEgress({proxyURL:`http://127.0.0.1:${proxy.address().port}`,username:'employee',password:'secret'});
  try{
    assert.match(await connect(egress.environment.HTTPS_PROXY,'auth.openai.com:443'),/hello/);
    assert.equal(hits,1);assert.equal(target,'auth.openai.com:443');assert.equal(receivedAuth,'Basic '+Buffer.from('employee:secret').toString('base64'));
    assert.match(await connect(egress.environment.HTTPS_PROXY,`127.0.0.1:${direct.address().port}`),/hello/);assert.equal(hits,1);
    const response=await new Promise((resolve,reject)=>{const req=http.get(egress.environment.HTTP_PROXY,{path:`http://127.0.0.1:${web.address().port}/`,headers:{'proxy-authorization':'caller-secret'}},res=>{let body='';res.on('data',d=>body+=d);res.on('end',()=>resolve(body))});req.on('error',reject)});
    assert.equal(response,'direct');assert.equal(leakedAuth,undefined);assert.equal(hits,1);
    assert.match(await connect(egress.environment.HTTPS_PROXY,'user:password@auth.openai.com:443'),/400/);
  }finally{egress.close();proxy.close();direct.close();web.close();}
});
test('upstream denial fails without fallback; configuration rejects credential URLs',async()=>{
  const proxy=http.createServer();let hits=0;proxy.on('connect',(_req,socket)=>{hits++;socket.end('HTTP/1.1 407 Proxy Authentication Required\r\n\r\n')});await listen(proxy);
  const egress=await startOpenAIEgress({proxyURL:`http://127.0.0.1:${proxy.address().port}`,username:'u',password:'p'});
  try{assert.match(await connect(egress.environment.HTTPS_PROXY,'chatgpt.com:443'),/502/);assert.equal(hits,1)}finally{egress.close();proxy.close()}
  await assert.rejects(startOpenAIEgress({proxyURL:'http://u:p@proxy.test',username:'u',password:'p'}),/invalid/);
  assert.equal(await startOpenAIEgress({}),null);
});
