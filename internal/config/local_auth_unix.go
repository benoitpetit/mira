//go:build !windows

package config

import "os"

func lockLocalAuthTokenRead() func() { return func() {} }

func secureLocalTokenFile(path string) error { return os.Chmod(path, 0o600) }

func installLocalTokenFile(tmp, path string) error { return os.Link(tmp, path) }
