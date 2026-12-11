package sharing

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	mcptypes "github.com/mark3labs/mcp-go/mcp"
)

type concurrentToolCaller struct {
	mu    sync.Mutex
	calls int
}

func (c *concurrentToolCaller) CallTool(_ context.Context, name string, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	if name != "mira_recall" || args["wing"] != "general" {
		return nil, errors.New("unexpected tool call")
	}
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return &mcptypes.CallToolResult{Content: []mcptypes.Content{mcptypes.TextContent{Type: "text", Text: "shared preference"}}}, nil
}

type failingToolCaller struct{}

func (failingToolCaller) CallTool(context.Context, string, map[string]interface{}) (*mcptypes.CallToolResult, error) {
	return nil, errors.New("daemon stopped")
}

func TestResolvePathsUsesStableUserConfigRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("AppData", root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)

	got, err := ResolvePaths()
	if err != nil {
		t.Fatalf("ResolvePaths: %v", err)
	}
	if want := filepath.Join(root, "mira", "shared.yaml"); got.ConfigPath != want {
		t.Fatalf("ConfigPath = %q, want %q", got.ConfigPath, want)
	}
	if want := filepath.Join(root, "mira", "shared-data"); got.DataDir != want {
		t.Fatalf("DataDir = %q, want %q", got.DataDir, want)
	}
}

func TestClientsShareConcurrentCalls(t *testing.T) {
	caller := &concurrentToolCaller{}
	first := NewClient(caller)
	second := NewClient(caller)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, client := range []*Client{first, second} {
		wg.Add(1)
		go func(client *Client) {
			defer wg.Done()
			result, err := client.CallTool(context.Background(), "mira_recall", map[string]any{"query": "preference", "wing": "general"})
			if err != nil {
				errs <- err
				return
			}
			if len(result.Content) != 1 {
				errs <- errors.New("shared recall returned no text")
				return
			}
			content, ok := result.Content[0].(mcptypes.TextContent)
			if !ok || content.Text != "shared preference" {
				errs <- fmt.Errorf("shared recall content = %T %#v, want shared preference text", result.Content[0], result.Content[0])
			}
		}(client)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("shared daemon call: %v", err)
	}
	caller.mu.Lock()
	defer caller.mu.Unlock()
	if caller.calls != 2 {
		t.Fatalf("shared tool calls = %d, want 2 concurrent project requests", caller.calls)
	}
}

func TestClientUnavailableDaemonReturnsError(t *testing.T) {
	client := NewClient(failingToolCaller{})
	if _, err := client.CallTool(context.Background(), "mira_recall", map[string]any{"wing": "general"}); err == nil {
		t.Fatal("CallTool succeeded with a stopped shared daemon")
	}
}
