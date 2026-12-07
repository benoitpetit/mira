package ownerlock

import (
	"fmt"
	"os"
	"path/filepath"
)

// OwnerLock is an OS-held lock, automatically released when the process exits.
// The lock file itself is never removed: unlinking it can create two lock inodes.
type OwnerLock struct{ file *os.File }

func AcquireOwnerLock(dir string) (*OwnerLock, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "owner.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("MIRA data directory already owned or lock unavailable: %w", err)
	}
	return &OwnerLock{file: f}, nil
}
func (l *OwnerLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	unlockErr := unlockFile(f)
	closeErr := f.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
