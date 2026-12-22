package videolibrary

import "tugantry/backend/internal/integration"

func Operations() []integration.Operation {
	return []integration.Operation{
		{Provider: "video-library", Name: "assets.list", Risk: integration.RiskRead, Transport: integration.TransportHTTP},
		{Provider: "video-library", Name: "assets.get", Risk: integration.RiskRead, Transport: integration.TransportHTTP},
		{Provider: "video-library", Name: "segments.search", Risk: integration.RiskRead, Transport: integration.TransportHTTP},
	}
}
