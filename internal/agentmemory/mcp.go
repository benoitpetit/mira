package agentmemory

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	mcptypes "github.com/mark3labs/mcp-go/mcp"
)

// ToolPrefix is the public MCP namespace for MIRA's built-in identity tools.
// The implementation remains part of MIRA; the name makes the identity
// surface easier to discover without exposing the internal package name.
const ToolPrefix = "soul_"

const (
	schemaTypeObject       = "object"
	schemaFieldType        = "type"
	schemaFieldDescription = "description"
	fieldAgentID           = "agent_id"
	fieldReason            = "reason"
)

type Controller struct{ runtime *Runtime }

func NewController(runtime *Runtime) *Controller { return &Controller{runtime: runtime} }

func (c *Controller) ToolDefinitions() []mcptypes.Tool {
	text := func(name, description string, properties map[string]interface{}) mcptypes.Tool {
		return mcptypes.Tool{Name: ToolPrefix + name, Description: description, InputSchema: mcptypes.ToolInputSchema{Type: schemaTypeObject, Properties: properties}}
	}
	str := func(description string) map[string]string {
		return map[string]string{schemaFieldType: "string", schemaFieldDescription: description}
	}
	num := func(description string) map[string]string {
		return map[string]string{schemaFieldType: "number", schemaFieldDescription: description}
	}
	return []mcptypes.Tool{
		text("capture", "Capture and version MIRA's built-in identity from structured role-aware messages. Only assistant messages update normative identity; legacy conversation is unattributed.", map[string]interface{}{fieldAgentID: str("Agent identifier (required)"), "conversation": str("Legacy unattributed context (optional)"), "messages": map[string]interface{}{schemaFieldType: "array", schemaFieldDescription: "Role-aware observations with role, content, timestamp and session_id", "items": map[string]interface{}{schemaFieldType: schemaTypeObject, "properties": map[string]interface{}{"role": str("assistant, user, system or tool"), "content": str("Message content"), "timestamp": str("RFC3339 timestamp"), "session_id": str("Session identifier")}}}, "model_id": str("Current model identifier"), "session_id": str("Session identifier"), "behavioral_metrics": map[string]interface{}{schemaFieldType: schemaTypeObject, schemaFieldDescription: "Optional runtime metrics object"}}),
		text("recall", "Compose MIRA's identity and relevant MIRA memories inside one bounded token budget.", map[string]interface{}{fieldAgentID: str("Agent identifier (required)"), "context": str("Current conversation context"), "budget": num("Maximum identity context tokens")}),
		text("drift", "Measure identity drift across immutable MIRA identity versions.", map[string]interface{}{fieldAgentID: str("Agent identifier (required)"), "window": num("Number of versions")}),
		text("swap", "Record a model transition and generate bounded identity continuity reinforcement.", map[string]interface{}{fieldAgentID: str("Agent identifier (required)"), "from_model": str("Previous model"), "to_model": str("New model")}),
		text("status", "Return the current MIRA identity summary for an agent.", map[string]interface{}{fieldAgentID: str("Agent identifier (required)")}),
		text("history", "Return immutable MIRA identity versions for an agent.", map[string]interface{}{fieldAgentID: str("Agent identifier (required)"), "limit": num("Maximum versions")}),
		text("update", "Apply a natural-language identity directive as a new immutable MIRA version.", map[string]interface{}{fieldAgentID: str("Agent identifier (required)"), "directive": str("Directive in French or English"), fieldReason: str("Reason for the change")}),
		text("patch", "Apply explicit bounded identity fields as a new immutable MIRA version.", map[string]interface{}{fieldAgentID: str("Agent identifier (required)"), fieldReason: str("Reason for the change"), fieldEnthusiasmLevel: num("0 to 1"), fieldFormalityLevel: num("0 to 1"), fieldHumorLevel: num("0 to 1"), fieldEmpathyLevel: num("0 to 1"), fieldTechnicalDepth: num("0 to 1"), fieldDirectnessLevel: num("0 to 1"), fieldVocabularyRichness: num("0 to 1"), fieldMetaphorUsage: num("0 to 1"), "uses_emojis": map[string]string{schemaFieldType: "boolean"}, "uses_markdown": map[string]string{schemaFieldType: "boolean"}, "sentence_structure": str("concise, elaborate, balanced, punchy or flowing")}),
	}
}

func (c *Controller) Call(ctx context.Context, name string, args map[string]interface{}) (*mcptypes.CallToolResult, error) {
	if !strings.HasPrefix(name, ToolPrefix) {
		return nil, fmt.Errorf("unknown soul tool %q", name)
	}
	name = strings.TrimPrefix(name, ToolPrefix)
	if c == nil || c.runtime == nil {
		return nil, fmt.Errorf("soul identity is not initialized")
	}
	agentID, err := requiredString(args, fieldAgentID)
	if err != nil {
		return nil, err
	}
	switch name {
	case "capture":
		conversation, _ := args["conversation"].(string)
		modelID, _ := args["model_id"].(string)
		sessionID, _ := args["session_id"].(string)
		metrics := map[string]interface{}{}
		if raw, ok := args["behavioral_metrics"]; ok {
			switch value := raw.(type) {
			case map[string]interface{}:
				for key, metric := range value {
					metrics[key] = metric
				}
			case string:
				if strings.TrimSpace(value) != "" {
					if err := json.Unmarshal([]byte(value), &metrics); err != nil {
						return nil, fmt.Errorf("behavioral_metrics must be a JSON object: %w", err)
					}
				}
			default:
				return nil, fmt.Errorf("behavioral_metrics must be an object")
			}
		}
		messages := []ConversationObservation{}
		if raw, ok := args["messages"]; ok {
			payload, err := json.Marshal(raw)
			if err != nil {
				return nil, fmt.Errorf("messages must be an array: %w", err)
			}
			if err := json.Unmarshal(payload, &messages); err != nil {
				return nil, fmt.Errorf("messages must be an array of role-aware observations: %w", err)
			}
		}
		if strings.TrimSpace(conversation) == "" && len(messages) == 0 {
			return nil, fmt.Errorf("conversation or messages is required")
		}
		snap, err := c.runtime.Capture(ctx, CaptureRequest{AgentID: agentID, Conversation: conversation, Messages: messages, ModelID: modelID, SessionID: sessionID, BehavioralMetrics: metrics})
		if err != nil {
			return nil, err
		}
		return textResult(fmt.Sprintf("Identity captured.\nAgent: %s\nVersion: %d\nConfidence: %.1f%%\nTraits: %d\nTimestamp: %s", snap.AgentID, snap.Version, snap.ConfidenceScore*100, len(snap.PersonalityTraits), snap.CreatedAt.Format("2006-01-02T15:04:05Z07:00"))), nil
	case "recall":
		budget := numberArg(args, "budget", 0)
		contextText, _ := args["context"].(string)
		prompt, err := c.runtime.Recall(ctx, agentID, contextText, budget)
		if err != nil {
			return nil, err
		}
		return textResult(fmt.Sprintf("=== MIRA IDENTITY CONTEXT (%d/%d tokens) ===\n%s\n=== END MIRA IDENTITY CONTEXT ===", prompt.TokenEstimate, prompt.BudgetTokens, prompt.Content)), nil
	case "drift":
		report, err := c.runtime.Drift(ctx, agentID, numberArg(args, "window", 0))
		if err != nil {
			return nil, err
		}
		return jsonResult(report)
	case "swap":
		from, err := requiredString(args, "from_model")
		if err != nil {
			return nil, err
		}
		to, err := requiredString(args, "to_model")
		if err != nil {
			return nil, err
		}
		swap, prompt, err := c.runtime.HandleSwap(ctx, agentID, from, to)
		if err != nil {
			return nil, err
		}
		if prompt == nil {
			return textResult(fmt.Sprintf("Model transition recorded: %s -> %s", from, to)), nil
		}
		return textResult(fmt.Sprintf("Model transition recorded: %s -> %s\nIdentity preserved: %v\nDrift: %.3f\n\n%s", from, to, swap.IdentityPreserved, swap.IdentityDrift, prompt.Content)), nil
	case "status":
		snap, err := c.runtime.Latest(ctx, agentID)
		if err != nil {
			return nil, err
		}
		if snap == nil {
			return textResult("No identity captured yet."), nil
		}
		return jsonResult(snap)
	case "history":
		history, err := c.runtime.History(ctx, agentID, numberArg(args, "limit", 0))
		if err != nil {
			return nil, err
		}
		return jsonResult(history)
	case "update":
		directive, err := requiredString(args, "directive")
		if err != nil {
			return nil, err
		}
		reason, _ := args[fieldReason].(string)
		_, result, err := c.runtime.Update(ctx, agentID, directive, reason)
		if err != nil {
			return nil, err
		}
		return jsonResult(result)
	case "patch":
		patch := map[string]interface{}{}
		for key, value := range args {
			if key != fieldAgentID && key != fieldReason {
				patch[key] = value
			}
		}
		reason, _ := args[fieldReason].(string)
		_, result, err := c.runtime.Patch(ctx, agentID, patch, reason)
		if err != nil {
			return nil, err
		}
		return jsonResult(result)
	default:
		return nil, fmt.Errorf("unknown soul tool %q", ToolPrefix+name)
	}
}

func requiredString(args map[string]interface{}, key string) (string, error) {
	value, ok := args[key].(string)
	if !ok || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s is required", key)
	}
	return strings.TrimSpace(value), nil
}
func numberArg(args map[string]interface{}, key string, fallback int) int {
	value, ok := args[key]
	if !ok {
		return fallback
	}
	switch v := value.(type) {
	case int:
		return v
	case float64:
		return int(v)
	case json.Number:
		n, _ := strconv.Atoi(string(v))
		return n
	}
	return fallback
}
func textResult(value string) *mcptypes.CallToolResult {
	return &mcptypes.CallToolResult{Content: []mcptypes.Content{mcptypes.TextContent{Type: "text", Text: value}}}
}
func jsonResult(value interface{}) (*mcptypes.CallToolResult, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return textResult(string(data)), nil
}
