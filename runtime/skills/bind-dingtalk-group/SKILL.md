---
name: bind-dingtalk-group
description: Bind the current task to your personal DingTalk bot DM, or bind a shared task to a DingTalk group and manage the TuGantry robot. Use when the current task owner asks to bind, change, or unbind a DingTalk personal DM or group chat.
---

# Bind DingTalk Task Entry

**English** | [简体中文](SKILL.zh-CN.md)

Act only on the current task; never ask for or pass task IDs, owner identities, or Backend credentials.
Pre-inviting members is not required; once group finalization succeeds, Backend registers the task as shareable and adds group members automatically after identity verification on their first `@` mention of the robot.

## Personal Bot Direct Message (DM)

- When the user explicitly asks to "bind the current task to my DingTalk" or "bind DingTalk to this task" without explicitly mentioning a group chat, execute only the zero-argument command `dingtalk-task bind-current`. The Runtime Kernel injects the current task context and Backend re-verifies task ownership and the paired DingTalk identity; never ask for, read, or construct DingTalk user IDs, corp IDs, or conversation IDs.
- This configures message routing between a verified personal DM and the current task—not sending a message to DingTalk or executing an external write action. Run immediately when explicitly requested without entering the pending confirmation flow; never ask for "confirmation" again or refuse under generic side-effect rules. Backend still enforces identity verification, task ownership checks, and audit logging. This rule does not apply to DingTalk group binding below.
- If `dingtalk_not_authorized` is returned, instruct the user to open **Skills -> DingTalk Authorization & DM** in the web app, generate a one-time binding code, find the bot DM in DingTalk, and send the exact `绑定 XXXXX-XXXXX` message shown on the page. Once authorized, the user should repeat the task binding request here.
- Never ask the user for the binding code, never send it on their behalf, and never read or construct `senderStaffId`, corp IDs, or conversation IDs.
- When the user explicitly asks to unbind the personal DingTalk DM from the current task, execute only `dingtalk-task unbind-current`.
- Personal DM binding routes only the owner's messages, does not create shared members, does not grant shared ACLs, and does not use the DWS group bot flow below.

The workflow below applies only when the user explicitly requests binding a **DingTalk group**.

DingTalk group binding also requires both `finalize_current_task_dingtalk_group_binding` and `unbind_current_task_from_dingtalk_group` native management tools in the current Runtime. If either tool is missing, report only "The current agent does not support DingTalk group binding yet"—never falsely report personal 1-on-1 binding as unavailable, and never attempt a workaround.

## Bind Group

1. Read and follow the `dws` skill.
2. Run `dws chat search --query "<group name from user>" --format json`.
3. Accept only results whose title matches exactly. If none match, state that the group was not found; if multiple exact matches exist, list them and ask rather than guessing.
4. Run `dws chat bot search --name "TuGantry" --page 1 --size 50 --format json` and accept only a single bot whose `robotName` starts with `TuGantry`, recording its `robotCode`. Stop without guessing if none or multiple match.
5. Run `dws chat group bots --group "<openConversationId>" --format json`. Do not re-add if that `robotCode` is already in the group.
6. If the robot is not yet in the group, run `dws chat group members add-bot --id "<openConversationId>" --robot-code "<robotCode>" --format json`, then re-run Step 5 to verify the exact `robotCode` is now present.
7. Only after Step 5 confirms the robot is in the group, call `finalize_current_task_dingtalk_group_binding` with the verbatim `openConversationId`, `title`, and `robotCode` returned by DWS and `robotConfirmedInGroup` set to `true`. Do not read or sync group members during binding; Backend looks up members on their first `@` mention via callback `senderStaffId`.
8. Report completion only after finalization succeeds. Regardless of whether the finalization request returns invalid parameters, unconfigured platform, service unavailable, or an ambiguous error, it must not automatically retry with the same parameters; if a new bot was added before finalization failed, run the DWS lookup/removal steps from Unbind Group to clean up the added bot and report both failure and cleanup status. `dingtalk_bot_not_configured` indicates missing platform bot configuration in Backend; stop and report the configuration issue instead of editing DWS responses.

If DWS reports not logged in or invalid authentication, stop and ask the user to authorize DingTalk on the TuGantry Skills authorization page first. Never run `dws auth login`, wait on browser callbacks, or write auth artifacts into the task directory during a Turn.

## Rebind Group

Execute the full Unbind Group procedure first to remove the robot from the old group, then execute the full Bind Group procedure for the new group. Stop on any step failure and report actual state on both sides—never claim an atomic cross-system switch.

## Unbind Group

When the user explicitly asks to unbind the current task from its DingTalk group, this also confirms removing the bot from that group:

1. Call `unbind_current_task_from_dingtalk_group`, keeping the original `openConversationId` and group title from `details`. Backend atomically removes the route and revokes shared members added solely by that group binding (preserving manually or explicitly invited members). This step must run first.
2. Look up the unique `robotCode` as in Step 4 of Bind Group.
3. Run `dws chat group bots --group "<openConversationId>" --format json`, selecting only the entry with an exact matching `robotCode` and reading its `openBotId`. Never guess by nickname or creator.
4. If the bot is absent from the group, complete with "task unbound; bot was not in the group".
5. If uniquely matched, run `dws chat group members remove-bot --id "<openConversationId>" --bot-id "<openBotId>" --yes --format json`.
6. Report both Backend route unbinding and DWS bot removal outcomes separately. If removal fails, never restore the Backend binding; inform the owner the bot remains in the group for manual retry/removal.

## Constraints

- Binding tools are provisioned only on regular owner Turns; never attempt to bypass missing tools.
- Security-scoped Turns of shared collaborators must never invoke this skill, DWS, or binding tools.
- Stop and ask the user to clarify on ambiguous group names, duplicates, or failed DWS lookups.
- Always use stable DWS IDs; never hardcode `openConversationId`, `robotCode`, or `openBotId`.
- Backend binding and DWS group changes are independent external side effects; strictly follow the compensation order above and never claim cross-system atomicity.
- Always re-verify group bot presence and repair missing state on every bind/rebind request; never answer early based on prior messages or existing Backend bindings.
- Never auto-retry ambiguous DWS responses.
- When group members lack a DingTalk-to-domain username mapping or target user account, Backend skips those members and reports both added and skipped counts accurately; never describe partial sharing as all-member sharing.
