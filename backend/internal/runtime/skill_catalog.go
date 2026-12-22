package runtime

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"tugantry/backend/internal/modelcatalog"
	"os"
	"strings"
	"sync"
)

// platformSkillCatalogJSON is the single versioned catalog consumed by both
// the Go Echo Runtime and the Node.js Runtime image.
//
//go:embed skill-catalog.json
var platformSkillCatalogJSON []byte

type platformSkill struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	CLI            string   `json:"cli"`
	Version        string   `json:"version"`
	VersionSource  string   `json:"versionSource"`
	Description    string   `json:"description"`
	Availability   string   `json:"availability"`
	DeepSeekOnly   bool     `json:"deepseekOnly"`
	FeatureFlag    string   `json:"featureFlag"`
	RuntimeEngines []string `json:"runtimeEngines"`
}

var (
	platformSkills     []platformSkill
	platformSkillsErr  error
	platformSkillsOnce sync.Once
)

func loadPlatformSkills() ([]platformSkill, error) {
	platformSkillsOnce.Do(func() {
		platformSkillsErr = json.Unmarshal(platformSkillCatalogJSON, &platformSkills)
		if platformSkillsErr != nil {
			platformSkillsErr = fmt.Errorf("decode platform Skill catalog: %w", platformSkillsErr)
			return
		}
		seen := make(map[string]bool, len(platformSkills))
		for _, skill := range platformSkills {
			if skill.ID == "" || skill.Name == "" || skill.CLI == "" || skill.Version == "" || (skill.VersionSource != "skill" && skill.VersionSource != "tugantry") || skill.Description == "" || skill.Availability == "" || seen[skill.ID] {
				platformSkillsErr = fmt.Errorf("invalid platform Skill catalog entry %q", skill.ID)
				return
			}
			seen[skill.ID] = true
		}
	})
	return platformSkills, platformSkillsErr
}

func CanonicalSkillID(skillID string) string {
	return skillID
}

func ValidSkillID(skillID string) bool {
	skillID = CanonicalSkillID(skillID)
	catalog, err := loadPlatformSkills()
	if err != nil {
		return false
	}
	for _, skill := range catalog {
		if skill.ID == skillID {
			return true
		}
	}
	return false
}

func echoSkillCatalog(modelID string) ([]Skill, error) {
	catalog, err := loadPlatformSkills()
	if err != nil {
		return nil, err
	}
	company, ok := modelcatalog.Lookup(modelID)
	deepSeek := company.InternalSkills
	if !ok && modelID != "" && !modelcatalog.IsRetired(modelID) && !strings.HasPrefix(modelID, "gpt-5.") && !strings.HasPrefix(modelID, "gpt-6.") {
		deepSeek = true
	}
	result := make([]Skill, 0, len(catalog))
	for _, item := range catalog {
		if item.FeatureFlag != "" && os.Getenv(item.FeatureFlag) != "true" {
			continue
		}
		if len(item.RuntimeEngines) > 0 {
			continue
		}
		enabled := !item.DeepSeekOnly || deepSeek
		result = append(result, Skill{
			ID: item.ID, Name: item.Name, CLI: item.CLI, Version: item.Version, VersionSource: item.VersionSource, Description: item.Description,
			Availability: item.Availability, Available: enabled, UserEnabled: true, Enabled: enabled,
		})
	}
	return result, nil
}
