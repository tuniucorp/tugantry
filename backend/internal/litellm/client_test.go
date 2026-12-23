package litellm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

type memoryStore struct {
	credential Credential
	writes     int
}

func (s *memoryStore) LiteLLMCredential(context.Context, string) (Credential, bool, error) {
	return s.credential, s.credential.Key != "", nil
}
func (s *memoryStore) StoreLiteLLMCredential(_ context.Context, _ string, credential Credential) error {
	s.credential, s.writes = credential, s.writes+1
	return nil
}

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	client, err := New(server.URL+"/v1", "sk-admin-secret", "tugantry", []string{"model-a"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	client.http = server.Client()
	return client
}

func testClientWithPrefix(t *testing.T, prefix string, handler http.HandlerFunc) *Client {
	t.Helper()
	client := testClient(t, handler)
	client.userPrefix = prefix
	return client
}

func TestPreviewUserUsesScopedAliasesAndOmitsDuplicateEmail(t *testing.T) {
	store := &memoryStore{}
	userExists, keyExists := false, false
	client := testClientWithPrefix(t, "tugantry-a", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			if !userExists {
				http.Error(w, "missing", http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"user_id":"tugantry-a-resource","models":["model-a"]}`))
		case "/user/new":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["user_id"] != "tugantry-a-resource" || body["user_alias"] != "tugantry-a-employee" || body["user_email"] != nil {
				t.Fatalf("preview user identity was not environment-scoped: %#v", body)
			}
			userExists = true
			w.WriteHeader(http.StatusCreated)
		case "/key/info":
			if !keyExists {
				http.Error(w, "missing", http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-a-resource"}}`))
		case "/key/generate":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			key, _ := body["key"].(string)
			if body["key_alias"] != keyAlias("tugantry-a-employee", Credential{Key: key}) {
				t.Fatalf("preview key alias was not environment-scoped: %#v", body)
			}
			keyExists = true
			w.WriteHeader(http.StatusCreated)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	if err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource", Username: "employee", Email: "employee@example.com"}); err != nil {
		t.Fatal(err)
	}
}

func TestUserConflictMustBelongToRequestedUserID(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			http.Error(w, "missing", http.StatusNotFound)
		case "/user/new":
			w.WriteHeader(http.StatusConflict)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	err := client.EnsureUser(context.Background(), &memoryStore{}, Principal{ResourceKey: "resource", Username: "employee"})
	if err == nil || !strings.Contains(err.Error(), "conflicted with another identity") {
		t.Fatalf("expected conflicting identity rejection, got %v", err)
	}
}

func TestUserPrefixSeparatesDeploymentEnvironments(t *testing.T) {
	primary, err := New("https://litellm.example/v1", "sk-admin-secret", "tugantry", []string{"model-a"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	bEnvironment, err := New("https://litellm.example/v1", "sk-admin-secret", "tugantry-b", []string{"model-a"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if primary.userID("employee-resource") != "tugantry-employee-resource" || bEnvironment.userID("employee-resource") != "tugantry-b-employee-resource" {
		t.Fatalf("unexpected environment user ids: primary=%q b=%q", primary.userID("employee-resource"), bEnvironment.userID("employee-resource"))
	}
}

func TestEnsureUserCreatesBoundRestrictedKeyIdempotently(t *testing.T) {
	store := &memoryStore{}
	userExists, keyExists := false, false
	var createdKey string
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-admin-secret" {
			t.Fatal("missing admin authorization")
		}
		switch r.URL.Path {
		case "/v2/user/info":
			if !userExists {
				http.Error(w, "missing", http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"user_id":"` + r.URL.Query().Get("user_id") + `","models":["model-a"]}`))
		case "/user/new":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			metadata, _ := body["metadata"].(map[string]any)
			if body["auto_create_key"] != false || body["user_id"] != "tugantry-resource" ||
				body["user_alias"] != "employee" || body["user_email"] != nil || metadata["username"] != "employee" {
				t.Fatalf("unexpected user payload: %#v", body)
			}
			userExists = true
			w.WriteHeader(http.StatusCreated)
		case "/key/info":
			if !keyExists {
				http.Error(w, "missing", http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","models":["model-a"]}}`))
		case "/key/generate":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdKey, _ = body["key"].(string)
			metadata, _ := body["metadata"].(map[string]any)
			if !strings.HasPrefix(createdKey, "sk-") || body["key_type"] != "llm_api" ||
				body["user_id"] != "tugantry-resource" || body["key_alias"] != keyAlias("employee", Credential{Key: createdKey}) ||
				metadata["username"] != "employee" {
				t.Fatalf("unexpected key payload: %#v", body)
			}
			keyExists = true
			w.WriteHeader(http.StatusCreated)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	principal := Principal{ResourceKey: "resource", Username: "employee", Email: "employee@example.com", DisplayName: "Employee"}
	if err := client.EnsureUser(context.Background(), store, principal); err != nil {
		t.Fatal(err)
	}
	if err := client.EnsureUser(context.Background(), store, principal); err != nil {
		t.Fatal(err)
	}
	if store.writes != 2 || store.credential.Key != createdKey || !store.credential.Ready {
		t.Fatalf("writes=%d credential=%+v created=%q", store.writes, store.credential, createdKey)
	}
}

func TestUsageReturnsThirtyDayAggregateWithoutCredentials(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/daily/activity" || r.URL.Query().Get("user_id") != "tugantry-resource" {
			t.Fatalf("unexpected request %s", r.URL.String())
		}
		_, _ = w.Write([]byte(`{"results":[{"date":"2026-07-20","metrics":{"spend":1.25,"prompt_tokens":10,"completion_tokens":20,"total_tokens":30,"api_requests":2}}],"metadata":{"total_spend":1.25,"total_prompt_tokens":10,"total_completion_tokens":20,"total_tokens":30,"total_api_requests":2}}`))
	})
	client.now = func() time.Time { return time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC) }
	usage, err := client.Usage(context.Background(), "resource")
	if err != nil {
		t.Fatal(err)
	}
	if !usage.Available || usage.PeriodStart != "2026-06-21" || usage.Total.TotalTokens != 30 || len(usage.Daily) != 30 || usage.Daily[29].TotalTokens != 30 {
		t.Fatalf("usage=%+v", usage)
	}
}

func TestUsagePreservesCacheTokenAvailability(t *testing.T) {
	for _, tt := range []struct {
		name, field string
		want        *int64
	}{
		{"missing", "", nil},
		{"null", `,"total_cache_read_input_tokens":null`, nil},
		{"zero", `,"total_cache_read_input_tokens":0`, cacheTokenPointer(0)},
		{"cached", `,"total_cache_read_input_tokens":125`, cacheTokenPointer(125)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/user/daily/activity" || r.URL.Query().Get("user_id") != "tugantry-resource" {
					t.Fatal("unexpected employee scope")
				}
				_, _ = w.Write([]byte(`{"metadata":{"total_prompt_tokens":200` + tt.field + `}}`))
			})
			usage, err := client.Usage(context.Background(), "resource")
			if err != nil || calls != 1 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
			got := usage.Total.CacheReadInputTokens
			if (got == nil) != (tt.want == nil) || got != nil && *got != *tt.want {
				t.Fatal("cache count or availability changed")
			}
			encoded, err := json.Marshal(usage)
			if err != nil || strings.Contains(string(encoded), "cacheReadInputTokens") != (tt.want != nil) {
				t.Fatal("wire availability mismatch")
			}
		})
	}
}

func cacheTokenPointer(value int64) *int64 { return &value }

func TestEvaluateGoalUsesEmployeeKeyOutsideAgentSession(t *testing.T) {
	store := &memoryStore{credential: Credential{UserID: "tugantry-resource", Key: "sk-employee-virtual-key", Ready: true}}
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer sk-employee-virtual-key" {
			t.Fatalf("unexpected goal evaluation request: path=%s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["model"] != "deepseek-flash" || !strings.Contains(body["input"].(string), "完成迁移") || body["store"] != false {
			t.Fatalf("unexpected evaluation payload: %#v", body)
		}
		_, _ = w.Write([]byte(`{"output":[{"type":"reasoning","content":[]},{"type":"message","content":[{"type":"output_text","text":"continue"}]}]}`))
	})
	client.models = []string{"deepseek-flash"}
	if err := client.ConfigureGoalModel("deepseek-flash"); err != nil {
		t.Fatal(err)
	}
	result, err := client.EvaluateGoal(context.Background(), store, "resource", "完成迁移", "本轮完成了数据复制，尚未验证切换。", 2)
	if err != nil || result.Status != "continue" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestEvaluateGoalFailsClosedOnMissingCredentialOrInvalidDecision(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"maybe"}]}]}`))
	})
	client.models = []string{"deepseek-flash"}
	if _, err := client.EvaluateGoal(context.Background(), &memoryStore{}, "resource", "目标", "结果", 1); err == nil {
		t.Fatal("missing employee credential accepted")
	}
	store := &memoryStore{credential: Credential{UserID: "tugantry-resource", Key: "sk-employee-virtual-key", Ready: true}}
	if _, err := client.EvaluateGoal(context.Background(), store, "resource", "目标", "结果", 1); err == nil {
		t.Fatal("invalid evaluator decision accepted")
	}
}

func TestEnsureUserRecoversWhenKeyCreationResponseIsLost(t *testing.T) {
	store := &memoryStore{}
	userExists, keyExists, loseResponse := false, false, true
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			if !userExists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"user_id":"tugantry-resource","models":["model-a"]}`))
		case "/user/new":
			userExists = true
			w.WriteHeader(http.StatusCreated)
		case "/key/info":
			if !keyExists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","models":["model-a"]}}`))
		case "/key/generate":
			keyExists = true
			if loseResponse {
				loseResponse = false
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusCreated)
		}
	})
	principal := Principal{ResourceKey: "resource", Email: "employee@example.com"}
	if err := client.EnsureUser(context.Background(), store, principal); err == nil {
		t.Fatal("expected the lost create response to fail the first login")
	}
	firstKey := store.credential.Key
	if err := client.EnsureUser(context.Background(), store, principal); err != nil {
		t.Fatal(err)
	}
	if store.writes != 2 || store.credential.Key != firstKey || !store.credential.Ready {
		t.Fatal("retry did not reuse the persisted employee key")
	}
}

func TestEnsureUserValidatesExistingKeyWithoutRewritingIt(t *testing.T) {
	store := &memoryStore{credential: Credential{
		UserID: "tugantry-resource",
		Key:    "sk-existing-employee-key",
		Ready:  true,
	}}
	requests := 0
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Path {
		case "/v2/user/info":
			_, _ = w.Write([]byte(`{"user_id":"tugantry-resource","models":["model-a"]}`))
		case "/key/info":
			_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":false,"models":["model-a"]}}`))
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	if err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource"}); err != nil {
		t.Fatal(err)
	}
	if requests != 2 || store.writes != 0 {
		t.Fatalf("requests=%d writes=%d", requests, store.writes)
	}
}

func TestEnsureUserUpdatesExistingKeyWhenReviewedModelsChange(t *testing.T) {
	store := &memoryStore{credential: Credential{
		UserID: "tugantry-resource",
		Key:    "sk-existing-employee-key",
		Ready:  true,
	}}
	models := []string{"retired-model"}
	updates := 0
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			_, _ = w.Write([]byte(`{"user_id":"tugantry-resource","models":["model-a"]}`))
		case "/key/info":
			encoded, _ := json.Marshal(models)
			_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":false,"models":` + string(encoded) + `}}`))
		case "/key/update":
			var body struct {
				Key    string   `json:"key"`
				Models []string `json:"models"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Key != store.credential.Key || strings.Join(body.Models, ",") != "model-a" {
				t.Fatalf("unexpected key update: %+v", body)
			}
			models = append([]string(nil), body.Models...)
			updates++
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	if err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource"}); err != nil {
		t.Fatal(err)
	}
	if updates != 1 || store.writes != 0 {
		t.Fatalf("updates=%d writes=%d", updates, store.writes)
	}
}

func TestEnsureUserUpdatesExistingUserWhenReviewedModelsChange(t *testing.T) {
	store := &memoryStore{credential: Credential{
		UserID: "tugantry-resource",
		Key:    "sk-existing-employee-key",
		Ready:  true,
	}}
	userModels := []string{"retired-model"}
	updates := 0
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			encoded, _ := json.Marshal(userModels)
			_, _ = w.Write([]byte(`{"user_id":"tugantry-resource","models":` + string(encoded) + `}`))
		case "/user/update":
			var body struct {
				UserID string   `json:"user_id"`
				Models []string `json:"models"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.UserID != store.credential.UserID || strings.Join(body.Models, ",") != "model-a" {
				t.Fatalf("unexpected user update: %+v", body)
			}
			userModels = append([]string(nil), body.Models...)
			updates++
			w.WriteHeader(http.StatusOK)
		case "/key/info":
			_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":false,"models":["model-a"]}}`))
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	if err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource"}); err != nil {
		t.Fatal(err)
	}
	if updates != 1 || store.writes != 0 {
		t.Fatalf("updates=%d writes=%d", updates, store.writes)
	}
}

func TestEnsureUserReplacesMissingOrExpiredExistingKey(t *testing.T) {
	for _, keyState := range []string{"missing", "expired"} {
		t.Run(keyState, func(t *testing.T) {
			oldKey := "sk-existing-employee-key"
			store := &memoryStore{credential: Credential{UserID: "tugantry-resource", Key: oldKey, Ready: true}}
			createdKey := ""
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/user/info":
					_, _ = w.Write([]byte(`{"user_id":"tugantry-resource","models":["model-a"]}`))
				case "/key/info":
					key := r.URL.Query().Get("key")
					if key == oldKey {
						if keyState == "expired" {
							_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":"2026-07-19T00:00:00Z","blocked":false}}`))
						} else {
							w.WriteHeader(http.StatusNotFound)
						}
						return
					}
					if key != createdKey || createdKey == "" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":false,"models":["model-a"]}}`))
				case "/key/generate":
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					createdKey, _ = body["key"].(string)
					w.WriteHeader(http.StatusCreated)
				default:
					t.Fatalf("unexpected path %s", r.URL.Path)
				}
			})
			client.now = func() time.Time { return time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC) }
			if err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource"}); err != nil {
				t.Fatal(err)
			}
			if createdKey == "" || createdKey == oldKey || store.credential.Key != createdKey || !store.credential.Ready || store.writes != 2 {
				t.Fatalf("created=%q writes=%d credential=%+v", createdKey, store.writes, store.credential)
			}
		})
	}
}

func TestEnsureUserDoesNotRotateBlockedKey(t *testing.T) {
	store := &memoryStore{credential: Credential{
		UserID: "tugantry-resource",
		Key:    "sk-blocked-employee-key",
		Ready:  true,
	}}
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			_, _ = w.Write([]byte(`{"user_id":"tugantry-resource","models":["model-a"]}`))
		case "/key/info":
			_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":true,"models":["model-a"]}}`))
		case "/key/generate":
			t.Fatal("blocked keys must not be bypassed by rotation")
		}
	})
	if err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource"}); err == nil {
		t.Fatal("expected blocked key login to fail")
	}
	if store.writes != 0 || store.credential.Key != "sk-blocked-employee-key" {
		t.Fatal("blocked key was changed")
	}
}

func TestRotateKeyCreatesReplacementBeforeBlockingPreviousKey(t *testing.T) {
	const oldKey = "sk-existing-employee-key"
	store := &memoryStore{credential: Credential{
		UserID: "tugantry-resource",
		Key:    oldKey,
		Ready:  true,
	}}
	newKey, oldBlocked := "", false
	var events []string
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/key/info":
			key := r.URL.Query().Get("key")
			switch key {
			case oldKey:
				_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":` + strconv.FormatBool(oldBlocked) + `,"models":["model-a"]}}`))
			case newKey:
				if newKey == "" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":false,"models":["model-a"]}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		case "/key/generate":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			newKey, _ = body["key"].(string)
			metadata, _ := body["metadata"].(map[string]any)
			if body["key_alias"] != keyAlias("employee", Credential{Key: newKey}) || metadata["username"] != "employee" {
				t.Fatalf("unexpected key identity: %#v", body)
			}
			events = append(events, "create")
			w.WriteHeader(http.StatusCreated)
		case "/key/block":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["key"] != oldKey || newKey == "" {
				t.Fatalf("unexpected block request: %#v", body)
			}
			events = append(events, "block")
			oldBlocked = true
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	returnedKey, err := client.RotateKey(context.Background(), store, Principal{ResourceKey: "resource", Username: "employee"})
	if err != nil {
		t.Fatal(err)
	}
	if returnedKey != newKey || strings.Join(events, ",") != "create,block" || newKey == "" || newKey == oldKey ||
		store.credential.Key != newKey || store.credential.PreviousKey != "" ||
		!store.credential.Ready || store.writes != 2 || !oldBlocked {
		t.Fatalf("returned=%q events=%v blocked=%v writes=%d credential=%+v", returnedKey, events, oldBlocked, store.writes, store.credential)
	}
}

func TestKeyAliasIsStablePerKeyAndUniqueAcrossKeys(t *testing.T) {
	first := keyAlias(" employee ", Credential{Key: "sk-first"})
	if first != keyAlias("employee", Credential{Key: "sk-first"}) {
		t.Fatalf("alias is not stable: %q", first)
	}
	if first == keyAlias("employee", Credential{Key: "sk-second"}) {
		t.Fatalf("different keys share alias %q", first)
	}
	if !strings.HasPrefix(first, "employee-") || len(first) != len("employee-")+12 {
		t.Fatalf("unexpected alias %q", first)
	}
}

func TestEnsureUserCompletesInterruptedKeyRotation(t *testing.T) {
	const (
		oldKey = "sk-previous-employee-key"
		newKey = "sk-replacement-employee-key"
	)
	store := &memoryStore{credential: Credential{
		UserID:      "tugantry-resource",
		Key:         newKey,
		PreviousKey: oldKey,
		Ready:       false,
	}}
	oldBlocked := false
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			_, _ = w.Write([]byte(`{"user_id":"tugantry-resource","models":["model-a"]}`))
		case "/key/info":
			if r.URL.Query().Get("key") == oldKey {
				_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":` + strconv.FormatBool(oldBlocked) + `,"models":["model-a"]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":false,"models":["model-a"]}}`))
		case "/key/block":
			oldBlocked = true
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	if err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource", Username: "employee"}); err != nil {
		t.Fatal(err)
	}
	if !oldBlocked || store.writes != 1 || !store.credential.Ready || store.credential.PreviousKey != "" || store.credential.Key != newKey {
		t.Fatalf("blocked=%v writes=%d credential=%+v", oldBlocked, store.writes, store.credential)
	}
}

func TestEnsureUserRecreatesMissingPendingRotationKeyBeforeBlockingOldKey(t *testing.T) {
	const (
		oldKey = "sk-previous-employee-key"
		newKey = "sk-replacement-employee-key"
	)
	store := &memoryStore{credential: Credential{
		UserID:      "tugantry-resource",
		Key:         newKey,
		PreviousKey: oldKey,
		Ready:       false,
	}}
	newExists, oldBlocked := false, false
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			_, _ = w.Write([]byte(`{"user_id":"tugantry-resource","models":["model-a"]}`))
		case "/key/info":
			switch r.URL.Query().Get("key") {
			case oldKey:
				_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":` + strconv.FormatBool(oldBlocked) + `,"models":["model-a"]}}`))
			case newKey:
				if !newExists {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(`{"info":{"user_id":"tugantry-resource","expires":null,"blocked":false,"models":["model-a"]}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		case "/key/generate":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["key"] != newKey {
				t.Fatalf("pending key was replaced: %#v", body)
			}
			newExists = true
			w.WriteHeader(http.StatusCreated)
		case "/key/block":
			oldBlocked = true
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	if err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource", Username: "employee"}); err != nil {
		t.Fatal(err)
	}
	if !newExists || !oldBlocked || store.writes != 1 || store.credential.Key != newKey ||
		store.credential.PreviousKey != "" || !store.credential.Ready {
		t.Fatalf("new=%v blocked=%v writes=%d credential=%+v", newExists, oldBlocked, store.writes, store.credential)
	}
}

func TestEnsureUserAcceptsGatewayAdditionalModels(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(strconv.FormatBool(missing), func(t *testing.T) {
			store := &memoryStore{credential: Credential{UserID: "tugantry-resource", Key: "sk-existing-employee-key", Ready: true}}
			userModels, keyModels := []string{"model-a", "gateway-added"}, []string{"gateway-added", "model-a"}
			if missing {
				userModels = []string{"gateway-added"}
				keyModels = []string{"gateway-added"}
			}
			updates := 0
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/user/info":
					_ = json.NewEncoder(w).Encode(map[string]any{"user_id": "tugantry-resource", "models": userModels})
				case "/key/info":
					_ = json.NewEncoder(w).Encode(map[string]any{"info": map[string]any{"user_id": "tugantry-resource", "models": keyModels, "blocked": false}})
				case "/user/update":
					updates++
					userModels = []string{"model-a", "gateway-added"}
					w.WriteHeader(http.StatusOK)
				case "/key/update":
					updates++
					keyModels = []string{"model-a", "gateway-added"}
					w.WriteHeader(http.StatusOK)
				default:
					t.Fatalf("unexpected path %s", r.URL.Path)
				}
			})
			if err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource"}); err != nil {
				t.Fatal(err)
			}
			expected := 0
			if missing {
				expected = 2
			}
			if updates != expected || store.writes != 0 {
				t.Fatalf("updates=%d writes=%d", updates, store.writes)
			}
		})
	}
}

func TestContainsRequiredModelsDoesNotAcceptMissingModels(t *testing.T) {
	if containsRequiredModels([]string{"extra"}, []string{"model-a"}) || containsRequiredModels(nil, []string{"model-a"}) {
		t.Fatal("missing required model accepted")
	}
}

func TestDirectClientGoalEvaluation(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer sk-direct-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/api/v1/chat/completions" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "complete"}},
			},
		})
	}))
	defer server.Close()

	client, err := NewDirect(server.URL+"/api/v1", "sk-direct-secret", []string{"deepseek-chat"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	client.SetAllowPrivateEndpoints(true)
	if !client.IsDirect() {
		t.Fatal("expected IsDirect() to be true")
	}
	if err := client.ConfigureGoalModel("deepseek-chat"); err != nil {
		t.Fatal(err)
	}
	if err := client.EnsureUser(context.Background(), nil, Principal{ResourceKey: "u1"}); err != nil {
		t.Fatal(err)
	}
	usage, err := client.Usage(context.Background(), "u1")
	if err != nil || usage.Available {
		t.Fatalf("expected direct usage unavailable without error, got %+v err=%v", usage, err)
	}
	eval, err := client.EvaluateGoal(context.Background(), nil, "u1", "finish report", "done and verified", 1)
	if err != nil || eval.Status != "complete" {
		t.Fatalf("eval=%+v err=%v", eval, err)
	}
	if len(paths) != 1 || paths[0] != "/api/v1/chat/completions" {
		t.Fatalf("expected chat completions call directly on non-catalog model, got %v", paths)
	}
}

func TestUpstreamModelTargetAndUpdateModels(t *testing.T) {
	cases := []struct {
		provider      string
		modelID       string
		flashOverride string
		want          string
	}{
		{"deepseek", "deepseek-flash", "", "deepseek/deepseek-chat"},
		{"deepseek", "deepseek-flash", "deepseek/deepseek-v3.2", "deepseek/deepseek-v3.2"},
		{"deepseek", "deepseek-chat", "", "deepseek/deepseek-chat"},
		{"deepseek", "deepseek-reasoner", "", "deepseek/deepseek-reasoner"},
		{"openai-compatible", "qwen-max", "", "openai/qwen-max"},
		{"litellm", "deepseek-chat", "", "openai/deepseek-chat"},
		{"deepseek", "openrouter/deepseek-chat", "", "openrouter/deepseek-chat"},
	}
	for _, tc := range cases {
		if got := UpstreamModelTarget(tc.provider, tc.modelID, tc.flashOverride); got != tc.want {
			t.Fatalf("UpstreamModelTarget(%q, %q, %q)=%q want=%q", tc.provider, tc.modelID, tc.flashOverride, got, tc.want)
		}
	}

	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {})
	client.UpdateModels([]string{"deepseek-flash", "deepseek-reasoner"}, "deepseek-flash")
	models := client.Models()
	if len(models) != 2 || models[0] != "deepseek-flash" || models[1] != "deepseek-reasoner" {
		t.Fatalf("unexpected Models()=%v", models)
	}
	_, goalModel := client.snapshotModels()
	if goalModel != "deepseek-flash" {
		t.Fatalf("expected goalModel=deepseek-flash, got %q", goalModel)
	}
	client.UpdateModels(nil, "")
	if len(client.Models()) != 0 {
		t.Fatalf("expected empty Models() after clearing, got %v", client.Models())
	}
}

func TestSyncModelsDeletesSupersededDBModelsAndRollsBackOnError(t *testing.T) {
	type modelEntry struct {
		id      string
		name    string
		target  string
		apiBase string
		dbModel bool
	}
	entries := []modelEntry{
		{id: "static-yaml-1", name: "legacy-static", target: "deepseek/deepseek-chat", apiBase: "https://api.deepseek.com/v1", dbModel: false},
		{id: "db-old-1", name: "deepseek-flash", target: "deepseek/deepseek-chat", apiBase: "https://api.deepseek.com/v1", dbModel: true},
	}
	var deleted []string
	failSecondNew := false

	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-admin-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/model/info":
			rows := make([]map[string]any, 0, len(entries))
			for _, e := range entries {
				rows = append(rows, map[string]any{
					"model_name":    e.name,
					"litellm_params": map[string]any{"model": e.target, "api_base": e.apiBase},
					"model_info":    map[string]any{"id": e.id, "db_model": e.dbModel},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": rows})
		case "/model/new":
			var body struct {
				ModelName     string `json:"model_name"`
				LiteLLMParams struct {
					Model   string `json:"model"`
					APIBase string `json:"api_base"`
					APIKey  string `json:"api_key"`
				} `json:"litellm_params"`
				ModelInfo struct {
					ID string `json:"id"`
				} `json:"model_info"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if failSecondNew && body.ModelName == "deepseek-reasoner" {
				http.Error(w, "upstream reject", http.StatusInternalServerError)
				return
			}
			if body.LiteLLMParams.APIKey == "" {
				t.Fatalf("expected non-empty api_key in /model/new")
			}
			entries = append(entries, modelEntry{
				id:      body.ModelInfo.ID,
				name:    body.ModelName,
				target:  body.LiteLLMParams.Model,
				apiBase: body.LiteLLMParams.APIBase,
				dbModel: true,
			})
			w.WriteHeader(http.StatusOK)
		case "/model/delete":
			var body struct {
				ID string `json:"id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			deleted = append(deleted, body.ID)
			kept := entries[:0]
			for _, e := range entries {
				if e.id != body.ID {
					kept = append(kept, e)
				}
			}
			entries = kept
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})

	specs := []UpstreamModelSpec{
		{ModelName: "deepseek-flash", TargetModel: "deepseek/deepseek-chat", APIBase: "https://api.deepseek.com/v1/", APIKey: "sk-new-secret-key"},
		{ModelName: "deepseek-reasoner", TargetModel: "deepseek/deepseek-reasoner", APIBase: "https://api.deepseek.com/v1", APIKey: "sk-new-secret-key"},
	}
	if err := client.SyncModels(context.Background(), specs); err != nil {
		t.Fatalf("SyncModels happy path failed: %v", err)
	}
	if len(deleted) != 1 || deleted[0] != "db-old-1" {
		t.Fatalf("expected only db-old-1 deleted (preserving static-yaml-1), got deleted=%v", deleted)
	}
	models, err := client.ProxyModels(context.Background())
	if err != nil || len(models) != 3 {
		t.Fatalf("expected 3 models (static + 2 synced), got %+v err=%v", models, err)
	}

	deleted = nil
	failSecondNew = true
	err = client.SyncModels(context.Background(), specs)
	if err == nil {
		t.Fatal("expected SyncModels to fail on partial /model/new error")
	}
	if len(deleted) != 1 || !strings.HasPrefix(deleted[0], "tugantry-deepseek-flash-") {
		t.Fatalf("expected partial creation rollback via /model/delete, got deleted=%v", deleted)
	}
	if len(entries) != 3 {
		t.Fatalf("expected previous deployments preserved after rollback, got %d entries", len(entries))
	}
}
