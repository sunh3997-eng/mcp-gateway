package proxy_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/sunh3997-eng/mcp-gateway/internal/audit"
	"github.com/sunh3997-eng/mcp-gateway/internal/auth"
	"github.com/sunh3997-eng/mcp-gateway/internal/billing"
	"github.com/sunh3997-eng/mcp-gateway/internal/config"
	"github.com/sunh3997-eng/mcp-gateway/internal/proxy"
)

// stubDB returns a path to a throwaway SQLite database for the test.
func stubDB(t *testing.T) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	// Pre-create tables so audit.New / billing.New succeed.
	db, err := sql.Open("sqlite", f.Name())
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	return f.Name()
}

func newTestHandler(t *testing.T, upstreams []config.UpstreamConfig) *proxy.Handler {
	t.Helper()
	dbPath := stubDB(t)
	al, err := audit.New(dbPath)
	if err != nil {
		t.Fatalf("audit.New: %v", err)
	}
	t.Cleanup(func() { al.Close() })

	m, err := billing.New(dbPath)
	if err != nil {
		t.Fatalf("billing.New: %v", err)
	}
	t.Cleanup(func() { m.Close() })

	return proxy.New(upstreams, al, m)
}

func TestProxy_ForwardsToMatchingUpstream(t *testing.T) {
	// Start a mock upstream that echoes a valid JSON-RPC response.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[]}}`)
	}))
	defer upstream.Close()

	h := newTestHandler(t, []config.UpstreamConfig{
		{
			Name:        "mock",
			URL:         upstream.URL,
			PathPrefix:  "/mcp/mock",
			StripPrefix: true,
			TimeoutSecs: 5,
		},
	})

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp/mock/rpc", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := auth.WithUserID(req.Context(), "testuser")
	req = req.WithContext(ctx)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d — body: %s", w.Code, w.Body.String())
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response is not valid JSON: %v", err)
	}
	if resp["jsonrpc"] != "2.0" {
		t.Errorf("expected jsonrpc=2.0, got %v", resp["jsonrpc"])
	}
}

func TestProxy_NoMatchingUpstream_Returns502(t *testing.T) {
	h := newTestHandler(t, []config.UpstreamConfig{
		{Name: "other", URL: "http://other:9999", PathPrefix: "/mcp/other"},
	})

	req := httptest.NewRequest(http.MethodPost, "/mcp/unknown/rpc", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d", w.Code)
	}

	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response must be JSON: %v", err)
	}
	errBlock, _ := resp["error"].(map[string]interface{})
	if errBlock == nil {
		t.Fatal("expected error block in JSON-RPC response")
	}
	if errBlock["code"].(float64) != -32002 {
		t.Errorf("expected error code -32002, got %v", errBlock["code"])
	}
}

func TestProxy_StripPrefixForwarding(t *testing.T) {
	var receivedPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer upstream.Close()

	h := newTestHandler(t, []config.UpstreamConfig{
		{Name: "svc", URL: upstream.URL, PathPrefix: "/mcp/svc", StripPrefix: true, TimeoutSecs: 5},
	})

	req := httptest.NewRequest(http.MethodPost, "/mcp/svc/tools/call", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if receivedPath != "/tools/call" {
		t.Errorf("expected upstream to receive /tools/call, got %q", receivedPath)
	}
}

func TestProxy_UpstreamDown_Returns502(t *testing.T) {
	h := newTestHandler(t, []config.UpstreamConfig{
		{Name: "dead", URL: "http://127.0.0.1:1", PathPrefix: "/mcp/dead", TimeoutSecs: 1},
	})

	req := httptest.NewRequest(http.MethodPost, "/mcp/dead/rpc", strings.NewReader(`{}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusBadGateway {
		t.Errorf("expected 502 for unreachable upstream, got %d", w.Code)
	}
}
