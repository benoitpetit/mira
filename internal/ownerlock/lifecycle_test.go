package ownerlock

import "testing"

func TestDaemonRejectsSecondOwner(t *testing.T) {
	dir := t.TempDir()
	first, err := AcquireOwnerLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := AcquireOwnerLock(dir); err == nil {
		second.Close()
		t.Fatal("second owner acquired lock")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := AcquireOwnerLock(dir)
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}
