package imagelibrary

import "tugantry/backend/internal/integration"

func Operations() []integration.Operation {
	return []integration.Operation{
		{Provider: "image-library", Name: "assets.list", Risk: integration.RiskRead, Transport: integration.TransportHTTP},
		{Provider: "image-library", Name: "assets.get", Risk: integration.RiskRead, Transport: integration.TransportHTTP},
		{Provider: "image-library", Name: "assets.search", Risk: integration.RiskRead, Transport: integration.TransportHTTP},
	}
}
