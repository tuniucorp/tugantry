import http from "node:http";
import net from "node:net";

// Exact hosts used by the pinned Codex ChatGPT login and model transports.
const proxiedHosts = new Set(["auth.openai.com", "chatgpt.com", "api.openai.com"]);
export function usesOpenAIProxy(hostname, port) {
  return port === 443 && proxiedHosts.has(hostname.toLowerCase());
}
export const proxyEnvironmentKeys = ["HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy"];
export function withoutProxyEnvironment(env) {
  const clean = { ...env };
  for (const key of [...proxyEnvironmentKeys, "TUGANTRY_OPENAI_PROXY_USERNAME", "TUGANTRY_OPENAI_PROXY_PASSWORD", "TUGANTRY_OPENAI_PROXY_URL"]) delete clean[key];
  return clean;
}

export async function startOpenAIEgress({ proxyURL, username, password }) {
  if (!proxyURL && !username && !password) return null;
  if (!proxyURL || !username || !password) throw new Error("openai_proxy_configuration_incomplete");
  const proxy = new URL(proxyURL);
  if (proxy.protocol !== "http:" || proxy.username || proxy.password || proxy.pathname !== "/" || proxy.search || proxy.hash) throw new Error("openai_proxy_url_invalid");
  const authorization = `Basic ${Buffer.from(`${username}:${password}`).toString("base64")}`;
  const sockets = new Set();
  const track = socket => { sockets.add(socket); socket.on("error", () => {}); socket.on("close", () => sockets.delete(socket)); return socket; };
  const reject = socket => { if (!socket.destroyed) socket.end("HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"); };
  // Plain HTTP never uses the credentialed upstream. Do not inherit env proxies.
  const server = http.createServer((req, res) => {
    let target;
    try {
      target = new URL(req.url);
      if (target.protocol !== "http:" || target.username || target.password || target.hash) throw new Error();
    } catch { res.writeHead(400); res.end(); return; }
    const headers = { ...req.headers, host: target.host };
    for (const name of String(headers.connection || "").split(",")) delete headers[name.trim().toLowerCase()];
    for (const name of ["proxy-authorization", "proxy-connection", "connection", "keep-alive", "upgrade"]) delete headers[name];
    const upstream = http.request(target, { method: req.method, headers, agent: false }, response => {
      const responseHeaders = { ...response.headers };
      delete responseHeaders["proxy-authenticate"];
      res.writeHead(response.statusCode, responseHeaders); response.pipe(res);
    });
    upstream.on("socket", socket => { track(socket); if (socket.connecting) { socket.setTimeout(15000, () => socket.destroy()); socket.once("connect", () => socket.setTimeout(0)); } });
    upstream.on("error", () => { if (!res.headersSent) res.writeHead(502); res.end(); });
    req.on("aborted", () => upstream.destroy());
    res.on("close", () => upstream.destroy());
    req.pipe(upstream);
  });
  server.on("connection", track);
  server.on("connect", (req, client, head) => {
    let host, port;
    try {
      const authority = new URL(`https://${req.url}`);
      if (authority.username || authority.password || authority.pathname !== "/" || authority.search || authority.hash || !/^([^\s/:]+|\[[0-9a-fA-F:]+\]):\d+$/.test(req.url)) throw new Error();
      host = authority.hostname.replace(/^\[|\]$/g, ""); port = Number(req.url.slice(req.url.lastIndexOf(":") + 1));
      if (port < 1 || port > 65535) throw new Error();
    } catch { client.end("HTTP/1.1 400 Bad Request\r\nConnection: close\r\n\r\n"); return; }
    const tunnel = (upstream, upstreamHead = Buffer.alloc(0)) => {
      if (client.destroyed) { upstream.destroy(); return; }
      track(upstream); upstream.setTimeout(0);
      upstream.on("error", () => client.destroy()); client.on("error", () => upstream.destroy());
      client.on("close", () => upstream.destroy()); upstream.on("close", () => client.destroy());
      client.write("HTTP/1.1 200 Connection Established\r\n\r\n");
      if (upstreamHead.length) client.write(upstreamHead);
      if (head.length) upstream.write(head);
      client.pipe(upstream); upstream.pipe(client);
    };
    if (usesOpenAIProxy(host, port)) {
      const upstream = http.request({ hostname: proxy.hostname, port: proxy.port || 80, method: "CONNECT", path: `${host}:${port}`, headers: { host: `${host}:${port}`, "proxy-authorization": authorization }, agent: false });
      const timer = setTimeout(() => upstream.destroy(), 15000);
      upstream.on("error", () => { clearTimeout(timer); reject(client); });
      upstream.on("connect", (response, socket, upstreamHead) => {
        clearTimeout(timer);
        if (response.statusCode !== 200) { socket.destroy(); reject(client); return; }
        tunnel(socket, upstreamHead);
      });
      client.on("close", () => { clearTimeout(timer); upstream.destroy(); });
      upstream.end();
    } else {
      const upstream = track(net.connect({ host, port }));
      upstream.setTimeout(15000, () => upstream.destroy());
      upstream.on("error", () => reject(client));
      client.on("close", () => upstream.destroy());
      upstream.once("connect", () => tunnel(upstream));
    }
  });
  server.on("clientError", (_error, socket) => socket.destroy());
  await new Promise((resolve, reject) => { server.once("error", reject); server.listen(0, "127.0.0.1", resolve); });
  const url = `http://127.0.0.1:${server.address().port}`;
  return { environment: { HTTP_PROXY: url, HTTPS_PROXY: url, http_proxy: url, https_proxy: url }, close() { for (const socket of sockets) socket.destroy(); server.close(); } };
}
