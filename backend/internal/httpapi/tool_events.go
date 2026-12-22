package httpapi

import (
	"encoding/json"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tugantry/backend/internal/attachmentpolicy"
	"tugantry/backend/internal/runtime"
)

const (
	maxToolSummaryRunes = 500
	maxToolOutputRunes  = 12000
	maxContextWindow    = 10_000_000
)

var (
	toolIDSegmentPattern          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)
	toolNamePattern               = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,79}$`)
	usernamePattern               = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	artifactURLPattern            = regexp.MustCompile(`^/api/v1/tasks/([a-f0-9]{32})/(charts|attachments|generations)/([a-f0-9]{32})$`)
	projectFileArtifactURLPattern = regexp.MustCompile(`^/api/v1/files/(?:files/)?([a-f0-9]{32})/(generated/(?:[A-Za-z0-9_-][A-Za-z0-9._-]*/)*[A-Za-z0-9_-][A-Za-z0-9._-]*)$`)
	ansiPattern                   = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	privateKeyBlock               = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	jsonSecret                    = regexp.MustCompile(`(?i)("(?:api[_-]?key|access[_-]?token|refresh[_-]?token|device[_-]?code|token|secret|password|passwd)"[ \t]*:[ \t]*")([^"]*)(")`)
	assignmentSecret              = regexp.MustCompile(`(?im)^([ \t]*(?:api[_-]?key|access[_-]?token|refresh[_-]?token|device[_-]?code|token|secret|password|passwd)[ \t]*=[ \t]*)([^\r\n]*)$`)
	authorization                 = regexp.MustCompile(`(?i)(authorization[ \t]*[:=][ \t]*(?:bearer[ \t]+)?)([^ \t\r\n,'"}]+)`)
	flagSecret                    = regexp.MustCompile(`(?i)((?:--)?(?:api[-_]?key|access[-_]?token|refresh[-_]?token|device[-_]?code|token|secret|password|passwd)(?:[ \t]*=|[ \t]+))([^ \t\r\n]+)`)
	knownToken                    = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|hvs\.[A-Za-z0-9_-]{16,})\b`)
)

type clientToolEvent struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Summary   string `json:"summary,omitempty"`
	Output    string `json:"output,omitempty"`
	State     string `json:"state"`
	Truncated bool   `json:"truncated,omitempty"`
}

type clientArtifactEvent struct {
	Version       int    `json:"version"`
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	URL           string `json:"url"`
	Title         string `json:"title"`
	DownloadName  string `json:"downloadName,omitempty"`
	ToolCallID    string `json:"toolCallId,omitempty"`
	ArtifactIndex *int   `json:"artifactIndex,omitempty"`
}

type clientCompactionEvent struct {
	ID           string `json:"id"`
	Reason       string `json:"reason"`
	TokensBefore *int   `json:"tokensBefore,omitempty"`
	Timestamp    string `json:"timestamp"`
}

func jsonWholeInt(value any) (int, bool) {
	switch number := value.(type) {
	case float64:
		if math.IsNaN(number) || math.IsInf(number, 0) || math.Trunc(number) != number {
			return 0, false
		}
		if number < 0 || number > float64(maxContextWindow*4) {
			return 0, false
		}
		return int(number), true
	case int:
		if number < 0 || number > maxContextWindow*4 {
			return 0, false
		}
		return number, true
	case int64:
		if number < 0 || number > int64(maxContextWindow*4) {
			return 0, false
		}
		return int(number), true
	default:
		return 0, false
	}
}

func sanitizeContextUsage(in *runtime.ContextUsage) (*runtime.ContextUsage, bool) {
	if in == nil || in.ContextWindow <= 0 || in.ContextWindow > maxContextWindow {
		return nil, false
	}
	if in.State != "active" && in.State != "compacted" {
		return nil, false
	}
	out := &runtime.ContextUsage{
		ContextWindow: in.ContextWindow,
		State:         in.State,
	}
	if in.AutoCompactLimit != nil {
		limit := *in.AutoCompactLimit
		if limit <= 0 || limit >= in.ContextWindow {
			return nil, false
		}
		out.AutoCompactLimit = &limit
	}
	if in.UpdatedAt != "" {
		if len(in.UpdatedAt) > 64 || strings.ContainsAny(in.UpdatedAt, "\r\n\x00") {
			return nil, false
		}
		if _, err := time.Parse(time.RFC3339Nano, in.UpdatedAt); err != nil {
			return nil, false
		}
		out.UpdatedAt = in.UpdatedAt
	}
	if in.State == "compacted" {
		return out, true
	}
	if in.UsedTokens == nil {
		return nil, false
	}
	used := *in.UsedTokens
	if used < 0 || used > maxContextWindow*4 {
		return nil, false
	}
	percent := int(math.Round(float64(used) * 100 / float64(in.ContextWindow)))
	if percent < 0 {
		percent = 0
	}
	if percent > 999 {
		percent = 999
	}
	out.UsedTokens = &used
	out.Percent = &percent
	if in.SystemTokens != nil {
		sys := *in.SystemTokens
		if sys < 0 || sys > used {
			return nil, false
		}
		out.SystemTokens = &sys
	}
	if in.Estimated {
		out.Estimated = true
	}
	return out, true
}

func parseContextUsageMap(data map[string]any) (*runtime.ContextUsage, bool) {
	for key := range data {
		switch key {
		case "usedTokens", "contextWindow", "autoCompactLimit", "systemTokens", "estimated", "percent", "state", "updatedAt":
		default:
			return nil, false
		}
	}
	window, ok := jsonWholeInt(data["contextWindow"])
	if !ok || window <= 0 || window > maxContextWindow {
		return nil, false
	}
	state, ok := data["state"].(string)
	if !ok || (state != "active" && state != "compacted") {
		return nil, false
	}
	usage := &runtime.ContextUsage{
		ContextWindow: window,
		State:         state,
	}
	if rawLimit, exists := data["autoCompactLimit"]; exists && rawLimit != nil {
		limit, ok := jsonWholeInt(rawLimit)
		if !ok {
			return nil, false
		}
		usage.AutoCompactLimit = &limit
	}
	if rawUsed, exists := data["usedTokens"]; exists && rawUsed != nil {
		used, ok := jsonWholeInt(rawUsed)
		if !ok {
			return nil, false
		}
		usage.UsedTokens = &used
	}
	if rawSystem, exists := data["systemTokens"]; exists && rawSystem != nil {
		sys, ok := jsonWholeInt(rawSystem)
		if !ok {
			return nil, false
		}
		usage.SystemTokens = &sys
	}
	if rawEstimated, exists := data["estimated"]; exists && rawEstimated != nil {
		estimated, ok := rawEstimated.(bool)
		if !ok {
			return nil, false
		}
		usage.Estimated = estimated
	}
	if rawPercent, exists := data["percent"]; exists && rawPercent != nil {
		percent, ok := jsonWholeInt(rawPercent)
		if !ok || percent > 999 {
			return nil, false
		}
		usage.Percent = &percent
	}
	if rawUpdatedAt, exists := data["updatedAt"]; exists && rawUpdatedAt != nil {
		updatedAt, ok := rawUpdatedAt.(string)
		if !ok {
			return nil, false
		}
		usage.UpdatedAt = updatedAt
	}
	return sanitizeContextUsage(usage)
}

// A whitespace-only guidance fragment can sit between two text fragments.
// Validate its identity/actor/time through the normal sanitizer, then preserve
// the whitespace for assembly. Live guidance still requires nonblank input.
func clientHistoryEvent(event runtime.Event, expectedTaskID string, fragmented bool) (runtime.Event, bool) {
	if event.Type == "history_process" {
		var summary struct {
			ID      string   `json:"id"`
			Names   []string `json:"names"`
			Preview string   `json:"preview"`
			Cursor  string   `json:"cursor"`
		}
		encoded, err := json.Marshal(event.Data)
		if err != nil || len(encoded) > 8192 || json.Unmarshal(encoded, &summary) != nil ||
			!validToolID(summary.ID) || len(summary.ID) > 32 || len(summary.Names) > 7 ||
			len(summary.Cursor) == 0 || len(summary.Cursor) > 512 || strings.ContainsAny(summary.Cursor, "\r\n\x00") {
			return runtime.Event{}, false
		}
		for _, name := range summary.Names {
			switch name {
			case "write", "read", "bash", "other":
			default:
				return runtime.Event{}, false
			}
		}
		summary.Preview, _ = safeToolText(summary.Preview, 240)
		return runtime.Event{Type: event.Type, Data: summary}, true
	}
	if fragmented && event.Type == "user_guidance" {
		if data, ok := event.Data.(map[string]any); ok {
			if message, ok := data["message"].(string); ok && strings.TrimSpace(message) == "" {
				copyData := make(map[string]any, len(data))
				for key, value := range data {
					copyData[key] = value
				}
				copyData["message"] = "fragment"
				event.Data = copyData
				safe, accepted := clientStreamEvent(event, expectedTaskID)
				if accepted {
					switch payload := safe.Data.(type) {
					case map[string]string:
						payload["message"] = safeUserMessage(message)
					case map[string]any:
						payload["message"] = safeUserMessage(message)
					}
				}
				return safe, accepted
			}
		}
	}
	return clientStreamEvent(event, expectedTaskID)
}

func limitHistoryToolOutput(event runtime.Event) runtime.Event {
	data, ok := event.Data.(clientToolEvent)
	if ok && len(data.Output) > 12*1024 {
		end := 12 * 1024
		for !utf8.RuneStart(data.Output[end]) {
			end--
		}
		data.Output, data.Truncated = data.Output[:end], true
		event.Data = data
	}
	return event
}

func clientStreamEvent(event runtime.Event, expectedTaskID string) (runtime.Event, bool) {
	if event.Type == "process_folded" {
		if event.Sequence <= 0 {
			return runtime.Event{}, false
		}
		data, ok := event.Data.(map[string]any)
		if !ok || len(data) != 1 {
			return runtime.Event{}, false
		}
		reason, ok := data["reason"].(string)
		if !ok || reason != "process_window" {
			return runtime.Event{}, false
		}
		return runtime.Event{Sequence: event.Sequence, Type: event.Type, Data: map[string]string{"reason": reason}}, true
	}
	if event.Type == "turn_started" {
		data, ok := event.Data.(map[string]any)
		if !ok {
			return runtime.Event{}, false
		}
		message, ok := data["message"].(string)
		if !ok {
			return runtime.Event{}, false
		}
		message = safeUserMessage(message)
		result := map[string]string{"message": message}
		if username, _ := data["actorUsername"].(string); username != "" {
			if !usernamePattern.MatchString(username) {
				return runtime.Event{}, false
			}
			result["actorUsername"] = username
		}
		return runtime.Event{Sequence: event.Sequence, Type: event.Type, Data: result}, true
	}
	if event.Type == "user_guidance" {
		data, ok := event.Data.(map[string]any)
		if !ok {
			return runtime.Event{}, false
		}
		id, idOK := data["id"].(string)
		message, messageOK := data["message"].(string)
		if !idOK || !validToolID(id) || !messageOK {
			return runtime.Event{}, false
		}
		message = safeUserMessage(message)
		if strings.TrimSpace(message) == "" {
			return runtime.Event{}, false
		}
		result := map[string]string{"id": id, "message": message}
		if username, _ := data["actorUsername"].(string); username != "" {
			if !usernamePattern.MatchString(username) {
				return runtime.Event{}, false
			}
			result["actorUsername"] = username
		}
		if createdAt, _ := data["createdAt"].(string); createdAt != "" {
			if len(createdAt) > 64 || strings.ContainsAny(createdAt, "\r\n\x00") {
				return runtime.Event{}, false
			}
			if _, err := time.Parse(time.RFC3339Nano, createdAt); err != nil {
				return runtime.Event{}, false
			}
			result["createdAt"] = createdAt
		}
		if raw, exists := data["attachments"]; exists && attachmentIDPattern.MatchString(expectedTaskID) {
			encoded, err := json.Marshal(raw)
			var attachments []runtime.Attachment
			if err != nil || len(encoded) > 32*1024 || json.Unmarshal(encoded, &attachments) != nil || len(attachments) > attachmentpolicy.MaxCount() {
				return runtime.Event{}, false
			}
			for index := range attachments {
				file := &attachments[index]
				if !attachmentIDPattern.MatchString(file.ID) || file.Size <= 0 || file.Size > attachmentpolicy.MaxDocumentBytes() || (!composerFileMIME(file.MIMEType) && file.MIMEType != "image/png" && file.MIMEType != "image/jpeg") {
					return runtime.Event{}, false
				}
				file.Name = safeComposerName(file.Name)
				file.URL = taskAttachmentURL(expectedTaskID, file.ID)
			}
			enriched := make(map[string]any, len(result)+2)
			for key, value := range result {
				enriched[key] = value
			}
			enriched["attachments"] = attachments
			if runID, _ := data["runId"].(string); attachmentIDPattern.MatchString(runID) {
				enriched["runId"] = runID
			}
			return runtime.Event{Sequence: event.Sequence, Type: event.Type, Data: enriched}, true
		}
		return runtime.Event{Sequence: event.Sequence, Type: event.Type, Data: result}, true
	}
	if event.Type == "context_usage" {
		data, ok := event.Data.(map[string]any)
		if !ok {
			return runtime.Event{}, false
		}
		safeUsage, ok := parseContextUsageMap(data)
		if !ok {
			return runtime.Event{}, false
		}
		return runtime.Event{Sequence: event.Sequence, Type: event.Type, Data: safeUsage}, true
	}
	if event.Type == "context_compacted" {
		data, ok := event.Data.(map[string]any)
		if !ok {
			return runtime.Event{}, false
		}
		for key := range data {
			switch key {
			case "id", "reason", "tokensBefore", "timestamp":
			default:
				return runtime.Event{}, false
			}
		}
		id, idOK := data["id"].(string)
		reason, reasonOK := data["reason"].(string)
		timestamp, tsOK := data["timestamp"].(string)
		if !idOK || !validToolID(id) || !reasonOK || (reason != "auto" && reason != "overflow" && reason != "manual") {
			return runtime.Event{}, false
		}
		if !tsOK || len(timestamp) == 0 || len(timestamp) > 64 || strings.ContainsAny(timestamp, "\r\n\x00") {
			return runtime.Event{}, false
		}
		if _, err := time.Parse(time.RFC3339Nano, timestamp); err != nil {
			return runtime.Event{}, false
		}
		compacted := clientCompactionEvent{
			ID:        id,
			Reason:    reason,
			Timestamp: timestamp,
		}
		if rawBefore, exists := data["tokensBefore"]; exists && rawBefore != nil {
			before, ok := jsonWholeInt(rawBefore)
			if !ok {
				return runtime.Event{}, false
			}
			compacted.TokensBefore = &before
		}
		return runtime.Event{Sequence: event.Sequence, Type: event.Type, Data: compacted}, true
	}
	if event.Type == "turn_actor" {
		data, ok := event.Data.(map[string]string)
		if !ok || !usernamePattern.MatchString(data["username"]) {
			return runtime.Event{}, false
		}
		return runtime.Event{Sequence: event.Sequence, Type: event.Type, Data: map[string]string{"username": data["username"]}}, true
	}
	if event.Type == "artifact" {
		data, ok := event.Data.(map[string]any)
		if !ok {
			return runtime.Event{}, false
		}
		version, versionOK := data["version"].(float64)
		id, idOK := data["id"].(string)
		kind, kindOK := data["kind"].(string)
		url, urlOK := data["url"].(string)
		title, titleOK := data["title"].(string)
		if !versionOK || version != 1 || !kindOK || !idOK || !urlOK || !titleOK {
			return runtime.Event{}, false
		}
		var downloadName string
		if kind == "file" {
			match := projectFileArtifactURLPattern.FindStringSubmatch(url)
			if len(match) != 3 || id != match[1]+":"+match[2] {
				return runtime.Event{}, false
			}
			if name, ok := data["downloadName"].(string); ok && publishedDownloadName(match[2], name) {
				downloadName = name
			}
		} else if kind == "image" && projectFileArtifactURLPattern.MatchString(url) {
			match := projectFileArtifactURLPattern.FindStringSubmatch(url)
			if len(match) != 3 || id != match[1]+":"+match[2] {
				return runtime.Event{}, false
			}
		} else {
			segment := map[string]string{"interactive-chart": "charts", "image": "attachments", "generated-media": "generations"}[kind]
			match := artifactURLPattern.FindStringSubmatch(url)
			if len(match) != 4 || id != match[3] ||
				(expectedTaskID != "" && match[1] != expectedTaskID) ||
				match[2] != segment {
				return runtime.Event{}, false
			}
		}
		title, _ = safeToolText(title, 80)
		if title == "" {
			return runtime.Event{}, false
		}
		card := clientArtifactEvent{Version: 1, ID: id, Kind: kind, URL: url, Title: title, DownloadName: downloadName}
		toolID, _ := data["toolCallId"].(string)
		// A publication occupies at least one character in the bounded 65536-character output.
		if index, ok := data["artifactIndex"].(float64); ok && validToolID(toolID) && index >= 0 && index < 65536 && float64(int(index)) == index {
			position := int(index)
			card.ToolCallID, card.ArtifactIndex = toolID, &position
		}
		return runtime.Event{Sequence: event.Sequence, Type: event.Type, Data: card}, true
	}
	if event.Type != "tool_start" && event.Type != "tool_update" && event.Type != "tool_end" {
		return event, true
	}
	data, ok := event.Data.(map[string]any)
	if !ok {
		return runtime.Event{}, false
	}
	id, idOK := data["id"].(string)
	name, nameOK := data["name"].(string)
	if !idOK || !nameOK || !validToolID(id) || !toolNamePattern.MatchString(name) {
		return runtime.Event{}, false
	}
	result := clientToolEvent{ID: id, Name: name, State: "running"}
	if summary, ok := data["summary"].(string); ok {
		result.Summary, _ = safeToolText(summary, maxToolSummaryRunes)
	}
	if output, ok := data["output"].(string); ok {
		var limited bool
		result.Output, limited = safeToolText(output, maxToolOutputRunes)
		result.Truncated = limited
	}
	if truncated, ok := data["truncated"].(bool); ok {
		result.Truncated = result.Truncated || truncated
	}
	if event.Type == "tool_end" {
		state, ok := data["state"].(string)
		if !ok || (state != "completed" && state != "failed") {
			return runtime.Event{}, false
		}
		result.State = state
	}
	return runtime.Event{Sequence: event.Sequence, Type: event.Type, Data: result}, true
}

func automationArtifactEvent(event runtime.Event) runtime.Event {
	if event.Type == "user_guidance" {
		if data, ok := event.Data.(map[string]any); ok {
			if attachments, ok := data["attachments"].([]runtime.Attachment); ok {
				for index := range attachments {
					attachments[index].URL = strings.Replace(attachments[index].URL, "/api/v1/tasks/", "/api/v1/automation/tasks/", 1)
				}
			}
		}
		return event
	}
	artifact, ok := event.Data.(clientArtifactEvent)
	if !ok || event.Type != "artifact" || artifact.Kind == "generated-media" {
		return event
	}
	artifact.URL = strings.Replace(artifact.URL, "/api/v1/tasks/", "/api/v1/automation/tasks/", 1)
	event.Data = artifact
	return event
}

func safeUserMessage(value string) string {
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, value)
	if utf8.RuneCountInString(value) > 32000 {
		return string([]rune(value)[:32000])
	}
	return value
}

func validToolID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	// DeepSeek's native Responses API composes the provider call ID and the
	// response item ID with one pipe. Keep both parts opaque, but continue to
	// reject paths, whitespace, control characters and ambiguous separators.
	parts := strings.Split(value, "|")
	if len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		if !toolIDSegmentPattern.MatchString(part) {
			return false
		}
	}
	return true
}

func safeToolText(value string, maxRunes int) (string, bool) {
	value = ansiPattern.ReplaceAllString(value, "")
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, value)
	value = privateKeyBlock.ReplaceAllString(value, "[REDACTED PRIVATE KEY]")
	value = jsonSecret.ReplaceAllString(value, `${1}[REDACTED]${3}`)
	value = assignmentSecret.ReplaceAllString(value, `${1}[REDACTED]`)
	value = authorization.ReplaceAllString(value, `${1}[REDACTED]`)
	value = flagSecret.ReplaceAllString(value, `${1}[REDACTED]`)
	value = knownToken.ReplaceAllString(value, "[REDACTED]")
	if utf8.RuneCountInString(value) <= maxRunes {
		return value, false
	}
	runes := []rune(value)
	return string(runes[:maxRunes]), true
}
