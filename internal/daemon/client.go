package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/benoitpetit/mira/internal/agentbridge"
	mcptypes "github.com/mark3labs/mcp-go/mcp"
)

const jsonRPCVersion = "2.0"

// Client is a bounded authenticated client for the project-local MIRA daemon.
type Client struct {
	endpoint string
	token    string
	http     *http.Client
	nextID   atomic.Uint64
}

func NewClient(address, token string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return NewClientWithHTTPClient(address, token, &http.Client{Timeout: timeout})
}

// NewClientWithHTTPClient allows embedders and tests to supply their existing
// HTTP transport while retaining MIRA's authenticated request protocol.
func NewClientWithHTTPClient(address, token string, client *http.Client) *Client {
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}
	return &Client{
		endpoint: "http://" + strings.TrimRight(address, "/"),
		token:    token,
		http:     client,
	}
}

// Request forwards a JSON-RPC request without changing its method or params.
func (c *Client) Request(ctx context.Context, method string, params any, result any) error {
	if c == nil || c.http == nil {
		return errors.New("MIRA daemon client is not configured")
	}
	if method == "" {
		return errors.New("MCP method is required")
	}
	id := c.nextID.Add(1)
	body, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      uint64 `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{jsonRPCVersion, id, method, params})
	if err != nil {
		return fmt.Errorf("encode daemon request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/mcp", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create daemon request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("call MIRA daemon: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("MIRA daemon returned HTTP %d", resp.StatusCode)
	}
	responseData, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil {
		return fmt.Errorf("read daemon response: %w", err)
	}
	if len(responseData) > 4<<20 {
		return errors.New("MIRA daemon response exceeds size limit")
	}
	var envelope struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(responseData, &envelope); err != nil {
		return fmt.Errorf("decode daemon response: %w", err)
	}
	if envelope.JSONRPC != jsonRPCVersion {
		return errors.New("MIRA daemon returned an invalid JSON-RPC response")
	}
	if envelope.Error != nil {
		return fmt.Errorf("MIRA daemon RPC error %d: %s", envelope.Error.Code, envelope.Error.Message)
	}
	var responseID uint64
	if err := json.Unmarshal(envelope.ID, &responseID); err != nil || responseID != id {
		return errors.New("MIRA daemon returned a mismatched JSON-RPC response ID")
	}
	if result == nil {
		return nil
	}
	if len(envelope.Result) == 0 || string(envelope.Result) == "null" {
		return errors.New("MIRA daemon returned no result")
	}
	if err := json.Unmarshal(envelope.Result, result); err != nil {
		return fmt.Errorf("decode daemon result: %w", err)
	}
	return nil
}

func (c *Client) ListTools(ctx context.Context) ([]mcptypes.Tool, error) {
	response, err := c.ListToolsPage(ctx, nil)
	if err != nil {
		return nil, err
	}
	return response.Tools, nil
}

func (c *Client) ListToolsPage(ctx context.Context, cursor *string) (*mcptypes.ListToolsResult, error) {
	params := map[string]any{}
	if cursor != nil {
		params["cursor"] = *cursor
	}
	var response mcptypes.ListToolsResult
	if err := c.Request(ctx, "tools/list", params, &response); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) CallTool(ctx context.Context, name string, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	var response mcptypes.CallToolResult
	if err := c.Request(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &response); err != nil {
		return nil, err
	}
	return &response, nil
}

func (c *Client) AgentEvent(ctx context.Context, event agentbridge.Event) (agentbridge.Result, error) {
	body, err := json.Marshal(event)
	if err != nil {
		return agentbridge.Result{}, fmt.Errorf("encode agent event: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/agent-event", bytes.NewReader(body))
	if err != nil {
		return agentbridge.Result{}, fmt.Errorf("create agent event request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return agentbridge.Result{}, fmt.Errorf("call MIRA daemon agent event: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return agentbridge.Result{}, fmt.Errorf("MIRA daemon agent event returned HTTP %d", resp.StatusCode)
	}
	responseData, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return agentbridge.Result{}, fmt.Errorf("read daemon agent event: %w", err)
	}
	if len(responseData) > 1<<20 {
		return agentbridge.Result{}, errors.New("MIRA daemon agent event response exceeds size limit")
	}
	var result agentbridge.Result
	if err := json.Unmarshal(responseData, &result); err != nil {
		return agentbridge.Result{}, fmt.Errorf("decode daemon agent event: %w", err)
	}
	return result, nil
}

// Capture forwards an already-normalized legacy hook capture through the
// daemon's shared StoreMemory use case.
func (c *Client) Capture(ctx context.Context, input agentbridge.CaptureInput) error {
	body, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode hook capture: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/capture", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create hook capture request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("call MIRA daemon hook capture: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("MIRA daemon hook capture returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// Operation invokes a narrow administrative use case owned by the daemon.
// It keeps one-shot CLI commands on the shared database/index owner.
func (c *Client) Operation(ctx context.Context, name string, input, output any) error {
	body, err := json.Marshal(struct {
		Name    string `json:"name"`
		Payload any    `json:"payload"`
	}{Name: name, Payload: input})
	if err != nil {
		return fmt.Errorf("encode daemon operation: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/operation", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create daemon operation request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("call MIRA daemon operation: %w", err)
	}
	defer resp.Body.Close()
	responseData, err := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
	if err != nil {
		return fmt.Errorf("read daemon operation response: %w", err)
	}
	if len(responseData) > 4<<20 {
		return errors.New("MIRA daemon operation response exceeds size limit")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("MIRA daemon operation returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(responseData)))
	}
	if output == nil {
		return nil
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(responseData, &envelope); err != nil {
		return fmt.Errorf("decode daemon operation response: %w", err)
	}
	if len(envelope.Result) == 0 || string(envelope.Result) == "null" {
		return nil
	}
	if err := json.Unmarshal(envelope.Result, output); err != nil {
		return fmt.Errorf("decode daemon operation result: %w", err)
	}
	return nil
}
