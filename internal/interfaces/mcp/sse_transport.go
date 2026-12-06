package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/benoitpetit/mira/internal/security"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/server"
)

type SSEServer struct {
	mcp            server.MCPServer
	address, token string
	sessions       sync.Map
	admissionMu    sync.Mutex
	stopping       bool
	srv            *http.Server
}
type sseSession struct {
	mu      sync.Mutex
	writer  http.ResponseWriter
	flusher http.Flusher
	done    chan struct{}
	once    sync.Once
}

func NewSSEServer(m server.MCPServer, address, token string) *SSEServer {
	s := &SSEServer{mcp: m, address: address, token: token}
	s.srv = &http.Server{Addr: address, Handler: s, ReadHeaderTimeout: 10 * time.Second}
	return s
}
func (s *SSEServer) Start() error {
	return s.srv.ListenAndServe()
}
func (s *SSEServer) Shutdown(ctx context.Context) error {
	s.admissionMu.Lock()
	s.stopping = true
	s.sessions.Range(func(_, v any) bool {
		session := v.(*sseSession)
		session.once.Do(func() { close(session.done) })
		return true
	})
	s.admissionMu.Unlock()
	if s.srv != nil {
		return s.srv.Shutdown(ctx)
	}
	return nil
}
func (s *SSEServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := security.ValidateAuthenticatedRequest(r, s.address, s.token); err != nil {
		if err == security.ErrInvalidHost {
			http.Error(w, "forbidden", http.StatusForbidden)
		} else {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
		return
	}
	switch r.URL.Path {
	case "/sse":
		s.stream(w, r)
	case "/message":
		s.message(w, r)
	default:
		http.NotFound(w, r)
	}
}
func (s *SSEServer) stream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	s.admissionMu.Lock()
	if s.stopping {
		s.admissionMu.Unlock()
		http.Error(w, "server shutting down", http.StatusServiceUnavailable)
		return
	}
	id := uuid.NewString()
	session := &sseSession{writer: w, flusher: flusher, done: make(chan struct{})}
	s.sessions.Store(id, session)
	s.admissionMu.Unlock()
	defer s.sessions.Delete(id)
	session.mu.Lock()
	//nolint:gosec // G705: this is an SSE URL, not HTML; net/http parses and validates the Host field.
	_, err := fmt.Fprintf(session.writer, "event: endpoint\ndata: http://%s/message?sessionId=%s\n\n", r.Host, id)
	if err == nil {
		session.flusher.Flush()
	}
	session.mu.Unlock()
	if err != nil {
		session.once.Do(func() { close(session.done) })
		return
	}
	select {
	case <-r.Context().Done():
	case <-session.done:
	}
	session.once.Do(func() { close(session.done) })
	//nolint:staticcheck // SA2001: acquire and release waits for in-flight message writes before deleting this session.
	session.mu.Lock()
	session.mu.Unlock() //nolint:staticcheck,gocritic // SA2001/badLock: this pair waits for active session writers.
}
func (s *SSEServer) message(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeHTTPRPCError(w, nil, 400, -32600, "Method not allowed")
		return
	}
	id := r.URL.Query().Get("sessionId")
	value, ok := s.sessions.Load(id)
	if !ok {
		writeHTTPRPCError(w, nil, 400, -32602, "Invalid session ID")
		return
	}
	var request server.JSONRPCRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
		writeHTTPRPCError(w, nil, 400, -32700, "Parse error")
		return
	}
	if request.JSONRPC != jsonRPCVersion {
		writeHTTPRPCError(w, request.ID, 400, -32600, "Invalid JSON-RPC version")
		return
	}
	result, err := s.mcp.Request(r.Context(), request.Method, request.Params)
	if err != nil {
		writeHTTPRPCError(w, request.ID, 400, -32603, err.Error())
		return
	}
	response := server.JSONRPCResponse{JSONRPC: jsonRPCVersion, ID: request.ID, Result: result}
	data, err := json.Marshal(response)
	if err != nil {
		http.Error(w, "internal error", 500)
		return
	}
	session := value.(*sseSession)
	session.mu.Lock()
	select {
	case <-session.done:
		session.mu.Unlock()
		http.Error(w, "session closed", http.StatusGone)
		return
	default:
	}
	_, err = fmt.Fprintf(session.writer, "event: message\ndata: %s\n\n", data)
	if err == nil {
		session.flusher.Flush()
	}
	session.mu.Unlock()
	if err != nil {
		http.Error(w, "session closed", http.StatusGone)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write(data)
}
