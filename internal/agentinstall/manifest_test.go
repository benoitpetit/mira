package agentinstall

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDefaultManifestUsesPrudentStandardPolicy(t *testing.T) {
	manifest := DefaultManifest("codex", "/repo")

	if manifest.Client != "codex" || manifest.Scope != ScopeProject {
		t.Fatalf("unexpected client scope: %+v", manifest)
	}
	if manifest.Policy != PolicyStandard || !manifest.Capture.UserPrompts {
		t.Fatalf("unexpected default policy: %+v", manifest)
	}
	if manifest.Capture.AssistantResponses || !manifest.Capture.RedactSecrets {
		t.Fatalf("prudent defaults leaked assistant capture or disabled redaction: %+v", manifest.Capture)
	}
	if manifest.Capture.Mode != CaptureModeClassified || manifest.Capture.TransientTTLHours != defaultTransientTTLHours {
		t.Fatalf("unexpected capture defaults: mode=%q ttl_hours=%d", manifest.Capture.Mode, manifest.Capture.TransientTTLHours)
	}
	if !manifest.Recall.Enabled || manifest.Recall.BudgetTokens <= 0 {
		t.Fatalf("unexpected recall defaults: %+v", manifest.Recall)
	}
}

func TestManifestRoundTripsYAMLAndPreservesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".mira", "agent.yaml")
	manifest := DefaultManifest("claude-code", "/project")
	manifest.Wing = "my-project"
	manifest.ClientConfigPath = "/project/.cursor/mcp.json"
	manifest.HookConfigPath = "/home/user/.codex/hooks.json"
	manifest.RecallMode = IntegrationHook
	manifest.CaptureMode = IntegrationHook
	manifest.Capture.MinChars = 32
	manifest.Capture.Mode = CaptureModeFull
	manifest.Capture.TransientTTLHours = 48
	manifest.Recall.BudgetTokens = 720

	if err := SaveManifest(path, manifest); err != nil {
		t.Fatalf("SaveManifest failed: %v", err)
	}
	got, err := LoadManifest(path)
	if err != nil {
		t.Fatalf("LoadManifest failed: %v", err)
	}
	if got.Client != manifest.Client || got.Wing != manifest.Wing || got.ClientConfigPath != manifest.ClientConfigPath || got.HookConfigPath != manifest.HookConfigPath || got.RecallMode != IntegrationHook || got.CaptureMode != IntegrationHook || got.Capture.MinChars != 32 || got.Capture.Mode != CaptureModeFull || got.Capture.TransientTTLHours != 48 || got.Recall.BudgetTokens != 720 {
		t.Fatalf("round trip changed manifest: got %+v want %+v", got, manifest)
	}
	if got.Capture.AssistantResponses || !got.Capture.RedactSecrets {
		t.Fatalf("round trip lost prudent defaults: %+v", got.Capture)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat manifest: %v", err)
	}
	// Windows Mode().Perm reports writable files as 0666, regardless of ACLs.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("manifest permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestLoadManifestRejectsInvalidPolicyAndWing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := os.WriteFile(path, []byte("client: codex\nscope: project\npolicy: reckless\nwing: bad wing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(path); err == nil {
		t.Fatal("LoadManifest accepted invalid policy and wing")
	}
}

func TestResolveProjectWingIsStableForNormalizedAbsolutePath(t *testing.T) {
	root := t.TempDir()
	first, err := ResolveProjectWing(root)
	if err != nil {
		t.Fatalf("ResolveProjectWing failed: %v", err)
	}
	second, err := ResolveProjectWing(filepath.Join(root, "."))
	if err != nil {
		t.Fatalf("ResolveProjectWing normalized path failed: %v", err)
	}
	if first != second {
		t.Fatalf("wing is not stable: %q != %q", first, second)
	}
	if !wingPattern.MatchString(first) {
		t.Fatalf("wing %q contains unsupported characters", first)
	}
}

func TestResolveProjectWingFollowsGitRemoteAcrossMovedCheckouts(t *testing.T) {
	firstRoot := t.TempDir()
	secondRoot := t.TempDir()
	for _, root := range []string{firstRoot, secondRoot} {
		writeTestGitRemote(t, root, "git@github.com:example/mira-project.git")
	}

	first, err := ResolveProjectWing(firstRoot)
	if err != nil {
		t.Fatalf("resolve first project wing: %v", err)
	}
	second, err := ResolveProjectWing(secondRoot)
	if err != nil {
		t.Fatalf("resolve moved checkout wing: %v", err)
	}
	if first != second {
		t.Fatalf("same git remote resolved to different wings: %q != %q", first, second)
	}
	if !wingPattern.MatchString(first) {
		t.Fatalf("wing %q contains unsupported characters", first)
	}
}

func TestResolveProjectWingTracksRemoteChanges(t *testing.T) {
	root := t.TempDir()
	writeTestGitRemote(t, root, "https://example.com/team/project.git")
	first, err := ResolveProjectWing(root)
	if err != nil {
		t.Fatalf("resolve original remote: %v", err)
	}
	writeTestGitRemote(t, root, "https://example.com/team/other.git")
	second, err := ResolveProjectWing(root)
	if err != nil {
		t.Fatalf("resolve changed remote: %v", err)
	}
	if first == second {
		t.Fatalf("different remotes resolved to the same wing %q", first)
	}
}

func writeTestGitRemote(t *testing.T, root, remote string) {
	t.Helper()
	gitDir := filepath.Join(root, ".git")
	for _, dir := range []string{gitDir, filepath.Join(gitDir, "objects"), filepath.Join(gitDir, "refs", "heads")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("create test git directory: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatalf("write test git HEAD: %v", err)
	}
	config := "[core]\n\trepositoryformatversion = 0\n\tbare = false\n[remote \"origin\"]\n\turl = " + remote + "\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte(config), 0o600); err != nil {
		t.Fatalf("write test git config: %v", err)
	}
}
