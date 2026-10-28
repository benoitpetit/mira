package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/daemon"
)

func TestRedactHookCaptureContentRemovesSecretsBeforeStorage(t *testing.T) {
	content, ok := redactHookCaptureContent("Remember the deployment bearer sk-test-secret-1234567890 for later.", 20)
	if !ok {
		t.Fatal("substantive hook content was discarded")
	}
	if strings.Contains(content, "sk-test-secret") || !strings.Contains(content, "[REDACTED") {
		t.Fatalf("hook capture leaked a secret: %q", content)
	}
}

func TestLegacyHookCaptureTimeoutFailsOpen(t *testing.T) {
	address := "127.0.0.1:3210"
	handler := daemon.NewHandlerWithCapture(nil, address, "secret", nil, nil, func(ctx context.Context, _ agentbridge.CaptureInput) error {
		<-ctx.Done()
		return ctx.Err()
	})
	client := daemon.NewClientWithHTTPClient(address, "secret", &http.Client{Timeout: 20 * time.Millisecond, Transport: daemonHandlerRoundTripper{handler}})
	if err := forwardHookCapture(context.Background(), client, agentbridge.CaptureInput{Client: "codex", Role: agentbridge.RoleUser, Content: "Remember this"}); err != nil {
		t.Fatalf("hook timeout blocked the agent: %v", err)
	}
}

func TestPromptHookMessageSelectsAssistantResponseOnStop(t *testing.T) {
	role, content := promptHookMessage(&claudeCodeHookInput{
		HookEventName:        "Stop",
		LastAssistantMessage: "The migration is complete.",
		Prompt:               "This must not be selected.",
	})
	if role != "assistant" || content != "The migration is complete." {
		t.Fatalf("stop message = (%q, %q), want assistant response", role, content)
	}
}

func TestPromptHookMessageSelectsUserPrompt(t *testing.T) {
	role, content := promptHookMessage(&claudeCodeHookInput{UserInput: "Keep all data in the EU."})
	if role != "user" || content != "Keep all data in the EU." {
		t.Fatalf("prompt message = (%q, %q), want user input", role, content)
	}
}
