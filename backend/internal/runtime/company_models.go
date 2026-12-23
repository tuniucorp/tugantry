package runtime

import "tugantry/backend/internal/modelcatalog"

func (k *Kubernetes) companyDefaultModel() string {
	if k.cfg.CompanyDefaultModel != "" {
		return k.cfg.CompanyDefaultModel
	}
	return modelcatalog.Default()
}

func (k *Kubernetes) enabledDefaultModel() string {
	id := k.effectiveSystemDefaultModel()
	_, allowed := k.effectiveSystemGateway()
	if modelcatalog.AllowedOrConfigured(id, allowed) {
		return id
	}
	return ""
}
