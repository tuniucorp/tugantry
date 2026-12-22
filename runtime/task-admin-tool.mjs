import { Type } from "typebox";
import { defineTool } from "@earendil-works/pi-coding-agent";
import { correlationHeaders } from "./structured-log.mjs";
export function createTaskAdminTools({ url, token, principal, taskID, executionProfile, correlation = () => ({}) }) {
  if (executionProfile !== "owner_normal" || !url || !token || !principal || !/^[a-f0-9]{32}$/.test(taskID || "")) return [];
  const call = async (action, input = {}) => {
    const response = await fetch(url, {
      method: "POST",
      headers: { ...correlationHeaders({
        TUGANTRY_TRACE_ID: correlation().traceId,
        TUGANTRY_TASK_ID: correlation().taskId,
        TUGANTRY_RUN_ID: correlation().runId,
        TUGANTRY_DOMAIN_USERNAME: correlation().username,
      }), authorization: `Bearer ${token}`, "content-type": "application/json" },
      body: JSON.stringify({ principal, taskId: taskID, runId: correlation().runId, action, ...input }),
      signal: AbortSignal.timeout(15000),
    });
    const body = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(typeof body.error === "string" ? body.error : "task_admin_failed");
    return body;
  };
  return [
    defineTool({
      name: "finalize_current_task_dingtalk_group_binding",
      label: "完成当前任务钉钉群绑定",
      description: "仅在已经通过 DWS 精确查群、确认 TuGantry 机器人已在该群内之后，最终建立当前任务的群路由。首次绑定会把普通任务登记为可共享任务，不要求预先邀请成员。不得在添加或确认机器人之前调用。仅当前任务所有者可用。",
      parameters: Type.Object({
        openConversationId: Type.String({ minLength: 8, maxLength: 256, description: "DWS 群搜索返回的 openConversationId" }),
        conversationTitle: Type.String({ minLength: 1, maxLength: 200, description: "DWS 群搜索返回的准确群名称" }),
        robotCode: Type.String({ minLength: 8, maxLength: 128, description: "已经通过 DWS 确认在目标群内的 TuGantry robotCode" }),
        robotConfirmedInGroup: Type.Literal(true, { description: "只有 DWS group bots 已确认机器人在群内时才能传 true" }),
      }),
      execute: async (_toolCallId, params) => {
        const body = await call("bind_dingtalk_group", params);
        return {
          content: [{
            type: "text",
            text: `已将当前任务绑定到钉钉群“${body.binding.conversationTitle}”。群成员首次 @ TuGantry 机器人时，将通过钉钉通讯录邮箱自动获得共享权限。`,
          }],
          details: {
            taskId: body.binding.taskId,
            conversationTitle: body.binding.conversationTitle,
          },
        };
      },
    }),
    defineTool({
      name: "unbind_current_task_from_dingtalk_group",
      label: "解除当前任务钉钉群绑定",
      description: "解除当前任务的钉钉群绑定。仅当前任务所有者可用。",
      parameters: Type.Object({}),
      execute: async () => {
        const body = await call("unbind_dingtalk_group");
        const revoked = Number(body.membersRevoked || 0);
        return {
          content: [{
            type: "text",
            text: `已解除当前任务与钉钉群“${body.binding.conversationTitle}”的绑定，并撤销 ${revoked} 个由该群自动加入的共享权限。请继续用 DWS 将 TuGantry 机器人移出该群。`,
          }],
          details: {
            unbound: true,
            openConversationId: body.binding.openConversationId,
            conversationTitle: body.binding.conversationTitle,
            membersRevoked: revoked,
          },
        };
      },
    }),
  ];
}
