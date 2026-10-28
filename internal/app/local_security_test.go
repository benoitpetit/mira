package app

import (
	"github.com/benoitpetit/mira/internal/config"
	"testing"
)

func TestNewApplicationRejectsUnauthenticatedPublicMetrics(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = t.TempDir()
	cfg.Metrics.PrometheusAddr = "0.0.0.0:9090"
	_, err := NewApplication(cfg)
	if err == nil || err.Error() != "metrics.auth_token is required when metrics.prometheus_addr is not loopback" {
		t.Fatalf("expected unauthenticated public metrics rejection, got %v", err)
	}
}
func TestMCPHTTPRequiresGeneratedLoopbackToken(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = t.TempDir()
	cfg.MCP.Transport = config.TransportHTTP
	cfg.Metrics.Enabled = false
	a := &Application{config: cfg}
	if err := a.initHTTPAuth(); err != nil {
		t.Fatal(err)
	}
	generated, err := config.EnsureLocalAuthToken(cfg.Storage.Path)
	if err != nil || a.mcpAuthToken != generated || generated == "" {
		t.Fatal("MCP listener did not use persisted token")
	}
	cfg.MCP.AuthToken = "explicit-token"
	b := &Application{config: cfg}
	if err := b.initHTTPAuth(); err != nil || b.mcpAuthToken != "explicit-token" {
		t.Fatal("configured token was replaced")
	}
}
