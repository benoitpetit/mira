package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/agentbridge"
	mcptypes "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type handlerRoundTripper struct{ handler http.Handler }

func (t handlerRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	t.handler.ServeHTTP(recorder, request)
	return recorder.Result(), nil
}

func TestDaemonClientForwardsAllMCPTools(t *testing.T) {
	address := "127.0.0.1:3210"

	mcpServer := server.NewDefaultServer("mira", "test")
	wantTools := make([]mcptypes.Tool, 22)
	for i := range wantTools {
		wantTools[i] = mcptypes.Tool{Name: "tool_" + strconv.Itoa(i)}
	}
	mcpServer.HandleListTools(func(context.Context, *string) (*mcptypes.ListToolsResult, error) {
		return &mcptypes.ListToolsResult{Tools: wantTools}, nil
	})
	var calledName string
	var calledArgs map[string]interface{}
	mcpServer.HandleCallTool(func(_ context.Context, name string, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
		calledName, calledArgs = name, args
		return &mcptypes.CallToolResult{Content: []mcptypes.Content{mcptypes.TextContent{Type: "text", Text: "called"}}}, nil
	})
	var eventGot agentbridge.Event
	handler := NewHandler(mcpServer, address, "local-secret", func(_ context.Context, event agentbridge.Event) (agentbridge.Result, error) {
		eventGot = event
		return agentbridge.Result{Continue: true, Context: "reference"}, nil
	}, nil)
	client := NewClientWithHTTPClient(address, "local-secret", &http.Client{Timeout: time.Second, Transport: handlerRoundTripper{handler}})
	ctx := context.Background()
	gotTools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotTools, wantTools) {
		t.Fatalf("tools/list changed definitions: got %d tools, want exact 22-tool contract", len(gotTools))
	}
	args := map[string]any{"content": "decision", "wing": "project"}
	if _, err := client.CallTool(ctx, "mira_store", args); err != nil {
		t.Fatal(err)
	}
	if calledName != "mira_store" || calledArgs["content"] != "decision" || calledArgs["wing"] != "project" {
		t.Fatalf("tools/call forwarded %q %#v", calledName, calledArgs)
	}
	event := agentbridge.Event{Client: "codex", EventName: agentbridge.EventPromptSubmit, Role: agentbridge.RoleUser, Content: "decision"}
	gotEvent, err := client.AgentEvent(ctx, event)
	if err != nil {
		t.Fatal(err)
	}
	if gotEvent.Context != "reference" || !gotEvent.Continue || eventGot != event {
		t.Fatalf("agent event round trip = %#v, event %#v", gotEvent, eventGot)
	}
}

func TestDaemonHandlerRequiresBearerAndChecksHost(t *testing.T) {
	mcpServer := server.NewDefaultServer("mira", "test")
	handler := NewHandler(mcpServer, "127.0.0.1:3210", "secret", nil, nil)
	for _, tc := range []struct {
		name, host, token string
		want              int
	}{
		{name: "missing token", host: "127.0.0.1:3210", want: http.StatusUnauthorized},
		{name: "wrong host", host: "evil.example:3210", token: "secret", want: http.StatusForbidden},
		{name: "valid", host: "127.0.0.1:3210", token: "secret", want: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
			if tc.token != "" {
				request.Header.Set("Authorization", "Bearer "+tc.token)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", response.Code, tc.want, response.Body.String())
			}
		})
	}
}

func TestDaemonClientStatusAndShutdown(t *testing.T) {
	address := "127.0.0.1:3210"
	stopped := make(chan struct{})
	handler := NewHandler(server.NewDefaultServer("mira", "test"), address, "secret", nil, func() { close(stopped) })
	client := NewClientWithHTTPClient(address, "secret", &http.Client{Timeout: time.Second, Transport: handlerRoundTripper{handler}})
	if err := client.Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := client.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("shutdown request did not invoke daemon shutdown")
	}
}

func TestStdioProxyPreservesToolDefinitions(t *testing.T) {
	mcpServer := server.NewDefaultServer("mira", "0.8.6")
	want := make([]mcptypes.Tool, 22)
	for i := range want {
		want[i] = mcptypes.Tool{Name: "mira_tool_" + strconv.Itoa(i), Description: "stable contract"}
	}
	mcpServer.HandleListTools(func(context.Context, *string) (*mcptypes.ListToolsResult, error) {
		return &mcptypes.ListToolsResult{Tools: want}, nil
	})
	address := "127.0.0.1:3210"
	handler := NewHandler(mcpServer, address, "secret", nil, nil)
	client := NewClientWithHTTPClient(address, "secret", &http.Client{Timeout: time.Second, Transport: handlerRoundTripper{handler}})
	proxy := NewStdioProxy(client, "mira", "0.8.6")
	result, err := proxy.Request(context.Background(), "tools/list", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	got := result.(*mcptypes.ListToolsResult).Tools
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stdio proxy changed MCP tool definitions: got %d, want exact 22-tool contract", len(got))
	}
}

func TestDaemonClientForwardsLegacyHookCapture(t *testing.T) {
	address := "127.0.0.1:3210"
	want := agentbridge.CaptureInput{Client: "codex", Source: "codex_hook", Role: agentbridge.RoleUser, Content: "Keep this decision.", Wing: "project", SessionID: "session-1"}
	var got agentbridge.CaptureInput
	handler := NewHandlerWithCapture(nil, address, "secret", nil, nil, func(_ context.Context, input agentbridge.CaptureInput) error {
		got = input
		return nil
	})
	client := NewClientWithHTTPClient(address, "secret", &http.Client{Timeout: time.Second, Transport: handlerRoundTripper{handler}})
	if err := client.Capture(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("capture = %#v, want %#v", got, want)
	}
}

func TestTwoClientsObserveCommittedStoreUpdateAndDelete(t *testing.T) {
	address := "127.0.0.1:3210"
	var memory string
	mcpServer := server.NewDefaultServer("mira", "test")
	mcpServer.HandleCallTool(func(_ context.Context, name string, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
		switch name {
		case "mira_store":
			memory, _ = args["content"].(string)
		case "mira_update":
			memory, _ = args["content"].(string)
		case "mira_delete":
			memory = ""
		case "mira_recall":
			return &mcptypes.CallToolResult{Content: []mcptypes.Content{mcptypes.TextContent{Type: "text", Text: memory}}}, nil
		}
		return &mcptypes.CallToolResult{Content: []mcptypes.Content{mcptypes.TextContent{Type: "text", Text: "ok"}}}, nil
	})
	handler := NewHandler(mcpServer, address, "secret", nil, nil)
	transport := handlerRoundTripper{handler}
	first := NewClientWithHTTPClient(address, "secret", &http.Client{Timeout: time.Second, Transport: transport})
	second := NewClientWithHTTPClient(address, "secret", &http.Client{Timeout: time.Second, Transport: transport})
	ctx := context.Background()
	if _, err := first.CallTool(ctx, "mira_store", map[string]interface{}{"content": "stored"}); err != nil {
		t.Fatal(err)
	}
	recalled, err := second.CallTool(ctx, "mira_recall", nil)
	if err != nil || !hasText(recalled, "stored") {
		t.Fatalf("second client did not see stored update: result=%#v err=%v", recalled, err)
	}
	if _, err := second.CallTool(ctx, "mira_update", map[string]interface{}{"content": "updated"}); err != nil {
		t.Fatal(err)
	}
	recalled, err = first.CallTool(ctx, "mira_recall", nil)
	if err != nil || !hasText(recalled, "updated") {
		t.Fatalf("first client did not see committed update: result=%#v err=%v", recalled, err)
	}
	if _, err := first.CallTool(ctx, "mira_delete", map[string]interface{}{}); err != nil {
		t.Fatal(err)
	}
	recalled, err = second.CallTool(ctx, "mira_recall", nil)
	if err != nil || hasText(recalled, "updated") {
		t.Fatalf("second client saw deleted memory: result=%#v err=%v", recalled, err)
	}
}

func TestDaemonClientInvokesAuthenticatedAdministrativeUseCase(t *testing.T) {
	address := "127.0.0.1:3210"
	handler := NewHandlerWithServices(nil, address, "secret", nil, nil, nil, func(_ context.Context, name string, payload json.RawMessage) (any, error) {
		if name != "status" {
			t.Fatalf("operation name = %q", name)
		}
		var input struct {
			Wing string `json:"wing"`
		}
		if err := json.Unmarshal(payload, &input); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"wing": input.Wing, "count": 3}, nil
	})
	client := NewClientWithHTTPClient(address, "secret", &http.Client{Timeout: time.Second, Transport: handlerRoundTripper{handler}})
	var result struct {
		Wing  string `json:"wing"`
		Count int    `json:"count"`
	}
	if err := client.Operation(context.Background(), "status", map[string]string{"wing": "project"}, &result); err != nil {
		t.Fatal(err)
	}
	if result.Wing != "project" || result.Count != 3 {
		t.Fatalf("operation result = %#v", result)
	}
}

func hasText(result *mcptypes.CallToolResult, want string) bool {
	if result == nil {
		return false
	}
	for _, content := range result.Content {
		if text, ok := content.(mcptypes.TextContent); ok && strings.Contains(text.Text, want) {
			return true
		}
		if item, ok := content.(map[string]interface{}); ok {
			if text, ok := item["text"].(string); ok && strings.Contains(text, want) {
				return true
			}
		}
	}
	return false
}
