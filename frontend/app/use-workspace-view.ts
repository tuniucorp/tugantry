import { useState } from "react";

export type WorkspaceView = "task" | "archive" | "connector" | "dingtalk" | "wecom" | "xiaohongshu" | "gitea" | "integration-auth" | "skills" | "settings" | "profile" | "help" | "scheduled-tasks" | "permissions";

export function useWorkspaceView() {
  const [workspaceView, setWorkspaceView] = useState<WorkspaceView | "create-task">("task");
  const setViewVisible = (view: WorkspaceView, visible: boolean) => {
    setWorkspaceView((current) => visible ? view : current === view ? "task" : current);
  };

  return {
    workspaceView,
    setCreateTaskView: () => setWorkspaceView("create-task"),
    archiveView: workspaceView === "archive",
    connectorView: workspaceView === "connector",
    dingTalkView: workspaceView === "dingtalk",
    weComView: workspaceView === "wecom",
    xiaohongshuView: workspaceView === "xiaohongshu",
    giteaView: workspaceView === "gitea",
    integrationAuthView: workspaceView === "integration-auth",
    skillsView: workspaceView === "skills",
    settingsView: workspaceView === "settings",
    profileView: workspaceView === "profile",
    helpView: workspaceView === "help",
    scheduledTasksView: workspaceView === "scheduled-tasks",
    permissionsView: workspaceView === "permissions",
    setTaskView: () => setWorkspaceView("task"),
    setArchiveView: (visible: boolean) => setViewVisible("archive", visible),
    setConnectorView: (visible: boolean) => setViewVisible("connector", visible),
    setDingTalkView: (visible: boolean) => setViewVisible("dingtalk", visible),
    setWeComView: (visible: boolean) => setViewVisible("wecom", visible),
    setXiaohongshuView: (visible: boolean) => setViewVisible("xiaohongshu", visible),
    setGiteaView: (visible: boolean) => setViewVisible("gitea", visible),
    setIntegrationAuthView: (visible: boolean) => setViewVisible("integration-auth", visible),
    setSkillsView: (visible: boolean) => setViewVisible("skills", visible),
    setSettingsView: (visible: boolean) => setViewVisible("settings", visible),
    setProfileView: (visible: boolean) => setViewVisible("profile", visible),
    setHelpView: (visible: boolean) => setViewVisible("help", visible),
    setScheduledTasksView: (visible: boolean) => setViewVisible("scheduled-tasks", visible),
    setPermissionsView: (visible: boolean) => setViewVisible("permissions", visible),
  };
}
