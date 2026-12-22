package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadJSONAndValidateArgv(t *testing.T) {
	raw := []byte(`[
		{
			"id": "erp-query",
			"name": "ERP Inventory",
			"cli": "erp",
			"description": "Query inventory",
			"workerUrl": "http://erp-worker:8899/v1/execute",
			"workerTokenEnv": "ERP_WORKER_TOKEN",
			"allowedSubcommands": ["stock", "sku"]
		}
	]`)
	env := func(key string) string {
		if key == "ERP_WORKER_TOKEN" {
			return strings.Repeat("s", 32)
		}
		return ""
	}
	reg, err := LoadJSON(raw, map[string]bool{"scm-git": true}, env)
	if err != nil {
		t.Fatalf("LoadJSON failed: %v", err)
	}
	entry, ok := reg.Lookup("erp-query")
	if !ok {
		t.Fatal("expected erp-query entry")
	}
	if err := entry.ValidateArgv([]string{"stock", "A123"}); err != nil {
		t.Fatalf("valid argv rejected: %v", err)
	}
	if err := entry.ValidateArgv([]string{"drop-db"}); err == nil {
		t.Fatal("disallowed subcommand accepted")
	}
	if err := entry.ValidateArgv([]string{"stock", "bad\nline"}); err == nil {
		t.Fatal("control char in argv accepted")
	}

	manifest := reg.RuntimeManifestJSON()
	if strings.Contains(manifest, "erp-worker") || strings.Contains(manifest, "ssssssss") {
		t.Fatalf("runtime manifest leaked worker endpoint or secret: %s", manifest)
	}
}

func TestLoadJSONRejectsInvalidPlugins(t *testing.T) {
	env := func(key string) string {
		if key == "TOK" {
			return strings.Repeat("a", 32)
		}
		return ""
	}
	cases := []struct {
		name string
		raw  string
	}{
		{"reserved-id", `[{"id":"scm-git","name":"X","description":"D","workerUrl":"http://w/v1/execute","workerTokenEnv":"TOK"}]`},
		{"bad-url-creds", `[{"id":"p1","name":"X","description":"D","workerUrl":"http://user:pass@w/v1/execute","workerTokenEnv":"TOK"}]`},
		{"missing-token", `[{"id":"p1","name":"X","description":"D","workerUrl":"http://w/v1/execute","workerTokenEnv":"MISSING"}]`},
		{"relative-skill-dir", `[{"id":"p1","name":"X","description":"D","workerUrl":"http://w/v1/execute","workerTokenEnv":"TOK","skillDir":"relative/dir"}]`},
		{"dup-cli", `[{"id":"p1","cli":"same","name":"X","description":"D","workerUrl":"http://w/v1/execute","workerTokenEnv":"TOK"},{"id":"p2","cli":"same","name":"Y","description":"D","workerUrl":"http://w2/v1/execute","workerTokenEnv":"TOK"}]`},
	}
	for _, tc := range cases {
		if _, err := LoadJSON([]byte(tc.raw), map[string]bool{"scm-git": true}, env); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestRuntimeTokenScopedToPrincipalAndPlugin(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	tok := RuntimeToken(secret, "alice", "erp-query")
	if !VerifyRuntimeToken(secret, "alice", "erp-query", tok) {
		t.Fatal("valid token failed verification")
	}
	if VerifyRuntimeToken(secret, "bob", "erp-query", tok) {
		t.Fatal("token verified for different principal")
	}
	if VerifyRuntimeToken(secret, "alice", "other-plugin", tok) {
		t.Fatal("token verified for different plugin")
	}
}

func TestSkillMarkdownHydrationConfirmationAndAuth(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "skills", "jira")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	skillContent := "---\nname: jira-sync\ndescription: Sync Jira issues\n---\n\n# Jira\nRun `jira list` or `jira create`.\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o600); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	manifestPath := filepath.Join(dir, "plugins.json")
	manifestJSON := `{
		"plugins": [{
			"id": "jira-sync",
			"name": "Jira Sync",
			"cli": "jira",
			"description": "Manage Jira tickets",
			"workerUrl": "http://jira-worker:8899/v1/execute",
			"workerTokenEnv": "JIRA_WORKER_TOKEN",
			"skillDir": "./skills/jira",
			"allowedSubcommands": ["list", "create"],
			"confirmSubcommands": ["create"],
			"confirmation": {
				"serviceLabel": "Jira",
				"actionLabel": "创建 Jira 工单"
			},
			"auth": {
				"displayName": "Jira Workspace",
				"credentialEnv": "JIRA_USER_TOKEN",
				"fields": [{"key": "apiToken", "label": "API Token"}]
			}
		}]
	}`
	if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	env := func(key string) string {
		switch key {
		case "TUGANTRY_PLUGINS_FILE":
			return manifestPath
		case "JIRA_WORKER_TOKEN":
			return strings.Repeat("w", 32)
		case "JIRA_USER_TOKEN":
			return "secret-jira-api-token"
		default:
			return ""
		}
	}
	reg, err := LoadFromEnv(nil, env)
	if err != nil {
		t.Fatalf("LoadFromEnv failed: %v", err)
	}
	entry, ok := reg.Lookup("jira-sync")
	if !ok {
		t.Fatal("expected jira-sync entry")
	}
	if !strings.Contains(entry.Spec.SkillMarkdown, "# Jira") {
		t.Fatalf("expected SkillMarkdown hydrated from SKILL.md, got %q", entry.Spec.SkillMarkdown)
	}
	if !entry.Spec.RequiresConfirmation {
		t.Fatal("expected confirmSubcommands to enable RequiresConfirmation")
	}
	if entry.RequiresConfirmationFor([]string{"list"}) {
		t.Fatal("expected read subcommand 'list' not to require confirmation")
	}
	if !entry.RequiresConfirmationFor([]string{"create", "PROJ-1"}) {
		t.Fatal("expected write subcommand 'create' to require confirmation")
	}
	if entry.Spec.Confirmation == nil || entry.Spec.Confirmation.SummaryTitle == "" || entry.Spec.Confirmation.CommandName != "jira" {
		t.Fatalf("unexpected confirmation defaults: %+v", entry.Spec.Confirmation)
	}
	creds := entry.EnvCredentialMap()
	if creds["apiToken"] != "secret-jira-api-token" {
		t.Fatalf("unexpected envCreds: %+v", creds)
	}
	manifest := reg.RuntimeManifestJSON()
	if strings.Contains(manifest, "JIRA_USER_TOKEN") || strings.Contains(manifest, "secret-jira-api-token") || strings.Contains(manifest, "jira-worker") {
		t.Fatalf("runtime manifest leaked sensitive/auth data: %s", manifest)
	}
	if !strings.Contains(manifest, "jira-sync") || !strings.Contains(manifest, "confirmSubcommands") {
		t.Fatalf("runtime manifest missing expected fields: %s", manifest)
	}
}

func TestDefaultPluginsFileFallbackAndValidationRejections(t *testing.T) {
	dir := t.TempDir()
	defaultPath := filepath.Join(dir, "plugins.json")
	if err := os.WriteFile(defaultPath, []byte(`[{"id":"ext-demo","name":"Ext","description":"Desc","workerUrl":"http://ext:8080/v1/execute","workerTokenEnv":"TOK"}]`), 0o600); err != nil {
		t.Fatalf("write default manifest: %v", err)
	}
	prevDefault := defaultPluginsFile
	defaultPluginsFile = defaultPath
	t.Cleanup(func() { defaultPluginsFile = prevDefault })

	reg, err := LoadFromEnv(nil, func(key string) string {
		if key == "TOK" {
			return strings.Repeat("t", 32)
		}
		return ""
	})
	if err != nil {
		t.Fatalf("default plugins file load failed: %v", err)
	}
	if reg.Count() != 1 || !reg.HasSkill("ext-demo") {
		t.Fatalf("expected default plugins manifest to load ext-demo, count=%d", reg.Count())
	}

	// Reject bad frontmatter, mismatched confirmSubcommand, and invalid auth field key.
	env := func(key string) string {
		if key == "TOK" {
			return strings.Repeat("t", 32)
		}
		return ""
	}
	for _, raw := range []string{
		`[{"id":"p1","name":"X","description":"D","workerUrl":"http://w/v1/execute","workerTokenEnv":"TOK","skillMarkdown":"# Missing frontmatter"}]`,
		`[{"id":"p1","name":"X","description":"D","workerUrl":"http://w/v1/execute","workerTokenEnv":"TOK","allowedSubcommands":["get"],"confirmSubcommands":["delete"]}]`,
		`[{"id":"p1","name":"X","description":"D","workerUrl":"http://w/v1/execute","workerTokenEnv":"TOK","auth":{"fields":[{"key":"1bad","label":"Bad"}]}}]`,
	} {
		if _, err := LoadJSON([]byte(raw), nil, env); err == nil {
			t.Fatalf("expected validation error for %s", raw)
		}
	}
}

func TestSkillOnlyPluginSkillFilesDelegationAndCompaction(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "skills", "doris-demo")
	if err := os.MkdirAll(filepath.Join(skillDir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: doris-demo\ndescription: Doris demo\n---\n\nSee [guide](references/guide.md).\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "references", "guide.md"), []byte("# Guide\nHello.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := func(key string) string {
		if key == "TOK" {
			return strings.Repeat("d", 32)
		}
		return ""
	}
	specs := []Plugin{
		{
			ID:            "pure-guide",
			Kind:          "skill",
			Name:          "Pure Guide",
			Description:   "Instruction-only skill",
			SkillMarkdown: "---\nname: pure-guide\ndescription: Instruction-only skill\n---\n\nUse built-in tools.",
			SkillFiles:    map[string]string{"references/tips.md": "# Tips\nOk"},
		},
		{
			ID:             "doris-demo",
			Name:           "Doris Demo",
			CLI:            "doris-demo",
			Description:    "Query Doris",
			WorkerURL:      "http://doris-worker:8899/v1/execute",
			WorkerTokenEnv: "TOK",
			SkillDir:       skillDir,
			Delegation: &PluginDelegationSpec{
				Audience:           "doris-order-mcp",
				Scope:              "doris-order-mcp-audience",
				RequiredClientRole: "doris-order-read-own",
				MaxLifetimeSeconds: 300,
			},
		},
	}
	reg, err := Build(specs, nil, env)
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if !reg.HasSkill("pure-guide") {
		t.Fatal("expected pure-guide skill active")
	}
	if _, ok := reg.Lookup("pure-guide"); ok {
		t.Fatal("skill-only plugin must not expose a worker Client on Lookup")
	}
	doris, ok := reg.Lookup("doris-demo")
	if !ok {
		t.Fatal("expected doris-demo entry")
	}
	if doris.Spec.SkillFiles["references/guide.md"] != "# Guide\nHello.\n" {
		t.Fatalf("expected hydrated references/guide.md, got %#v", doris.Spec.SkillFiles)
	}
	if doris.Spec.Delegation == nil || doris.Spec.Delegation.Mode != "oidc_exchange" {
		t.Fatalf("unexpected delegation config: %+v", doris.Spec.Delegation)
	}
	full := reg.RuntimeManifestJSON()
	if strings.Contains(full, "doris-order-mcp-audience") {
		t.Fatalf("runtime manifest leaked delegation internals: %s", full)
	}
	compact := reg.RuntimeEnvManifestJSON(32)
	if len(compact) >= len(full) || strings.Contains(compact, "Use built-in tools") || strings.Contains(compact, "# Guide") {
		t.Fatalf("expected compact env manifest to omit markdown/files, got %s", compact)
	}

	// Reject invalid skill-only or traversal skillFiles combinations.
	invalidSpecs := [][]Plugin{
		{{ID: "bad-skill", Kind: "skill", Name: "B", Description: "D", WorkerURL: "http://w/v1/execute", WorkerTokenEnv: "TOK", SkillMarkdown: "---\nname: b\ndescription: d\n---\n"}},
		{{ID: "bad-empty-skill", Kind: "skill", Name: "B", Description: "D"}},
		{{ID: "bad-file", Kind: "skill", Name: "B", Description: "D", SkillMarkdown: "---\nname: b\ndescription: d\n---\n", SkillFiles: map[string]string{"../etc/passwd": "x"}}},
		{{ID: "bad-del", Name: "B", Description: "D", WorkerURL: "http://w/v1/execute", WorkerTokenEnv: "TOK", Delegation: &PluginDelegationSpec{Audience: "aud"}}},
	}
	for _, s := range invalidSpecs {
		if _, err := Build(s, nil, env); err == nil {
			t.Fatalf("expected error for invalid spec %+v", s)
		}
	}
}

func TestEnterpriseExtensionExampleManifestsLoadCleanly(t *testing.T) {
	if _, err := os.Stat("../../../Makefile"); errors.Is(err, os.ErrNotExist) {
		t.Skip("skipping monorepo enterprise extension example test outside full repository context")
	}
	lookup := func(key string) string {
		if key == "ACME_TICKET_WORKER_TOKEN" {
			return strings.Repeat("x", 32)
		}
		return ""
	}
	for _, relPath := range []string{
		"../../../examples/enterprise-extension/deploy/plugins.json",
		"../../../examples/enterprise-extension/deploy/k8s/plugins.json",
	} {
		manifestPath, err := filepath.Abs(relPath)
		if err != nil {
			t.Fatalf("Abs(%s): %v", relPath, err)
		}
		reg, err := LoadFromEnv(nil, func(key string) string {
			if key == "TUGANTRY_PLUGINS_FILE" {
				return manifestPath
			}
			return lookup(key)
		})
		if err != nil {
			t.Fatalf("LoadFromEnv(%s) failed: %v", relPath, err)
		}
		ticket, ok := reg.Lookup("acme-ticket")
		if !ok {
			t.Fatalf("%s: expected acme-ticket worker entry", relPath)
		}
		if err := ticket.ValidateArgv([]string{"list"}); err != nil {
			t.Fatalf("%s: expected 'list' subcommand allowed: %v", relPath, err)
		}
		if ticket.RequiresConfirmationFor([]string{"list"}) {
			t.Fatalf("%s: expected 'list' subcommand not to require confirmation", relPath)
		}
		if !ticket.RequiresConfirmationFor([]string{"create"}) {
			t.Fatalf("%s: expected 'create' subcommand to require confirmation", relPath)
		}
		if ticket.Spec.Auth == nil || len(ticket.Spec.Auth.Fields) == 0 {
			t.Fatalf("%s: expected Web UI auth spec on acme-ticket", relPath)
		}
		if !reg.HasSkill("acme-release-checklist") {
			t.Fatalf("%s: expected acme-release-checklist skill-only plugin active", relPath)
		}
	}
}
