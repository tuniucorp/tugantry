package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/chart"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

type chartTestAgent struct {
	*fakeNavigationAgent
	created int
}

func (a *chartTestAgent) AuthenticateChartRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "employee-chart-token"
}

func (a *chartTestAgent) CreateTaskAttachment(_ context.Context, _ string, _ runtime.TaskRef, metadata runtime.Attachment, data []byte) (runtime.Attachment, error) {
	a.created++
	metadata.ID = strings.Repeat(string(rune('0'+a.created)), 32)
	metadata.Size = int64(len(data))
	if a.attachments == nil {
		a.attachments = map[string]runtime.AttachmentContent{}
	}
	a.attachments[metadata.ID] = runtime.AttachmentContent{Attachment: metadata, Data: append([]byte(nil), data...)}
	return metadata, nil
}

func TestRenderChartBindsRuntimeIdentityToOwnedTaskAndStoresPNG(t *testing.T) {
	workerToken := strings.Repeat("w", 32)
	var pngData bytes.Buffer
	imageData := image.NewRGBA(image.Rect(0, 0, 2, 2))
	imageData.Set(0, 0, color.RGBA{R: 20, G: 90, B: 180, A: 255})
	if err := png.Encode(&pngData, imageData); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+workerToken {
			t.Fatal("missing dedicated worker token")
		}
		writeJSON(w, http.StatusOK, chart.Result{Format: "png", MIMEType: "image/png", Width: 2, Height: 2, Data: base64.StdEncoding.EncodeToString(pngData.Bytes()), EChartsOption: json.RawMessage(`{"xAxis":{"type":"category","data":["一月"]},"yAxis":{"type":"value"},"series":[{"type":"bar","data":[1]}]}`)})
	}))
	defer upstream.Close()

	navigation, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer navigation.Close()
	owner := auth.ResourceKey("dev", "employee")
	project, err := navigation.CreateProject(context.Background(), owner, "Charts")
	if err != nil {
		t.Fatal(err)
	}
	task, err := navigation.CreateTask(context.Background(), owner, project.ID, "Render")
	if err != nil {
		t.Fatal(err)
	}
	agent := &chartTestAgent{fakeNavigationAgent: &fakeNavigationAgent{fakeAgent: &fakeAgent{}, Store: navigation}}
	server := devServer(agent)
	server.chart = chart.NewClient(upstream.URL, workerToken, time.Second)

	request := httptest.NewRequest(http.MethodPost, "/internal/v1/charts/render", strings.NewReader(`{"format":"png","spec":{}}`))
	request.Header.Set("Authorization", "Bearer employee-chart-token")
	request.Header.Set("X-TuGantry-Principal", owner)
	request.Header.Set("X-TuGantry-Task-ID", task.ID)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), taskChartURL(task.ID, "22222222222222222222222222222222")) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	cookie := loginCookie(t, server)
	chartRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test"+taskChartURL(task.ID, "22222222222222222222222222222222")+"?format=echarts", nil)
	chartRequest.AddCookie(cookie)
	chartResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(chartResponse, chartRequest)
	if chartResponse.Code != http.StatusOK || chartResponse.Header().Get("Content-Type") != chartArtifactMIMEType || !strings.Contains(chartResponse.Body.String(), `"type":"bar"`) {
		t.Fatalf("interactive status=%d headers=%v body=%s", chartResponse.Code, chartResponse.Header(), chartResponse.Body.String())
	}
	fallbackRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test"+taskChartURL(task.ID, "22222222222222222222222222222222"), nil)
	fallbackRequest.AddCookie(cookie)
	fallbackResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(fallbackResponse, fallbackRequest)
	if fallbackResponse.Code != http.StatusOK || fallbackResponse.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("fallback status=%d headers=%v", fallbackResponse.Code, fallbackResponse.Header())
	}

	forbidden := httptest.NewRequest(http.MethodPost, "/internal/v1/charts/render", strings.NewReader(`{"format":"png","spec":{}}`))
	forbidden.Header.Set("Authorization", "Bearer employee-chart-token")
	forbidden.Header.Set("X-TuGantry-Principal", "other-resource")
	forbidden.Header.Set("X-TuGantry-Task-ID", task.ID)
	denied := httptest.NewRecorder()
	server.Handler().ServeHTTP(denied, forbidden)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("wrong principal status=%d", denied.Code)
	}
}

func TestEChartsOptionValidationRejectsExecutableAndRemoteContent(t *testing.T) {
	if !validEChartsOption(json.RawMessage(`{"tooltip":{"renderMode":"richText"},"series":[{"type":"bar","data":[1,2]}]}`)) {
		t.Fatal("reviewed declarative option must be accepted")
	}
	for _, raw := range []string{
		`{"series":[{"formatter":"{value}"}]}`,
		`{"series":[{"symbol":"image://https://example.com/a.png"}]}`,
		`{"graphic":[{"image":"data:image/png;base64,AAAA"}]}`,
		`{"_transform":{}}`,
		`{"title":{"text":"javascript:alert(1)"}}`,
	} {
		if validEChartsOption(json.RawMessage(raw)) {
			t.Fatalf("unsafe option accepted: %s", raw)
		}
	}
}

func TestRenderChartInlineFallbackWhenWorkerDisabled(t *testing.T) {
	navigation, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer navigation.Close()
	owner := auth.ResourceKey("dev", "employee")
	project, err := navigation.CreateProject(context.Background(), owner, "Charts")
	if err != nil {
		t.Fatal(err)
	}
	task, err := navigation.CreateTask(context.Background(), owner, project.ID, "Inline")
	if err != nil {
		t.Fatal(err)
	}
	agent := &chartTestAgent{fakeNavigationAgent: &fakeNavigationAgent{fakeAgent: &fakeAgent{}, Store: navigation}}
	server := devServer(agent)
	server.chart = chart.NewClient("", "", time.Second)

	disabledReq := httptest.NewRequest(http.MethodPost, "/internal/v1/charts/render", strings.NewReader(`{"format":"png","spec":{}}`))
	disabledReq.Header.Set("Authorization", "Bearer employee-chart-token")
	disabledReq.Header.Set("X-TuGantry-Principal", owner)
	disabledReq.Header.Set("X-TuGantry-Task-ID", task.ID)
	disabledResp := httptest.NewRecorder()
	server.Handler().ServeHTTP(disabledResp, disabledReq)
	if disabledResp.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when chart worker disabled without inlineFallback, got=%d", disabledResp.Code)
	}

	inlineReq := httptest.NewRequest(http.MethodPost, "/internal/v1/charts/render", strings.NewReader(`{"inlineFallback":true,"format":"png","width":640,"height":360,"option":{"xAxis":{"type":"category","data":["A"]},"yAxis":{"type":"value"},"series":[{"type":"bar","data":[10]}]}}`))
	inlineReq.Header.Set("Authorization", "Bearer employee-chart-token")
	inlineReq.Header.Set("X-TuGantry-Principal", owner)
	inlineReq.Header.Set("X-TuGantry-Task-ID", task.ID)
	inlineResp := httptest.NewRecorder()
	server.Handler().ServeHTTP(inlineResp, inlineReq)
	if inlineResp.Code != http.StatusOK || !strings.Contains(inlineResp.Body.String(), taskChartURL(task.ID, "22222222222222222222222222222222")) {
		t.Fatalf("inline status=%d body=%s", inlineResp.Code, inlineResp.Body.String())
	}

	unsafeInlineReq := httptest.NewRequest(http.MethodPost, "/internal/v1/charts/render", strings.NewReader(`{"inlineFallback":true,"format":"png","width":640,"height":360,"option":{"series":[{"formatter":"{value}"}]}}`))
	unsafeInlineReq.Header.Set("Authorization", "Bearer employee-chart-token")
	unsafeInlineReq.Header.Set("X-TuGantry-Principal", owner)
	unsafeInlineReq.Header.Set("X-TuGantry-Task-ID", task.ID)
	unsafeResp := httptest.NewRecorder()
	server.Handler().ServeHTTP(unsafeResp, unsafeInlineReq)
	if unsafeResp.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected unsafe inline option rejection, got=%d", unsafeResp.Code)
	}
}
