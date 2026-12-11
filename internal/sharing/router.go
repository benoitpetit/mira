package sharing

import (
	"context"
	"errors"
	"fmt"
	"strings"

	mcptypes "github.com/mark3labs/mcp-go/mcp"
)

type Router struct {
	policy        Policy
	client        ToolCaller
	defaultBudget int
}

func NewRouter(policy Policy, client ToolCaller) *Router {
	return &Router{policy: policy, client: client, defaultBudget: 4000}
}

func (r *Router) WithDefaultBudget(budget int) *Router {
	if r != nil && budget > 0 {
		r.defaultBudget = budget
	}
	return r
}

func (r *Router) SetClient(client ToolCaller) {
	if r != nil {
		r.client = client
	}
}

func (r *Router) SoulEnabled() bool {
	return r != nil && r.policy.Soul
}

func (r *Router) Recall(ctx context.Context, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	kind, _ := args["kind"].(string)
	if !r.preferencesEnabled() || (kind != "" && kind != "user" && kind != "identity") {
		return nil, nil
	}
	args = cloneArgs(args)
	args["wing"] = "general"
	if kind == "" {
		args["kind"] = "user"
	}
	totalBudget := r.totalRecallBudget(args)
	args["budget"] = sharedRecallBudget(totalBudget)
	if args["budget"] == 0 {
		return nil, nil
	}
	return r.call(ctx, "mira_recall", args)
}

func (r *Router) LocalRecallBudget(args map[string]interface{}) int {
	if !r.preferencesEnabled() || !generalRecallKind(args) {
		return recallBudgetArgument(args)
	}
	return r.totalRecallBudget(args) - sharedRecallBudget(r.totalRecallBudget(args))
}

func (r *Router) Store(ctx context.Context, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	if !r.preferencesEnabled() || !generalUserData(args) {
		return nil, nil
	}
	args = cloneArgs(args)
	args["wing"] = "general"
	return r.call(ctx, "mira_store", args)
}

func (r *Router) SoulRecall(ctx context.Context, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	if r == nil || !r.policy.Soul {
		return nil, nil
	}
	args = cloneArgs(args)
	args["agent_id"] = SharedSoulIdentity
	return r.call(ctx, "soul_recall", args)
}

func (r *Router) SoulCapture(ctx context.Context, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	if r == nil || !r.policy.Soul {
		return nil, nil
	}
	args = cloneArgs(args)
	args["agent_id"] = SharedSoulIdentity
	return r.call(ctx, "soul_capture", args)
}

func (r *Router) preferencesEnabled() bool {
	return r != nil && r.policy.Preferences
}

func (r *Router) totalRecallBudget(args map[string]interface{}) int {
	if budget := recallBudgetArgument(args); budget > 0 {
		return budget
	}
	if r != nil && r.defaultBudget > 0 {
		return r.defaultBudget
	}
	return 4000
}

func sharedRecallBudget(total int) int { return total / 5 }

func recallBudgetArgument(args map[string]interface{}) int {
	switch value := args["budget"].(type) {
	case int:
		return value
	case float64:
		return int(value)
	default:
		return 0
	}
}

func generalRecallKind(args map[string]interface{}) bool {
	kind, _ := args["kind"].(string)
	return kind == "" || kind == "user" || kind == "identity"
}

func (r *Router) call(ctx context.Context, name string, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	if r.client == nil {
		return nil, errors.New("shared MIRA daemon is unavailable")
	}
	result, err := r.client.CallTool(ctx, name, args)
	if err != nil {
		return nil, err
	}
	if result != nil && result.IsError {
		message := Text(result)
		if message == "" {
			message = "shared MIRA tool returned an error"
		}
		return nil, fmt.Errorf("shared MIRA %s failed: %s", name, message)
	}
	return result, nil
}

func generalUserData(args map[string]interface{}) bool {
	wing, _ := args["wing"].(string)
	kind, _ := args["kind"].(string)
	if strings.TrimSpace(wing) != "general" {
		return false
	}
	return kind == "user" || kind == "identity"
}

func cloneArgs(args map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(args)+1)
	for key, value := range args {
		out[key] = value
	}
	return out
}
