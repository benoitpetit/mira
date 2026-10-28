//go:build !windows

package config

import "os"

func secureLocalTokenFile(path string) error { return os.Chmod(path, 0600) }

func installLocalTokenFile(tmp, path string) error { return os.Link(tmp, path) }
