package runtime

import "tugantry/backend/internal/modelcatalog"

func (k *Kubernetes) companyDefaultModel() string {
	if k.cfg.CompanyDefaultModel != "" {
		return k.cfg.CompanyDefaultModel
	}
	return modelcatalog.Default()
}

func (k *Kubernetes) enabledDefaultModel() string {
	id := k.companyDefaultModel()
	if modelcatalog.AllowedOrConfigured(id, k.cfg.LiteLLMModels) {
		return id
	}
	return ""
}
