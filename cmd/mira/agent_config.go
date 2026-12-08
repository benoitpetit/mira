package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/benoitpetit/mira/internal/agentinstall"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/spf13/cobra"
)

// projectConfigForManifest returns the config file that belongs to a
// project-scope agent manifest. Agent hooks and the MCP server inherit the
// session cwd, where a stray ./config.yaml (for example a development config)
// must not shadow the project's own .mira/config.yaml.
func projectConfigForManifest(manifestPath string) (string, bool) {
	dir := filepath.Dir(filepath.Clean(manifestPath))
	if filepath.Base(dir) != miraDirName {
		return "", false
	}
	manifest, err := agentinstall.LoadManifest(manifestPath)
	if err != nil || manifest.Scope != agentinstall.ScopeProject {
		return "", false
	}
	path := filepath.Join(filepath.Dir(dir), miraDirName, "config.yaml")
	if _, err := os.Stat(path); err != nil {
		return "", false
	}
	return path, true
}

// loadConfigForManifest loads the config bound to an agent manifest. For a
// project install that is the project's .mira/config.yaml, so a development
// config.yaml at the repository root cannot break hooks or the MCP server.
func loadConfigForManifest(manifestPath string) (*config.Config, error) {
	path, ok := projectConfigForManifest(manifestPath)
	if !ok {
		return loadConfig()
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, fmt.Errorf("failed to load project config %q: %w", path, err)
	}
	return cfg, nil
}

// loadConfigForServer resolves the MCP server config. Without an explicit
// --config, a project agent manifest takes precedence so the server uses the
// project's .mira/config.yaml instead of a stray ./config.yaml.
func loadConfigForServer(cmd *cobra.Command) (*config.Config, error) {
	if cmd != nil && !cmd.Root().Flags().Changed("config") {
		if manifestPath, err := resolveAgentManifest(""); err == nil {
			return loadConfigForManifest(manifestPath)
		}
	}
	return loadConfig()
}
