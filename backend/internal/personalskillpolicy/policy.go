// Package personalskillpolicy owns the versioned personal Skill resource budget.
package personalskillpolicy

import (
	"embed"
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"
)

//go:embed policy.json
var source embed.FS

type Policy struct {
	Version        int      `json:"version"`
	ZIPBytes       int      `json:"zipBytes"`
	ContentBytes   int      `json:"contentBytes"`
	DocumentBytes  int      `json:"documentBytes"`
	Files          int      `json:"files"`
	ArchiveEntries int      `json:"archiveEntries"`
	Nodes          int      `json:"nodes"`
	Depth          int      `json:"depth"`
	PathBytes      int      `json:"pathBytes"`
	Skills         int      `json:"skills"`
	MessageBytes   int      `json:"messageBytes"`
	Fields         []string `json:"fields"`
}

var policies = func() []Policy {
	raw, err := source.ReadFile("policy.json")
	if err != nil {
		panic(err)
	}
	var value struct {
		Versions []Policy `json:"versions"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		panic(err)
	}
	return value.Versions
}()

func ForVersion(version int) (Policy, bool) {
	for _, p := range policies {
		if p.Version == version {
			p.Fields = append([]string(nil), p.Fields...)
			return p, true
		}
	}
	return Policy{}, false
}
func Latest() Policy { p, _ := ForVersion(2); return p }
func Legacy() Policy { p, _ := ForVersion(1); return p }

type Details struct {
	Field    string `json:"field,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Observed int    `json:"observed,omitempty"`
	Unit     string `json:"unit,omitempty"`
	AtLeast  bool   `json:"atLeast,omitempty"`
}
type Failure struct {
	ErrorCode string   `json:"error"`
	Reason    string   `json:"reason,omitempty"`
	Details   *Details `json:"details,omitempty"`
}

func (f *Failure) Error() string { return f.ErrorCode + ": " + f.Reason }
func Invalid(reason string) *Failure {
	return &Failure{ErrorCode: "invalid_skill_package", Reason: reason}
}
func Limit(reason, field string, limit, observed int, unit string, atLeast bool) *Failure {
	return &Failure{ErrorCode: "skill_package_too_large", Reason: reason, Details: &Details{Field: field, Limit: limit, Observed: observed, Unit: unit, AtLeast: atLeast}}
}

func SafePath(p string) bool {
	if p == "" || !utf8.ValidString(p) || path.IsAbs(p) || path.Clean(p) != p || strings.ContainsAny(p, "\\:") {
		return false
	}
	for _, c := range p {
		if c < 32 || c == 127 {
			return false
		}
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
func ValidatePath(p string, policy Policy) error {
	if !SafePath(p) {
		return Invalid("unsafe_path")
	}
	if len(p) > policy.PathBytes {
		return Limit("path_too_long", "path", policy.PathBytes, len(p), "bytes", false)
	}
	if depth := len(strings.Split(p, "/")); depth > policy.Depth {
		return Limit("directory_too_deep", "depth", policy.Depth, depth, "components", false)
	}
	return nil
}
func ValidatePaths(paths []string, policy Policy) error {
	nodes := map[string]bool{}
	if len(paths) > policy.Files {
		return Limit("too_many_files", "files", policy.Files, len(paths), "count", false)
	}
	for _, p := range paths {
		if err := ValidatePath(p, policy); err != nil {
			return err
		}
		parts := strings.Split(p, "/")
		for i := 1; i <= len(parts); i++ {
			key := strings.Join(parts[:i], "/")
			file := i == len(parts)
			if previous, exists := nodes[key]; exists && (previous || file) {
				return Invalid("duplicate_path")
			}
			nodes[key] = file
		}
	}
	if len(nodes) > policy.Nodes {
		return Limit("too_many_nodes", "nodes", policy.Nodes, len(nodes), "count", false)
	}
	return nil
}
