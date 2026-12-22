package gcxpolicy

import "testing"

func TestValidateArgv(t *testing.T) {
	for _, okArgs := range [][]string{
		{"config", "check"},
		{"alert", "rules", "list", "-o", "json"},
		{"api", "/api/search?type=dash-db&limit=100", "-o", "json"},
		{"metrics", "query", "up", "--since", "1h", "-o", "json"},
	} {
		if _, err := ValidateArgv(okArgs); err != nil {
			t.Fatalf("expected valid argv %v, got %v", okArgs, err)
		}
	}
	for _, badArgs := range [][]string{
		nil,
		{},
		{"--version"},
		{"login"},
		{"cloud", "login"},
		{"agent", "skills", "install"},
		{"config", "set", "server", "http://evil"},
		{"config", "view"},
		{"dashboards", "list", "--server=http://evil"},
		{"dashboards", "list", "--token", "secret"},
		{"dashboards", "list", "--config=/etc/passwd"},
		{"dashboards", "list", "-c", "/etc/passwd"},
		{"dashboards", "list", "--insecure-log-http-payload"},
		{"--constructor"},
		{"config\ncheck"},
	} {
		if _, err := ValidateArgv(badArgs); err == nil {
			t.Fatalf("expected error for invalid argv %v", badArgs)
		}
	}
}

func TestCredentialValidators(t *testing.T) {
	if got, ok := ValidServerURL(" https://grafana.example.com/ "); !ok || got != "https://grafana.example.com" {
		t.Fatalf("ValidServerURL valid failed: ok=%v got=%q", ok, got)
	}
	if got, ok := ValidServerURL("http://grafana.monitoring.svc:3000/"); !ok || got != "http://grafana.monitoring.svc:3000" {
		t.Fatalf("ValidServerURL http failed: ok=%v got=%q", ok, got)
	}
	for _, bad := range []string{"", "ftp://grafana.example.com", "https://user:pass@grafana.example.com", "http://169.254.169.254", "https://grafana.example.com?foo=bar"} {
		if _, ok := ValidServerURL(bad); ok {
			t.Fatalf("expected invalid server URL %q", bad)
		}
	}
	if _, ok := ValidToken("short"); ok {
		t.Fatal("expected short token to fail")
	}
	if got, ok := ValidToken(" glsa_valid_token_1234 "); !ok || got != "glsa_valid_token_1234" {
		t.Fatalf("expected trimmed token, got %q ok=%v", got, ok)
	}
	if _, ok := ValidOrgID("abc"); ok {
		t.Fatal("expected non-numeric orgId to fail")
	}
	if got, ok := ValidOrgID(" 42 "); !ok || got != "42" {
		t.Fatalf("expected valid orgId, got %q ok=%v", got, ok)
	}
}
