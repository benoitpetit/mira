package sharing

import (
	"context"
	"errors"
	"strings"

	mcptypes "github.com/mark3labs/mcp-go/mcp"
)

type ToolCaller interface {
	CallTool(context.Context, string, map[string]interface{}) (*mcptypes.CallToolResult, error)
}

type Client struct {
	daemon ToolCaller
}

func NewClient(client ToolCaller) *Client {
	return &Client{daemon: client}
}

func (c *Client) CallTool(ctx context.Context, name string, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	if c == nil || c.daemon == nil {
		return nil, errors.New("shared MIRA daemon client is not configured")
	}
	return c.daemon.CallTool(ctx, name, args)
}

func Text(result *mcptypes.CallToolResult) string {
	if result == nil {
		return ""
	}
	var parts []string
	for _, content := range result.Content {
		if text, ok := content.(mcptypes.TextContent); ok && strings.TrimSpace(text.Text) != "" {
			parts = append(parts, text.Text)
			continue
		}
		if object, ok := content.(map[string]interface{}); ok {
			if text, ok := object["text"].(string); ok && strings.TrimSpace(text) != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "\n")
}
