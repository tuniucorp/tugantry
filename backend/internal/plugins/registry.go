package plugins

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"tugantry/backend/internal/toolworker"
)

const (
	// DefaultPluginsFile is auto-loaded when mounted in Kubernetes and no explicit env override is set.
	DefaultPluginsFile      = "/etc/tugantry/plugins/plugins.json"
	MaxSkillMarkdownBytes   = 128 * 1024
	MaxSkillFileBytes       = 64 * 1024
	MaxSkillFilesCount      = 16
	MaxSkillFilesTotalBytes = 192 * 1024
	MaxRuntimeManifestBytes = 2 * 1024 * 1024
)

var (
	validSlugPattern         = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)
	validAuthFieldKeyPattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,63}$`)
	frontmatterNamePattern   = regexp.MustCompile(`(?m)^name\s*:\s*\S.*$`)
	frontmatterDescPattern   = regexp.MustCompile(`(?m)^description\s*:\s*\S.*$`)
	defaultPluginsFile       = DefaultPluginsFile
)

// PluginConfirmation configures copy displayed for cross-turn confirmed executions.
type PluginConfirmation struct {
	ServiceLabel string `json:"serviceLabel,omitempty"`
	ActionLabel  string `json:"actionLabel,omitempty"`
	SummaryTitle string `json:"summaryTitle,omitempty"`
	CommandName  string `json:"commandName,omitempty"`
}

// PluginAuthField declares one credential field rendered dynamically in Skills authorization UI.
type PluginAuthField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder,omitempty"`
	Type        string `json:"type,omitempty"`
	Required    *bool  `json:"required,omitempty"`
	HelpText    string `json:"helpText,omitempty"`
}

// PluginAuthSpec declares encrypted integration credentials managed on Backend for a plugin worker.
type PluginAuthSpec struct {
	DisplayName   string            `json:"displayName,omitempty"`
	Eyebrow       string            `json:"eyebrow,omitempty"`
	Summary       string            `json:"summary,omitempty"`
	SecurityNote  string            `json:"securityNote,omitempty"`
	CredentialEnv string            `json:"credentialEnv,omitempty"`
	Fields        []PluginAuthField `json:"fields"`
}

// PluginDelegationSpec configures server-to-worker OIDC token delegation for an external plugin worker.
type PluginDelegationSpec struct {
	Audience           string `json:"audience"`
	Scope              string `json:"scope"`
	Mode               string `json:"mode,omitempty"`
	AuthorizedParty    string `json:"authorizedParty,omitempty"`
	RequiredClientRole string `json:"requiredClientRole,omitempty"`
	MaxLifetimeSeconds int    `json:"maxLifetimeSeconds,omitempty"`
	RequireFreshSource bool   `json:"requireFreshSource,omitempty"`
	RequireNumericUID  bool   `json:"requireNumericUID,omitempty"`
}

// Plugin declares an external Skill (+ optional ToolWorker) extension without modifying core Go/Runtime code.
type Plugin struct {
	ID                   string                `json:"id"`
	Kind                 string                `json:"kind,omitempty"`
	Name                 string                `json:"name"`
	CLI                  string                `json:"cli"`
	Version              string                `json:"version,omitempty"`
	Description          string                `json:"description"`
	Availability         string                `json:"availability,omitempty"`
	InternalOnly         bool                  `json:"internalOnly,omitempty"`
	FeatureFlag          string                `json:"featureFlag,omitempty"`
	WorkerURL            string                `json:"workerUrl,omitempty"`
	WorkerTokenEnv       string                `json:"workerTokenEnv,omitempty"`
	TimeoutSeconds       int                   `json:"timeoutSeconds,omitempty"`
	AllowedSubcommands   []string              `json:"allowedSubcommands,omitempty"`
	MaxArgv              int                   `json:"maxArgv,omitempty"`
	MaxArgBytes          int                   `json:"maxArgBytes,omitempty"`
	RequiresConfirmation bool                  `json:"requiresConfirmation,omitempty"`
	ConfirmSubcommands   []string              `json:"confirmSubcommands,omitempty"`
	Confirmation         *PluginConfirmation   `json:"confirmation,omitempty"`
	Auth                 *PluginAuthSpec       `json:"auth,omitempty"`
	Delegation           *PluginDelegationSpec `json:"delegation,omitempty"`
	SkillDir             string                `json:"skillDir,omitempty"`
	SkillMarkdown        string                `json:"skillMarkdown,omitempty"`
	SkillFiles           map[string]string     `json:"skillFiles,omitempty"`
}

// RuntimePluginSpec is the secret-free metadata projected to the agent runtime.
type RuntimePluginSpec struct {
	ID                   string              `json:"id"`
	Kind                 string              `json:"kind,omitempty"`
	CLI                  string              `json:"cli"`
	Name                 string              `json:"name"`
	Version              string              `json:"version"`
	Description          string              `json:"description"`
	Availability         string              `json:"availability"`
	InternalOnly         bool                `json:"internalOnly,omitempty"`
	AllowedSubcommands   []string            `json:"allowedSubcommands,omitempty"`
	RequiresConfirmation bool                `json:"requiresConfirmation,omitempty"`
	ConfirmSubcommands   []string            `json:"confirmSubcommands,omitempty"`
	Confirmation         *PluginConfirmation `json:"confirmation,omitempty"`
	SkillDir             string              `json:"skillDir,omitempty"`
	SkillMarkdown        string              `json:"skillMarkdown,omitempty"`
	SkillFiles           map[string]string   `json:"skillFiles,omitempty"`
}

type Entry struct {
	Spec       Plugin
	Client     *toolworker.Client
	allowedSet map[string]bool
	confirmSet map[string]bool
	envCreds   map[string]string
	active     bool
}

type Registry struct {
	order   []string
	entries map[string]Entry
}

func Empty() *Registry {
	return &Registry{entries: map[string]Entry{}}
}

func LoadFromEnv(reservedIDs map[string]bool, lookup func(string) string) (*Registry, error) {
	if lookup == nil {
		lookup = os.Getenv
	}
	var specs []Plugin
	filePath := strings.TrimSpace(lookup("TUGANTRY_PLUGINS_FILE"))
	inline := strings.TrimSpace(lookup("TUGANTRY_PLUGINS_JSON"))
	if filePath == "" && inline == "" && defaultPluginsFile != "" {
		if _, err := os.Stat(defaultPluginsFile); err == nil {
			filePath = defaultPluginsFile
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("stat default plugins manifest %s: %w", defaultPluginsFile, err)
		}
	}
	if filePath != "" {
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("read plugins manifest %s: %w", filePath, err)
		}
		parsed, err := decodePluginList(raw)
		if err != nil {
			return nil, fmt.Errorf("parse plugins manifest %s: %w", filePath, err)
		}
		manifestDir := filepath.Dir(filePath)
		for i := range parsed {
			dir := strings.TrimSpace(parsed[i].SkillDir)
			if dir != "" && !filepath.IsAbs(dir) {
				parsed[i].SkillDir = filepath.Clean(filepath.Join(manifestDir, dir))
			}
		}
		specs = append(specs, parsed...)
	}
	if inline != "" {
		parsed, err := decodePluginList([]byte(inline))
		if err != nil {
			return nil, fmt.Errorf("parse inline plugins manifest: %w", err)
		}
		specs = append(specs, parsed...)
	}
	return Build(specs, reservedIDs, lookup)
}

func LoadJSON(raw []byte, reservedIDs map[string]bool, lookup func(string) string) (*Registry, error) {
	specs, err := decodePluginList(raw)
	if err != nil {
		return nil, err
	}
	return Build(specs, reservedIDs, lookup)
}

func decodePluginList(raw []byte) ([]Plugin, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []Plugin
		if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	var wrapper struct {
		Plugins []Plugin `json:"plugins"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Plugins, nil
}

func Build(specs []Plugin, reservedIDs map[string]bool, lookup func(string) string) (*Registry, error) {
	if lookup == nil {
		lookup = os.Getenv
	}
	reg := Empty()
	usedCLIs := map[string]bool{}
	for _, spec := range specs {
		spec.ID = strings.TrimSpace(spec.ID)
		spec.Kind = strings.TrimSpace(strings.ToLower(spec.Kind))
		if spec.Kind == "worker" {
			spec.Kind = ""
		}
		if spec.Kind != "" && spec.Kind != "skill" {
			return nil, fmt.Errorf("plugin %q kind must be \"worker\" or \"skill\"", spec.ID)
		}
		spec.CLI = strings.TrimSpace(spec.CLI)
		spec.Name = strings.TrimSpace(spec.Name)
		spec.Description = strings.TrimSpace(spec.Description)
		spec.Version = strings.TrimSpace(spec.Version)
		spec.Availability = strings.TrimSpace(spec.Availability)
		spec.WorkerURL = strings.TrimSpace(spec.WorkerURL)
		spec.WorkerTokenEnv = strings.TrimSpace(spec.WorkerTokenEnv)
		spec.FeatureFlag = strings.TrimSpace(spec.FeatureFlag)
		spec.SkillDir = strings.TrimSpace(spec.SkillDir)
		isSkillOnly := spec.Kind == "skill"
		if !isSkillOnly && spec.CLI == "" {
			spec.CLI = spec.ID
		}
		if spec.Version == "" {
			spec.Version = "1.0.0"
		}
		if spec.Availability == "" {
			if spec.InternalOnly {
				spec.Availability = "仅内部兼容模型"
			} else {
				spec.Availability = "所有已支持模型"
			}
		}
		if !validSlugPattern.MatchString(spec.ID) {
			return nil, fmt.Errorf("invalid plugin id %q", spec.ID)
		}
		if spec.CLI != "" && !validSlugPattern.MatchString(spec.CLI) {
			return nil, fmt.Errorf("plugin %q has invalid cli %q", spec.ID, spec.CLI)
		}
		if reservedIDs[spec.ID] {
			return nil, fmt.Errorf("plugin id %q conflicts with built-in skill", spec.ID)
		}
		if _, dup := reg.entries[spec.ID]; dup {
			return nil, fmt.Errorf("duplicate plugin id %q", spec.ID)
		}
		if !isSkillOnly && usedCLIs[spec.CLI] {
			return nil, fmt.Errorf("duplicate plugin cli %q", spec.CLI)
		}
		if spec.Name == "" || spec.Description == "" {
			return nil, fmt.Errorf("plugin %q requires name and description", spec.ID)
		}
		if isSkillOnly {
			if spec.WorkerURL != "" || spec.WorkerTokenEnv != "" || spec.Auth != nil || spec.Delegation != nil || spec.RequiresConfirmation || len(spec.AllowedSubcommands) > 0 || len(spec.ConfirmSubcommands) > 0 || spec.Confirmation != nil {
				return nil, fmt.Errorf("plugin %q kind \"skill\" cannot configure workerUrl, workerTokenEnv, auth, delegation, or confirmation", spec.ID)
			}
		} else if err := validateWorkerURL(spec.WorkerURL); err != nil {
			return nil, fmt.Errorf("plugin %q workerUrl: %w", spec.ID, err)
		}
		if spec.SkillDir != "" && (!filepath.IsAbs(spec.SkillDir) || filepath.Clean(spec.SkillDir) != spec.SkillDir) {
			return nil, fmt.Errorf("plugin %q skillDir must be a clean absolute path", spec.ID)
		}
		spec.SkillMarkdown = strings.TrimSpace(spec.SkillMarkdown)
		if spec.SkillMarkdown == "" && spec.SkillDir != "" {
			hydrated, err := readSkillMarkdownIfPresent(spec.SkillDir)
			if err != nil {
				return nil, fmt.Errorf("plugin %q skillDir SKILL.md: %w", spec.ID, err)
			}
			spec.SkillMarkdown = hydrated
		}
		if spec.SkillMarkdown != "" {
			if err := validateSkillMarkdown(spec.SkillMarkdown); err != nil {
				return nil, fmt.Errorf("plugin %q skillMarkdown: %w", spec.ID, err)
			}
		}
		if isSkillOnly && spec.SkillMarkdown == "" && spec.SkillDir == "" {
			return nil, fmt.Errorf("plugin %q kind \"skill\" requires skillMarkdown or skillDir", spec.ID)
		}
		if err := hydrateAndValidateSkillFiles(&spec); err != nil {
			return nil, fmt.Errorf("plugin %q skillFiles: %w", spec.ID, err)
		}
		if spec.TimeoutSeconds == 0 {
			spec.TimeoutSeconds = 30
		} else if spec.TimeoutSeconds < 5 || spec.TimeoutSeconds > 300 {
			return nil, fmt.Errorf("plugin %q timeoutSeconds must be 5..300", spec.ID)
		}
		if spec.MaxArgv == 0 {
			spec.MaxArgv = 32
		} else if spec.MaxArgv < 1 || spec.MaxArgv > 64 {
			return nil, fmt.Errorf("plugin %q maxArgv must be 1..64", spec.ID)
		}
		if spec.MaxArgBytes == 0 {
			spec.MaxArgBytes = 16 * 1024
		} else if spec.MaxArgBytes < 256 || spec.MaxArgBytes > 64*1024 {
			return nil, fmt.Errorf("plugin %q maxArgBytes must be 256..65536", spec.ID)
		}

		active := spec.FeatureFlag == "" || lookup(spec.FeatureFlag) == "true"
		var token string
		if !isSkillOnly {
			if spec.WorkerTokenEnv != "" {
				token = strings.TrimSpace(lookup(spec.WorkerTokenEnv))
				if active && len(token) < 32 {
					return nil, fmt.Errorf("plugin %q requires >=32 char secret in env %s", spec.ID, spec.WorkerTokenEnv)
				}
			} else if active {
				return nil, fmt.Errorf("plugin %q requires workerTokenEnv", spec.ID)
			}
		}

		var allowed map[string]bool
		if len(spec.AllowedSubcommands) > 0 {
			allowed = make(map[string]bool, len(spec.AllowedSubcommands))
			cleaned := make([]string, 0, len(spec.AllowedSubcommands))
			for _, cmd := range spec.AllowedSubcommands {
				cmd = strings.TrimSpace(cmd)
				if cmd == "" || strings.ContainsAny(cmd, "\r\n\x00 \t") {
					return nil, fmt.Errorf("plugin %q has invalid allowedSubcommand %q", spec.ID, cmd)
				}
				if !allowed[cmd] {
					allowed[cmd] = true
					cleaned = append(cleaned, cmd)
				}
			}
			spec.AllowedSubcommands = cleaned
		}

		var confirmSet map[string]bool
		if len(spec.ConfirmSubcommands) > 0 {
			confirmSet = make(map[string]bool, len(spec.ConfirmSubcommands))
			cleanedConfirm := make([]string, 0, len(spec.ConfirmSubcommands))
			for _, cmd := range spec.ConfirmSubcommands {
				cmd = strings.TrimSpace(cmd)
				if cmd == "" || strings.ContainsAny(cmd, "\r\n\x00 \t") {
					return nil, fmt.Errorf("plugin %q has invalid confirmSubcommand %q", spec.ID, cmd)
				}
				if len(allowed) > 0 && !allowed[cmd] {
					return nil, fmt.Errorf("plugin %q confirmSubcommand %q must be in allowedSubcommands", spec.ID, cmd)
				}
				if !confirmSet[cmd] {
					confirmSet[cmd] = true
					cleanedConfirm = append(cleanedConfirm, cmd)
				}
			}
			spec.ConfirmSubcommands = cleanedConfirm
			spec.RequiresConfirmation = true
		}

		if spec.RequiresConfirmation {
			spec.Confirmation = normalizePluginConfirmation(spec.Confirmation, spec)
		} else {
			spec.Confirmation = nil
		}

		var envCreds map[string]string
		if spec.Auth != nil {
			normalizedAuth, resolvedEnv, err := normalizeAndValidateAuth(spec, lookup, active)
			if err != nil {
				return nil, fmt.Errorf("plugin %q auth: %w", spec.ID, err)
			}
			spec.Auth = normalizedAuth
			envCreds = resolvedEnv
		}
		if spec.Delegation != nil {
			normalizedDelegation, err := normalizeAndValidateDelegation(spec.Delegation)
			if err != nil {
				return nil, fmt.Errorf("plugin %q delegation: %w", spec.ID, err)
			}
			spec.Delegation = normalizedDelegation
		}

		var client *toolworker.Client
		if active && !isSkillOnly {
			baseURL := strings.TrimSuffix(strings.TrimRight(spec.WorkerURL, "/"), "/v1/execute")
			client = toolworker.NewClient(baseURL, token, time.Duration(spec.TimeoutSeconds)*time.Second)
		}
		reg.order = append(reg.order, spec.ID)
		if !isSkillOnly {
			usedCLIs[spec.CLI] = true
		}
		reg.entries[spec.ID] = Entry{
			Spec:       spec,
			Client:     client,
			allowedSet: allowed,
			confirmSet: confirmSet,
			envCreds:   envCreds,
			active:     active,
		}
	}
	if manifest := reg.RuntimeManifestJSON(); len(manifest) > MaxRuntimeManifestBytes {
		return nil, fmt.Errorf("runtime plugins manifest exceeds %d bytes", MaxRuntimeManifestBytes)
	}
	return reg, nil
}

func readSkillMarkdownIfPresent(skillDir string) (string, error) {
	skillFile := filepath.Join(skillDir, "SKILL.md")
	info, err := os.Stat(skillFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("SKILL.md is a directory")
	}
	if info.Size() > MaxSkillMarkdownBytes {
		return "", fmt.Errorf("SKILL.md exceeds %d bytes", MaxSkillMarkdownBytes)
	}
	raw, err := os.ReadFile(skillFile)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

func validateSkillMarkdown(content string) error {
	if len(content) > MaxSkillMarkdownBytes {
		return fmt.Errorf("exceeds %d bytes", MaxSkillMarkdownBytes)
	}
	if !utf8.ValidString(content) {
		return errors.New("must be valid UTF-8")
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return errors.New("must start with YAML frontmatter (---)")
	}
	rest := normalized[len("---\n"):]
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return errors.New("YAML frontmatter is missing closing ---")
	}
	frontmatter := rest[:endIdx]
	if !frontmatterNamePattern.MatchString(frontmatter) || !frontmatterDescPattern.MatchString(frontmatter) {
		return errors.New("YAML frontmatter must declare non-empty name and description")
	}
	return nil
}

func normalizePluginConfirmation(cfg *PluginConfirmation, spec Plugin) *PluginConfirmation {
	out := &PluginConfirmation{}
	if cfg != nil {
		out.ServiceLabel = strings.TrimSpace(cfg.ServiceLabel)
		out.ActionLabel = strings.TrimSpace(cfg.ActionLabel)
		out.SummaryTitle = strings.TrimSpace(cfg.SummaryTitle)
		out.CommandName = strings.TrimSpace(cfg.CommandName)
	}
	if out.ServiceLabel == "" {
		out.ServiceLabel = spec.Name
	}
	if out.ActionLabel == "" {
		out.ActionLabel = spec.Name
	}
	if out.SummaryTitle == "" {
		out.SummaryTitle = fmt.Sprintf("即将通过 %s 执行操作", out.ServiceLabel)
	}
	if out.CommandName == "" {
		out.CommandName = spec.CLI
	}
	return out
}

func normalizeAndValidateAuth(spec Plugin, lookup func(string) string, active bool) (*PluginAuthSpec, map[string]string, error) {
	in := spec.Auth
	if len(in.Fields) == 0 || len(in.Fields) > 8 {
		return nil, nil, errors.New("fields must contain 1..8 entries")
	}
	out := &PluginAuthSpec{
		DisplayName:   strings.TrimSpace(in.DisplayName),
		Eyebrow:       strings.TrimSpace(in.Eyebrow),
		Summary:       strings.TrimSpace(in.Summary),
		SecurityNote:  strings.TrimSpace(in.SecurityNote),
		CredentialEnv: strings.TrimSpace(in.CredentialEnv),
		Fields:        make([]PluginAuthField, 0, len(in.Fields)),
	}
	if out.DisplayName == "" {
		out.DisplayName = spec.Name
	}
	if out.Eyebrow == "" {
		out.Eyebrow = "EXTERNAL PLUGIN"
	}
	if out.Summary == "" {
		out.Summary = spec.Description
	}
	seenKeys := make(map[string]bool, len(in.Fields))
	for _, f := range in.Fields {
		key := strings.TrimSpace(f.Key)
		label := strings.TrimSpace(f.Label)
		if !validAuthFieldKeyPattern.MatchString(key) {
			return nil, nil, fmt.Errorf("invalid field key %q", f.Key)
		}
		if seenKeys[key] {
			return nil, nil, fmt.Errorf("duplicate field key %q", key)
		}
		seenKeys[key] = true
		if label == "" {
			return nil, nil, fmt.Errorf("field %q requires label", key)
		}
		fieldType := strings.TrimSpace(f.Type)
		if fieldType == "" {
			fieldType = "password"
		}
		if fieldType != "password" && fieldType != "text" {
			return nil, nil, fmt.Errorf("field %q type must be password or text", key)
		}
		req := true
		if f.Required != nil {
			req = *f.Required
		}
		out.Fields = append(out.Fields, PluginAuthField{
			Key:         key,
			Label:       label,
			Placeholder: strings.TrimSpace(f.Placeholder),
			Type:        fieldType,
			Required:    &req,
			HelpText:    strings.TrimSpace(f.HelpText),
		})
	}
	var envCreds map[string]string
	if active && out.CredentialEnv != "" {
		raw := strings.TrimSpace(lookup(out.CredentialEnv))
		if raw != "" {
			parsed, err := parseEnvCredentials(raw, out.Fields)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid credentialEnv %s: %w", out.CredentialEnv, err)
			}
			envCreds = parsed
		}
	}
	return out, envCreds, nil
}

func parseEnvCredentials(raw string, fields []PluginAuthField) (map[string]string, error) {
	if strings.HasPrefix(raw, "{") {
		var obj map[string]string
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			return nil, err
		}
		allowed := make(map[string]bool, len(fields))
		for _, f := range fields {
			allowed[f.Key] = true
		}
		cleaned := make(map[string]string, len(fields))
		for _, f := range fields {
			val := strings.TrimSpace(obj[f.Key])
			if f.Required != nil && *f.Required && val == "" {
				return nil, fmt.Errorf("missing required credential field %q", f.Key)
			}
			if val != "" && allowed[f.Key] {
				cleaned[f.Key] = val
			}
		}
		return cleaned, nil
	}
	if len(fields) != 1 {
		return nil, errors.New("scalar credentialEnv is only valid for single-field auth specs")
	}
	return map[string]string{fields[0].Key: raw}, nil
}

func normalizeAndValidateDelegation(in *PluginDelegationSpec) (*PluginDelegationSpec, error) {
	mode := strings.TrimSpace(strings.ToLower(in.Mode))
	if mode == "" {
		mode = "oidc_exchange"
	}
	if mode != "oidc_exchange" {
		return nil, errors.New("mode must be \"oidc_exchange\"")
	}
	audience := strings.TrimSpace(in.Audience)
	scope := strings.TrimSpace(in.Scope)
	if audience == "" || scope == "" {
		return nil, errors.New("audience and scope are required")
	}
	if strings.ContainsAny(audience, "\r\n\x00 \t") || hasControlRune(scope) {
		return nil, errors.New("invalid characters in audience or scope")
	}
	azp := strings.TrimSpace(in.AuthorizedParty)
	role := strings.TrimSpace(in.RequiredClientRole)
	if hasControlRune(azp) || hasControlRune(role) {
		return nil, errors.New("invalid control characters")
	}
	if in.MaxLifetimeSeconds < 0 || in.MaxLifetimeSeconds > 86400 {
		return nil, errors.New("maxLifetimeSeconds must be 0..86400")
	}
	return &PluginDelegationSpec{
		Audience:           audience,
		Scope:              scope,
		Mode:               mode,
		AuthorizedParty:    azp,
		RequiredClientRole: role,
		MaxLifetimeSeconds: in.MaxLifetimeSeconds,
		RequireFreshSource: in.RequireFreshSource,
		RequireNumericUID:  in.RequireNumericUID,
	}, nil
}

func hydrateAndValidateSkillFiles(spec *Plugin) error {
	cleaned := make(map[string]string, len(spec.SkillFiles))
	totalBytes := 0
	for rawKey, content := range spec.SkillFiles {
		cleanKey, err := validateSkillFileRelPath(rawKey)
		if err != nil {
			return err
		}
		if _, dup := cleaned[cleanKey]; dup {
			return fmt.Errorf("duplicate path %q", cleanKey)
		}
		if len(content) > MaxSkillFileBytes {
			return fmt.Errorf("file %q exceeds %d bytes", cleanKey, MaxSkillFileBytes)
		}
		if !utf8.ValidString(content) {
			return fmt.Errorf("file %q must be valid UTF-8", cleanKey)
		}
		cleaned[cleanKey] = content
		totalBytes += len(content)
	}
	if len(cleaned) > MaxSkillFilesCount {
		return fmt.Errorf("exceeds maximum %d files", MaxSkillFilesCount)
	}
	if totalBytes > MaxSkillFilesTotalBytes {
		return fmt.Errorf("total exceeds %d bytes", MaxSkillFilesTotalBytes)
	}

	if spec.SkillDir != "" {
		diskFiles, err := readSkillFilesIfPresent(spec.SkillDir, MaxSkillFilesCount-len(cleaned), MaxSkillFilesTotalBytes-totalBytes)
		if err != nil {
			return err
		}
		for rel, body := range diskFiles {
			if _, exists := cleaned[rel]; !exists {
				cleaned[rel] = body
			}
		}
	}
	if len(cleaned) == 0 {
		spec.SkillFiles = nil
		return nil
	}
	spec.SkillFiles = cleaned
	return nil
}

func validateSkillFileRelPath(raw string) (string, error) {
	if raw == "" || strings.Contains(raw, "\\") || hasControlRune(raw) {
		return "", fmt.Errorf("invalid relative skill file path %q", raw)
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("skill file path %q must be relative", raw)
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.EqualFold(cleaned, "SKILL.md") || cleaned != raw {
		return "", fmt.Errorf("invalid relative skill file path %q", raw)
	}
	top, _, _ := strings.Cut(cleaned, "/")
	if top != "references" && top != "agents" {
		return "", fmt.Errorf("skill file path %q must live under references/ or agents/", raw)
	}
	ext := strings.ToLower(path.Ext(cleaned))
	switch ext {
	case ".md", ".txt", ".yaml", ".yml", ".json":
	default:
		return "", fmt.Errorf("unsupported skill file extension for %q", raw)
	}
	return cleaned, nil
}

func readSkillFilesIfPresent(skillDir string, remainingFiles, remainingBytes int) (map[string]string, error) {
	if remainingFiles <= 0 || remainingBytes <= 0 {
		return nil, nil
	}
	type candidate struct {
		rel  string
		body string
	}
	var candidates []candidate
	total := 0
	for _, sub := range []string{"references", "agents"} {
		rootDir := filepath.Join(skillDir, sub)
		info, err := os.Lstat(rootDir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		var walkErr error
		err = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") || d.Name() == "__pycache__" {
					return filepath.SkipDir
				}
				return nil
			}
			relFS, err := filepath.Rel(skillDir, p)
			if err != nil {
				return err
			}
			rel := filepath.ToSlash(relFS)
			if _, err := validateSkillFileRelPath(rel); err != nil {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if fi.Size() > MaxSkillFileBytes {
				walkErr = fs.SkipAll
				return fs.SkipAll
			}
			if len(candidates)+1 > remainingFiles || total+int(fi.Size()) > remainingBytes {
				walkErr = fs.SkipAll
				return fs.SkipAll
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if !utf8.Valid(raw) {
				return nil
			}
			total += len(raw)
			candidates = append(candidates, candidate{rel: rel, body: string(raw)})
			return nil
		})
		if err != nil && !errors.Is(err, fs.SkipAll) {
			return nil, err
		}
		// If the skill has larger reference trees intended for a runtime overlay image,
		// skip disk hydration so large image-backed skills (e.g. >192 KiB references/) load cleanly.
		if errors.Is(walkErr, fs.SkipAll) {
			return nil, nil
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].rel < candidates[j].rel })
	out := make(map[string]string, len(candidates))
	for _, c := range candidates {
		out[c.rel] = c.body
	}
	return out, nil
}

func validateWorkerURL(raw string) error {
	if raw == "" {
		return errors.New("required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("must be a clean http/https URL without credentials or query")
	}
	return nil
}

func (r *Registry) Count() int {
	if r == nil {
		return 0
	}
	return len(r.order)
}

func (r *Registry) Lookup(id string) (Entry, bool) {
	if r == nil {
		return Entry{}, false
	}
	e, ok := r.entries[id]
	if !ok || !e.active || e.Client == nil {
		return Entry{}, false
	}
	return e, true
}

func (r *Registry) HasSkill(id string) bool {
	if r == nil {
		return false
	}
	e, ok := r.entries[id]
	return ok && e.active
}

func (r *Registry) ActiveEntries() []Entry {
	if r == nil || len(r.order) == 0 {
		return nil
	}
	out := make([]Entry, 0, len(r.order))
	for _, id := range r.order {
		e := r.entries[id]
		if e.active {
			out = append(out, e)
		}
	}
	return out
}

func (r *Registry) ActiveSpecs() []RuntimePluginSpec {
	if r == nil || len(r.order) == 0 {
		return nil
	}
	out := make([]RuntimePluginSpec, 0, len(r.order))
	for _, id := range r.order {
		e := r.entries[id]
		if !e.active {
			continue
		}
		var confCopy *PluginConfirmation
		if e.Spec.Confirmation != nil {
			c := *e.Spec.Confirmation
			confCopy = &c
		}
		out = append(out, RuntimePluginSpec{
			ID:                   e.Spec.ID,
			Kind:                 e.Spec.Kind,
			CLI:                  e.Spec.CLI,
			Name:                 e.Spec.Name,
			Version:              e.Spec.Version,
			Description:          e.Spec.Description,
			Availability:         e.Spec.Availability,
			InternalOnly:         e.Spec.InternalOnly,
			AllowedSubcommands:   slices.Clone(e.Spec.AllowedSubcommands),
			RequiresConfirmation: e.Spec.RequiresConfirmation,
			ConfirmSubcommands:   slices.Clone(e.Spec.ConfirmSubcommands),
			Confirmation:         confCopy,
			SkillDir:             e.Spec.SkillDir,
			SkillMarkdown:        e.Spec.SkillMarkdown,
			SkillFiles:           maps.Clone(e.Spec.SkillFiles),
		})
	}
	return out
}

// RuntimeManifestJSON returns secret-free metadata safe to project into runtime containers.
func (r *Registry) RuntimeManifestJSON() string {
	specs := r.ActiveSpecs()
	if len(specs) == 0 {
		return ""
	}
	encoded, err := json.Marshal(specs)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// CompactRuntimeManifestJSON omits hydrated skill markdown/files for small Pod/subprocess env vars.
func (r *Registry) CompactRuntimeManifestJSON() string {
	specs := r.ActiveSpecs()
	if len(specs) == 0 {
		return ""
	}
	for i := range specs {
		specs[i].SkillMarkdown = ""
		specs[i].SkillFiles = nil
	}
	encoded, err := json.Marshal(specs)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// RuntimeEnvManifestJSON returns the full runtime manifest when <= maxBytes, otherwise the compact
// metadata manifest so Kubernetes Pod env vars stay well below Linux MAX_ARG_STRLEN (128 KiB).
func (r *Registry) RuntimeEnvManifestJSON(maxBytes int) string {
	full := r.RuntimeManifestJSON()
	if full == "" || maxBytes <= 0 || len(full) <= maxBytes {
		return full
	}
	return r.CompactRuntimeManifestJSON()
}

// RequiresHTTPSync reports whether full active specs exceed the inline Pod env size limit.
func (r *Registry) RequiresHTTPSync(maxEnvBytes int) bool {
	if r == nil || maxEnvBytes <= 0 {
		return false
	}
	return len(r.RuntimeManifestJSON()) > maxEnvBytes
}

// ManifestHash returns a stable digest of ActiveSpecs for once-per-pod HTTP sync tracking.
func (r *Registry) ManifestHash() string {
	full := r.RuntimeManifestJSON()
	if full == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(full))
	return hex.EncodeToString(sum[:16])
}

func (e Entry) ProviderID() string {
	return "plugin:" + e.Spec.ID
}

func (e Entry) EnvCredentialMap() map[string]string {
	if len(e.envCreds) == 0 {
		return nil
	}
	out := make(map[string]string, len(e.envCreds))
	for k, v := range e.envCreds {
		out[k] = v
	}
	return out
}

func (e Entry) RequiresConfirmationFor(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	if len(e.confirmSet) > 0 {
		return e.confirmSet[argv[0]]
	}
	return e.Spec.RequiresConfirmation
}

func (e Entry) ValidateArgv(argv []string) error {
	if len(argv) == 0 || len(argv) > e.Spec.MaxArgv {
		return errors.New("invalid plugin argv count")
	}
	total := 0
	for _, arg := range argv {
		if arg == "" || hasControlRune(arg) {
			return errors.New("invalid plugin argument")
		}
		total += len(arg)
		if total > e.Spec.MaxArgBytes {
			return errors.New("plugin arguments exceed limit")
		}
	}
	if len(e.allowedSet) > 0 && !e.allowedSet[argv[0]] {
		return errors.New("plugin subcommand is not allowlisted")
	}
	return nil
}

func hasControlRune(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// RuntimeToken mints an HMAC-SHA256 bearer credential scoped strictly to one principal and plugin ID.
func RuntimeToken(secret, principal, pluginID string) string {
	if len(secret) < 16 || principal == "" || !validSlugPattern.MatchString(pluginID) {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("tugantry-plugin-v1\n"))
	mac.Write([]byte(principal))
	mac.Write([]byte("\n"))
	mac.Write([]byte(pluginID))
	return hex.EncodeToString(mac.Sum(nil))
}

func VerifyRuntimeToken(secret, principal, pluginID, provided string) bool {
	expected := RuntimeToken(secret, principal, pluginID)
	if expected == "" || len(provided) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}

func (r *Registry) PrincipalTokensJSON(secret, principal string) string {
	specs := r.ActiveSpecs()
	if len(specs) == 0 || len(secret) < 16 || principal == "" {
		return ""
	}
	tokens := make(map[string]string, len(specs))
	for _, spec := range specs {
		if tok := RuntimeToken(secret, principal, spec.ID); tok != "" {
			tokens[spec.ID] = tok
		}
	}
	encoded, err := json.Marshal(tokens)
	if err != nil {
		return ""
	}
	return string(encoded)
}
