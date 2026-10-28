package daemon

import (
	"context"

	mcptypes "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// NewStdioProxy keeps the host-facing MCP stdio contract while routing the
// memory operations to the single project-local daemon owner.
func NewStdioProxy(client *Client, name, version string) server.MCPServer {
	proxy := server.NewDefaultServer(name, version)
	proxy.HandleInitialize(func(_ context.Context, _ mcptypes.ClientCapabilities, _ mcptypes.Implementation, _ string) (*mcptypes.InitializeResult, error) {
		return &mcptypes.InitializeResult{
			ProtocolVersion: "2024-11-05",
			ServerInfo:      mcptypes.Implementation{Name: name, Version: version},
			Capabilities: mcptypes.ServerCapabilities{
				Tools: &struct {
					ListChanged bool `json:"listChanged"`
				}{ListChanged: false},
			},
		}, nil
	})
	proxy.HandleListTools(func(ctx context.Context, cursor *string) (*mcptypes.ListToolsResult, error) {
		return client.ListToolsPage(ctx, cursor)
	})
	proxy.HandleCallTool(func(ctx context.Context, name string, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
		return client.CallTool(ctx, name, args)
	})
	return proxy
}
