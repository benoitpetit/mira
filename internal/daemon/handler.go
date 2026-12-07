package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/security"
	"github.com/mark3labs/mcp-go/server"
)

type AgentEventHandler func(context.Context, agentbridge.Event) (agentbridge.Result, error)
type AgentCaptureHandler func(context.Context, agentbridge.CaptureInput) error
type OperationHandler func(context.Context, string, json.RawMessage) (any, error)

type operationRequest struct {
	Name    string          `json:"name"`
	Payload json.RawMessage `json:"payload"`
}

// Handler exposes MCP and hook event operations over authenticated HTTP.
type Handler struct {
	mcpServer    server.MCPServer
	bindAddress  string
	token        string
	agentEvent   AgentEventHandler
	agentCapture AgentCaptureHandler
	operation    OperationHandler
	shutdown     func()
}

func NewHandler(mcpServer server.MCPServer, bindAddress, token string, agentEvent AgentEventHandler, shutdown func()) http.Handler {
	return NewHandlerWithCapture(mcpServer, bindAddress, token, agentEvent, shutdown, nil)
}

func NewHandlerWithCapture(mcpServer server.MCPServer, bindAddress, token string, agentEvent AgentEventHandler, shutdown func(), agentCapture AgentCaptureHandler) http.Handler {
	return NewHandlerWithServices(mcpServer, bindAddress, token, agentEvent, shutdown, agentCapture, nil)
}

func NewHandlerWithServices(mcpServer server.MCPServer, bindAddress, token string, agentEvent AgentEventHandler, shutdown func(), agentCapture AgentCaptureHandler, operation OperationHandler) http.Handler {
	return &Handler{mcpServer: mcpServer, bindAddress: bindAddress, token: token, agentEvent: agentEvent, agentCapture: agentCapture, operation: operation, shutdown: shutdown}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := security.ValidateAuthenticatedRequest(r, h.bindAddress, h.token); err != nil {
		if errors.Is(err, security.ErrInvalidHost) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="mira-daemon"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/mcp":
		h.serveMCP(w, r)
	case "/agent-event":
		h.serveAgentEvent(w, r)
	case "/capture":
		h.serveCapture(w, r)
	case "/operation":
		h.serveOperation(w, r)
	case "/status":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "running"})
	case "/shutdown":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if h.shutdown == nil {
			http.Error(w, "shutdown unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		go h.shutdown()
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) serveOperation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.operation == nil {
		http.Error(w, "operation unavailable", http.StatusServiceUnavailable)
		return
	}
	var request operationRequest
	if err := decodeLimitedBody(r, 4<<20, &request); err != nil || request.Name == "" {
		http.Error(w, "invalid operation", http.StatusBadRequest)
		return
	}
	result, err := h.operation(r.Context(), request.Name, request.Payload)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Result any `json:"result"`
	}{Result: result})
}

func (h *Handler) serveCapture(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.agentCapture == nil {
		http.Error(w, "capture unavailable", http.StatusServiceUnavailable)
		return
	}
	var input agentbridge.CaptureInput
	if err := decodeLimitedBody(r, 1<<20, &input); err != nil {
		http.Error(w, "invalid capture", http.StatusBadRequest)
		return
	}
	if err := h.agentCapture(r.Context(), input); err != nil {
		http.Error(w, "capture failed", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) serveMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.mcpServer == nil {
		http.Error(w, "MCP server unavailable", http.StatusServiceUnavailable)
		return
	}
	var request server.JSONRPCRequest
	if err := decodeLimitedBody(r, 1<<20, &request); err != nil {
		writeRPCError(w, nil, http.StatusBadRequest, -32700, "Parse error")
		return
	}
	if request.JSONRPC != jsonRPCVersion || request.Method == "" {
		writeRPCError(w, request.ID, http.StatusBadRequest, -32600, "Invalid Request")
		return
	}
	result, err := h.mcpServer.Request(r.Context(), request.Method, request.Params)
	if err != nil {
		code := -32603
		if strings.HasPrefix(err.Error(), "method not found:") {
			code = -32601
		}
		writeRPCError(w, request.ID, http.StatusOK, code, err.Error())
		return
	}
	if request.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, server.JSONRPCResponse{JSONRPC: jsonRPCVersion, ID: request.ID, Result: result})
}

func (h *Handler) serveAgentEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.agentEvent == nil {
		http.Error(w, "agent event unavailable", http.StatusServiceUnavailable)
		return
	}
	var event agentbridge.Event
	if err := decodeLimitedBody(r, 1<<20, &event); err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	result, err := h.agentEvent(r.Context(), event)
	if err != nil {
		http.Error(w, "agent event failed", http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func decodeLimitedBody(r *http.Request, limit int64, target any) error {
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return errors.New("request body exceeds size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return errors.New("request body contains trailing data")
	}
	return nil
}

func writeRPCError(w http.ResponseWriter, id any, status, code int, message string) {
	writeJSON(w, status, struct {
		JSONRPC string `json:"jsonrpc"`
		ID      any    `json:"id,omitempty"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{JSONRPC: jsonRPCVersion, ID: id, Error: struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
