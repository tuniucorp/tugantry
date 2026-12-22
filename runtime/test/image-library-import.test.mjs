import assert from "node:assert/strict";
import { mkdtemp, mkdir, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { openProjectImage } from "../image-library-import.mjs";

test("project image import accepts supported files and rejects escapes", async () => {
  const root = await mkdtemp(join(tmpdir(), "image-library-"));
  const task = join(root, "task"); await mkdir(task);
  const image = join(task, "photo.png"); await writeFile(image, Buffer.concat([Buffer.from("89504e470d0a1a0a", "hex"), Buffer.alloc(32)]));
  const source = await openProjectImage({ projectRoot: root, taskCwd: task, requestedPath: "photo.png" });
  assert.equal(source.mimeType, "image/png"); assert.equal(source.filename, "task/photo.png"); await source.handle.close();
  await assert.rejects(openProjectImage({ projectRoot: root, taskCwd: task, requestedPath: "/etc/passwd" }), /invalid_image_path/u);
});
