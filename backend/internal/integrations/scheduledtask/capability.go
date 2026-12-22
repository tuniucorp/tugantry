package scheduledtask

import "tugantry/backend/internal/integration"

func Operations() []integration.Operation {
	confirmed := func(name, title, risk, label string) integration.Operation {
		return integration.Operation{Provider: "scheduled-task", Name: name, Risk: integration.RiskWrite, Transport: integration.TransportHTTP, RequiresConfirmation: true, Confirmation: &integration.ConfirmationPresentation{Title: title, RiskDescription: risk, ConfirmLabel: label, RejectLabel: "拒绝"}}
	}
	return []integration.Operation{
		{Provider: "scheduled-task", Name: "schedules.list", Risk: integration.RiskRead, Transport: integration.TransportHTTP},
		{Provider: "scheduled-task", Name: "runs.list", Risk: integration.RiskRead, Transport: integration.TransportHTTP},
		confirmed("schedules.create", "确认创建定时任务？", "该计划会在指定时间自动唤醒当前任务并提交新的 Turn；其中产生的写操作仍需单独确认。", "确认创建"),
		confirmed("schedules.pause", "确认暂停定时任务？", "暂停后不会再产生新的自动 Turn，已开始执行的 Turn 不受影响。", "确认暂停"),
		confirmed("schedules.resume", "确认恢复定时任务？", "恢复后将从下一个符合计划的时间开始自动提交 Turn，不会补跑暂停期间的执行。", "确认恢复"),
		confirmed("schedules.delete", "确认删除定时任务？", "删除后该计划不能恢复；已产生的任务历史和执行记录仍会保留。", "确认删除"),
	}
}
