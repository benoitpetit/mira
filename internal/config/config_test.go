package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benoitpetit/mira/internal/util"
)

func TestCurrentCandidateVersion(t *testing.T) {
	if got, want := Default().System.Version, CurrentVersion; got != want {
		t.Fatalf("Default().System.Version = %q, want candidate %q", got, want)
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := Default()

	if cfg.Storage.Path == "" {
		t.Error("Storage.Path should not be empty")
	}

	if cfg.Embeddings.Dimension <= 0 {
		t.Error("Embeddings.Dimension should be positive")
	}

	if cfg.Allocator.DefaultBudget <= 0 {
		t.Error("Allocator.DefaultBudget should be positive")
	}
	if !cfg.AgentMemory.Enabled {
		t.Error("built-in agent memory should be enabled by default")
	}
	if cfg.MCP.MaxContentLength != 100000 {
		t.Errorf("MCP.MaxContentLength = %d, want 100000", cfg.MCP.MaxContentLength)
	}
	if cfg.MCP.ToolProfile != "full" {
		t.Errorf("MCP.ToolProfile = %q, want full", cfg.MCP.ToolProfile)
	}
	if cfg.BenchmarkAblation != "" {
		t.Errorf("default benchmark ablation = %q, want production full profile", cfg.BenchmarkAblation)
	}
}

func TestSharingConfigDefaultsPrivate(t *testing.T) {
	cfg := Default()
	if cfg.Sharing.Preferences || cfg.Sharing.Soul {
		t.Fatalf("default sharing = %+v, want both options disabled", cfg.Sharing)
	}
}

func TestSharingConfigLoadsLegacyConfigAsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.yaml")
	if err := os.WriteFile(path, []byte("storage:\n  path: /tmp/mira-legacy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load legacy config: %v", err)
	}
	if cfg.Sharing.Preferences || cfg.Sharing.Soul {
		t.Fatalf("legacy config sharing = %+v, want both options disabled", cfg.Sharing)
	}
}

func TestSharingConfigRoundTripsIndependently(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sharing.yaml")
	cfg := Default()
	cfg.Sharing.Preferences = true
	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.Sharing.Preferences || got.Sharing.Soul {
		t.Fatalf("sharing after round-trip = %+v, want preferences=true and soul=false", got.Sharing)
	}
}

func TestMCPToolProfileValidation(t *testing.T) {
	for _, profile := range []string{"full", "minimal"} {
		cfg := Default()
		cfg.MCP.ToolProfile = profile
		if err := cfg.Validate(); err != nil {
			t.Errorf("Validate profile %q: %v", profile, err)
		}
	}
	cfg := Default()
	cfg.MCP.ToolProfile = "unknown"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "mcp.tool_profile") {
		t.Fatalf("Validate unknown profile error = %v, want mcp.tool_profile validation error", err)
	}
}

func TestCustomEmbeddingModelDefaultsMatchingHash(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	content := "embeddings:\n  current_model: intfloat/multilingual-e5-small\n  dimension: 384\n"
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := util.ComputeModelHash("intfloat/multilingual-e5-small")
	if cfg.Embeddings.ModelHash != want {
		t.Fatalf("model hash = %q, want %q for configured model", cfg.Embeddings.ModelHash, want)
	}
}

func TestConfiguredEmbeddingModelNormalizesStaleHash(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	content := "embeddings:\n  current_model: intfloat/multilingual-e5-small\n  model_hash: stale\n  dimension: 384\n"
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(configPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := util.ComputeModelHash("intfloat/multilingual-e5-small")
	if cfg.Embeddings.ModelHash != want {
		t.Fatalf("model hash = %q, want derived identity %q", cfg.Embeddings.ModelHash, want)
	}
}

func TestValidatePreservesConfiguredContentLength(t *testing.T) {
	cfg := Default()
	cfg.MCP.MaxContentLength = 70000
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if cfg.MCP.MaxContentLength != 70000 {
		t.Fatalf("MCP.MaxContentLength = %d, want configured 70000", cfg.MCP.MaxContentLength)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     *Config
		wantErr bool
	}{
		{
			name:    "valid config",
			cfg:     Default(),
			wantErr: false,
		},
		{
			name: "zero values get defaults",
			cfg: &Config{
				Storage:    StorageConfig{},
				Embeddings: EmbeddingsConfig{},
				Allocator:  AllocatorConfig{},
			},
			wantErr: false,
		},
		{
			name: "negative values get fixed",
			cfg: &Config{
				Embeddings: EmbeddingsConfig{
					Dimension: -1,
					BatchSize: -10,
				},
				Allocator: AllocatorConfig{
					DefaultBudget: -100,
					MaxCandidates: -5,
				},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}

			// Check that defaults were applied
			if tt.cfg.Embeddings.Dimension <= 0 {
				t.Error("Dimension should have been set to default")
			}
			if tt.cfg.Allocator.DefaultBudget <= 0 {
				t.Error("DefaultBudget should have been set to default")
			}
		})
	}
}

func TestValidateAppliesDefaults(t *testing.T) {
	cfg := &Config{
		Storage: StorageConfig{Path: ""},
		Embeddings: EmbeddingsConfig{
			Dimension: 0,
			BatchSize: 0,
		},
		Allocator: AllocatorConfig{
			DefaultBudget: 0,
			MaxCandidates: 0,
		},
		Recall: RecallConfig{
			FTS5Limit: 0,
		},
	}

	err := cfg.Validate()
	if err != nil {
		t.Errorf("Validate() should not return error: %v", err)
	}

	// Check defaults were applied
	if cfg.Storage.Path != ".mira" {
		t.Errorf("Storage.Path = %s, want .mira", cfg.Storage.Path)
	}
	if cfg.Embeddings.Dimension != 384 {
		t.Errorf("Embeddings.Dimension = %d, want 384", cfg.Embeddings.Dimension)
	}
	if cfg.Embeddings.BatchSize != 32 {
		t.Errorf("Embeddings.BatchSize = %d, want 32", cfg.Embeddings.BatchSize)
	}
	if cfg.Allocator.DefaultBudget != 4000 {
		t.Errorf("Allocator.DefaultBudget = %d, want 4000", cfg.Allocator.DefaultBudget)
	}
	if cfg.Allocator.MaxCandidates != 200 {
		t.Errorf("Allocator.MaxCandidates = %d, want 200", cfg.Allocator.MaxCandidates)
	}
	if cfg.Recall.FTS5Limit != 200 {
		t.Errorf("Recall.FTS5Limit = %d, want 200", cfg.Recall.FTS5Limit)
	}
}

func TestValidateRejectsRecallDefaultAboveMaximum(t *testing.T) {
	cfg := Default()
	cfg.Allocator.DefaultBudget = 100001
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "allocator default budget exceeds maximum") {
		t.Fatalf("Validate() error = %v, want default recall budget maximum error", err)
	}
}

func TestValidateRejectsUnsafeNetworkBindings(t *testing.T) {
	tests := []struct {
		name string
		cfg  func() *Config
	}{
		{
			name: "mcp http without token",
			cfg: func() *Config {
				cfg := Default()
				cfg.MCP.Transport = TransportHTTP
				cfg.MCP.Address = ":3001"
				return cfg
			},
		},
		{
			name: "mcp sse outside loopback",
			cfg: func() *Config {
				cfg := Default()
				cfg.MCP.Transport = TransportSSE
				cfg.MCP.Address = ":3001"
				return cfg
			},
		},
		{
			name: "rest without token",
			cfg: func() *Config {
				cfg := Default()
				cfg.API.Enabled = true
				cfg.API.Address = ":8080"
				return cfg
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cfg().Validate(); err == nil {
				t.Fatal("Validate() unexpectedly accepted an unsafe binding")
			}
		})
	}

	cfg := Default()
	cfg.MCP.Transport = TransportHTTP
	cfg.MCP.Address = ":3001"
	cfg.MCP.AuthToken = "secret"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("token-protected MCP binding rejected: %v", err)
	}
}

// ── Load / Save ───────────────────────────────────────────────────────────────

func TestSaveAndLoad(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "config.yaml")

	cfg := Default()
	cfg.System.Version = "test-version"

	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.System.Version != CurrentVersion {
		t.Errorf("loaded.System.Version = %q, want %q", loaded.System.Version, CurrentVersion)
	}
}

func TestSaveUsesAgentMemoryConfigurationKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Default().Save(path); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	contents := string(data)
	if !strings.Contains(contents, "agent_memory:") {
		t.Fatal("saved configuration is missing agent_memory section")
	}
	if strings.Contains(contents, "\nsoul:") {
		t.Fatal("saved configuration still exposes the deprecated soul section")
	}
}

func TestLoad_NotExist(t *testing.T) {
	_, err := Load("/nonexistent/path/config.yaml")
	if err == nil {
		t.Error("Load() on missing file should return error")
	}
}

func TestLoad_BadYAML(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "bad.yaml")
	if err := os.WriteFile(path, []byte(": : : invalid yaml :::"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Error("Load() on bad YAML should return error")
	}
}

func TestLoadPreservesDefaultsForPartialConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "partial.yaml")
	if err := os.WriteFile(path, []byte("storage:\n  path: /tmp/mira-partial\n"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Embeddings.Dimension != 384 {
		t.Fatalf("partial config lost embedding default: got %d", cfg.Embeddings.Dimension)
	}
	if !cfg.AgentMemory.Enabled {
		t.Fatal("partial config lost built-in agent-memory default")
	}
}

func TestValidateKeepsAgentMemoryBudgetWithinMiraBudget(t *testing.T) {
	cfg := Default()
	cfg.Allocator.DefaultBudget = 500
	cfg.AgentMemory.Recall.DefaultBudgetTokens = 2000
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if cfg.AgentMemory.Recall.DefaultBudgetTokens != 500 {
		t.Fatalf("agent memory budget = %d, want global MIRA budget 500", cfg.AgentMemory.Recall.DefaultBudgetTokens)
	}
}

// ── LoadOrDefault ─────────────────────────────────────────────────────────────

func TestLoadOrDefault_MissingFile(t *testing.T) {
	cfg, err := LoadOrDefault("/definitely/not/here/config.yaml")
	if err != nil {
		t.Fatalf("LoadOrDefault() unexpected error = %v", err)
	}
	if cfg == nil {
		t.Fatal("LoadOrDefault() returned nil config")
	}
	if cfg.Storage.Path == "" {
		t.Error("default config should have a storage path")
	}
}

func TestLoadOrDefault_ExistingFile(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "config.yaml")
	cfg := Default()
	cfg.System.Version = "from-file"
	cfg.MCP.Version = "from-file"
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadOrDefault(path)
	if err != nil {
		t.Fatalf("LoadOrDefault() error = %v", err)
	}
	if loaded.System.Version != CurrentVersion {
		t.Errorf("system version = %q, want %q", loaded.System.Version, CurrentVersion)
	}
	if loaded.MCP.Version != CurrentVersion {
		t.Errorf("MCP version = %q, want %q", loaded.MCP.Version, CurrentVersion)
	}
}

func TestLoadOrDefault_EmptyPath(t *testing.T) {
	// Should resolve to a default path — likely won't exist, so returns Default().
	cfg, err := LoadOrDefault("")
	if err != nil {
		t.Fatalf("LoadOrDefault(\"\") error = %v", err)
	}
	if cfg == nil {
		t.Fatal("returned nil")
	}
}

func TestLoadOrDefault_MIRA_DATA_PATH(t *testing.T) {
	t.Setenv("MIRA_DATA_PATH", "/custom/data")
	cfg, err := LoadOrDefault("/nonexistent/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Storage.Path != "/custom/data" {
		t.Errorf("Storage.Path = %q, want %q", cfg.Storage.Path, "/custom/data")
	}
}

// ── ResolveConfigPath ─────────────────────────────────────────────────────────

func TestResolveConfigPath_Preferred(t *testing.T) {
	got := ResolveConfigPath("/my/config.yaml")
	if got != "/my/config.yaml" {
		t.Errorf("ResolveConfigPath(preferred) = %q, want %q", got, "/my/config.yaml")
	}
}

func TestResolveConfigPath_EnvVar(t *testing.T) {
	want := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("MIRA_CONFIG", want)
	got := ResolveConfigPath("")
	if got != want {
		t.Errorf("ResolveConfigPath(env) = %q, want %q", got, want)
	}
}

func TestResolveConfigPath_Default(t *testing.T) {
	t.Setenv("MIRA_CONFIG", "")
	got := ResolveConfigPath("")
	if got == "" {
		t.Error("ResolveConfigPath should return a non-empty path")
	}
}

// ── fallbackConfigDir ─────────────────────────────────────────────────────────

func TestFallbackConfigDir_HomeSet(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	got := fallbackConfigDir()
	want := filepath.Join(home, ".config")
	if got != want {
		t.Errorf("fallbackConfigDir() = %q, want %q", got, want)
	}
}

func TestFallbackConfigDir_HomeEmpty(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	// Also clear XDG-style env vars that UserConfigDir might use
	t.Setenv("XDG_CONFIG_HOME", "")
	got := fallbackConfigDir()
	if got != "." {
		want := "."
		t.Errorf("fallbackConfigDir() = %q, want %q", got, want)
	}
}

func TestValidateHTTPBindingsAllowsMetricsWithoutListener(t *testing.T) {
	cfg := Default()
	cfg.Metrics.Enabled = true
	cfg.Metrics.PrometheusAddr = ""
	cfg.Metrics.AuthToken = ""
	if err := cfg.ValidateHTTPBindings(); err != nil {
		t.Fatalf("simple in-process metrics should not require an HTTP auth token: %v", err)
	}
}

func TestFallbackConfigDir_UsedByResolveConfigPath(t *testing.T) {
	// When os.UserConfigDir succeeds, fallbackConfigDir is not called.
	// Force UserConfigDir to fail by clearing HOME and XDG_CONFIG_HOME.
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("MIRA_CONFIG", "")
	got := ResolveConfigPath("")
	// Should not be empty — fallbackConfigDir returns "." so path is "./mira/config.yaml"
	if got == "" {
		t.Error("ResolveConfigPath should return non-empty even when UserConfigDir fails")
	}
}

func TestLocalAuthTokenIsStableAndRedacted(t *testing.T) {
	dir := t.TempDir()
	a, err := EnsureLocalAuthToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := EnsureLocalAuthToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) < 40 || a != b {
		t.Fatal("token must be strong and persistent")
	}
	data, err := os.ReadFile(filepath.Join(dir, "local-auth-token"))
	if err != nil || string(data) != a {
		t.Fatal("token file missing or changed")
	}
}
func TestLocalAuthTokenConcurrentCreation(t *testing.T) {
	dir := t.TempDir()
	results := make(chan string, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() { token, err := EnsureLocalAuthToken(dir); results <- token; errs <- err }()
	}
	first := ""
	for i := 0; i < 8; i++ {
		token := <-results
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = token
		} else if first != token {
			t.Fatal("concurrent callers received different tokens")
		}
	}
}

func TestResolveConfigPath_FindsProjectMiraConfigFromSubdirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	projectConfig := filepath.Join(root, ".mira", "config.yaml")
	if err := os.WriteFile(projectConfig, []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	t.Setenv("MIRA_CONFIG", "")
	if got := ResolveConfigPath(""); got != projectConfig {
		t.Fatalf("ResolveConfigPath = %q, want %q", got, projectConfig)
	}
}

func TestResolveConfigPath_KeepsLocalConfigYAMLPrecedence(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mira", "config.yaml"), []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(local, []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("MIRA_CONFIG", "")
	if got := ResolveConfigPath(""); got != local {
		t.Fatalf("ResolveConfigPath = %q, want %q", got, local)
	}
}
