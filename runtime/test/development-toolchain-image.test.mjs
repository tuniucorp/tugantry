import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

async function readSource(t, relativePath) {
  const url = new URL(relativePath, import.meta.url);
  try { await access(url); } catch (error) {
    if (error?.code === "ENOENT") {
      t.skip("source-level packaging assertions run before the Runtime image discards Dockerfiles");
      return "";
    }
    throw error;
  }
  return readFile(url, "utf8");
}

for (const dockerfile of ["../Dockerfile", "../Dockerfile.local"]) {
  test(`${dockerfile} keeps Pi lightweight and puts the development toolchain in Codex`, async (t) => {
    const source = await readSource(t, dockerfile);
    if (!source) return;

    assert.match(source, /ARG RUNTIME_ENGINE=pi/);
    assert.match(source, / AS go-toolchain/);
    assert.match(source, /AS runtime-common/);
    assert.match(source, /FROM runtime-common AS runtime-pi/);
    assert.match(source, /FROM runtime-common AS runtime-codex-agent/);
    assert.match(source, /FROM runtime-codex-agent AS runtime-codex/);
    assert.match(source, /FROM runtime-\$\{RUNTIME_ENGINE\} AS runtime-engine/);
    assert.match(source, /ca-certificates[^\n]*curl[^\n]*git[^\n]*jq[^\n]*sqlite3/);

    const piStart = source.indexOf("FROM runtime-common AS runtime-pi");
    const codexAgentStart = source.indexOf("FROM runtime-common AS runtime-codex-agent");
    const codexStart = source.indexOf("FROM runtime-codex-agent AS runtime-codex");
    const selectedStart = source.indexOf("FROM runtime-${RUNTIME_ENGINE} AS runtime-engine");
    const piStage = source.slice(piStart, codexAgentStart);
    const codexAgentStage = source.slice(codexAgentStart, codexStart);
    const codexStage = source.slice(codexStart, selectedStart);
    assert.doesNotMatch(piStage, /COPY --from=go-toolchain/);
    assert.doesNotMatch(piStage, /build-essential|pkg-config/);
    assert.doesNotMatch(codexAgentStage, /COPY --from=go-toolchain|build-essential|pkg-config/);
    assert.match(codexStage, /COPY --from=go-toolchain \/usr\/local\/go \/usr\/local\/go/);
    assert.match(codexStage, /build-essential pkg-config/);
    assert.match(source, /if \[ "\$RUNTIME_ENGINE" = codex \]; then/);
    assert.match(source, /node --version/);
    assert.match(source, /npm --version/);
    assert.match(source, /npx --version/);
    assert.match(source, /corepack --version/);
    assert.match(source, /jq --version/);
    assert.match(source, /sqlite3 --version/);
    assert.match(source, /go version/);
    assert.match(source, /make --version/);
    assert.match(source, /gcc --version/);
    assert.match(source, /g\+\+ --version/);
    assert.match(source, /pkg-config --version/);
    assert.match(source, /! command -v go/);
    assert.match(source, /! command -v make/);
    assert.match(source, /! command -v gcc/);
    assert.match(source, /! command -v g\+\+/);
    assert.match(source, /! command -v pkg-config/);
    assert.match(source, /GOPATH=\/workspace\/\.tugantry\/dev\/go/);
    assert.match(source, /GOCACHE=\/workspace\/\.tugantry\/dev\/go-build/);
    assert.match(source, /GOTOOLCHAIN=local/);
    assert.match(source, /GOPROXY=\$GOPROXY/);
    assert.match(source, /PATH=\/workspace\/\.tugantry\/dev\/go\/bin:\/usr\/local\/go\/bin:\$PATH/);
    assert.match(source, /runtime\/development-cache\.mjs/);
  });
}

test("the local Runtime pins the same Go release line as production", async (t) => {
  const source = await readSource(t, "../Dockerfile.local");
  if (!source) return;
  assert.match(source, /FROM golang:1\.26-bookworm AS go-toolchain/);
});
