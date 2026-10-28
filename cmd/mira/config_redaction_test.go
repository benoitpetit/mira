package main

import (
	"encoding/json"
	"github.com/benoitpetit/mira/internal/config"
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
