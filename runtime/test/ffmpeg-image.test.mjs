import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

const expectedVersion = "8.1.2";
const localIndexDigest = "sha256:33f770f812cbfc3de96c547157fc9faf8bd95a36481753439ffa761045167585";

async function readSource(t, relativePath) {
  const url = new URL(relativePath, import.meta.url);
  try {
    await access(url);
  } catch (error) {
    if (error?.code === "ENOENT") {
      t.skip("source-level packaging assertions are covered before image sources are discarded");
      return null;
    }
    throw error;
  }
  return readFile(url, "utf8");
}

for (const dockerfile of ["../Dockerfile", "../Dockerfile.local"]) {
  test(`${dockerfile} installs only the controlled media proxy`, async (t) => {
    const source = await readSource(t, dockerfile);
    if (source === null) return;
    assert.doesNotMatch(source, /COPY --from=ffmpeg/);
    assert.doesNotMatch(source, /static-ffmpeg@/);
    assert.match(source, /runtime\/media-proxy\.mjs/);
    assert.match(source, /media-proxy\.mjs \/usr\/local\/bin\/ffmpeg/);
    assert.match(source, /media-proxy\.mjs \/usr\/local\/bin\/ffprobe/);
  });
}

test("production media worker pins and verifies the upstream FFmpeg image", async (t) => {
  const source = await readSource(t, "../../workers/media-worker/Dockerfile");
  if (source === null) return;
  assert.ok(source.includes(`ARG FFMPEG_VERSION=${expectedVersion}`));
  assert.ok(source.includes(`ARG FFMPEG_IMAGE=docker.io/mwader/static-ffmpeg@${localIndexDigest}`));
  assert.ok(source.includes("FROM --platform=$MEDIA_IMAGE_PLATFORM ${FFMPEG_IMAGE} AS ffmpeg"));
  assert.match(source, /ARG FFMPEG_SHA256=[a-f0-9]{64}/);
  assert.match(source, /ARG FFPROBE_SHA256=[a-f0-9]{64}/);
  assert.match(source, /ffmpeg -version/);
  assert.match(source, /ffprobe -version/);
});

test("local media worker pins the upstream multi-arch index", async (t) => {
  const source = await readSource(t, "../../workers/media-worker/Dockerfile.local");
  if (source === null) return;
  assert.ok(source.includes(`docker.io/mwader/static-ffmpeg@${localIndexDigest} AS ffmpeg`));
});
