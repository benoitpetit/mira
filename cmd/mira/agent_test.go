package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/agentinstall"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

// setUserHome mirrors both the Unix HOME and the Windows USERPROFILE so
// os.UserHomeDir stays isolated from the developer profile on every platform.
func setUserHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// setUserConfigDir mirrors both XDG_CONFIG_HOME and the Windows AppData so
// os.UserConfigDir resolves to the temporary directory on every platform.
func setUserConfigDir(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
}

func TestInitPersistsSharingOptions(t *testing.T) {
	tests := []struct {
		name        string
		flags       []string
		preferences bool
		soul        bool
	}{
		{name: "private by default"},
		{name: "share preferences", flags: []string{"--share-preferences"}, preferences: true},
		{name: "share soul", flags: []string{"--share-soul"}, soul: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			projectDir := t.TempDir()
			args := append([]string{"--dir", projectDir}, tt.flags...)
			cmd := newInitCmd()
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("mira init: %v", err)
			}
			cfg, err := config.Load(filepath.Join(projectDir, ".mira", "config.yaml"))
			if err != nil {
				t.Fatalf("load initialized config: %v", err)
			}
			if cfg.Sharing.Preferences != tt.preferences || cfg.Sharing.Soul != tt.soul {
				t.Fatalf("sharing = %+v, want preferences=%v soul=%v", cfg.Sharing, tt.preferences, tt.soul)
			}
		})
	}
}

func TestClientMCPAdaptersPreserveExistingConfiguration(t *testing.T) {
	for _, tt := range []struct {
		name      string
		initial   string
		configure func(string, string, string, bool) ([]byte, error)
		json      bool
	}{
		{name: "OpenCode", initial: `{"theme":"dark","mcp":{"other":{"type":"local","command":"other"}}}`, configure: configureOpenCodeMCP, json: true},
		{name: "Pi", initial: `{"mcpServers":{"other":{"command":"other"}}}`, configure: configurePiMCP, json: true},
		{name: "Hermes", initial: "theme: dark\nmcp_servers:\n  other:\n    command: other\n", configure: configureHermesMCP},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config")
			if err := os.WriteFile(path, []byte(tt.initial), 0o600); err != nil {
				t.Fatal(err)
			}
			data, err := tt.configure(path, "/bin/mira", "/project/.mira/config.yaml", false)
			if err != nil {
				t.Fatal(err)
			}
			settings := map[string]any{}
			if tt.json {
				err = json.Unmarshal(data, &settings)
			} else {
				err = yaml.Unmarshal(data, &settings)
			}
			if err != nil {
				t.Fatal(err)
			}
			key := "mcp"
			switch tt.name {
			case "Pi":
				key = "mcpServers"
			case "Hermes":
				key = "mcp_servers"
			}
			servers := settings[key].(map[string]any)
			if servers["other"] == nil || servers["mira"] == nil {
				t.Fatalf("MCP entries were not preserved and merged: %#v", servers)
			}
		})
	}
}

func TestCursorRuleHasFrontMatter(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".cursor", "rules", "mira.mdc")
	if err := installManagedInstructions(path, "MIRA guidance", false, io.Discard); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "---\n") || !strings.Contains(string(data), "alwaysApply: true") {
		t.Fatalf("Cursor rule is missing front matter: %s", data)
	}
}

func TestAgentStatusReportsActualModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	manifest := agentinstall.DefaultManifest("opencode", t.TempDir())
	manifest.RecallMode = agentinstall.IntegrationSkillGuided
	manifest.CaptureMode = agentinstall.IntegrationNone
	if err := agentinstall.SaveManifest(path, manifest); err != nil {
		t.Fatal(err)
	}
	cmd := newAgentStatusCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"--manifest", path})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "recall=skill-guided capture=none") {
		t.Fatalf("status lacks actual modes: %s", output.String())
	}
}

func TestAgentDocumentationContract(t *testing.T) {
	clients := agentinstall.SupportedClients()
	if len(clients) != 8 {
		t.Fatalf("public clients = %d, want 8", len(clients))
	}
	for _, client := range clients {
		if client.ID == "" || !client.RecallMode.IsValid() || !client.CaptureMode.IsValid() {
			t.Fatalf("invalid public client contract: %#v", client)
		}
	}
}

func TestAgentHooksInstallSessionStartForCodexAndClaude(t *testing.T) {
	projectRoot := t.TempDir()
	configPath := filepath.Join(projectRoot, ".mira", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	options := agentInstallOptions{
		BinaryPath:   "/bin/mira",
		MiraConfig:   configPath,
		ManifestPath: filepath.Join(projectRoot, ".mira", "agent.yaml"),
		Scope:        agentinstall.ScopeProject,
		Policy:       string(agentinstall.PolicyStandard),
	}
	for _, client := range []string{clientCodex, clientClaudeCode} {
		t.Run(client, func(t *testing.T) {
			cmd := &cobra.Command{}
			if err := installAgentHooks(cmd, client, t.TempDir(), options); err != nil {
				t.Fatalf("install hooks: %v", err)
			}
			path := resolvedAgentHookPath(client, options, t.TempDir())
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read hooks: %v", err)
			}
			var settings map[string]any
			if err := json.Unmarshal(data, &settings); err != nil {
				t.Fatal(err)
			}
			hooks := settings["hooks"].(map[string]any)
			events := []string{"SessionStart", "UserPromptSubmit"}
			if client == clientClaudeCode {
				events = append(events, "PreCompact", "SessionEnd")
			}
			for _, event := range events {
				if _, ok := hooks[event]; !ok {
					t.Errorf("missing %s hook", event)
				}
			}
		})
	}
}

func TestNormalizeAgentEventAppliesClientEventAndManifest(t *testing.T) {
	event, err := normalizeAgentEvent(strings.NewReader(`{"role":"user","content":"Keep project memory local.","session_id":"s1"}`), "codex", "prompt-submit", "/project/.mira/agent.yaml")
	if err != nil {
		t.Fatalf("normalizeAgentEvent failed: %v", err)
	}
	if event.Client != "codex" || event.EventName != "prompt-submit" || event.ManifestPath != "/project/.mira/agent.yaml" || event.Role != "user" || event.SessionID != "s1" {
		t.Fatalf("unexpected normalized event: %+v", event)
	}
}

func TestNormalizeAgentEventRejectsMalformedInput(t *testing.T) {
	if _, err := normalizeAgentEvent(strings.NewReader("not json"), "codex", "prompt-submit", "manifest"); err == nil {
		t.Fatal("normalizeAgentEvent accepted malformed JSON")
	}
}

func TestNormalizeAgentEventAdaptsClientHookPayloads(t *testing.T) {
	claude, err := normalizeAgentEvent(strings.NewReader(`{"prompt":"Use a local memory store for this project.","session_id":"s2"}`), "claude-code", "prompt-submit", "manifest")
	if err != nil || claude.Role != "user" || claude.Content == "" {
		t.Fatalf("Claude hook payload was not normalized: %+v err=%v", claude, err)
	}
	windsurf, err := normalizeAgentEvent(strings.NewReader(`{"agent_action_name":"post_cascade_response","tool_info":{"response":"### Planner Response\\nThe response should stay concise.\\n### Tool Action\\ncommand output"}}`), "windsurf", "response-complete", "manifest")
	if err != nil || windsurf.Role != agentbridge.RoleAssistant || windsurf.Content != "" {
		t.Fatalf("mixed Windsurf response must not become assistant evidence: %+v err=%v", windsurf, err)
	}
}

func TestNormalizeWindsurfResponseDoesNotCaptureMixedToolOutput(t *testing.T) {
	event, err := normalizeAgentEvent(strings.NewReader(`{"agent_action_name":"post_cascade_response","tool_info":{"response":"### Planner Response\\nI will inspect the configuration.\\n### Tool Action\\nAPI_KEY=secret-from-command"}}`), "windsurf", "response-complete", "manifest")
	if err != nil {
		t.Fatalf("normalize Windsurf response: %v", err)
	}
	if event.Content != "" {
		t.Fatalf("mixed Cascade response was accepted as assistant evidence: %q", event.Content)
	}
}

func TestConfigureWindsurfAgentHooksUsesStructuredTranscript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hooks.json")
	if err := os.WriteFile(path, []byte(`{"hooks":{"post_cascade_response":[{"command":"mira response"},{"command":"other hook"}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := configureWindsurfAgentHooks(path, "mira prompt", true, "mira response")
	if err != nil {
		t.Fatalf("configure Windsurf hooks: %v", err)
	}
	var settings struct {
		Hooks map[string][]map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings.Hooks["post_cascade_response_with_transcript"]) != 1 {
		t.Fatalf("structured transcript hook = %+v, want one MIRA handler", settings.Hooks["post_cascade_response_with_transcript"])
	}
	if len(settings.Hooks["post_cascade_response"]) != 1 || settings.Hooks["post_cascade_response"][0]["command"] != "other hook" {
		t.Fatalf("legacy hook migration did not preserve other hooks: %+v", settings.Hooks["post_cascade_response"])
	}
}

func TestNormalizeWindsurfTranscriptUsesOnlyAssistantPlannerResponses(t *testing.T) {
	home := t.TempDir()
	setUserHome(t, home)
	transcriptDir := filepath.Join(home, ".windsurf", "transcripts")
	if err := os.MkdirAll(transcriptDir, 0o700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(transcriptDir, "trajectory.jsonl")
	content := strings.Join([]string{
		`{"type":"user_input","user_input":{"user_response":"older question"}}`,
		`{"type":"planner_response","planner_response":{"response":"Older assistant response"}}`,
		`{"type":"user_input","user_input":{"user_response":"current question"}}`,
		`{"type":"planner_response","planner_response":{"response":"I checked the configuration."}}`,
		`{"type":"code_action","code_action":{"output":"TOOL_SECRET=never-capture"}}`,
		`{"type":"planner_response","planner_response":{"response":"The configuration uses a local store."}}`,
	}, "\n")
	if err := os.WriteFile(transcript, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := `{"agent_action_name":"post_cascade_response_with_transcript","tool_info":{"transcript_path":` + strconv.Quote(transcript) + `}}`
	event, err := normalizeAgentEvent(strings.NewReader(payload), "windsurf", "response-complete", "manifest")
	if err != nil {
		t.Fatalf("normalize transcript response: %v", err)
	}
	if event.Role != agentbridge.RoleAssistant || event.Content != "I checked the configuration.\nThe configuration uses a local store." {
		t.Fatalf("transcript event = %+v, want only assistant response from latest turn", event)
	}
}

func TestNormalizeClaudeLifecycleEventsWithoutContent(t *testing.T) {
	for _, tt := range []struct {
		hook string
		want string
	}{
		{hook: "PreCompact", want: agentbridge.EventSessionCompacted},
		{hook: "SessionEnd", want: agentbridge.EventSessionEnd},
	} {
		t.Run(tt.hook, func(t *testing.T) {
			event, err := normalizeAgentEvent(strings.NewReader(`{"hook_event_name":"`+tt.hook+`","session_id":"lifecycle-session"}`), "claude-code", "session-start", "manifest")
			if err != nil {
				t.Fatalf("lifecycle payload rejected: %v", err)
			}
			if event.EventName != tt.want || event.SessionID != "lifecycle-session" || event.Content != "" {
				t.Fatalf("unexpected normalized lifecycle event: %+v", event)
			}
		})
	}
}

func TestAgentInstallCursorIsIdempotentAndWritesManagedFiles(t *testing.T) {
	projectDir := t.TempDir()
	initCmd := newInitCmd()
	initCmd.SetArgs([]string{"--dir", projectDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatalf("init failed: %v", err)
	}
	configPath := filepath.Join(projectDir, ".mira", "config.yaml")
	runInstall := func() string {
		cmd := newAgentCmd()
		var output bytes.Buffer
		cmd.SetOut(&output)
		cmd.SetArgs([]string{"install", "--client", "cursor", "--mira-config", configPath, "--policy", "standard", "--capture-mode", "full", "--transient-ttl-hours", "24"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("agent install failed: %v", err)
		}
		return output.String()
	}
	runInstall()
	runInstall()

	manifestPath := filepath.Join(projectDir, ".mira", "agent.yaml")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("manifest missing: %v", err)
	}
	if !strings.Contains(string(manifest), "policy: standard") {
		t.Fatalf("manifest missing policy: %s", manifest)
	}
	loadedManifest, err := agentinstall.LoadManifest(manifestPath)
	if err != nil || loadedManifest.Capture.Mode != agentinstall.CaptureModeFull || loadedManifest.Capture.TransientTTLHours != 24 {
		t.Fatalf("capture mode and TTL were not installed: manifest=%+v err=%v", loadedManifest.Capture, err)
	}
	rules, err := os.ReadFile(filepath.Join(projectDir, ".cursor", "rules", "mira.mdc"))
	if err != nil {
		t.Fatalf("managed Cursor rules missing: %v", err)
	}
	if strings.Count(string(rules), "MIRA:BEGIN managed instructions") != 1 {
		t.Fatalf("managed rules were duplicated: %s", rules)
	}
	mcp, err := os.ReadFile(filepath.Join(projectDir, ".cursor", "mcp.json"))
	if err != nil || strings.Count(string(mcp), `"mira"`) != 1 {
		t.Fatalf("Cursor MCP config is invalid: %s err=%v", mcp, err)
	}
}

func TestAgentInstallDoctorMatrixUsesProjectOwnedArtifacts(t *testing.T) {
	miraBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	for _, executable := range []string{"codex", "claude"} {
		if runtime.GOOS == "windows" {
			executable += ".cmd"
		}
		path := filepath.Join(binDir, executable)
		contents, mode := []byte("#!/bin/sh\nexit 0\n"), os.FileMode(0o755)
		if runtime.GOOS == "windows" {
			contents, mode = []byte("@echo off\r\nexit /b 0\r\n"), 0o600
		}
		if err := os.WriteFile(path, contents, mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", binDir)
	setUserHome(t, t.TempDir())
	// Keep the Hermes subtest away from the real profile: it installs a
	// profile-level hook pointing at the test binary.
	t.Setenv("HERMES_HOME", filepath.Join(t.TempDir(), "hermes"))

	for _, client := range []string{"codex", "claude-code", "windsurf", "cursor", "hermes", "opencode", "pi"} {
		t.Run(client, func(t *testing.T) {
			projectDir := t.TempDir()
			initCmd := newInitCmd()
			initCmd.SetArgs([]string{"--dir", projectDir})
			if err := initCmd.Execute(); err != nil {
				t.Fatalf("init failed: %v", err)
			}
			configPath := filepath.Join(projectDir, ".mira", "config.yaml")
			manifestPath := filepath.Join(projectDir, ".mira", "agent.yaml")
			clientConfig := filepath.Join(projectDir, ".agent-config", client+".json")
			clientConfigArgs := []string{"--client-config", clientConfig}
			if client == clientClaudeCode {
				clientConfigArgs = nil
			}
			install := newAgentCmd()
			install.SetArgs(append([]string{"install", "--client", client, "--mira-config", configPath, "--mira-binary", miraBinary}, clientConfigArgs...))
			if err := install.Execute(); err != nil {
				t.Fatalf("install failed: %v", err)
			}
			reinstall := newAgentCmd()
			reinstall.SetArgs(append([]string{"install", "--client", client, "--mira-config", configPath, "--mira-binary", miraBinary}, clientConfigArgs...))
			if err := reinstall.Execute(); err != nil {
				t.Fatalf("reinstall failed: %v", err)
			}
			manifest, err := agentinstall.LoadManifest(manifestPath)
			if err != nil {
				t.Fatalf("load manifest: %v", err)
			}
			if client != clientClaudeCode && manifest.ClientConfigPath != clientConfig {
				t.Fatalf("client config path = %q, want %q", manifest.ClientConfigPath, clientConfig)
			}
			// Hermes hooks live in the active profile configuration by design.
			if client != agentClientHermes && manifest.HookConfigPath != "" && !strings.HasPrefix(manifest.HookConfigPath, projectDir+string(filepath.Separator)) {
				t.Fatalf("hook config escaped project scope: %q", manifest.HookConfigPath)
			}
			doctor := newAgentCmd()
			doctor.SetArgs([]string{"doctor", "--manifest", manifestPath})
			if err := doctor.Execute(); err != nil {
				t.Fatalf("doctor failed: %v", err)
			}
		})
	}
}

func TestAgentInstallDryRunDoesNotWrite(t *testing.T) {
	projectDir := t.TempDir()
	initCmd := newInitCmd()
	initCmd.SetArgs([]string{"--dir", projectDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(projectDir, ".mira", "config.yaml")
	cmd := newAgentCmd()
	cmd.SetArgs([]string{"install", "--client", "cursor", "--mira-config", configPath, "--dry-run"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("dry-run install failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".mira", "agent.yaml")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created manifest: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".cursor")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created Cursor files: %v", err)
	}
}

func TestAgentUninstallPreservesUserInstructionContent(t *testing.T) {
	projectDir := t.TempDir()
	initCmd := newInitCmd()
	initCmd.SetArgs([]string{"--dir", projectDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(projectDir, ".mira", "config.yaml")
	install := newAgentCmd()
	install.SetArgs([]string{"install", "--client", "cursor", "--mira-config", configPath})
	if err := install.Execute(); err != nil {
		t.Fatal(err)
	}
	rulesPath := filepath.Join(projectDir, ".cursor", "rules", "mira.mdc")
	rules, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatal(err)
	}
	rules = append([]byte("# User rules\nKeep this.\n"), rules...)
	if err := os.WriteFile(rulesPath, rules, 0o644); err != nil {
		t.Fatal(err)
	}
	uninstall := newAgentCmd()
	uninstall.SetArgs([]string{"uninstall", "--manifest", filepath.Join(projectDir, ".mira", "agent.yaml")})
	if err := uninstall.Execute(); err != nil {
		t.Fatalf("uninstall failed: %v", err)
	}
	remaining, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(remaining) != "# User rules\nKeep this.\n" {
		t.Fatalf("uninstall changed user instructions: %q", remaining)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".mira", "agent.yaml")); !os.IsNotExist(err) {
		t.Fatalf("manifest was not removed: %v", err)
	}
}

func TestAgentUninstallUsesExplicitClientConfigPath(t *testing.T) {
	projectDir := t.TempDir()
	initCmd := newInitCmd()
	initCmd.SetArgs([]string{"--dir", projectDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(projectDir, ".mira", "config.yaml")
	clientPath := filepath.Join(projectDir, "settings", "cursor.json")
	install := newAgentCmd()
	install.SetArgs([]string{"install", "--client", "cursor", "--mira-config", configPath, "--client-config", clientPath})
	if err := install.Execute(); err != nil {
		t.Fatal(err)
	}
	uninstall := newAgentCmd()
	uninstall.SetArgs([]string{"uninstall", "--manifest", filepath.Join(projectDir, ".mira", "agent.yaml")})
	if err := uninstall.Execute(); err != nil {
		t.Fatalf("uninstall failed: %v", err)
	}
	data, err := os.ReadFile(clientPath)
	if err != nil || strings.Contains(string(data), `"mira"`) {
		t.Fatalf("explicit client config was not cleaned: %s err=%v", data, err)
	}
}

func TestAgentDryRunReportsHookChanges(t *testing.T) {
	projectDir := t.TempDir()
	initCmd := newInitCmd()
	initCmd.SetArgs([]string{"--dir", projectDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	cmd := newAgentCmd()
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"install", "--client", "windsurf", "--mira-config", filepath.Join(projectDir, ".mira", "config.yaml"), "--client-config", filepath.Join(projectDir, "windsurf.json"), "--dry-run"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("dry-run install failed: %v", err)
	}
	if !strings.Contains(output.String(), "hooks.json") {
		t.Fatalf("dry-run did not report hook changes: %s", output.String())
	}
}

func TestAgentManifestResolutionWalksUp(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mira", "config.yaml"), []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(root, ".mira", "agent.yaml")
	if err := os.WriteFile(manifestPath, []byte("agent: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "pkg", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	got, err := resolveAgentManifest("")
	if err != nil || got != manifestPath {
		t.Fatalf("resolveAgentManifest = %q, %v; want %q", got, err, manifestPath)
	}
}

func writeTestAgentManifest(t *testing.T, path, client, scope, wing string) string {
	t.Helper()
	manifest := agentinstall.DefaultManifest(client, filepath.Dir(filepath.Dir(path)))
	manifest.Scope = scope
	manifest.Wing = wing
	if err := agentinstall.SaveManifest(path, manifest); err != nil {
		t.Fatalf("save test manifest: %v", err)
	}
	return path
}

func TestResolveAgentManifestPrefersNearestProjectManifest(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "workspace")
	if err := os.MkdirAll(filepath.Join(project, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".mira", "config.yaml"), []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifestPath := writeTestAgentManifest(t, filepath.Join(project, ".mira", "agent.yaml"), "hermes", "project", "project-test")
	sub := filepath.Join(project, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	got, err := resolveAgentManifest("")
	if err != nil || got != manifestPath {
		t.Fatalf("resolveAgentManifest = %q, %v; want nearest project manifest %q", got, err, manifestPath)
	}
}

func TestResolveAgentManifestDoesNotUseAncestorManifestWhenProjectHasNoManifest(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, ".mira", "config.yaml"), []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	setUserConfigDir(t, configDir)
	userManifest := writeTestAgentManifest(t, filepath.Join(configDir, "mira", "agent.yaml"), "hermes", "user", "user-wing")
	sub := filepath.Join(base, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	got, err := resolveAgentManifest("")
	if err != nil {
		t.Fatal(err)
	}
	if got != userManifest {
		t.Fatalf("resolveAgentManifest = %q; want user manifest %q, not an ancestor project manifest", got, userManifest)
	}
}

func TestUserManifestInMiraDirIsNotProjectManifest(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mira", "config.yaml"), []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	userManifest := writeTestAgentManifest(t, filepath.Join(root, ".mira", "agent.yaml"), "hermes", "user", "old-wing")
	if isProjectAgentManifest(userManifest) {
		t.Fatal("user-scope manifest was treated as project manifest because its directory is .mira")
	}
	t.Chdir(root)
	wing, err := agentinstall.ResolveProjectWing(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := agentEventWing(userManifest); got != wing {
		t.Fatalf("agentEventWing = %q; want current project wing %q for a user-scope manifest", got, wing)
	}
}

func TestAgentEventReturnsEmptyOnClientMismatch(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)
	configDir := t.TempDir()
	setUserConfigDir(t, configDir)
	writeTestAgentManifest(t, filepath.Join(configDir, "mira", "agent.yaml"), "opencode", "project", "project-b675c27a578b")
	cmd := newAgentEventCmd()
	var out, errBuf bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(`{"hook_event_name":"pre_llm_call","extra":{"user_message":"hello"}}`))
	cmd.SetArgs([]string{"--client", "hermes", "--event", "prompt-submit"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("output = %q, want {} for a manifest belonging to another client", out.String())
	}
	if !strings.Contains(errBuf.String(), "opencode") || !strings.Contains(errBuf.String(), "hermes") {
		t.Fatalf("stderr = %q, want client mismatch warning", errBuf.String())
	}
}

func TestResolveAgentManifestForClientPrefersMatchingUserManifest(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, ".mira", "config.yaml"), []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	projectManifest := writeTestAgentManifest(t, filepath.Join(base, ".mira", "agent.yaml"), "opencode", "project", "project-b675c27a578b")
	configDir := t.TempDir()
	setUserConfigDir(t, configDir)
	userManifest := writeTestAgentManifest(t, filepath.Join(configDir, "mira", "agent.yaml"), "hermes", "user", "user-wing")
	sub := filepath.Join(base, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	got, err := resolveAgentManifestForClient("hermes", "")
	if err != nil || got != userManifest {
		t.Fatalf("hermes manifest = %q, %v; want user manifest %q", got, err, userManifest)
	}
	got, err = resolveAgentManifestForClient("opencode", "")
	if err != nil || got != projectManifest {
		t.Fatalf("opencode manifest = %q, %v; want project manifest %q", got, err, projectManifest)
	}
	if _, err := resolveAgentManifestForClient("codex", ""); err == nil {
		t.Fatal("expected an error when no manifest belongs to codex")
	}
}

func TestResolveDefaultAgentManifestPrefersActiveHookManifest(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, ".hermes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, ".mira", "config.yaml"), []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	projectManifest := writeTestAgentManifest(t, filepath.Join(base, ".mira", "agent.yaml"), "opencode", "project", "project-b675c27a578b")
	configDir := t.TempDir()
	setUserConfigDir(t, configDir)
	userManifest := writeTestAgentManifest(t, filepath.Join(configDir, "mira", "agent.yaml"), "hermes", "user", "user-wing")
	userManifestRecord, err := agentinstall.LoadManifest(userManifest)
	if err != nil {
		t.Fatal(err)
	}
	clientSpec, ok := agentinstall.LookupClient("hermes")
	if !ok {
		t.Fatal("hermes client not registered")
	}
	userManifestRecord.RecallMode, userManifestRecord.CaptureMode = clientSpec.Modes(agentinstall.PolicyStandard)
	if err := agentinstall.SaveManifest(userManifest, userManifestRecord); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(base, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	got, err := resolveDefaultAgentManifest("")
	if err != nil {
		t.Fatal(err)
	}
	if got != userManifest {
		t.Fatalf("default manifest = %q; want active hook manifest %q", got, userManifest)
	}
	gotExplicit, err := resolveDefaultAgentManifest(projectManifest)
	if err != nil {
		t.Fatal(err)
	}
	if gotExplicit != projectManifest {
		t.Fatalf("explicit manifest = %q; want authoritative project manifest %q", gotExplicit, projectManifest)
	}
}

func TestResolveAgentManifestWalksUp(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, ".mira", "config.yaml")
	if err := os.WriteFile(configPath, []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	gotRoot, gotConfig, err := resolveAgentProject("", "")
	if err != nil {
		t.Fatal(err)
	}
	if gotRoot != root || gotConfig != configPath {
		t.Fatalf("resolveAgentProject = %q, %q; want %q, %q", gotRoot, gotConfig, root, configPath)
	}
}

func TestInstallHermesHooks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	initial := "# keep\nmcp_servers: {}\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	command := hermesAgentHookCommand("/bin/mira", agentbridge.EventPromptSubmit)
	data, err := configureHermesHooks(path, hermesHookSpec{event: "pre_llm_call", command: command})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "pre_llm_call") || !strings.Contains(string(data), "# keep") {
		t.Fatalf("hooks not merged or comments lost:\n%s", data)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := configureHermesHooks(path, hermesHookSpec{event: "pre_llm_call", command: command})
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Hooks map[string][]struct {
			Command string `yaml:"command"`
		} `yaml:"hooks"`
	}
	if err := yaml.Unmarshal(again, &parsed); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entries := range parsed.Hooks {
		for _, entry := range entries {
			if entry.Command == command {
				count++
			}
		}
	}
	if count != 1 {
		t.Fatalf("hook stored %d times:\n%s", count, again)
	}
}

func TestHermesAgentHookCommand(t *testing.T) {
	got := hermesAgentHookCommand("/bin/mira", agentbridge.EventPromptSubmit)
	want := "'/bin/mira' agent event --client hermes --event prompt-submit"
	if got != want {
		t.Fatalf("command = %q, want %q", got, want)
	}
	if strings.Contains(got, "--config") || strings.Contains(got, "--manifest") {
		t.Fatalf("hook command must be project-agnostic: %q", got)
	}
}

func TestRemoveHermesHooksKeepsOtherHooks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	command := hermesAgentHookCommand("/bin/mira", agentbridge.EventPromptSubmit)
	initial := "hooks:\n  pre_llm_call:\n    - command: other-hook\n    - command: \"" + command + "\"\n  on_session_end:\n    - command: other-end\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	data, changed, err := removeHermesHooks(path)
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected a change")
	}
	text := string(data)
	if strings.Contains(text, command) || !strings.Contains(text, "other-hook") || !strings.Contains(text, "other-end") {
		t.Fatalf("unexpected removal result:\n%s", text)
	}
}

func TestNormalizeHermesAgentEvent(t *testing.T) {
	payload := `{"hook_event_name":"pre_llm_call","session_id":"s1","extra":{"user_message":"we decided to use postgres"}}`
	event, err := normalizeAgentEvent(strings.NewReader(payload), "hermes", agentbridge.EventPromptSubmit, "/tmp/agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if event.Role != agentbridge.RoleUser || event.Content != "we decided to use postgres" || event.SessionID != "s1" {
		t.Fatalf("unexpected event: %#v", event)
	}
	payload = `{"hook_event_name":"post_llm_call","session_id":"s1","extra":{"assistant_response":"done"}}`
	event, err = normalizeAgentEvent(strings.NewReader(payload), "hermes", agentbridge.EventResponseComplete, "/tmp/agent.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if event.Role != agentbridge.RoleAssistant || event.Content != "done" {
		t.Fatalf("unexpected event: %#v", event)
	}
}

func TestAgentEventWithoutManifestIsSilentNoOp(t *testing.T) {
	home := t.TempDir()
	setUserHome(t, home)
	setUserConfigDir(t, filepath.Join(home, ".config"))
	// Keep the cwd outside any ancestor .mira project (the development home
	// itself has one), otherwise the test would resolve an unrelated manifest.
	base := t.TempDir()
	t.Chdir(base)
	cmd := newAgentEventCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetIn(strings.NewReader(`{"hook_event_name":"pre_llm_call","extra":{"user_message":"hello"}}`))
	cmd.SetArgs([]string{"--client", "hermes", "--event", "prompt-submit"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("output = %q, want {}", out.String())
	}
}

func TestAgentEventUserManifestUsesCurrentProjectWing(t *testing.T) {
	root := t.TempDir()
	// The test runner's temp dir can live under a home that already contains a
	// .mira/config.yaml. Make the root an explicit project so the nearest
	// project marker is the test root, not an ambient ancestor.
	if err := os.MkdirAll(filepath.Join(root, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mira", "config.yaml"), []byte("# isolated test project\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wing, err := agentinstall.ResolveProjectWing(root)
	if err != nil {
		t.Fatal(err)
	}
	userManifest := filepath.Join(t.TempDir(), ".config", "mira", "agent.yaml")
	if err := os.MkdirAll(filepath.Dir(userManifest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userManifest, []byte("client: codex\nscope: user\npolicy: standard\nwing: user-wing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if isProjectAgentManifest(userManifest) {
		t.Fatal("user manifest recognized as project manifest")
	}
	t.Chdir(root)
	if got := agentEventWing(userManifest); got != wing {
		t.Fatalf("wing = %q, want current project wing %q (user manifest wing must not leak)", got, wing)
	}
}

func TestUserScopeArtifactsAreProjectAgnostic(t *testing.T) {
	body := agentManagedInstructions(agentinstall.Manifest{Scope: agentinstall.ScopeUser, Wing: "project-abc", Policy: agentinstall.PolicyStandard}, "/project/.mira/config.yaml", config.SharingConfig{})
	if strings.Contains(body, "project-abc") || strings.Contains(body, "/project/.mira/config.yaml") {
		t.Fatalf("user-scope instructions leak the install project:\n%s", body)
	}
	project := agentManagedInstructions(agentinstall.Manifest{Scope: agentinstall.ScopeProject, Wing: "project-abc", Policy: agentinstall.PolicyStandard}, "/project/.mira/config.yaml", config.SharingConfig{})
	if !strings.Contains(project, "project-abc") || !strings.Contains(project, "/project/.mira/config.yaml") {
		t.Fatalf("project-scope instructions lost their wing/config:\n%s", project)
	}
	if args := miraServerArgs(""); len(args) != 1 || args[0] != "server" {
		t.Fatalf("user MCP args = %v, want [server]", args)
	}
	if args := miraServerArgs("/p/.mira/config.yaml"); strings.Join(args, " ") != "--config /p/.mira/config.yaml server" {
		t.Fatalf("project MCP args = %v", args)
	}
	if args := codexSetupArgs("/bin/mira", ""); strings.Contains(strings.Join(args, " "), "--config") {
		t.Fatalf("user-scope Codex registration must not pin a config: %v", args)
	}
}

func TestAgentManagedInstructionsReflectProjectSharingPolicy(t *testing.T) {
	manifest := agentinstall.Manifest{Scope: agentinstall.ScopeProject, Wing: "project-abc", Policy: agentinstall.PolicyStandard}
	shared := agentManagedInstructions(manifest, "/project/.mira/config.yaml", config.SharingConfig{Preferences: true, Soul: true})
	for _, want := range []string{"General preferences are shared", "Soul identity is shared"} {
		if !strings.Contains(shared, want) {
			t.Errorf("shared project instructions missing %q:\n%s", want, shared)
		}
	}
	private := agentManagedInstructions(manifest, "/project/.mira/config.yaml", config.SharingConfig{})
	for _, want := range []string{"General preferences stay in this project", "Soul identity stays specific to this project"} {
		if !strings.Contains(private, want) {
			t.Errorf("private project instructions missing %q:\n%s", want, private)
		}
	}
	user := agentManagedInstructions(agentinstall.Manifest{Scope: agentinstall.ScopeUser, Policy: agentinstall.PolicyStandard}, "", config.SharingConfig{})
	if !strings.Contains(user, "Sharing policy follows the active project's configuration") ||
		strings.Contains(user, "General preferences are shared") ||
		strings.Contains(user, "Soul identity is shared") {
		t.Fatalf("user-scope instructions must defer sharing policy to the active project:\n%s", user)
	}
}

func TestAgentManagedInstructionsDefaultsAgentSavedMemoryToEnglish(t *testing.T) {
	body := agentManagedInstructions(agentinstall.Manifest{Scope: agentinstall.ScopeProject, Wing: "project-abc", Policy: agentinstall.PolicyStandard}, "/project/.mira/config.yaml", config.SharingConfig{})
	for _, want := range []string{
		"write the memory content in English by default",
		"explicitly asks to save it in another language",
		"Content captured automatically by MIRA keeps its original language.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("managed instructions missing %q", want)
		}
	}
}

func TestHermesInstallReplacesOldMiraHooks(t *testing.T) {
	miraBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	setUserHome(t, home)
	setUserConfigDir(t, filepath.Join(home, ".config"))
	t.Setenv("HERMES_HOME", filepath.Join(home, ".hermes"))
	hermesConfig := filepath.Join(home, ".hermes", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(hermesConfig), 0o755); err != nil {
		t.Fatal(err)
	}
	oldHook := `/home/ben/.local/bin/mira agent event --client hermes --event prompt-submit`
	otherHook := `node /tmp/other-hook.mjs`
	raw := "hooks:\n  pre_llm_call:\n    - command: '" + oldHook + "'\n      timeout: 30\n    - command: '" + otherHook + "'\n      timeout: 10\n"
	if err := os.WriteFile(hermesConfig, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	projectDir := t.TempDir()
	initCmd := newInitCmd()
	initCmd.SetArgs([]string{"--dir", projectDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	install := newAgentCmd()
	install.SetArgs([]string{
		"install", "--client", "hermes",
		"--mira-config", filepath.Join(projectDir, ".mira", "config.yaml"),
		"--mira-binary", miraBinary,
		"--wing", "workspace",
	})
	if err := install.Execute(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(hermesConfig)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Hooks map[string][]struct {
			Command string `yaml:"command"`
		} `yaml:"hooks"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	entries := cfg.Hooks["pre_llm_call"]
	miraCount := 0
	oldCount := 0
	for _, entry := range entries {
		if strings.Contains(entry.Command, "agent event --client hermes") {
			miraCount++
		}
		if strings.Contains(entry.Command, "/home/ben/.local/bin/mira") {
			oldCount++
		}
	}
	if miraCount != 1 {
		t.Fatalf("MIRA hooks = %d; want exactly 1 after reinstall:\n%s", miraCount, data)
	}
	if oldCount != 0 {
		t.Fatalf("old MIRA hook survived reinstall:\n%s", data)
	}
	foundOther := false
	for _, entry := range entries {
		if entry.Command == otherHook {
			foundOther = true
			break
		}
	}
	if !foundOther {
		t.Fatalf("non-MIRA hook was lost:\n%s", data)
	}
}

func TestHermesInstallDoesNotPinProjectConfigInMCPServer(t *testing.T) {
	miraBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	projectDir := t.TempDir()
	initCmd := newInitCmd()
	initCmd.SetArgs([]string{"--dir", projectDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	setUserHome(t, home)
	t.Setenv("HERMES_HOME", filepath.Join(home, ".hermes"))
	install := newAgentCmd()
	install.SetArgs([]string{
		"install", "--client", "hermes",
		"--mira-config", filepath.Join(projectDir, ".mira", "config.yaml"),
		"--mira-binary", miraBinary,
		"--wing", "workspace",
	})
	if err := install.Execute(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".hermes", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCPServers map[string]struct {
			Args []string `yaml:"args"`
		} `yaml:"mcp_servers"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	entry, ok := cfg.MCPServers["mira"]
	if !ok {
		t.Fatal("Hermes MCP entry missing")
	}
	if len(entry.Args) != 1 || entry.Args[0] != "server" {
		t.Fatalf("Hermes MCP args = %v; want [server] so the server resolves the project config from cwd", entry.Args)
	}
}

func TestAgentInstallHermesUserWritesGlobalGenericSkill(t *testing.T) {
	miraBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	setUserHome(t, home)
	setUserConfigDir(t, filepath.Join(home, ".config"))
	t.Setenv("HERMES_HOME", filepath.Join(home, ".hermes"))
	projectDir := t.TempDir()
	initCmd := newInitCmd()
	initCmd.SetArgs([]string{"--dir", projectDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	install := newAgentCmd()
	install.SetArgs([]string{
		"install", "--client", "hermes", "--scope", "user",
		"--mira-config", filepath.Join(projectDir, ".mira", "config.yaml"),
		"--mira-binary", miraBinary,
		"--wing", "workspace",
	})
	if err := install.Execute(); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(home, ".hermes", "skills", "mira", "SKILL.md")
	data, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("read global skill: %v", err)
	}
	text := string(data)
	if strings.Contains(text, `wing "`) {
		t.Fatalf("global Hermes skill still pins a wing:\n%s", text)
	}
	if !strings.Contains(text, "current project's wing") {
		t.Fatalf("global Hermes skill is not project-agnostic:\n%s", text)
	}
	manifestPath, err := userAgentManifestPath()
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := agentinstall.LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("load user manifest %s: %v", manifestPath, err)
	}
	if manifest.Client != "hermes" || manifest.Scope != agentinstall.ScopeUser {
		t.Fatalf("user manifest = %s/%s; want hermes/user", manifest.Client, manifest.Scope)
	}
}

func TestHermesArtifactPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HERMES_HOME", filepath.Join(home, ".hermes"))
	root := t.TempDir()
	if got := agentInstructionPath("hermes", root, home, "project"); got != filepath.Join(root, "AGENTS.md") {
		t.Fatalf("project instructions = %q", got)
	}
	if got := agentInstructionPath("hermes", root, home, "user"); got != filepath.Join(home, ".hermes", "SOUL.md") {
		t.Fatalf("user instructions = %q", got)
	}
	if got := agentSkillPath("hermes", root, home, "user"); got != filepath.Join(home, ".hermes", "skills", "mira", "SKILL.md") {
		t.Fatalf("user skill = %q", got)
	}
}

func TestHermesDoctorReportsUnapprovedHooks(t *testing.T) {
	hermesHome := t.TempDir()
	t.Setenv("HERMES_HOME", hermesHome)
	command := hermesAgentHookCommand("/bin/mira", agentbridge.EventPromptSubmit)
	if err := os.WriteFile(filepath.Join(hermesHome, "shell-hooks-allowlist.json"), []byte(`{"approvals":[{"event":"pre_llm_call","command":"`+command+`"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	approved, missing := hermesHooksApproved([]hookPair{{"pre_llm_call", command}, {"post_llm_call", "other"}})
	if approved || len(missing) != 1 {
		t.Fatalf("approved=%v missing=%v", approved, missing)
	}
	approved, missing = hermesHooksApproved([]hookPair{{"pre_llm_call", command}})
	if !approved || len(missing) != 0 {
		t.Fatalf("approved=%v missing=%v", approved, missing)
	}
}

func TestHermesUninstallKeepsSharedEntriesUnlessPurged(t *testing.T) {
	hermesHome := t.TempDir()
	t.Setenv("HERMES_HOME", hermesHome)
	path := filepath.Join(hermesHome, "config.yaml")
	command := hermesAgentHookCommand("/bin/mira", agentbridge.EventPromptSubmit)
	initial := "mcp_servers:\n  mira:\n    command: /bin/mira\n    args:\n      - server\nhooks:\n  pre_llm_call:\n    - command: \"" + command + "\"\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	manifest := agentinstall.DefaultManifest("hermes", project)
	manifest.Scope = agentinstall.ScopeProject
	manifest.ClientConfigPath = path
	manifest.HookConfigPath = path
	manifestPath := filepath.Join(project, ".mira", "agent.yaml")
	if err := removeAgentClientFiles(manifest, project, hermesHome, manifestPath, false, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mira:") || !strings.Contains(string(data), "pre_llm_call") {
		t.Fatalf("project uninstall removed shared entries:\n%s", data)
	}
	if err := removeAgentClientFiles(manifest, project, hermesHome, manifestPath, true, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "mira:") || strings.Contains(string(data), "pre_llm_call") {
		t.Fatalf("purge kept shared entries:\n%s", data)
	}
}

func TestUserScopeInstructionAndSkillPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	root := t.TempDir()
	cases := []struct{ client, instruction, skill string }{
		{"codex", filepath.Join(home, ".codex", "AGENTS.md"), filepath.Join(home, ".agents", "skills", "mira", "SKILL.md")},
		{"claude-code", filepath.Join(home, ".claude", "CLAUDE.md"), filepath.Join(home, ".claude", "skills", "mira", "SKILL.md")},
		{"opencode", filepath.Join(home, ".config", "opencode", "AGENTS.md"), filepath.Join(home, ".config", "opencode", "skills", "mira", "SKILL.md")},
		{"pi", filepath.Join(home, ".pi", "agent", "APPEND_SYSTEM.md"), filepath.Join(home, ".pi", "agent", "skills", "mira", "SKILL.md")},
		{"windsurf", filepath.Join(home, ".codeium", "windsurf", "memories", "global_rules.md"), filepath.Join(home, ".windsurf", "skills", "mira", "SKILL.md")},
	}
	for _, c := range cases {
		if got := agentInstructionPath(c.client, root, home, "user"); got != c.instruction {
			t.Errorf("%s instruction = %q, want %q", c.client, got, c.instruction)
		}
		if got := agentSkillPath(c.client, root, home, "user"); got != c.skill {
			t.Errorf("%s skill = %q, want %q", c.client, got, c.skill)
		}
	}
	if got := resolvedAgentMCPPath("pi", root, home, agentInstallOptions{Scope: agentinstall.ScopeUser}); got != filepath.Join(home, ".pi", "agent", "mcp.json") {
		t.Errorf("pi user MCP = %q", got)
	}
}

func TestOpenCodeMCPUsesCommandArray(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	data, err := configureOpenCodeMCP(path, "/bin/mira", "/p/.mira/config.yaml", false)
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		MCP map[string]struct {
			Type    string   `json:"type"`
			Command []string `json:"command"`
			Enabled bool     `json:"enabled"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		t.Fatal(err)
	}
	entry := settings.MCP["mira"]
	if entry.Type != "local" || !entry.Enabled || strings.Join(entry.Command, " ") != "/bin/mira --config /p/.mira/config.yaml server" {
		t.Fatalf("unexpected OpenCode entry: %#v", entry)
	}
}

func managedBlockForTest(body string) string {
	block, err := agentinstall.MergeManagedBlock("", body)
	if err != nil {
		panic(err)
	}
	return block
}

func TestDetectAgentClientHermes(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".hermes"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("PATH", t.TempDir())
	if got := detectAgentClient(root); got != "hermes" {
		t.Fatalf("detected %q, want hermes", got)
	}
}

func TestLegacyInstructionCleanupKeepsUserContent(t *testing.T) {
	home := t.TempDir()
	legacy := filepath.Join(home, "AGENTS.md")
	body := "# user notes\n\n" + managedBlockForTest("MIRA guidance") + "\nuser tail\n"
	if err := os.WriteFile(legacy, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cleanupLegacyAgentArtifacts("hermes", home, t.TempDir(), false, io.Discard); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "MIRA guidance") || !strings.Contains(string(data), "user notes") || !strings.Contains(string(data), "user tail") {
		t.Fatalf("legacy cleanup damaged the file:\n%s", data)
	}
}

func TestUninstallRemovesOpenCodeAndPiMCPEntries(t *testing.T) {
	home := t.TempDir()
	opencodePath := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(opencodePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opencodePath, []byte(`{"mcp":{"mira":{"type":"local","command":["mira","server"]},"other":{"type":"local"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	piPath := filepath.Join(home, ".pi", "agent", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(piPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(piPath, []byte(`{"mcpServers":{"mira":{"command":"mira"},"other":{"command":"other"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := agentinstall.DefaultManifest("opencode", t.TempDir())
	manifest.Scope = agentinstall.ScopeUser
	manifest.ClientConfigPath = opencodePath
	if err := removeAgentClientFiles(manifest, "", home, "/tmp/agent.yaml", false, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	manifestPi := agentinstall.DefaultManifest("pi", t.TempDir())
	manifestPi.Scope = agentinstall.ScopeUser
	manifestPi.ClientConfigPath = piPath
	if err := removeAgentClientFiles(manifestPi, "", home, "/tmp/agent.yaml", false, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{opencodePath, piPath} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"mira"`) || !strings.Contains(string(data), `"other"`) {
			t.Fatalf("uninstall did not remove only MIRA from %s:\n%s", path, data)
		}
	}
}

func TestUserScopeAgentHookCommandIsProjectAgnostic(t *testing.T) {
	user := agentHookCommand("/bin/mira", "codex", agentbridge.EventPromptSubmit, "/project/.mira/config.yaml", "/home/ben/.config/mira/agent.yaml", true)
	if strings.Contains(user, "--config") || strings.Contains(user, "--manifest") || strings.Contains(user, "/project") {
		t.Fatalf("user-scope hook pins the install project: %q", user)
	}
	project := agentHookCommand("/bin/mira", "codex", agentbridge.EventPromptSubmit, "/project/.mira/config.yaml", "/project/.mira/agent.yaml", false)
	if !strings.Contains(project, "--config") || !strings.Contains(project, "--manifest") {
		t.Fatalf("project-scope hook lost its paths: %q", project)
	}
}

func TestRemoveHermesMCPKeepsForeignMiraEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	initial := "mcp_servers:\n  mira:\n    command: /usr/local/bin/not-mira\n    args:\n      - --custom\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := removeHermesMCP(path); err != nil {
		t.Fatal(err)
	} else if changed {
		t.Fatal("foreign mira entry was removed")
	}
	initial = "mcp_servers:\n  mira:\n    command: /bin/mira\n    args:\n      - server\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	data, changed, err := removeHermesMCP(path)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || strings.Contains(string(data), "mira:") {
		t.Fatalf("mira entry was kept:\n%s", data)
	}
}

func TestHermesInstallPrintsApprovalHint(t *testing.T) {
	miraBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	projectDir := t.TempDir()
	initCmd := newInitCmd()
	initCmd.SetArgs([]string{"--dir", projectDir})
	if err := initCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERMES_HOME", t.TempDir())
	setUserHome(t, t.TempDir())
	install := newAgentCmd()
	var out bytes.Buffer
	install.SetOut(&out)
	install.SetErr(&out)
	install.SetArgs([]string{"install", "--client", "hermes", "--mira-config", filepath.Join(projectDir, ".mira", "config.yaml"), "--mira-binary", miraBinary})
	if err := install.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "approve") {
		t.Fatalf("install output has no approval hint:\n%s", out.String())
	}
}

func TestAgentEventWingUsesProjectRootFromSubdirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".mira", "config.yaml"), []byte("storage: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	rootWing, err := agentinstall.ResolveProjectWing(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	if got := agentEventWing(filepath.Join(t.TempDir(), ".config", "mira", "agent.yaml")); got != rootWing {
		t.Fatalf("wing = %q, want %q", got, rootWing)
	}
}

func TestProjectConfigForManifestPrefersProjectConfig(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mira"), 0o755); err != nil {
		t.Fatal(err)
	}
	projectConfig := filepath.Join(root, ".mira", "config.yaml")
	if err := os.WriteFile(projectConfig, []byte("storage:\n    path: "+filepath.Join(root, "store")+"\nmetrics:\n    prometheus_addr: 127.0.0.1:19090\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A development config at the repository root must not shadow the project one.
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("metrics:\n    prometheus_addr: \":9090\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(root, ".mira", "agent.yaml")
	if err := os.WriteFile(manifestPath, []byte("agent:\n    client: hermes\n    scope: project\n    wing: project-test\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok := projectConfigForManifest(manifestPath)
	if !ok || got != projectConfig {
		t.Fatalf("projectConfigForManifest = %q, %v; want %q", got, ok, projectConfig)
	}
	cfg, err := loadConfigForManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Metrics.PrometheusAddr != "127.0.0.1:19090" {
		t.Fatalf("loaded %q; want the project config 127.0.0.1:19090", cfg.Metrics.PrometheusAddr)
	}
}

func TestProjectConfigForManifestIgnoresUserScope(t *testing.T) {
	root := t.TempDir()
	userConfigDir := filepath.Join(root, ".config", "mira")
	if err := os.MkdirAll(userConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(userConfigDir, "agent.yaml")
	if err := os.WriteFile(manifestPath, []byte("agent:\n    client: hermes\n    scope: user\n    wing: project-test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := projectConfigForManifest(manifestPath); ok {
		t.Fatalf("projectConfigForManifest = %q, true; want false for a user-scope manifest", got)
	}
}
