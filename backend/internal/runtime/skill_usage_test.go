package runtime

import (
	"reflect"
	"testing"
)

func TestUsedPlatformSkills(t *testing.T) {
	for _, tc := range []struct {
		name, tool, command string
		want                []string
	}{
		{"cli", "bash", "qichacha query --keyword demo", []string{"qichacha"}},
		{"chain", "bash", "cd /workspace && qichacha query", []string{"qichacha"}},
		{"quoted mention", "bash", "echo 'qichacha query'", []string{}},
		{"quoted chain", "bash", "echo 'hi && qichacha query'", []string{}},
		{"conditional", "bash", "true || qichacha query", []string{}},
		{"script", "bash", "python -c 'print(\"qichacha\")'", []string{}},
		{"substitution", "bash", "echo $(qichacha query)", []string{}},
		{"ambiguous cli", "bash", "mcp query", []string{}},
		{"read", "read", "/opt/tugantry/pi/skills/qichacha/SKILL.md", []string{"qichacha"}},
		{"codex", "bash", "cat /etc/codex/skills/qichacha/SKILL.md", []string{"qichacha"}},
		{"personal", "read", "/workspace/.agents/skills/qichacha/SKILL.md", []string{}},
		{"unknown", "read", "/opt/tugantry/pi/skills/made-up/SKILL.md", []string{}},
		{"wrapper", "bash", "/bin/bash -lc 'qichacha query'", []string{"qichacha"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := UsedPlatformSkills(tc.tool, tc.command); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestSCMSkillUsesCanonicalID(t *testing.T) {
	for _, command := range []string{"cat /opt/tugantry/pi/skills/scm-git/SKILL.md", "scm status"} {
		got := UsedPlatformSkills("bash", command)
		if len(got) != 1 || got[0] != "scm-git" {
			t.Fatalf("%s: %v", command, got)
		}
	}
	if !ValidSkillID("scm-git") {
		t.Fatal("missing scm-git skill ID")
	}
}
