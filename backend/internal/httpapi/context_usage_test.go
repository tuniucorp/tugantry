package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"tugantry/backend/internal/runtime"
)

func intPtr(v int) *int { return &v }

func TestClientStreamEventContextUsageValidation(t *testing.T) {
	valid := runtime.Event{
		Sequence: 10,
		Type:     "context_usage",
		Data: map[string]any{
			"usedTokens":       float64(184320),
			"contextWindow":    float64(256000),
			"autoCompactLimit": float64(220000),
			"systemTokens":     float64(9800),
			"estimated":        true,
			"percent":          float64(72),
			"state":            "active",
			"updatedAt":        "2026-12-21T08:00:00Z",
		},
	}
	safe, ok := clientStreamEvent(valid, "")
	if !ok {
		t.Fatal("expected valid context_usage event to pass")
	}
	usage, ok := safe.Data.(*runtime.ContextUsage)
	if !ok || usage.UsedTokens == nil || *usage.UsedTokens != 184320 || usage.Percent == nil || *usage.Percent != 72 || usage.AutoCompactLimit == nil || *usage.AutoCompactLimit != 220000 || usage.SystemTokens == nil || *usage.SystemTokens != 9800 || !usage.Estimated {
		t.Fatalf("unexpected sanitized context_usage: %#v", safe.Data)
	}

	compacted := runtime.Event{
		Sequence: 11,
		Type:     "context_usage",
		Data: map[string]any{
			"usedTokens":       nil,
			"contextWindow":    float64(256000),
			"autoCompactLimit": float64(220000),
			"percent":          nil,
			"state":            "compacted",
			"updatedAt":        "2026-12-21T08:01:00Z",
		},
	}
	safe, ok = clientStreamEvent(compacted, "")
	if !ok {
		t.Fatal("expected valid compacted context_usage event to pass")
	}
	usage = safe.Data.(*runtime.ContextUsage)
	if usage.State != "compacted" || usage.UsedTokens != nil || usage.Percent != nil {
		t.Fatalf("expected compacted usage with nil tokens/percent, got %#v", usage)
	}

	rejectedCases := []struct {
		name string
		data map[string]any
	}{
		{
			name: "extra free-text field",
			data: map[string]any{"usedTokens": float64(100), "contextWindow": float64(256000), "state": "active", "summary": "leak"},
		},
		{
			name: "negative tokens",
			data: map[string]any{"usedTokens": float64(-5), "contextWindow": float64(256000), "state": "active"},
		},
		{
			name: "invalid state",
			data: map[string]any{"usedTokens": float64(100), "contextWindow": float64(256000), "state": "unknown"},
		},
		{
			name: "zero context window",
			data: map[string]any{"usedTokens": float64(100), "contextWindow": float64(0), "state": "active"},
		},
		{
			name: "autoCompactLimit exceeds window",
			data: map[string]any{"usedTokens": float64(100), "contextWindow": float64(256000), "autoCompactLimit": float64(256000), "state": "active"},
		},
		{
			name: "systemTokens exceeds usedTokens",
			data: map[string]any{"usedTokens": float64(100), "contextWindow": float64(256000), "systemTokens": float64(200), "state": "active"},
		},
		{
			name: "non-boolean estimated",
			data: map[string]any{"usedTokens": float64(100), "contextWindow": float64(256000), "estimated": "yes", "state": "active"},
		},
	}
	for _, tc := range rejectedCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := clientStreamEvent(runtime.Event{Type: "context_usage", Data: tc.data}, ""); ok {
				t.Fatalf("expected %s to be rejected", tc.name)
			}
		})
	}
}

func TestClientStreamEventContextCompactedValidation(t *testing.T) {
	valid := runtime.Event{
		Sequence: 12,
		Type:     "context_compacted",
		Data: map[string]any{
			"id":           "c1",
			"reason":       "auto",
			"tokensBefore": float64(225000),
			"timestamp":    "2026-12-21T08:32:08.954Z",
		},
	}
	safe, ok := clientStreamEvent(valid, "")
	if !ok {
		t.Fatal("expected valid context_compacted event to pass")
	}
	ev, ok := safe.Data.(clientCompactionEvent)
	if !ok || ev.ID != "c1" || ev.Reason != "auto" || ev.TokensBefore == nil || *ev.TokensBefore != 225000 {
		t.Fatalf("unexpected sanitized context_compacted: %#v", safe.Data)
	}

	rejectedCases := []struct {
		name string
		data map[string]any
	}{
		{
			name: "summary field forbidden",
			data: map[string]any{"id": "c1", "reason": "auto", "timestamp": "2026-12-21T08:32:08Z", "summary": "private summary"},
		},
		{
			name: "invalid reason",
			data: map[string]any{"id": "c1", "reason": "threshold", "timestamp": "2026-12-21T08:32:08Z"},
		},
		{
			name: "negative tokensBefore",
			data: map[string]any{"id": "c1", "reason": "auto", "tokensBefore": float64(-1), "timestamp": "2026-12-21T08:32:08Z"},
		},
		{
			name: "bad timestamp",
			data: map[string]any{"id": "c1", "reason": "auto", "timestamp": "not-a-date"},
		},
		{
			name: "bad id",
			data: map[string]any{"id": "../escape", "reason": "auto", "timestamp": "2026-12-21T08:32:08Z"},
		},
	}
	for _, tc := range rejectedCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := clientStreamEvent(runtime.Event{Type: "context_compacted", Data: tc.data}, ""); ok {
				t.Fatalf("expected %s to be rejected", tc.name)
			}
		})
	}
}

func TestTaskHistoryContextUsageOnlyOnInitialPage(t *testing.T) {
	agent := &fakeAgent{
		settings: runtime.ModelSettings{Configured: true},
		historyPage: &runtime.HistoryPage{
			Turns: []runtime.HistoryTurn{
				{
					ID:        "u1",
					Message:   "hello",
					CreatedAt: "2026-12-21T08:00:00Z",
					Engine:    "pi",
					Events: []runtime.Event{
						{Type: "text_delta", Data: "world"},
						{
							Type: "context_compacted",
							Data: map[string]any{
								"id":           "c1",
								"reason":       "auto",
								"tokensBefore": float64(221000),
								"timestamp":    "2026-12-21T08:01:00Z",
							},
						},
					},
				},
			},
			NextCursor:    "cursor-older",
			HasMore:       true,
			Pagination:    "cursor-v3",
			FormatVersion: 3,
			State:         "ready",
			Snapshot:      "0123456789abcdef0123456789abcdef",
			ContextUsage: &runtime.ContextUsage{
				UsedTokens:       intPtr(128000),
				ContextWindow:    256000,
				AutoCompactLimit: intPtr(220000),
				Percent:          intPtr(50),
				State:            "active",
				UpdatedAt:        "2026-12-21T08:02:00Z",
			},
		},
	}
	srv := devServer(agent)
	cookie := loginCookie(t, srv)

	workspaceReq := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceReq.AddCookie(cookie)
	workspaceRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(workspaceRec, workspaceReq)
	var workspaceBody struct {
		Projects []struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceRec.Body.Bytes(), &workspaceBody); err != nil {
		t.Fatalf("decode workspace: %v", err)
	}
	taskID := workspaceBody.Projects[0].Tasks[0].ID

	// 1. Initial page includes sanitized contextUsage and context_compacted event.
	req := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+taskID+"/history?limit=6&format=cursor-v3", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on initial history page, got %d: %s", rec.Code, rec.Body.String())
	}
	var initialBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &initialBody); err != nil {
		t.Fatalf("decode initial history: %v", err)
	}
	usageMap, ok := initialBody["contextUsage"].(map[string]any)
	if !ok || usageMap["usedTokens"] != float64(128000) || usageMap["percent"] != float64(50) {
		t.Fatalf("expected contextUsage on initial page, got %#v", initialBody["contextUsage"])
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"context_compacted"`)) {
		t.Fatalf("expected context_compacted event in initial history: %s", rec.Body.String())
	}

	// 2. Older page (before != "") must NOT include contextUsage even if runtime supplied one.
	reqOlder := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+taskID+"/history?limit=6&format=cursor-v3&before=cursor-older", nil)
	reqOlder.AddCookie(cookie)
	recOlder := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recOlder, reqOlder)
	if recOlder.Code != http.StatusOK {
		t.Fatalf("expected 200 on older history page, got %d: %s", recOlder.Code, recOlder.Body.String())
	}
	var olderBody map[string]any
	if err := json.Unmarshal(recOlder.Body.Bytes(), &olderBody); err != nil {
		t.Fatalf("decode older history: %v", err)
	}
	if _, exists := olderBody["contextUsage"]; exists {
		t.Fatalf("expected older page to omit contextUsage, got %#v", olderBody["contextUsage"])
	}
	_ = context.Background()
}
