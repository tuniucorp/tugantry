import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

async function readSource(t, name) {
  const url = new URL(`../${name}`, import.meta.url);
  try {
    await access(url);
  } catch (error) {
    if (error?.code === "ENOENT") {
      t.skip("source-level packaging assertions are covered before the image source is discarded");
      return null;
    }
    throw error;
  }
  return readFile(url, "utf8");
}

for (const name of ["Dockerfile", "Dockerfile.local"]) {
  test(`${name} builds and installs the mandatory collaborator Landlock helper`, async (t) => {
    const source = await readSource(t, name);
    if (source === null) return;
    assert.match(source, /AS sandbox-builder/);
    assert.match(source, /gcc -std=c11 -O2 -Wall -Wextra -Werror/);
    assert.match(source, /landlock-exec\.c/);
    assert.match(source, /COPY --from=sandbox-builder \/usr\/local\/bin\/tugantry-landlock-exec \/usr\/local\/bin\/tugantry-office-convert \/usr\/local\/libexec\//);
    assert.match(source, /tugantry-landlock-exec --version/);
    assert.match(source, /sha256sum landlock-exec\.c office-convert\.c/);
    assert.match(source, /sha256sum tugantry-landlock-exec tugantry-office-convert/);
    assert.match(source, /COPY runtime\/landlock-exec\.c runtime\/office-convert\.c \/tmp\/tugantry-native-helper-sources\//);
    assert.match(source, /sha256sum -c \/usr\/local\/share\/tugantry\/native-helper-sources\.sha256/);
    assert.match(source, /sha256sum -c \/usr\/local\/share\/tugantry\/native-helper-binaries\.sha256/);
  });
}
