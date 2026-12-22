package runtime

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBridgeHistoryNegotiatesProjectionAndPreservesV2(t *testing.T) {
	for _, version := range []int{2, 3} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				q := r.URL.Query()
				if q.Get("format") != "cursor-v2" || q.Get("prefer") != "cursor-v3" {
					t.Errorf("query = %s", r.URL.RawQuery)
				}
				fmt.Fprintf(w, `{"formatVersion":%d,"pagination":"cursor-v%d","state":"ready","snapshot":"s","turns":[{"id":"t","message":"input","events":[]}]}`, version, version)
			}))
			defer server.Close()
			bridge := NewBridge(server.URL, "test-token", time.Second)
			page, err := bridge.TaskHistory(context.Background(), "employee", TaskRef{Key: "abcd", Engine: "pi", HistoryPaginated: true, HistoryFormat: 2, HistoryPreferV3: true})
			if err != nil || page.FormatVersion != version || calls != 1 {
				t.Fatalf("version=%d calls=%d err=%v", page.FormatVersion, calls, err)
			}
		})
	}
}

func TestBridgeHistoryProjectionForwardsScopedDetail(t *testing.T) {
	for _, section := range []string{"content", "process"} {
		t.Run(section, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if q.Get("format") != "cursor-v3" || q.Get("section") != section || q.Get("detail") != "1" || q.Get("before") != "cursor+value" {
					t.Errorf("query=%s", r.URL.RawQuery)
				}
				fmt.Fprint(w, `{"formatVersion":3,"pagination":"cursor-v3","state":"ready","snapshot":"s","turns":[{"id":"t","message":"","events":[],"readCursor":"cursor+value","contentCursor":"next"}]}`)
			}))
			defer server.Close()
			page, err := NewBridge(server.URL, "test-token", time.Second).TaskHistory(context.Background(), "employee", TaskRef{Key: "abcd", Engine: "pi", HistoryPaginated: true, HistoryFormat: 3, HistoryDetail: true, HistorySection: section, HistoryBefore: "cursor+value"})
			if err != nil || len(page.Turns) != 1 || page.Turns[0].ReadCursor != "cursor+value" || page.Turns[0].ContentCursor != "next" {
				t.Fatalf("detail err=%v page=%+v", err, page)
			}
		})
	}
}
