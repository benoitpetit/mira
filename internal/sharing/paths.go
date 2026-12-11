package sharing

import (
	"fmt"
	"os"
	"path/filepath"
)

type Paths struct {
	ConfigPath string
	DataDir    string
}

func ResolvePaths() (Paths, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return Paths{}, fmt.Errorf("resolve user config directory: %w", err)
	}
	root := filepath.Join(configDir, "mira")
	return Paths{
		ConfigPath: filepath.Join(root, "shared.yaml"),
		DataDir:    filepath.Join(root, "shared-data"),
	}, nil
}
