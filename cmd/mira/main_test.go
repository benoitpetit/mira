package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/agentinstall"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/security"
	"github.com/benoitpetit/mira/internal/testsupport"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/cobra"
)

func TestInitCreatesProjectLocalConfiguration(t *testing.T) {
	projectDir := t.TempDir()
	cmd := newInitCmd()
	cmd.SetArgs([]string{"--dir", projectDir})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("init failed: %v", err)
	}

	configPath := filepath.Join(projectDir, ".mira", "config.yaml")
	if _, err := os.Stat(configPath); err != nil {
		t.Fatalf("configuration was not created: %v", err)
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("generated configuration is invalid: %v", err)
	}
	if got, want := cfg.Storage.Path, filepath.Join(projectDir, ".mira"); got != want {
		t.Errorf("storage path = %q, want %q", got, want)
	}

	second := newInitCmd()
	second.SetArgs([]string{"--dir", projectDir})
	if err := second.Execute(); err == nil {
		t.Fatal("expected init to reject an existing configuration")
	}
}

func TestServerProvidesStartAlias(t *testing.T) {
	for _, alias := range newServerCmd().Aliases {
		if alias == "start" {
			return
		}
	}
	t.Error("server command does not provide the start alias")
}

func TestCodexAgentMCPArgs(t *testing.T) {
	got := codexSetupArgs("/usr/local/bin/mira", "/work/api/.mira/config.yaml")
	want := []string{
		"mcp", "add", "mira", "--", "/usr/local/bin/mira",
		"--config", "/work/api/.mira/config.yaml", "server",
	}
	if len(got) != len(want) {
		t.Fatalf("argument count = %d, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("argument %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestCodexProjectMCPConfigPreservesUnrelatedTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[sandbox]\nmode = \"workspace-write\"\n\n[mcp_servers.other]\ncommand = \"other\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	data, err := configureCodexProjectMCP(path, "/bin/mira", "/project/.mira/config.yaml", false)
	if err != nil {
		t.Fatalf("configure project MCP: %v", err)
	}
	var settings map[string]any
	if err := toml.Unmarshal(data, &settings); err != nil {
		t.Fatalf("result is not TOML: %v", err)
	}
	if got := settings["sandbox"].(map[string]any)["mode"]; got != "workspace-write" {
		t.Errorf("sandbox mode = %q", got)
	}
	servers := settings["mcp_servers"].(map[string]any)
	if got := servers["other"].(map[string]any)["command"]; got != "other" {
		t.Errorf("other MCP command = %q", got)
	}
	if got := servers["mira"].(map[string]any)["command"]; got != "/bin/mira" {
		t.Errorf("MIRA MCP command = %q", got)
	}
}

func TestCodexProjectConfigPath(t *testing.T) {
	if got, want := codexMCPConfigPath("/work/api", "/home/alice", "project"), filepath.Join("/work/api", ".codex", "config.toml"); got != want {
		t.Errorf("project config path = %q, want %q", got, want)
	}
	if got, want := codexHooksConfigPathForScope("/work/api", "/home/alice", "project"), filepath.Join("/work/api", ".codex", "hooks.json"); got != want {
		t.Errorf("project hooks path = %q, want %q", got, want)
	}
}

func TestClaudeCodeAgentMCPArgs(t *testing.T) {
	got := claudeCodeSetupArgs("/usr/local/bin/mira", "/work/api/.mira/config.yaml", "project")
	want := []string{
		"mcp", "add", "mira", "--scope", "project", "--",
		"/usr/local/bin/mira", "--config", "/work/api/.mira/config.yaml", "server",
	}
	if !slices.Equal(got, want) {
		t.Errorf("arguments = %#v, want %#v", got, want)
	}
}

func TestConfigureCursorMCP(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".cursor", "mcp.json")
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"other":{"command":"other","args":[]},"mira":{"command":"old","args":["server"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := configureCursorMCP(path, "/bin/mira", "/project/.mira/config.yaml", false); err == nil {
		t.Fatal("expected a conflicting MIRA Cursor configuration to be rejected")
	}

	data, err := configureCursorMCP(path, "/bin/mira", "/project/.mira/config.yaml", true)
	if err != nil {
		t.Fatalf("configureCursorMCP failed: %v", err)
	}
	var parsedConfig mcpConfigFile
	if err := json.Unmarshal(data, &parsedConfig); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	if parsedConfig.MCPServers["other"].Command != "other" {
		t.Error("existing non-MIRA Cursor servers should be preserved")
	}
	if got := parsedConfig.MCPServers["mira"]; got.Command != "/bin/mira" || !slices.Equal(got.Args, []string{"--config", "/project/.mira/config.yaml", "server"}) {
		t.Errorf("MIRA Cursor config = %#v", got)
	}
}

func TestConfigureMCPConfigPreservesUnknownSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	original := `{"editor":{"fontSize":14},"mcpServers":{"other":{"command":"other","args":[],"custom":true}}}`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := configureMCPConfig(path, "Cursor", "/bin/mira", "/project/.mira/config.yaml", false)
	if err != nil {
		t.Fatalf("configureMCPConfig failed: %v", err)
	}
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	if settings["editor"].(map[string]any)["fontSize"] != float64(14) {
		t.Error("unknown top-level settings should be preserved")
	}
	other := settings["mcpServers"].(map[string]any)["other"].(map[string]any)
	if other["custom"] != true {
		t.Error("unknown MCP server settings should be preserved")
	}
}

func TestCursorMCPConfigPath(t *testing.T) {
	got := cursorMCPConfigPath("/work/api/.mira/config.yaml")
	want := filepath.Join("/work/api", ".cursor", "mcp.json")
	if got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
}

func TestProjectRootFromMiraConfig(t *testing.T) {
	if got, want := projectRootFromMiraConfig(filepath.FromSlash("/work/api/.mira/config.yaml")), filepath.FromSlash("/work/api"); got != want {
		t.Errorf("project root = %q, want %q", got, want)
	}
	if got, want := projectRootFromMiraConfig(filepath.FromSlash("/work/api/config.yaml")), filepath.FromSlash("/work/api"); got != want {
		t.Errorf("custom project root = %q, want %q", got, want)
	}
}

func TestClaudeCodeHooksConfigPathRespectsScope(t *testing.T) {
	configPath := "/work/api/.mira/config.yaml"
	if got, want := claudeCodeHooksConfigPath(configPath, "local", "/home/alice"), filepath.Join("/work/api", ".claude", "settings.local.json"); got != want {
		t.Errorf("local hooks path = %q, want %q", got, want)
	}
	if got, want := claudeCodeHooksConfigPath(configPath, "project", "/home/alice"), filepath.Join("/work/api", ".claude", "settings.json"); got != want {
		t.Errorf("project hooks path = %q, want %q", got, want)
	}
	if got, want := claudeCodeHooksConfigPath(configPath, "user", "/home/alice"), filepath.Join("/home/alice", ".claude", "settings.json"); got != want {
		t.Errorf("user hooks path = %q, want %q", got, want)
	}
}

func TestRedactedSetupPreviewDoesNotExposeCredentials(t *testing.T) {
	data := []byte(`{"api_key":"secret-api-key","nested":{"ANTHROPIC_AUTH_TOKEN":"secret-token"},"name":"mira"}`)
	preview := string(redactedSetupPreview(data))
	for _, secret := range []string{"secret-api-key", "secret-token"} {
		if strings.Contains(preview, secret) {
			t.Fatalf("preview exposed credential %q: %s", secret, preview)
		}
	}
	if !strings.Contains(preview, "[REDACTED]") || !strings.Contains(preview, "mira") {
		t.Fatalf("preview did not preserve safe fields and redaction marker: %s", preview)
	}
}

func TestConfigureWindsurfMCP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp_config.json")
	data, err := configureWindsurfMCP(path, "/bin/mira", "/project/.mira/config.yaml", false)
	if err != nil {
		t.Fatalf("configureWindsurfMCP failed: %v", err)
	}
	var parsedConfig mcpConfigFile
	if err := json.Unmarshal(data, &parsedConfig); err != nil {
		t.Fatalf("result is not JSON: %v", err)
	}
	if got := parsedConfig.MCPServers["mira"]; got.Command != "/bin/mira" || !slices.Equal(got.Args, []string{"--config", "/project/.mira/config.yaml", "server"}) {
		t.Errorf("MIRA Windsurf config = %#v", got)
	}
}

func TestWindsurfMCPConfigPath(t *testing.T) {
	got := windsurfMCPConfigPath("/home/alice")
	want := filepath.Join("/home/alice", ".codeium", "windsurf", "mcp_config.json")
	if got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
}

func TestClaudeDesktopMCPConfigPath(t *testing.T) {
	path, err := claudeDesktopMCPConfigPath("darwin", "/Users/alice", "")
	if err != nil {
		t.Fatalf("macOS path: %v", err)
	}
	if want := filepath.Join("/Users/alice", "Library", "Application Support", "Claude", "claude_desktop_config.json"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	path, err = claudeDesktopMCPConfigPath("windows", "", `C:\\Users\\alice\\AppData\\Roaming`)
	if err != nil {
		t.Fatalf("Windows path: %v", err)
	}
	if !strings.HasSuffix(path, filepath.Join("Claude", "claude_desktop_config.json")) {
		t.Errorf("Windows path = %q", path)
	}
	if _, err := claudeDesktopMCPConfigPath("linux", "/home/alice", ""); err == nil {
		t.Error("expected Linux to require --client-config")
	}
}

func TestAgentInstallDryRunCoversEverySupportedClient(t *testing.T) {
	binaryPath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	for _, clientID := range agentinstall.SupportedClientIDs() {
		t.Run(clientID, func(t *testing.T) {
			projectDir := t.TempDir()
			homeDir := filepath.Join(projectDir, "home")
			configDir := filepath.Join(projectDir, "config")
			t.Setenv("HOME", homeDir)
			t.Setenv("XDG_CONFIG_HOME", configDir)
			t.Setenv("HERMES_HOME", filepath.Join(homeDir, ".hermes"))

			initCmd := newInitCmd()
			initCmd.SetArgs([]string{"--dir", projectDir})
			if err := initCmd.Execute(); err != nil {
				t.Fatalf("init failed: %v", err)
			}

			clientSpec, ok := agentinstall.LookupClient(clientID)
			if !ok {
				t.Fatalf("supported client %q is missing from the registry", clientID)
			}
			scope := agentinstall.ScopeProject
			if !clientSpec.SupportsScope(scope) {
				scope = agentinstall.ScopeUser
			}

			miraConfig := filepath.Join(projectDir, ".mira", "config.yaml")
			clientConfig := filepath.Join(projectDir, "client-config", clientID)
			var output bytes.Buffer
			cmd := newAgentInstallCmd()
			cmd.SetOut(&output)
			cmd.SetErr(&output)
			cmd.SetArgs([]string{
				"--client", clientID,
				"--scope", scope,
				"--policy", string(agentinstall.PolicyStandard),
				"--wing", "api",
				"--mira-config", miraConfig,
				"--client-config", clientConfig,
				"--mira-binary", binaryPath,
				"--dry-run",
			})
			if err := cmd.Execute(); err != nil {
				t.Fatalf("dry-run install failed: %v\n%s", err, output.String())
			}
			if !strings.Contains(output.String(), "Would write manifest") {
				t.Fatalf("dry-run did not plan a manifest:\n%s", output.String())
			}
			instructionPath := agentInstructionPath(clientID, projectDir, homeDir, scope)
			if !strings.Contains(output.String(), "Would write "+instructionPath) {
				t.Fatalf("dry-run did not plan managed instructions at %s:\n%s", instructionPath, output.String())
			}
			if clientSpec.NativeSkill && !strings.Contains(output.String(), filepath.Join("skills", commandMira, "SKILL.md")) {
				t.Fatalf("dry-run did not plan the native skill:\n%s", output.String())
			}
			hookPath := resolvedAgentHookPath(clientID, agentInstallOptions{
				MiraConfig: miraConfig,
				Scope:      scope,
			}, homeDir)
			if hookPath != "" && !strings.Contains(output.String(), "Would write "+hookPath) {
				t.Fatalf("dry-run did not plan supported hooks at %s:\n%s", hookPath, output.String())
			}
			if _, err := os.Stat(filepath.Join(projectDir, ".mira", "agent.yaml")); !os.IsNotExist(err) {
				t.Fatalf("dry-run wrote project manifest: %v", err)
			}
			if _, err := os.Stat(filepath.Join(configDir, commandMira, "agent.yaml")); !os.IsNotExist(err) {
				t.Fatalf("dry-run wrote user manifest: %v", err)
			}
			if _, err := os.Stat(clientConfig); !os.IsNotExist(err) {
				t.Fatalf("dry-run wrote client config: %v", err)
			}
		})
	}
}

func TestReadOptimizeAssertions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "assertions.json")
	if err := os.WriteFile(path, []byte(`["Database is PostgreSQL", "Use migrations"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	assertions, err := readOptimizeAssertions(path)
	if err != nil {
		t.Fatalf("readOptimizeAssertions failed: %v", err)
	}
	if len(assertions) != 2 || assertions[0] != "Database is PostgreSQL" {
		t.Errorf("assertions = %#v", assertions)
	}

	invalid := filepath.Join(dir, "invalid.json")
	if err := os.WriteFile(invalid, []byte(`["ok", " "]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readOptimizeAssertions(invalid); err == nil {
		t.Error("expected an empty assertion to be rejected")
	}
}

func TestConversationMemoryInputs(t *testing.T) {
	messages, err := interactors.ParseConversationMessages([]byte(`{"messages":[{"role":"user","content":"Use PostgreSQL as the primary database."},{"role":"assistant","content":"I will record the decision."}]}`))
	if err != nil {
		t.Fatalf("ParseConversationMessages failed: %v", err)
	}
	if len(messages) != 2 || messages[0].Role != "user" {
		t.Fatalf("messages = %#v", messages)
	}

	inputs, err := interactors.ConversationMemoryInputs(messages, "test", nil, false, 20)
	if err != nil {
		t.Fatalf("ConversationMemoryInputs failed: %v", err)
	}
	if len(inputs) != 1 || inputs[0].Metrics["role"] != "user" {
		t.Errorf("default inputs = %#v, want only the user message", inputs)
	}
	inputs, err = interactors.ConversationMemoryInputs(messages, "test", nil, true, 20)
	if err != nil {
		t.Fatalf("ConversationMemoryInputs including assistant failed: %v", err)
	}
	if len(inputs) != 2 {
		t.Errorf("inputs including assistant = %#v, want two messages", inputs)
	}
}

func TestParseConversationMessagesRejectsEmptyMessages(t *testing.T) {
	if _, err := interactors.ParseConversationMessages([]byte(`[]`)); err == nil {
		t.Error("expected an empty conversation to be rejected")
	}
}

func TestIngestRequiresExactlyOneInputMode(t *testing.T) {
	for _, args := range [][]string{
		{"--wing", "test"},
		{"--wing", "test", "--file", "conversation.json", "--stream"},
	} {
		cmd := newIngestCmd()
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil {
			t.Errorf("args %v: expected input mode validation error", args)
		}
	}
}

func TestIngestDryRunReportsConfiguredContentValidation(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("mcp:\n  max_content_length: 4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conversationPath := filepath.Join(dir, "conversation.json")
	if err := os.WriteFile(conversationPath, []byte(`[{"role":"assistant","content":"excluded"},{"role":"user","content":"five!"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	previousConfigPath := globalFlags.configPath
	globalFlags.configPath = configPath
	t.Cleanup(func() { globalFlags.configPath = previousConfigPath })

	readPipe, writePipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previousStdout := os.Stdout
	os.Stdout = writePipe
	cmd := newIngestCmd()
	cmd.SetArgs([]string{"--file", conversationPath, "--wing", "api", "--min-chars", "1", "--dry-run"})
	commandErr := cmd.Execute()
	_ = writePipe.Close()
	os.Stdout = previousStdout
	output, readErr := io.ReadAll(readPipe)
	_ = readPipe.Close()
	if commandErr != nil {
		t.Fatalf("ingest dry-run failed: %v", commandErr)
	}
	if readErr != nil {
		t.Fatalf("read dry-run output: %v", readErr)
	}
	if !strings.Contains(string(output), "1 fail") || !strings.Contains(string(output), "maximum length of 4") || !strings.Contains(string(output), "Extraction and storage are not attempted") || !strings.Contains(string(output), "[2]") {
		t.Fatalf("dry-run output does not report input validation accurately:\n%s", output)
	}
}

func TestIngestStreamDryRunReportsSourceLineValidation(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("mcp:\n  max_content_length: 4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previousConfigPath := globalFlags.configPath
	globalFlags.configPath = configPath
	t.Cleanup(func() { globalFlags.configPath = previousConfigPath })

	stdin, stdinWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stdinWriter.WriteString("{\"role\":\"assistant\",\"content\":\"excluded\"}\n{\"role\":\"user\",\"content\":\"five!\"}\n"); err != nil {
		t.Fatal(err)
	}
	_ = stdinWriter.Close()
	previousStdin := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() { os.Stdin = previousStdin })

	readPipe, writePipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previousStdout := os.Stdout
	os.Stdout = writePipe
	t.Cleanup(func() { os.Stdout = previousStdout })
	commandErr := ingestConversationStream("api", nil, false, 1, true)
	_ = writePipe.Close()
	os.Stdout = previousStdout
	_ = stdin.Close()
	output, readErr := io.ReadAll(readPipe)
	_ = readPipe.Close()
	if commandErr != nil {
		t.Fatalf("stream ingest dry-run failed: %v", commandErr)
	}
	if readErr != nil {
		t.Fatalf("read stream dry-run output: %v", readErr)
	}
	if !strings.Contains(string(output), "line 2") || !strings.Contains(string(output), "maximum length of 4") || !strings.Contains(string(output), "Extraction and storage are not attempted") {
		t.Fatalf("stream dry-run output does not report the source line accurately:\n%s", output)
	}
}

func TestRenderMarkdownExport(t *testing.T) {
	room := "sprint-42"
	got := renderMarkdownExport([]exportRecord{{
		ID:        "a-memory-id",
		Content:   "Use PostgreSQL for JSONB support.",
		Wing:      "backend",
		Room:      &room,
		Type:      "decision",
		Kind:      "project",
		CreatedAt: "2026-09-02T10:00:00Z",
	}})

	for _, want := range []string{
		"# MIRA memory export",
		"1 memories exported.",
		"## `a-memory-id`",
		"- Wing: `backend`",
		"- Room: `sprint-42`",
		"- Type: `decision`",
		"- Kind: `project`",
		"Use PostgreSQL for JSONB support.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Markdown export missing %q:\n%s", want, got)
		}
	}
}

func TestParseMarkdownImportRoundTrip(t *testing.T) {
	room := "decisions"
	from := time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC)
	until := from.Add(24 * time.Hour)
	export := renderMarkdownExport([]exportRecord{{
		ID:         "memory-id",
		Content:    "Use PostgreSQL for JSONB support.\nKeep the migration reversible.",
		Wing:       "backend",
		Room:       &room,
		Type:       "decision",
		Kind:       "project",
		CreatedAt:  "2026-09-02T10:00:00Z",
		ValidFrom:  &from,
		ValidUntil: &until,
	}})

	records, err := parseImportRecords([]byte(export), "markdown")
	if err != nil {
		t.Fatalf("parseImportRecords failed: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("record count = %d, want 1", len(records))
	}
	got := records[0]
	if got.Content != "Use PostgreSQL for JSONB support.\nKeep the migration reversible." || got.Wing != "backend" || got.Room == nil || *got.Room != room || got.Type != "decision" || got.Kind != "project" {
		t.Errorf("record = %#v, want round-tripped values", got)
	}
	if got.ValidFrom == nil || !got.ValidFrom.Equal(from) || got.ValidUntil == nil || !got.ValidUntil.Equal(until) {
		t.Errorf("validity = %v..%v, want %v..%v", got.ValidFrom, got.ValidUntil, from, until)
	}
}

func TestParseJSONImportRoundTrip(t *testing.T) {
	record := exportRecord{Content: "Remember the JSON format.", Wing: "backend", Type: "fact", Kind: "project"}
	data, err := json.Marshal([]exportRecord{record})
	if err != nil {
		t.Fatal(err)
	}
	records, err := parseImportRecords(data, "json")
	if err != nil || len(records) != 1 {
		t.Fatalf("JSON import = %d records, %v", len(records), err)
	}
	got := records[0]
	if got.Content != record.Content || got.Wing != record.Wing || got.Type != record.Type || got.Kind != record.Kind {
		t.Errorf("JSON round trip = %#v, want %#v", got, record)
	}
}

func TestParseMem0ImportRoundTrip(t *testing.T) {
	room := "decisions"
	from := time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC)
	until := from.Add(24 * time.Hour)
	data, err := json.Marshal(renderMem0Export([]exportRecord{{
		ID:         "memory-id",
		Content:    "Use PostgreSQL for JSONB support.",
		Wing:       "backend",
		Room:       &room,
		Type:       "decision",
		Kind:       "project",
		CreatedAt:  "2026-09-02T10:00:00Z",
		ValidFrom:  &from,
		ValidUntil: &until,
	}}))
	if err != nil {
		t.Fatalf("marshal Mem0 export: %v", err)
	}

	records, err := parseImportRecords(data, "mem0")
	if err != nil {
		t.Fatalf("parseImportRecords failed: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("record count = %d, want 1", len(records))
	}
	got := records[0]
	if got.Content != "Use PostgreSQL for JSONB support." || got.Wing != "backend" || got.Room == nil || *got.Room != room || got.Type != "decision" || got.Kind != "project" {
		t.Errorf("record = %#v, want round-tripped values", got)
	}
	if got.ValidFrom == nil || !got.ValidFrom.Equal(from) || got.ValidUntil == nil || !got.ValidUntil.Equal(until) {
		t.Errorf("validity = %v..%v, want %v..%v", got.ValidFrom, got.ValidUntil, from, until)
	}
}

func TestImportUsesSharedRedactionBoundary(t *testing.T) {
	records, err := parseImportRecords([]byte(`[{"content":"{\"password\":\"hunter two\"}","wing":"w"}]`), "json")
	if err != nil || len(records) != 1 {
		t.Fatalf("parse import: %v", err)
	}
	input, err := importMemoryInput(records[0], "", 100000)
	if err != nil {
		t.Fatal(err)
	}
	fixture := testsupport.New()
	t.Cleanup(fixture.Cleanup)
	_, err = fixture.Store().Execute(context.Background(), input)
	if err != nil || fixture.Memory == nil || fixture.Embedding == nil || fixture.Candidate == nil {
		t.Fatalf("import store: %v", err)
	}
	if strings.Contains(fixture.Input, "hunter two") || strings.Contains(fixture.Memory.Content, "hunter two") || strings.Contains(fixture.Candidate.Verbatim.Content, "hunter two") {
		t.Fatal("import secret leaked")
	}
	provenance, ok := fixture.Memory.Metadata["provenance"].(entities.MemoryProvenance)
	if !ok || provenance.Source != "import" {
		t.Fatalf("provenance: %#v", provenance)
	}
}

func TestImportMemoryInputRejectsInvalidTypeAndKind(t *testing.T) {
	for _, rec := range []importRecord{{Content: "x", Type: "bogus"}, {Content: "x", Kind: "bogus"}} {
		if _, err := importMemoryInput(rec, "", 100000); err == nil {
			t.Errorf("expected invalid type/kind error for %+v", rec)
		}
	}
}

func runImportCLI(t *testing.T, cfgPath, storagePath, file string, dryRun bool) (string, error) {
	t.Helper()
	oldConfig, oldStorage := globalFlags.configPath, globalFlags.storagePath
	globalFlags.configPath, globalFlags.storagePath = cfgPath, storagePath
	t.Cleanup(func() { globalFlags.configPath, globalFlags.storagePath = oldConfig, oldStorage })
	args := []string{"--file", file}
	if dryRun {
		args = append(args, "--dry-run")
	}
	cmd := newImportCmd()
	cmd.SetArgs(args)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = writer
	runErr := cmd.Execute()
	_ = writer.Close()
	os.Stdout = oldStdout
	output, _ := io.ReadAll(reader)
	_ = reader.Close()
	return string(output), runErr
}

func importCLIConfig(t *testing.T, contentLimit int) string {
	t.Helper()
	cfg := config.Default()
	cfg.MCP.MaxContentLength = contentLimit
	cfg.Embeddings.UseSimpleEmbedder = true
	cfg.Metrics.Enabled = false
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportDryRunUsesStoreValidationWithoutCreatingStorage(t *testing.T) {
	cfgPath := importCLIConfig(t, 4)
	cases := []struct {
		name   string
		record importRecord
	}{
		{"empty content", importRecord{Content: "", Wing: "w"}},
		{"invalid wing", importRecord{Content: "ok", Wing: "bad wing"}},
		{"invalid room", importRecord{Content: "ok", Wing: "w", Room: ptrString("bad room")}},
		{"too long", importRecord{Content: "12345", Wing: "w"}},
		{"invalid dates", importRecord{Content: "ok", Wing: "w", ValidFrom: ptrTime(time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC)), ValidUntil: ptrTime(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))}},
		{"invalid kind", importRecord{Content: "ok", Wing: "w", Kind: "bogus"}},
		{"invalid type", importRecord{Content: "ok", Wing: "w", Type: "bogus"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			storage := filepath.Join(t.TempDir(), "must-not-exist")
			data, err := json.Marshal([]importRecord{tc.record})
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "input.json")
			if err = os.WriteFile(file, data, 0o600); err != nil {
				t.Fatal(err)
			}
			output, runErr := runImportCLI(t, cfgPath, storage, file, true)
			if runErr == nil || !strings.Contains(output, "invalid") {
				t.Fatalf("dry-run error/output = %v / %q", runErr, output)
			}
			if _, err = os.Stat(storage); !os.IsNotExist(err) {
				t.Fatalf("dry-run created storage: %v", err)
			}
		})
	}
	t.Run("valid input", func(t *testing.T) {
		storage := filepath.Join(t.TempDir(), "must-not-exist")
		file := filepath.Join(t.TempDir(), "input.json")
		if err := os.WriteFile(file, []byte(`[{"content":"ok","wing":"w","room":"room-1","kind":"project"}]`), 0o600); err != nil {
			t.Fatal(err)
		}
		output, err := runImportCLI(t, cfgPath, storage, file, true)
		if err != nil || !strings.Contains(output, "1 records") {
			t.Fatalf("valid dry-run = %v, output %q", err, output)
		}
		if _, err := os.Stat(storage); !os.IsNotExist(err) {
			t.Fatalf("valid dry-run created storage: %v", err)
		}
	})
}

func TestImportPartialFailureReportsAndReturnsError(t *testing.T) {
	cfgPath := importCLIConfig(t, 100)
	storage := filepath.Join(t.TempDir(), "store")
	data := []byte(`[{"content":"valid memory","wing":"w"},{"content":"bad","wing":"bad wing"}]`)
	file := filepath.Join(t.TempDir(), "input.json")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := runImportCLI(t, cfgPath, storage, file, false)
	if err == nil || !strings.Contains(output, "Import complete: 1 stored, 1 failed (total: 2)") {
		t.Fatalf("partial import = %v, output %q", err, output)
	}
}

func ptrString(s string) *string     { return &s }
func ptrTime(v time.Time) *time.Time { return &v }

func TestPortabilityDocumentationAndFormats(t *testing.T) {
	for _, path := range []string{"README.md", "README_FR.md"} {
		data, err := os.ReadFile(filepath.Join("..", "..", path))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if !strings.Contains(text, "Mem0") || !strings.Contains(text, "SQL") || !strings.Contains(text, "Markdown") {
			t.Errorf("%s omits transfer/backup format distinction", path)
		}
		for _, example := range []string{"--format markdown", "--format mem0", "--dry-run"} {
			if !strings.Contains(text, example) {
				t.Errorf("%s omits documented format example %q", path, example)
			}
		}
		if !strings.Contains(text, "two representatives") && !strings.Contains(text, "deux représentants") && !strings.Contains(text, "jusqu'à deux représentants") {
			t.Errorf("%s omits representative count", path)
		}
	}
}

func TestImportValidationUsesRedactedContentLength(t *testing.T) {
	longSecret := `api_key="` + strings.Repeat("x", 100) + `"`
	shortSecret := `api_key="x"`
	maskedLong, _ := security.RedactSecrets(longSecret)
	maskedShort, _ := security.RedactSecrets(shortSecret)
	limit := len([]rune(maskedLong))
	if len([]rune(maskedLong)) != len([]rune(maskedShort)) {
		t.Fatalf("masked lengths differ: %d != %d", len([]rune(maskedLong)), len([]rune(maskedShort)))
	}
	for _, content := range []string{longSecret, shortSecret} {
		input, err := importMemoryInput(importRecord{Content: content, Wing: "w"}, "", limit)
		if err != nil {
			t.Fatalf("redacted input rejected at limit %d: %v", limit, err)
		}
		if input.Content != maskedLong || strings.Contains(input.Content, "xxxx") || strings.Contains(input.Content, `api_key="x"`) {
			t.Fatalf("input content was not safely redacted: %q", input.Content)
		}
	}

	cfgPath := importCLIConfig(t, limit)
	file := filepath.Join(t.TempDir(), "secrets.json")
	data, err := json.Marshal([]importRecord{
		{Content: longSecret, Wing: "w"},
		{Content: shortSecret, Wing: "w"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := runImportCLI(t, cfgPath, filepath.Join(t.TempDir(), "no-storage"), file, true)
	if err != nil {
		t.Fatalf("dry-run rejected secrets after redaction: %v", err)
	}
	if strings.Contains(output, strings.Repeat("x", 10)) || strings.Contains(output, `api_key="x"`) {
		t.Fatalf("dry-run output leaked secret input: %q", output)
	}
}

func TestRootHelpShowsBanner(t *testing.T) {
	root := newRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), banner) {
		t.Fatalf("root help is missing the banner:\n%s", out.String())
	}
}

func TestRootHelpShowsCommandGroups(t *testing.T) {
	var out bytes.Buffer
	root := newRootCommand()
	root.SetOut(&out)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Getting started:", "Memory:", "Maintenance:"} {
		if !strings.Contains(out.String(), title) {
			t.Fatalf("root help is missing group %q:\n%s", title, out.String())
		}
	}
}

func TestVisibleCommandsHaveExamples(t *testing.T) {
	root := newRootCommand()
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, child := range cmd.Commands() {
			if child.Hidden || !child.IsAvailableCommand() || child.Name() == "help" || child.Name() == "completion" {
				continue
			}
			if strings.TrimSpace(child.Example) == "" {
				t.Errorf("command %q has no Example", child.CommandPath())
			}
			for _, line := range strings.Split(child.Example, "\n") {
				if strings.HasPrefix(line, "\t") {
					t.Errorf("%q example line starts with a tab: %q", child.CommandPath(), line)
				}
			}
			walk(child)
		}
	}
	walk(root)
	if strings.TrimSpace(root.Example) == "" {
		t.Error("root command has no Example")
	}
}

func TestAgentInstallHelpListsEveryClient(t *testing.T) {
	var out bytes.Buffer
	cmd := newAgentInstallCmd()
	cmd.SetOut(&out)
	if err := cmd.ParseFlags(nil); err != nil {
		t.Fatal(err)
	}
	help := cmd.Flag("client").Usage
	for _, id := range agentinstall.SupportedClientIDs() {
		if !strings.Contains(help, id) {
			t.Errorf("--client help is missing %q: %s", id, help)
		}
	}
}

func TestRootDoesNotExposeLegacySetup(t *testing.T) {
	root := newRootCommand()
	for _, cmd := range root.Commands() {
		if cmd.Name() == "setup" {
			t.Fatal("root command still exposes legacy setup")
		}
	}

	found, _, err := root.Find([]string{"setup"})
	if err == nil && found != root && found.Name() == "setup" {
		t.Fatal("root command resolves legacy setup")
	}
}

func TestRuntimeErrorDoesNotPrintUsage(t *testing.T) {
	root := newRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"query"}) // missing -q
	if err := root.Execute(); err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(out.String(), "Usage:") {
		t.Fatalf("runtime error printed usage:\n%s", out.String())
	}
}

func TestUnknownFlagPrintsUsageOnce(t *testing.T) {
	root := newRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"doctor", "--nope"})
	if err := root.Execute(); err == nil {
		t.Fatal("expected an error")
	}
	if strings.Count(out.String(), "Usage:") != 1 {
		t.Fatalf("want usage once, got:\n%s", out.String())
	}
}
