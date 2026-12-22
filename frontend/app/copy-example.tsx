import { useState } from "react";

export function CopyExample({ text }: { text: string }) {
  const [status, setStatus] = useState("");
  async function copy() {
    try {
      // 复制只是编辑入口，不创建任务或授予样例中的业务操作权限。
      await navigator.clipboard.writeText(text);
      setStatus("已复制，替换【占位内容】后粘贴到任务中发送。");
    } catch {
      setStatus("未能复制，请手动选择下方文字复制。");
    }
  }
  return <div className="skill-example-copy"><button type="button" onClick={copy}>复制需求</button><span role="status">{status}</span></div>;
}
