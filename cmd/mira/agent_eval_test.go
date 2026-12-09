package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/agentinstall"
)

func writeEvalManifest(t *testing.T, mutate func(*agentinstall.Manifest)) string {
	t.Helper()
	manifest := agentinstall.DefaultManifest("codex", t.TempDir())
	if mutate != nil {
		mutate(&manifest)
	}
	path := filepath.Join(t.TempDir(), "agent.yaml")
	if err := agentinstall.SaveManifest(path, manifest); err != nil {
		t.Fatal(err)
	}
	return path
}

func runEvalCmd(t *testing.T, manifestPath string, args ...string) (string, string, error) {
	t.Helper()
	cmd := newAgentEvalCmd()
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs(append([]string{"--manifest", manifestPath}, args...))
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func TestAgentEvalCmdJSONPass(t *testing.T) {
	path := writeEvalManifest(t, nil)
	out, _, err := runEvalCmd(t, path, "--json")
	if err != nil {
		t.Fatalf("eval failed: %v\n%s", err, out)
	}
	var result agentbridge.CaptureEvalResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out)
	}
	if result.Total != 16 || result.Correct != result.Total || result.FalsePositives != 0 || result.FalseNegatives != 0 {
		t.Fatalf("unexpected eval result: total=%d correct=%d fp=%d fn=%d", result.Total, result.Correct, result.FalsePositives, result.FalseNegatives)
	}
}

func TestAgentEvalCmdFailsOnMismatch(t *testing.T) {
	path := writeEvalManifest(t, func(manifest *agentinstall.Manifest) {
		manifest.Capture.DurableThreshold = 0.99
	})
	out, _, err := runEvalCmd(t, path, "--json")
	if err == nil {
		t.Fatalf("expected eval failure, output: %s", out)
	}
	var result agentbridge.CaptureEvalResult
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out)
	}
	if result.Correct == result.Total {
		t.Fatalf("expected mismatches, got correct=%d total=%d", result.Correct, result.Total)
	}

}
