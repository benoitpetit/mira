//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocalAuthTokenUnixPermissions(t *testing.T) {
	dir := t.TempDir()
	if _, err := EnsureLocalAuthToken(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "local-auth-token"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("token permissions %o, want 0600", info.Mode().Perm())
	}
}
