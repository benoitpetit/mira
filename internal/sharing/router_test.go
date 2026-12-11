package sharing

import (
	"context"
	"errors"
	"testing"

	mcptypes "github.com/mark3labs/mcp-go/mcp"
)

type recordingToolClient struct {
	calls []struct {
		name string
		args map[string]interface{}
	}
}

type errorResultToolClient struct{}

func (errorResultToolClient) CallTool(context.Context, string, map[string]interface{}) (*mcptypes.CallToolResult, error) {
	return &mcptypes.CallToolResult{
		IsError: true,
		Content: []mcptypes.Content{mcptypes.TextContent{Type: "text", Text: "shared daemon error"}},
	}, nil
}

func (c *recordingToolClient) CallTool(_ context.Context, name string, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	c.calls = append(c.calls, struct {
		name string
		args map[string]interface{}
	}{name: name, args: args})
	return nil, errors.New("recorded call")
}

func TestRouterDisabledPolicyNeverCallsSharedClient(t *testing.T) {
	client := &recordingToolClient{}
	router := NewRouter(Policy{}, client)

	_, _ = router.Recall(context.Background(), map[string]interface{}{"query": "preference", "wing": "general", "include_global": true})
	_, _ = router.Store(context.Background(), map[string]interface{}{"content": "pref", "kind": "user"})
	_, _ = router.Store(context.Background(), map[string]interface{}{"content": "unspecified kind", "wing": "general"})
	_, _ = router.SoulRecall(context.Background(), map[string]interface{}{"agent_id": "mira"})
	_, _ = router.SoulCapture(context.Background(), map[string]interface{}{"agent_id": "mira"})

	if len(client.calls) != 0 {
		t.Fatalf("shared calls = %#v, want none when policy is disabled", client.calls)
	}
}

func TestRouterPreferencesOnlySharesGeneralUserIdentityData(t *testing.T) {
	client := &recordingToolClient{}
	router := NewRouter(Policy{Preferences: true}, client)

	recallArgs := map[string]interface{}{"query": "preference", "wing": "general", "kind": "user", "budget": 1000}
	_, _ = router.Recall(context.Background(), recallArgs)
	_, _ = router.Store(context.Background(), map[string]interface{}{"content": "pref", "wing": "general", "kind": "identity"})
	_, _ = router.Store(context.Background(), map[string]interface{}{"content": "project decision", "wing": "general", "kind": "project"})
	_, _ = router.Recall(context.Background(), map[string]interface{}{"query": "project memory", "wing": "project", "kind": "project", "include_global": true})

	if len(client.calls) != 2 {
		t.Fatalf("shared calls = %d, want only user and identity operations", len(client.calls))
	}
	if got := client.calls[0].args["budget"]; got != 200 {
		t.Errorf("shared recall budget = %#v, want 200 (20%% reserve)", got)
	}
	if got := router.LocalRecallBudget(recallArgs); got != 800 {
		t.Errorf("project recall budget = %d, want 800", got)
	}
	for _, call := range client.calls {
		if call.args["wing"] != "general" {
			t.Errorf("shared wing = %#v, want general", call.args["wing"])
		}
		if call.args["kind"] != "user" && call.args["kind"] != "identity" {
			t.Errorf("shared kind = %#v, want user or identity", call.args["kind"])
		}
	}
}

func TestRouterSkipsSharedRecallWhenBudgetCannotReserveTokens(t *testing.T) {
	client := &recordingToolClient{}
	router := NewRouter(Policy{Preferences: true}, client)

	for budget := 1; budget < 5; budget++ {
		args := map[string]interface{}{"query": "preference", "kind": "user", "budget": budget}
		result, err := router.Recall(context.Background(), args)
		if err != nil || result != nil {
			t.Errorf("budget %d shared recall = (%v, %v), want no call", budget, result, err)
		}
		if got := router.LocalRecallBudget(args); got != budget {
			t.Errorf("budget %d project recall budget = %d, want unchanged budget", budget, got)
		}
	}
	if len(client.calls) != 0 {
		t.Fatalf("shared calls = %d, want none for budgets below five", len(client.calls))
	}
}

func TestRouterReturnsErrorForMCPToolErrorResult(t *testing.T) {
	router := NewRouter(Policy{Preferences: true}, errorResultToolClient{})

	result, err := router.Recall(context.Background(), map[string]interface{}{
		"query": "preference", "kind": "user", "budget": 1000,
	})
	if err == nil || result != nil {
		t.Fatalf("shared recall = (%v, %v), want an error and no result", result, err)
	}
}

func TestRouterSoulSharingUsesStableIdentityKey(t *testing.T) {
	client := &recordingToolClient{}
	router := NewRouter(Policy{Soul: true}, client)

	_, _ = router.SoulRecall(context.Background(), map[string]interface{}{"agent_id": "project-agent", "context": "work"})
	_, _ = router.SoulCapture(context.Background(), map[string]interface{}{"agent_id": "project-agent", "conversation": "observed"})

	if len(client.calls) != 2 {
		t.Fatalf("shared calls = %d, want recall and capture", len(client.calls))
	}
	for _, call := range client.calls {
		if call.args["agent_id"] != SharedSoulIdentity {
			t.Errorf("shared Soul identity = %#v, want %q", call.args["agent_id"], SharedSoulIdentity)
		}
	}
}
