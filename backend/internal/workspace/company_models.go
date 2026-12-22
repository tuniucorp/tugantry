package workspace

import (
	"slices"

	"tugantry/backend/internal/modelcatalog"
)

// ConfigureCompanyDefault is called once at startup. Explicit saved user
// preferences and historical/archived task metadata are not changed.
func (s *Store) ConfigureCompanyDefault(id string) {
	if id == "" {
		id = modelcatalog.Default()
	}
	s.modelsMu.Lock()
	defer s.modelsMu.Unlock()
	if _, ok := modelcatalog.Lookup(id); !ok && !s.configuredModels[id] {
		panic("invalid company default")
	}
	s.companyDefaultModel = id
}

// ConfigurePlatformModels registers enabled custom platform models alongside
// the built-in catalog and configures the default model for new workspaces.
func (s *Store) ConfigurePlatformModels(defaultID string, enabled []string) {
	set := map[string]bool{}
	for _, id := range enabled {
		if id != "" && !modelcatalog.IsRetired(id) {
			set[id] = true
		}
	}
	if defaultID != "" && !modelcatalog.IsRetired(defaultID) {
		if _, ok := modelcatalog.Lookup(defaultID); !ok {
			set[defaultID] = true
		}
	}
	if defaultID == "" {
		if len(enabled) > 0 && !modelcatalog.IsRetired(enabled[0]) {
			defaultID = enabled[0]
		} else {
			defaultID = modelcatalog.Default()
		}
	}
	s.modelsMu.Lock()
	defer s.modelsMu.Unlock()
	s.configuredModels = set
	s.companyDefaultModel = defaultID
}

func (s *Store) CompanyDefaultModel() string {
	s.modelsMu.RLock()
	defer s.modelsMu.RUnlock()
	if s.companyDefaultModel == "" {
		return modelcatalog.Default()
	}
	return s.companyDefaultModel
}

func (s *Store) IsValidModelID(modelID string) bool {
	if ValidModelID(modelID) {
		return true
	}
	s.modelsMu.RLock()
	defer s.modelsMu.RUnlock()
	return s.configuredModels[modelID]
}

func (s *Store) ValidAgentModel(engine, modelID string) bool {
	return s.IsValidModelID(modelID) && (!IsOpenAIModel(modelID) || engine == "codex")
}

func (s *Store) ValidModelReasoning(modelID, effort string) bool {
	if IsOpenAIModel(modelID) {
		return slices.Contains(OpenAIModels[modelID], effort)
	}
	if !s.IsValidModelID(modelID) {
		return false
	}
	if m, ok := modelcatalog.Lookup(modelID); ok {
		return effort == m.DefaultEffort
	}
	return ValidReasoningEffort(effort)
}

func (s *Store) reasoningEffortFor(modelID string) string {
	s.modelsMu.RLock()
	configured := s.configuredModels[modelID]
	s.modelsMu.RUnlock()
	if configured {
		if m, ok := modelcatalog.Lookup(modelID); ok {
			return m.DefaultEffort
		}
		return DefaultReasoningEffort
	}
	return reasoningEffortForModel(modelID)
}
