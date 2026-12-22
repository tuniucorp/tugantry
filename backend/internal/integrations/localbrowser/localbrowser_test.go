package localbrowser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateStructuredBrowserOperations(t *testing.T) {
	for _, input := range []Request{{Operation: "open", URL: "https://example.com/path"}, {Operation: "snapshot"}, {Operation: "read"}, {Operation: "get_url"}, {Operation: "get_title"}, {Operation: "tabs"}, {Operation: "select_tab", Tab: "t2"}, {Operation: "click", Selector: "@e1"}, {Operation: "fill", Selector: "#query", Text: "hello"}, {Operation: "press", Key: "Control+a"}, {Operation: "select", Selector: "@e2", Values: []string{"one"}}, {Operation: "scroll", Direction: "down", Pixels: 500}, {Operation: "upload", Selector: "@e3", Files: []string{"tr_0123456789abcdef0123456789abcdef"}}, {Operation: "download", Selector: "@e4", Filename: "result.xlsx"}, {Operation: "screenshot", Full: true}, {Operation: "cookies_metadata"}, {Operation: "cookies_clear"}, {Operation: "devtools"}, {Operation: "dom_get", Selector: "@e5", Property: "href"}} {
		if _, err := Validate(input); err != nil {
			t.Fatalf("input=%+v err=%v", input, err)
		}
	}
	for _, input := range []Request{{Operation: "click"}, {Operation: "eval", Text: "document.cookie"}, {Operation: "connect", Pixels: 9222}, {Operation: "open", URL: "file:///etc/passwd"}, {Operation: "open", URL: "http://127.0.0.1:8080/secret"}, {Operation: "open", URL: "https://user:pass@example.com"}, {Operation: "select_tab", Tab: "../../x"}, {Operation: "read", URL: "https://example.com"}, {Operation: "upload", Selector: "@e1", Files: []string{"../secret"}}, {Operation: "download", Selector: "@e1", Filename: "/tmp/out"}} {
		if _, err := Validate(input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("input=%+v err=%v", input, err)
		}
	}
}

const testTaskScope = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestClientUsesFixedHostDynamicPortAndAdapterToken(t *testing.T) {
	token := strings.Repeat("a", 43)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/browser" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get(TaskScopeHeader) != testTaskScope {
			t.Fatalf("request=%s authorization=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"success":true,"data":{"url":"https://example.com"}}}`))
	}))
	defer server.Close()
	port, _ := strconv.Atoi(strings.TrimPrefix(server.URL, "http://127.0.0.1:"))
	client, err := New("127.0.0.1", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Call(context.Background(), port, token, testTaskScope, Request{Operation: "get_url"})
	if err != nil || result.RoutingMode != "legacy" || !strings.Contains(string(result.Result), "example.com") {
		t.Fatalf("result=%s err=%v", result, err)
	}
}

func TestClientPreservesSafeBrowserFailureCodes(t *testing.T) {
	for _, tc := range []struct {
		body   string
		status int
		want   string
	}{
		{`{"ok":false,"error":"browser_element_not_found"}`, 502, "local_browser_element_not_found"},
		{`{"ok":false,"error":"browser_element_not_visible"}`, 502, "local_browser_element_not_visible"},
		{`{"ok":false,"error":"browser_element_covered"}`, 502, "local_browser_element_covered"},
		{`{"ok":false,"error":"browser_output_too_large"}`, 502, "local_browser_output_too_large"},
		{`{"ok":false,"error":"browser_busy"}`, 429, "local_browser_busy"},
		{`{"ok":false,"error":"browser_command_failed"}`, 502, "local_browser_command_failed"},
		{`{"ok":false,"error":"secret https://private/?token=value"}`, 502, "local_browser_command_failed"},
		{`{"ok":true,"result":{"success":false,"error":"secret"}}`, 200, "local_browser_command_failed"},
		{`{"ok":true,"result":`, 200, "local_browser_invalid_response"},
		{`{"ok":true,"result":{}}`, 200, "local_browser_invalid_response"},
		{`{"ok":true,"result":null}`, 200, "local_browser_invalid_response"},
		{`{"ok":true,"result":{"success":"true"}}`, 200, "local_browser_invalid_response"},
		{`null`, 200, "local_browser_invalid_response"},
		{`{}`, 200, "local_browser_invalid_response"},
		{`private error page`, 401, "local_browser_authorization_failed"},
		{`private error page`, 403, "local_browser_authorization_failed"},
		{`private error page`, 429, "local_browser_busy"},
		{`{"error":"timeout"}`, 502, "local_browser_timeout"},
		{`{"error":"invalid_browser_response"}`, 502, "local_browser_invalid_response"},
	} {
		t.Run(tc.want+tc.body, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			port, _ := strconv.Atoi(strings.TrimPrefix(server.URL, "http://127.0.0.1:"))
			client, _ := New("127.0.0.1", server.Client())
			_, err := client.Call(context.Background(), port, strings.Repeat("a", 43), testTaskScope, Request{Operation: "click", Selector: "@e1"})
			if err == nil || ErrorCode(err) != tc.want || calls.Load() != 1 || strings.Contains(err.Error(), "secret") {
				t.Fatalf("err=%v want=%s calls=%d", err, tc.want, calls.Load())
			}
		})
	}
}

type browserRoundTripFunc func(*http.Request) (*http.Response, error)

func (f browserRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type browserReadFailure struct{ err error }

func (b browserReadFailure) Read([]byte) (int, error) { return 0, b.err }

func TestClientClassifiesTransportAndBodyReadFailures(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		sendError, readError error
		want                 string
	}{
		{name: "connection", sendError: errors.New("synthetic private connection"), want: "local_browser_transport_failed"},
		{name: "request timeout", sendError: context.DeadlineExceeded, want: "local_browser_timeout"},
		{name: "body timeout", readError: context.DeadlineExceeded, want: "local_browser_timeout"},
		{name: "body broken", readError: io.ErrUnexpectedEOF, want: "local_browser_transport_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				if tc.sendError != nil {
					return nil, tc.sendError
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(browserReadFailure{tc.readError})}, nil
			})})
			_, err := client.Call(context.Background(), 24871, strings.Repeat("a", 43), testTaskScope, Request{Operation: "snapshot"})
			if ErrorCode(err) != tc.want || ErrorStage(err) != "transport" || calls != 1 {
				t.Fatalf("code=%s stage=%s calls=%d", ErrorCode(err), ErrorStage(err), calls)
			}
		})
	}
}

func TestClientRejectsOversizedConnectorResponse(t *testing.T) {
	client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", maxResponseBytes+1)))}, nil
	})})
	_, err := client.Call(context.Background(), 24871, strings.Repeat("a", 43), testTaskScope, Request{Operation: "snapshot"})
	if ErrorCode(err) != "local_browser_output_too_large" {
		t.Fatalf("err=%v", err)
	}
}

func TestOpenFileImportStreams100MiBWithBoundedReadAhead(t *testing.T) {
	const maxFileSize = 100 << 20
	const upstreamPrefix = `{"ok":true,"result":{"data":"`
	const taskAdminPrefix = `{"operation":"import","result":{"data":"`
	const suffix = `"}}`
	encodedLen := base64.StdEncoding.EncodedLen(maxFileSize)
	if encodedLen+4096 >= maxFileResponseBytes || maxResponseBytes != 32<<20 {
		t.Fatal("file envelope budget or browser response budget changed unexpectedly")
	}

	// Use a shared block so the fixture does not allocate a 133 MiB string.
	block := strings.Repeat("A", 64<<10)
	pieces := []io.Reader{strings.NewReader(upstreamPrefix)}
	for remaining := encodedLen - 2; remaining > 0; remaining -= len(block) {
		pieces = append(pieces, strings.NewReader(block[:min(remaining, len(block))]))
	}
	pieces = append(pieces, strings.NewReader("=="+suffix))
	var readAhead fileByteCounter
	token := strings.Repeat("a", 43)
	id := "tr_" + strings.Repeat("b", 32)
	client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "127.0.0.1:24872" || r.URL.Path != "/v1/files" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Fatal("file import did not use the registered adapter endpoint and token")
		}
		var request FileRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Operation != "import" || request.TransferID != id {
			t.Fatalf("request=%+v error=%v", request, err)
		}
		return &http.Response{
			StatusCode:    http.StatusOK,
			ContentLength: int64(len(upstreamPrefix) + encodedLen + len(suffix)),
			Body:          io.NopCloser(io.TeeReader(io.MultiReader(pieces...), &readAhead)),
		}, nil
	})})
	body, length, err := client.OpenFileImport(context.Background(), 24872, token, id)
	if err != nil {
		t.Fatalf("100 MiB file response rejected: %v", err)
	}
	defer body.Close()
	if readAhead > 4<<10 || length != int64(len(taskAdminPrefix)+encodedLen+len(suffix)) {
		t.Fatalf("read ahead=%d bytes, content length=%d", readAhead, length)
	}
	prefix := make([]byte, len(taskAdminPrefix))
	if _, err := io.ReadFull(body, prefix); err != nil || string(prefix) != taskAdminPrefix {
		t.Fatalf("task-admin prefix=%q error=%v", prefix, err)
	}
	bytes, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding.Strict(), io.LimitReader(body, int64(encodedLen))))
	if err != nil || bytes != maxFileSize {
		t.Fatalf("decoded bytes=%d, err=%v", bytes, err)
	}
	tail := make([]byte, len(suffix))
	if _, err := io.ReadFull(body, tail); err != nil || string(tail) != suffix {
		t.Fatalf("task-admin suffix=%q error=%v", tail, err)
	}
	if extra, err := io.Copy(io.Discard, body); err != nil || extra != 0 {
		t.Fatalf("unexpected response tail: bytes=%d error=%v", extra, err)
	}
}

type fileByteCounter int64

func (counter *fileByteCounter) Write(p []byte) (int, error) {
	*counter += fileByteCounter(len(p))
	return len(p), nil
}

func TestOpenFileImportRejectsUnavailableOrUnboundedResponses(t *testing.T) {
	const success = `{"ok":true,"result":{"data":"YWJj"}}`
	for _, tc := range []struct {
		name, body string
		status     int
		length     int64
	}{
		{"upstream rejection", success, http.StatusForbidden, int64(len(success))},
		{"missing length", success, http.StatusOK, -1},
		{"exceeds budget", success, http.StatusOK, maxFileResponseBytes + 1},
		{"failed envelope", `{"ok":false,"result":{}}`, http.StatusOK, 32},
		{"non-object result", `{"ok":true,"result":null}`, http.StatusOK, 32},
		{"malformed prefix", `{"ok":true,"result":`, http.StatusOK, 32},
		{"oversized prefix", strings.Repeat(" ", 4<<10) + success, http.StatusOK, int64(4<<10 + len(success))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, ContentLength: tc.length, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})})
			body, length, err := client.OpenFileImport(context.Background(), 24872, strings.Repeat("a", 43), "tr_"+strings.Repeat("b", 32))
			if !errors.Is(err, ErrUnavailable) || length != 0 || body != nil {
				t.Fatalf("length=%d body=%v error=%v", length, body, err)
			}
		})
	}
}

func TestClientTimeoutIsDistinct(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() { close(release); server.Close() }()
	port, _ := strconv.Atoi(strings.TrimPrefix(server.URL, "http://127.0.0.1:"))
	client, _ := New("127.0.0.1", server.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := client.Call(ctx, port, strings.Repeat("a", 43), testTaskScope, Request{Operation: "snapshot"})
	if ErrorCode(err) != "local_browser_timeout" {
		t.Fatalf("error=%v", err)
	}
}

func TestVisibleTextCompatibilityIsNarrowAndNeverRetries(t *testing.T) {
	for _, tc := range []struct {
		name, property, body, want string
		status                     int
	}{
		{"new connector", "visible_text", `{"ok":true,"result":{"success":true,"data":{"visible_text":""}}}`, "", 200},
		{"missing value", "visible_text", `{"ok":true,"result":{"success":true,"data":{"text":"hidden"}}}`, "local_browser_invalid_response", 200},
		{"null value", "visible_text", `{"ok":true,"result":{"success":true,"data":{"visible_text":null}}}`, "local_browser_invalid_response", 200},
		{"non-string value", "visible_text", `{"ok":true,"result":{"success":true,"data":{"visible_text":7}}}`, "local_browser_invalid_response", 200},
		{"old connector", "visible_text", `{"error":"invalid_browser_property"}`, "local_browser_operation_unsupported", 400},
		{"old property", "text", `{"error":"invalid_browser_property"}`, "invalid_local_browser_request", 400},
		{"other rejection", "visible_text", `{"error":"invalid_browser_request"}`, "invalid_local_browser_request", 400},
		{"bad proxy page", "visible_text", `private proxy page`, "invalid_local_browser_request", 400},
		{"no broad mapping", "visible_text", `{"error":"invalid_browser_property"}`, "local_browser_command_failed", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				body, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(body), `"property":"`+tc.property+`"`) {
					t.Fatal(string(body))
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})})
			raw, err := client.Call(context.Background(), 24871, strings.Repeat("a", 43), testTaskScope, Request{Operation: "dom_get", Selector: "@e3", Property: tc.property})
			if tc.want == "" {
				if err != nil || !strings.Contains(string(raw.Result), `"visible_text":""`) {
					t.Fatalf("raw=%s err=%v", raw, err)
				}
			} else if err == nil || ErrorCode(err) != tc.want {
				t.Fatalf("err=%v want=%s", err, tc.want)
			}
			if calls != 1 {
				t.Fatalf("calls=%d", calls)
			}
		})
	}
	for _, input := range []Request{
		{Operation: "dom_get", Selector: "body", Property: "visible-text"},
		{Operation: "dom_get", Selector: "body", Property: "visible_text", Text: "script"},
		{Operation: "dom_get", Selector: "", Property: "visible_text"},
	} {
		if _, err := Validate(input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %+v", input)
		}
	}
}

func TestCountReadValidatesNumericResultAndNeverFallsBack(t *testing.T) {
	input := Request{Operation: "dom_get", Selector: "xpath=//div[@class='card']", Property: "count"}
	if _, err := Validate(input); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body, want string
		status           int
	}{
		{"zero", `{"ok":true,"result":{"success":true,"data":{"count":0}}}`, "", 200},
		{"window", `{"ok":true,"result":{"success":true,"data":{"count":9}}}`, "", 200},
		{"max safe", `{"ok":true,"result":{"success":true,"data":{"count":9007199254740991}}}`, "", 200},
		{"missing", `{"ok":true,"result":{"success":true,"data":{"html":"不可代用"}}}`, "local_browser_invalid_response", 200},
		{"null", `{"ok":true,"result":{"success":true,"data":{"count":null}}}`, "local_browser_invalid_response", 200},
		{"string", `{"ok":true,"result":{"success":true,"data":{"count":"9"}}}`, "local_browser_invalid_response", 200},
		{"boolean", `{"ok":true,"result":{"success":true,"data":{"count":true}}}`, "local_browser_invalid_response", 200},
		{"negative", `{"ok":true,"result":{"success":true,"data":{"count":-1}}}`, "local_browser_invalid_response", 200},
		{"fraction", `{"ok":true,"result":{"success":true,"data":{"count":1.5}}}`, "local_browser_invalid_response", 200},
		{"unsafe", `{"ok":true,"result":{"success":true,"data":{"count":9007199254740992}}}`, "local_browser_invalid_response", 200},
		{"old connector", `{"error":"invalid_browser_property"}`, "local_browser_operation_unsupported", 400},
		{"other rejection", `{"error":"invalid_browser_request"}`, "invalid_local_browser_request", 400},
		{"no broad mapping", `{"error":"invalid_browser_property"}`, "local_browser_command_failed", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				body, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(body), `"property":"count"`) || strings.Contains(string(body), `"script"`) {
					t.Fatal(string(body))
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})})
			raw, err := client.Call(context.Background(), 24871, strings.Repeat("a", 43), testTaskScope, input)
			if tc.want == "" {
				if err != nil || !strings.Contains(string(raw.Result), `"count":`) {
					t.Fatalf("raw=%s err=%v", raw, err)
				}
			} else if err == nil || ErrorCode(err) != tc.want {
				t.Fatalf("err=%v want=%s", err, tc.want)
			}
			if calls != 1 {
				t.Fatalf("calls=%d", calls)
			}
		})
	}
	for _, invalid := range []Request{
		{Operation: "dom_get", Selector: "", Property: "count"},
		{Operation: "dom_get", Selector: "body", Property: "count", Text: "script"},
	} {
		if _, err := Validate(invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %+v", invalid)
		}
	}
}

func TestTargetedScrollAndPosition(t *testing.T) {
	for _, input := range []Request{{Operation: "scroll", Direction: "down", Pixels: 500, Selector: "#shelf"}, {Operation: "dom_get", Property: "scroll_position", Selector: "#shelf"}} {
		if _, err := Validate(input); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []string{`{"x":0,"y":12.5}`, `{"x":-2,"y":0}`, `{"x":0,"y":null}`, `{"x":0}`, `{"x":"0","y":2}`, `{"x":true,"y":2}`, `{"x":0,"y":2,"z":1}`, `null`} {
		calls := 0
		client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"property":"scroll_position"`) || !strings.Contains(string(body), `"selector":"#shelf"`) {
				t.Fatal(string(body))
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"success":true,"data":{"scroll_position":` + value + `}}}`))}, nil
		})})
		_, err := client.Call(context.Background(), 24871, strings.Repeat("a", 43), testTaskScope, Request{Operation: "dom_get", Property: "scroll_position", Selector: "#shelf"})
		good := value == `{"x":0,"y":12.5}` || value == `{"x":-2,"y":0}`
		if good && err != nil || !good && (err == nil || ErrorCode(err) != "local_browser_invalid_response") {
			t.Fatalf("%s: %v", value, err)
		}
		if calls != 1 {
			t.Fatal(calls)
		}
	}
	for _, input := range []Request{{Operation: "scroll", Direction: "down", Pixels: 1, Selector: "x\ny"}, {Operation: "scroll", Direction: "down", Pixels: 1, Selector: "#shelf", Text: "private"}, {Operation: "dom_get", Selector: "#shelf", Property: "scroll_position", Text: "private"}} {
		if _, err := Validate(input); err == nil {
			t.Fatalf("accepted %+v", input)
		}
	}
}

func TestOldConnectorRejectsTargetedScrollWithoutRetry(t *testing.T) {
	for _, tc := range []struct{ name, selector, rejection, want string }{
		{"old targeted scroll", "#shelf", "invalid_browser_request", "local_browser_operation_unsupported"},
		{"plain scroll", "", "invalid_browser_request", "invalid_local_browser_request"},
		{"invalid direction", "#shelf", "invalid_browser_scroll", "invalid_local_browser_request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				var sent Request
				if err := json.NewDecoder(r.Body).Decode(&sent); err != nil || sent.Selector != tc.selector || sent.Operation != "scroll" {
					t.Fatalf("unexpected scroll request: %+v, %v", sent, err)
				}
				body := `{"error":"` + tc.rejection + `"}`
				return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			_, err := client.Call(context.Background(), 24871, strings.Repeat("a", 43), testTaskScope, Request{Operation: "scroll", Selector: tc.selector, Direction: "down", Pixels: 80})
			if ErrorCode(err) != tc.want || calls != 1 {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
		})
	}
}

func TestClickOptionUsesOneScopedWriteAndRequiresClickReceipt(t *testing.T) {
	input := Request{Operation: "click_option", Selector: "@e2", RowSelector: ".option", Text: "完整名称"}
	for _, tc := range []struct {
		name, body, code string
		status           int
	}{
		{"confirmed", `{"ok":true,"result":{"success":true,"data":{"clicked":true}}}`, "", 200},
		{"absent", `{"ok":true,"result":{"success":true,"data":{}}}`, "local_browser_invalid_response", 200},
		{"false", `{"ok":true,"result":{"success":true,"data":{"clicked":false}}}`, "local_browser_invalid_response", 200},
		{"malformed", `{"ok":true,"result":{"success":true,"data":{"clicked":"true"}}}`, "local_browser_invalid_response", 200},
		{"old connector", `{"error":"invalid_browser_request"}`, "local_browser_operation_unsupported", 400},
		{"ambiguous", `{"error":"browser_element_ambiguous"}`, "local_browser_element_ambiguous", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				var payload Request
				if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Operation != input.Operation ||
					payload.Selector != input.Selector || payload.RowSelector != input.RowSelector || payload.Text != input.Text ||
					r.Header.Get(TaskScopeHeader) != testTaskScope {
					t.Fatal("option request lost its target or task")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})})
			_, err := client.Call(context.Background(), 24871, strings.Repeat("a", 43), testTaskScope, input)
			if calls != 1 || (tc.code == "" && err != nil) || (tc.code != "" && (err == nil || ErrorCode(err) != tc.code)) {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
	for _, mutate := range []func(*Request){
		func(r *Request) { r.RowSelector = "\t" },
		func(r *Request) { r.Text = " " },
		func(r *Request) { r.Text = strings.Repeat("字", 86) },
		func(r *Request) { r.URL = "https://example.test" },
		func(r *Request) { r.Operation = "click" },
	} {
		invalid := input
		mutate(&invalid)
		if _, err := Validate(invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %+v", invalid)
		}
	}
}

func TestSetOptionStateAndFrameScopeValidationAndCompatibility(t *testing.T) {
	doc := strings.Repeat("a", 64)
	valid := Request{
		Operation:             "set_option_state",
		Selector:              ".combo-p",
		RowSelector:           ".tree-node",
		Text:                  "收团款",
		DesiredState:          "checked",
		TargetSelector:        ".tree-checkbox",
		CheckedSelector:       ".tree-checkbox1",
		UncheckedSelector:     ".tree-checkbox0",
		IndeterminateSelector: ".tree-checkbox2",
		Ancestors:             []string{"收款类型"},
		FrameRef:              "@e12",
		FrameDocument:         doc,
	}
	if _, err := Validate(valid); err != nil {
		t.Fatalf("valid set_option_state rejected: %v", err)
	}
	for _, extraValid := range []Request{
		{Operation: "click_option", Selector: ".combo-p", RowSelector: ".tree-node", Text: "收款类型", TargetSelector: ".tree-hit", Ancestors: []string{"根"}, FrameRef: "@e3", FrameDocument: doc},
		{Operation: "dom_get", Selector: ".combo-p", Property: "html", FrameRef: "@e3", FrameDocument: doc},
		{Operation: "click", Selector: ".btn", FrameRef: "@e3"},
		{Operation: "scroll", Direction: "down", Pixels: 200, FrameRef: "@e3"},
	} {
		if _, err := Validate(extraValid); err != nil {
			t.Fatalf("valid scoped request rejected: %+v err=%v", extraValid, err)
		}
	}

	goodReceipt := `{"ok":true,"result":{"success":true,"data":{"clicked":true,"changed":true,"before":"unchecked","after":"checked","stateVerified":true,"panelClosedAfterClick":false,"checkedCount":2,"checkedLabels":["收款类型","收团款"],"checkedTruncated":false,"frameDocument":"` + doc + `"}}}`
	for _, tc := range []struct {
		name, body, want string
		status           int
		req              Request
	}{
		{"verified checked", goodReceipt, "", 200, valid},
		{"missing checkedLabels", `{"ok":true,"result":{"success":true,"data":{"clicked":true,"changed":true,"before":"unchecked","after":"checked","stateVerified":true,"panelClosedAfterClick":false,"checkedCount":1,"checkedTruncated":false}}}`, "local_browser_invalid_response", 200, valid},
		{"bad before enum", `{"ok":true,"result":{"success":true,"data":{"clicked":true,"changed":true,"before":"unknown","after":"checked","stateVerified":true,"panelClosedAfterClick":false,"checkedCount":1,"checkedLabels":[],"checkedTruncated":false}}}`, "local_browser_invalid_response", 200, valid},
		{"old connector rejects set_option_state", `{"error":"invalid_browser_request"}`, "local_browser_operation_unsupported", 400, valid},
		{"old connector rejects frameRef on dom_get", `{"error":"invalid_browser_request"}`, "local_browser_operation_unsupported", 400, Request{Operation: "dom_get", Selector: ".combo-p", Property: "html", FrameRef: "@e5"}},
		{"old connector rejects frameRef on click", `{"error":"invalid_browser_request"}`, "local_browser_operation_unsupported", 400, Request{Operation: "click", Selector: ".btn", FrameRef: "@e5"}},
		{"frame changed", `{"ok":false,"error":"browser_frame_changed"}`, "local_browser_frame_changed", 502, valid},
		{"state unverifiable", `{"ok":false,"error":"browser_option_state_unverifiable"}`, "local_browser_option_state_unverifiable", 502, valid},
		{"state not updated", `{"ok":false,"error":"browser_option_state_not_updated"}`, "local_browser_option_state_not_updated", 502, valid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client, _ := New("127.0.0.1", &http.Client{Transport: browserRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})})
			_, err := client.Call(context.Background(), 24871, strings.Repeat("a", 43), testTaskScope, tc.req)
			if calls != 1 || (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || ErrorCode(err) != tc.want)) {
				t.Fatalf("calls=%d err=%v want=%s", calls, err, tc.want)
			}
		})
	}

	for _, invalid := range []Request{
		{Operation: "set_option_state", Selector: ".combo-p", RowSelector: ".tree-node", Text: "收团款", DesiredState: "toggle"},
		{Operation: "set_option_state", Selector: ".combo-p", RowSelector: ".tree-node", Text: "收团款", DesiredState: "checked", FrameDocument: doc},
		{Operation: "set_option_state", Selector: ".combo-p", RowSelector: ".tree-node", Text: "收团款", DesiredState: "checked", FrameRef: "@e0"},
		{Operation: "set_option_state", Selector: ".combo-p", RowSelector: ".tree-node", Text: "收团款", DesiredState: "checked", FrameRef: "@e1", FrameDocument: "not-hex"},
		{Operation: "set_option_state", Selector: ".combo-p", RowSelector: ".tree-node", Text: "收团款", DesiredState: "checked", Ancestors: []string{"a", "b", "c", "d", "e", "f", "g"}},
		{Operation: "dom_get", Selector: ".combo-p", Property: "html", FrameDocument: doc},
		{Operation: "fill", Selector: "#x", Text: "1", FrameRef: "@e1"},
		{Operation: "click", Selector: ".x", TargetSelector: ".y"},
	} {
		if _, err := Validate(invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted invalid request: %+v", invalid)
		}
	}
}
