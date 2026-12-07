package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EnsureLocalAuthToken persists a shared random token for local HTTP listeners.
func EnsureLocalAuthToken(configDir string) (string, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return "", fmt.Errorf("create local auth directory: %w", err)
	}
	path := filepath.Join(configDir, "local-auth-token")
	if token, err := ReadLocalAuthToken(configDir); err == nil {
		return token, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(configDir, ".local-auth-*")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = secureLocalTokenFile(tmp); err == nil {
		_, err = f.WriteString(hex.EncodeToString(random[:]))
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", fmt.Errorf("create secure local token: %w", err)
	}
	if err := installLocalTokenFile(tmp, path); err != nil && !os.IsExist(err) {
		return "", fmt.Errorf("install local auth token: %w", err)
	}
	return ReadLocalAuthToken(configDir)
}

// ReadLocalAuthToken validates the existing shared local bearer token without
// creating one. It also reapplies the platform's private file permissions.
func ReadLocalAuthToken(configDir string) (string, error) {
	unlock := lockLocalAuthTokenRead()
	defer unlock()

	path := filepath.Join(configDir, "local-auth-token")
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("local auth token must be a regular file")
	}
	if err := secureLocalTokenFile(path); err != nil {
		return "", fmt.Errorf("secure local auth token permissions: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := string(data)
	if len(token) != 64 {
		return "", fmt.Errorf("invalid local auth token file")
	}
	if _, err := hex.DecodeString(token); err != nil || strings.TrimSpace(token) != token {
		return "", fmt.Errorf("invalid local auth token file")
	}
	return token, nil
}

// SecureLocalFile applies the same private permissions used for local auth
// credentials to another file stored in the project data directory.
func SecureLocalFile(path string) error { return secureLocalTokenFile(path) }
