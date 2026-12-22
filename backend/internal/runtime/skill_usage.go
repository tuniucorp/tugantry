package runtime

import (
	"path"
	"sort"
	"strings"
)

// UsedPlatformSkills recognizes explicit platform SKILL.md reads and unambiguous
// CLI invocations. It deliberately ignores arbitrary scripts and ambiguous CLIs:
// a mention of a skill in a prompt or shell argument is not usage.
func UsedPlatformSkills(tool, summary string) []string {
	if len(summary) == 0 || len(summary) >= 2048 {
		return nil
	}
	catalog, err := loadPlatformSkills()
	if err != nil {
		return nil
	}
	known := map[string]bool{}
	aliases := map[string][]string{}
	for _, skill := range catalog {
		known[skill.ID] = true
		for _, cli := range strings.Split(skill.CLI, " / ") {
			if cli != "TuGantry" && !strings.ContainsAny(cli, " \t") {
				aliases[cli] = append(aliases[cli], skill.ID)
			}
		}
	}
	found := map[string]bool{}
	read := func(file string) {
		// Personal/workspace copies never enter the company ranking.
		for _, prefix := range []string{"/opt/tugantry/pi/skills/", "/etc/codex/skills/"} {
			if strings.HasPrefix(file, prefix) && strings.HasSuffix(file, "/SKILL.md") {
				id := strings.TrimSuffix(strings.TrimPrefix(file, prefix), "/SKILL.md")
				id = CanonicalSkillID(id)
				if known[id] {
					found[id] = true
				}
			}
		}
	}
	if tool == "read" {
		read(strings.TrimSpace(summary))
	}
	if tool == "bash" {
		commands := simpleSkillCommands(summary)
		// Codex command summaries can contain the explicit shell wrapper.
		if len(commands) == 1 && len(commands[0]) == 3 && (path.Base(commands[0][0]) == "bash" || path.Base(commands[0][0]) == "sh" || path.Base(commands[0][0]) == "zsh") && (commands[0][1] == "-lc" || commands[0][1] == "-c") {
			commands = simpleSkillCommands(commands[0][2])
		}
		for _, argv := range commands {
			if len(argv) == 0 {
				continue
			}
			cli := argv[0]
			if strings.HasPrefix(cli, "/usr/local/bin/") {
				cli = strings.TrimPrefix(cli, "/usr/local/bin/")
			}
			if ids := aliases[cli]; len(ids) == 1 {
				found[ids[0]] = true
			}
			if cli == "cat" && len(argv) == 2 {
				read(argv[1])
			}
		}
	}
	ids := make([]string, 0, len(found))
	for id := range found {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Parse only literal words and && chains. Successful completion of such a chain
// means every command ran. Reject substitutions, scripts, pipelines and branches
// instead of guessing which commands executed. Quoted arguments remain arguments.
func simpleSkillCommands(command string) [][]string {
	var commands [][]string
	var argv []string
	var word strings.Builder
	var quote rune
	started, escaped := false, false
	flush := func() {
		if started {
			argv = append(argv, word.String())
			word.Reset()
			started = false
		}
	}
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if escaped {
			word.WriteRune(r)
			started = true
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				if quote == '"' && (r == '$' || r == '`') {
					return nil
				}
				word.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\'', '"':
			quote = r
			started = true
		case ' ', '\t':
			flush()
		case '&':
			if i+1 >= len(runes) || runes[i+1] != '&' {
				return nil
			}
			flush()
			if len(argv) == 0 {
				return nil
			}
			commands = append(commands, argv)
			argv = nil
			i++
		case '$', '`', ';', '|', '<', '>', '(', ')', '{', '}', '\n', '\r', '#':
			return nil
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if quote != 0 || escaped {
		return nil
	}
	flush()
	if len(argv) == 0 {
		return nil
	}
	return append(commands, argv)
}
