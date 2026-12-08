package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestConfigureHermesMCPPreservesCommentsAndOtherKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	initial := "# my hermes config\nmodel: solar\nmcp_servers:\n  other:\n    command: other  # keep me\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := configureHermesMCP(path, "/bin/mira", "/project/.mira/config.yaml", false)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"# my hermes config", "# keep me", "model: solar", "other:", "mira:"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
}

func TestYAMLChildRejectsWrongKind(t *testing.T) {
	mapping := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: "hooks"},
		{Kind: yaml.SequenceNode, Tag: "!!seq"},
	}}
	if _, err := yamlChild(mapping, "hooks", yaml.MappingNode); err == nil {
		t.Fatal("expected a kind mismatch error")
	}
}
