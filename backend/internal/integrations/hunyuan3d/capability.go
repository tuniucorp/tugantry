package hunyuan3d

import "tugantry/backend/internal/integration"

func Operations() []integration.Operation {
	return []integration.Operation{
		{Provider: "hunyuan-3d", Name: "model.prepare", Risk: integration.RiskRead, Transport: integration.TransportHTTP, RequiresCredential: true},
		{
			Provider: "hunyuan-3d", Name: "model.generate", Risk: integration.RiskWrite,
			Transport: integration.TransportHTTP, RequiresCredential: true, RequiresConfirmation: true,
			Confirmation: &integration.ConfirmationPresentation{
				Title:           "确认生成混元 3D 模型？",
				RiskDescription: "该操作会把预览中的文字或图片发送给腾讯混元，并消耗平台共享额度。",
				ConfirmLabel:    "确认生成",
				RejectLabel:     "拒绝",
			},
		},
		{Provider: "hunyuan-3d", Name: "model.status", Risk: integration.RiskRead, Transport: integration.TransportHTTP, RequiresCredential: true},
		{Provider: "hunyuan-3d", Name: "model.retrieve", Risk: integration.RiskRead, Transport: integration.TransportHTTP, RequiresCredential: false},
	}
}
