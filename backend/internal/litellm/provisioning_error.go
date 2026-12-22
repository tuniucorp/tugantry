package litellm

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type missingModelsError struct {
	stage  string
	models []string
}

func (e *missingModelsError) Error() string {
	return fmt.Sprintf("verify LiteLLM %s models failed: missing required models: %s", e.stage, strings.Join(e.models, ", "))
}
func requiredModelsError(stage string, available, required []string) error {
	var missing []string
	for _, model := range required {
		if !containsRequiredModels(available, []string{model}) {
			missing = append(missing, model)
		}
	}
	return &missingModelsError{stage: stage, models: missing}
}

var publicModelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,127}$`)

// ProvisioningFailure returns only reviewed user-facing text, never upstream
// response bodies, URLs, employee identifiers, or credential material.
func ProvisioningFailure(err error) (string, string) {
	var missing *missingModelsError
	if errors.As(err, &missing) {
		names := []string{}
		for _, model := range missing.models {
			if publicModelID.MatchString(model) && len(names) < 8 {
				names = append(names, model)
			}
		}
		target := "员工账号"
		if missing.stage == "key" {
			target = "模型凭证"
		}
		message := target + "缺少必需模型的授权"
		if len(names) > 0 {
			message += "：" + strings.Join(names, "、")
		}
		return "model_permission_missing", message + "。请联系管理员检查模型授权。"
	}
	if err != nil {
		switch err.Error() {
		case "employee LiteLLM key is blocked":
			return "model_credential_blocked", "公司模型凭证已被禁用，请联系管理员恢复授权。"
		case "pending employee LiteLLM key is expired":
			return "model_credential_expired", "待启用的公司模型凭证已过期，请联系管理员检查凭证轮换。"
		case "employee LiteLLM identity mismatch", "LiteLLM user identity mismatch", "LiteLLM key owner mismatch", "create LiteLLM user conflicted with another identity":
			return "model_identity_mismatch", "公司模型凭证与当前员工身份不匹配，请联系管理员检查账号绑定。"
		}
	}
	return "model_provisioning_unavailable", "公司模型授权校验未完成，请稍后重试；持续失败时请联系管理员并提供排查编号。"
}
