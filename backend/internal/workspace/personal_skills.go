package workspace

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type PersonalSkill struct {
	ID, Name, Description, RelativePath, ContentHash string
}

var personalSkillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var personalSkillHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

// SyncPersonalSkills stores only an owner-scoped projection, never executable
// Skill content. Files on the employee PVC remain authoritative.
func (s *Store) SyncPersonalSkills(ctx context.Context, owner string, skills []PersonalSkill) error {
	if owner == "" || len(skills) > 100 {
		return fmt.Errorf("invalid_personal_skills")
	}
	seen := map[string]bool{}
	for _, skill := range skills {
		if !personalSkillName.MatchString(skill.Name) || len(skill.Name) > 64 || skill.ID != "personal:"+skill.Name || skill.RelativePath != ".agents/skills/"+skill.Name || !personalSkillHash.MatchString(skill.ContentHash) || len(skill.Description) == 0 || len(skill.Description) > 4096 || strings.ContainsAny(skill.Description, "\x00\r\n") || seen[skill.ID] {
			return fmt.Errorf("invalid_personal_skills")
		}
		seen[skill.ID] = true
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE personal_skills SET present=0 WHERE owner=?`, owner); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, skill := range skills {
		_, err = tx.ExecContext(ctx, `INSERT INTO personal_skills(owner,skill_id,name,description,relative_path,content_hash,revision,present,created_at,updated_at) VALUES(?,?,?,?,?,?,1,1,?,?) ON CONFLICT(owner,skill_id) DO UPDATE SET name=excluded.name,description=excluded.description,relative_path=excluded.relative_path,revision=personal_skills.revision+CASE WHEN personal_skills.content_hash=excluded.content_hash THEN 0 ELSE 1 END,updated_at=CASE WHEN personal_skills.content_hash=excluded.content_hash THEN personal_skills.updated_at ELSE excluded.updated_at END,content_hash=excluded.content_hash,present=1`, owner, skill.ID, skill.Name, skill.Description, skill.RelativePath, skill.ContentHash, now, now)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) HasPersonalSkill(ctx context.Context, owner, id string) bool {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM personal_skills WHERE owner=? AND skill_id=? AND present=1`, owner, id).Scan(&count)
	return err == nil && count == 1
}
