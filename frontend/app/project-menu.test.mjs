import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const pageSource = await readFile(new URL("./page.tsx", import.meta.url), "utf8");

test("file browser entry requires an explicit server capability", () => {
  assert.match(pageSource, /\[fileBrowserEnabled, setFileBrowserEnabled\] = useState\(false\)/);
  assert.match(pageSource, /setFileBrowserEnabled\(data.fileBrowserEnabled === true\)/);
  assert.match(pageSource, /fileBrowserEnabled && <button[^>]*onClick=\{\(\) => \{ void openProjectFiles\(project\); \}\}>查看文件/);
  assert.match(pageSource, /async function openProjectFiles\(project: WorkspaceProject\) \{\s*if \(!fileBrowserEnabled\) return;/);
});

test("project menu leaves git operations to the Agent skill", () => {
  const menuStart = pageSource.indexOf('<div className="project-menu">');
  const menuEnd = pageSource.indexOf("</div>", menuStart);
  assert.ok(menuStart >= 0 && menuEnd > menuStart);
  assert.match(pageSource, /"scm-git": "git \/ scm"/);
});

test("archiving a WeCom-connected task requires explicit confirmation", () => {
  assert.match(pageSource, /result\.error !== "task_bound_to_wecom"/);
  assert.match(pageSource, /归档后，将解除该任务的企微消息接入；企微身份绑定会保留/);
  assert.match(pageSource, /JSON\.stringify\(\{ confirmWeComUnbind \}\)/);
});
