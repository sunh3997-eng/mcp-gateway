// Package proxy implements the core MCP JSON-RPC reverse proxy.
package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/sunh3997-eng/mcp-gateway/internal/audit"
	"github.com/sunh3997-eng/mcp-gateway/internal/auth"
	"github.com/sunh3997-eng/mcp-gateway/internal/billing"
	"github.com/sunh3997-eng/mcp-gateway/internal/config"
)

// rpcRequest is used for minimal parsing of the incoming JSON-RPC envelope.
type rpcRequest struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      interface{} `json:"id"`
	Method  string      `json:"method"`
}

// Handler is an http.Handler that proxies MCP requests to configured upstreams.
type Handler struct {
	upstreams []config.UpstreamConfig
	clients   map[string]*http.Client
	audit     *audit.Logger
	billing   *billing.Meter
}

// New creates a Handler.
func New(upstreams []config.UpstreamConfig, al *audit.Logger, m *billing.Meter) *Handler {
	h := &Handler{
		upstreams: upstreams,
		clients:   make(map[string]*http.Client),
		audit:     al,
		billing:   m,
	}
	for _, u := range upstreams {
		h.clients[u.Name] = &http.Client{
			Timeout: time.Duration(u.TimeoutSecs) * time.Second,
		}
	}
	return h
}

// ServeHTTP implements http.Handler.  The handler is typically mounted at
// /mcp/* so r.URL.Path starts with "/mcp/".
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	upstream, ok := h.matchUpstream(r.URL.Path)
	if !ok {
		writeRPCError(w, nil, http.StatusBadGateway, -32002,
			fmt.Sprintf("no upstream configured for path %s", r.URL.Path))
		return
	}
	h.forward(w, r, upstream)
}

// matchUpstream returns the first upstream whose PathPrefix matches path.
func (h *Handler) matchUpstream(path string) (config.UpstreamConfig, bool) {
	for _, u := range h.upstreams {
		if strings.HasPrefix(path, u.PathPrefix) {
			return u, true
		}
	}
	return config.UpstreamConfig{}, false
}

func (h *Handler) forward(w http.ResponseWriter, r *http.Request, upstream config.UpstreamConfig) {
	start := time.Now()

	// Buffer the body so we can (a) parse the method and (b) forward it.
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20)) // 4 MiB max
	if err != nil {
		writeRPCError(w, nil, http.StatusBadRequest, -32700, "failed to read request body")
		return
	}

	var rpc rpcRequest
	_ = json.Unmarshal(body, &rpc) // best-effort; proceed even on parse failure

	// Build the upstream path.
	targetPath := r.URL.Path
	if upstream.StripPrefix {
		targetPath = strings.TrimPrefix(targetPath, upstream.PathPrefix)
		if targetPath == "" || targetPath[0] != '/' {
			targetPath = "/" + targetPath
		}
	}

	targetURL := upstream.URL + targetPath
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	upstreamReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bytes.NewReader(body))
	if err != nil {
		writeRPCError(w, rpc.ID, http.StatusInternalServerError, -32603, "failed to build upstream request")
		return
	}

	copyHeaders(upstreamReq.Header, r.Header)
	upstreamReq.Header.Set("X-Forwarded-For", r.RemoteAddr)
	upstreamReq.Header.Set("X-Forwarded-Host", r.Host)
	upstreamReq.Header.Set("X-Gateway-Request-ID", middleware.GetReqID(r.Context()))

	client := h.clients[upstream.Name]
	resp, err := client.Do(upstreamReq)

	statusCode := http.StatusBadGateway
	errMsg := ""

	if err != nil {
		errMsg = err.Error()
		slog.Warn("proxy: upstream request failed",
			"upstream", upstream.Name,
			"path", targetPath,
			"error", err,
		)
		writeRPCError(w, rpc.ID, statusCode, -32002, "upstream unavailable")
	} else {
		defer resp.Body.Close()
		statusCode = resp.StatusCode

		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		if _, copyErr := io.Copy(w, resp.Body); copyErr != nil {
			slog.Warn("proxy: failed to copy response body", "error", copyErr)
		}
	}

	latency := time.Since(start)
	userID, _ := auth.UserIDFromContext(r.Context())

	h.audit.Log(audit.Entry{
		RequestID:  middleware.GetReqID(r.Context()),
		UserID:     userID,
		Method:     rpc.Method,
		Upstream:   upstream.Name,
		Path:       r.URL.Path,
		StatusCode: statusCode,
		LatencyMS:  latency.Milliseconds(),
		ErrMsg:     errMsg,
	})

	if userID != "" && userID != "anonymous" {
		h.billing.Record(userID)
	}
}

// copyHeaders copies relevant headers from src to dst, skipping hop-by-hop headers.
func copyHeaders(dst, src http.Header) {
	hopByHop := map[string]bool{
		"Connection":          true,
		"Keep-Alive":          true,
		"Proxy-Authenticate":  true,
		"Proxy-Authorization": true,
		"Te":                  true,
		"Trailers":            true,
		"Transfer-Encoding":   true,
		"Upgrade":             true,
	}
	for k, vs := range src {
		if hopByHop[k] {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

// writeRPCError writes a JSON-RPC 2.0 error response.
func writeRPCError(w http.ResponseWriter, id interface{}, httpStatus, rpcCode int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(httpStatus)
	resp := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]interface{}{
			"code":    rpcCode,
			"message": msg,
		},
	}
	_ = json.NewEncoder(w).Encode(resp)
}
