package minimax

import "tugantry/backend/internal/integration"

func Operations() []integration.Operation {
	return []integration.Operation{
		{Provider: "minimax", Name: "image.prepare", Risk: integration.RiskRead, Transport: integration.TransportHTTP, RequiresCredential: true},
		{Provider: "minimax", Name: "image.retrieve", Risk: integration.RiskRead, Transport: integration.TransportHTTP, RequiresCredential: false},
		{
			Provider: "minimax", Name: "image.generate", Risk: integration.RiskWrite,
			Transport: integration.TransportHTTP, RequiresCredential: true, RequiresConfirmation: true,
			Confirmation: &integration.ConfirmationPresentation{
				Title:           "确认生成 MiniMax 图片？",
				RiskDescription: "该操作会将预览中的提示词发送给 MiniMax，并消耗平台共享额度。",
				ConfirmLabel:    "确认生成",
				RejectLabel:     "拒绝",
			},
		},
		{Provider: "minimax", Name: "video.prepare", Risk: integration.RiskRead, Transport: integration.TransportHTTP, RequiresCredential: true},
		{
			Provider: "minimax", Name: "video.generate", Risk: integration.RiskWrite,
			Transport: integration.TransportHTTP, RequiresCredential: true, RequiresConfirmation: true,
			Confirmation: &integration.ConfirmationPresentation{
				Title:           "确认生成 MiniMax 视频？",
				RiskDescription: "该操作会将预览中的提示词发送给 MiniMax，并消耗平台共享额度。",
				ConfirmLabel:    "确认生成",
				RejectLabel:     "拒绝",
			},
		},
		{Provider: "minimax", Name: "video.status", Risk: integration.RiskRead, Transport: integration.TransportHTTP, RequiresCredential: true},
		{Provider: "minimax", Name: "video.retrieve", Risk: integration.RiskRead, Transport: integration.TransportHTTP, RequiresCredential: false},
	}
}
