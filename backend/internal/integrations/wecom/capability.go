package wecom

import "tugantry/backend/internal/integration"

const (
	Provider              = "wecom"
	OperationMessageSend  = "message.send"
	OperationFileSendSelf = "file.send_self"
)

func Operations() []integration.Operation {
	return []integration.Operation{
		{
			Provider: Provider, Name: OperationMessageSend, Risk: integration.RiskWrite,
			Transport: integration.TransportWorkerRPC, RequiresCredential: true, RequiresConfirmation: true,
			Confirmation: &integration.ConfirmationPresentation{
				Title:           "确认发送企业微信消息？",
				RiskDescription: "该操作会使用平台企业微信机器人向预览中的会话发送消息；发送后对方将立即看到，不能由 TuGantry 撤回。",
				ConfirmLabel:    "确认发送",
				RejectLabel:     "取消",
			},
		},
		{
			Provider: Provider, Name: OperationFileSendSelf, Risk: integration.RiskWrite,
			Transport: integration.TransportWorkerRPC, RequiresCredential: true, RequiresConfirmation: true,
			Confirmation: &integration.ConfirmationPresentation{
				Title:           "确认发送文件到本人企业微信？",
				RiskDescription: "该操作会把预览中的当前任务产物上传到企业微信，并发送给已绑定的本人单聊；发送后不能由 TuGantry 撤回。",
				ConfirmLabel:    "确认发送文件",
				RejectLabel:     "取消",
			},
		},
	}
}
