package main

import (
	"encoding/json"
	"github.com/benoitpetit/mira/internal/config"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigShowRedactsAllTokens(t *testing.T) {
	cfg := config.Default()
	cfg.API.AuthToken = "secret-api"
	cfg.MCP.AuthToken = "secret-mcp"
	cfg.Metrics.AuthToken = "secret-metrics"
	cfg.API.WingTokens = map[string][]string{"secret-wing": {"read"}}
	redactConfigSecrets(cfg)
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-api", "secret-mcp", "secret-metrics", "secret-wing"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("configuration exposed %s", secret)
		}
	}
}
func TestAgentInstallDryRunPreviewRedactsTransportTokens(t *testing.T) {
	const token = "generated-secret-value"
	preview := redactedSetupPreview([]byte(`{"mcp":{"auth_token":"generated-secret-value"},"headers":{"Authorization":"Bearer generated-secret-value"},"metrics_token":"generated-secret-value"}`))
	if strings.Contains(string(preview), token) {
		t.Fatal("transport token leaked in setup preview")
	}
}

func TestConfigShowCommandDoesNotPrintTokens(t *testing.T) {
	cfg := config.Default()
	cfg.API.AuthToken = "secret-api-command"
	cfg.MCP.AuthToken = "secret-mcp-command"
	cfg.Metrics.AuthToken = "secret-metrics-command"
	cfg.API.WingTokens = map[string][]string{"secret-wing-command": {"read"}}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	oldConfig := globalFlags.configPath
	globalFlags.configPath = path
	defer func() { globalFlags.configPath = oldConfig }()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldOut := os.Stdout
	os.Stdout = writer
	defer func() { os.Stdout = oldOut }()
	output := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(reader); output <- b }()
	cmd := newConfigShowCmd()
	err = cmd.Execute()
	writer.Close()
	os.Stdout = oldOut
	data := <-output
	reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-api-command", "secret-mcp-command", "secret-metrics-command", "secret-wing-command"} {
		if strings.Contains(string(data), secret) {
			t.Fatal("config show leaked token")
		}
	}
}
