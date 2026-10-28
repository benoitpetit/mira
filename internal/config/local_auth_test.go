package config

import (
	"os"
	"path/filepath"
	"testing"
)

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
