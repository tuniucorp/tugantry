import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("connector device verification URL resolves to the local-computer skill configuration page", async () => {
  const [connectorRoute, connectorsPage, verifyPage, skillPage] = await Promise.all([
    readFile(new URL("./connectors/page.tsx", import.meta.url), "utf8"),
    readFile(new URL("./connectors/connector-panel.tsx", import.meta.url), "utf8"),
    readFile(new URL("./connectors/verify/page.tsx", import.meta.url), "utf8"),
    readFile(new URL("./skills/local-computer/page.tsx", import.meta.url), "utf8"),
  ]);

  assert.match(verifyPage, /export \{ default \} from "\.\.\/page"/u);
  assert.match(skillPage, /export \{ default \} from "\.\.\/\.\.\/connectors\/page"/u);
  assert.match(connectorRoute, /import \{ ConnectorPanel \} from "\.\/connector-panel"/u);
  assert.match(connectorRoute, /export default function ConnectorsPage\(\) \{ return <ConnectorPanel \/>; \}/u);
  assert.doesNotMatch(connectorRoute, /export (?:function|\{) ConnectorPanel/u);
  assert.match(connectorsPage, /^"use client"/u);
  assert.match(connectorsPage, /get\("user_code"\)/u);
  assert.match(connectorsPage, /settings\/connectors\/pairing/u);
  assert.match(connectorsPage, /\/api\/v1\/settings\/connectors\/config/u);
  assert.match(connectorsPage, /device\.connected \? "已连接" : "已离线"/u);
  assert.match(connectorsPage, /setInterval\(\(\) => void load\(""\), 10_000\)/u);
  assert.match(connectorsPage, /连接器与 FRP 服务端配置/u);
  assert.match(connectorsPage, /caCertificateUrl/u);
  assert.match(connectorsPage, /tugantry-ca\.crt/u);
  assert.match(connectorsPage, /未签名开源构建安装提示/u);
  assert.match(connectorsPage, /com\.apple\.quarantine/u);
  assert.doesNotMatch(connectorsPage, /<input[^>]*type="url"[^>]*macArm64DownloadUrl/u);
  assert.doesNotMatch(connectorsPage, /maven\.infra\.tuniu\.org|windows7/u);
});

test("local-computer settings are opened from the skill card and not the account menu", async () => {
  const [home, views] = await Promise.all([
    readFile(new URL("./page.tsx", import.meta.url), "utf8"),
    readFile(new URL("./use-workspace-view.ts", import.meta.url), "utf8"),
  ]);
  assert.match(views, /"connector"/u);
  assert.doesNotMatch(home, /onClick=\{openConnector\}>/u);
  assert.doesNotMatch(home, /account-menu[^\n]*连接器/u);
  assert.match(home, /skill\.id === "local-computer"/u);
  assert.match(home, /openLocalComputerConfiguration/u);
  assert.match(home, /connectorView && <ConnectorPanel embedded/u);
  assert.match(home, /import \{ ConnectorPanel \} from "\.\/connectors\/connector-panel"/u);
  assert.doesNotMatch(home, /window\.location\.assign\("\/connectors"\)/u);
});

test("connector workspace uses the shared workspace heading layout", async () => {
  const [connectorsPage, globalStyles] = await Promise.all([
    readFile(new URL("./connectors/connector-panel.tsx", import.meta.url), "utf8"),
    readFile(new URL("./globals.css", import.meta.url), "utf8"),
  ]);
  assert.match(connectorsPage, /className=\{embedded \? "connector-workspace" : styles\.content\}/u);
  assert.match(connectorsPage, /className="archive-heading"/u);
  assert.match(connectorsPage, /id="connector-title"/u);
  assert.match(globalStyles, /\.archive-workspace, \.connector-workspace,/u);
});
