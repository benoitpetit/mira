package daemon

import (
	"path/filepath"
	"testing"
)

func TestDaemonStateRoundTripAndRejectsNonLoopbackAddresses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.json")
	want := State{Address: "127.0.0.1:32123", PID: 1234}
	if err := WriteState(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadState(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("state = %#v, want %#v", got, want)
	}
	if err := WriteState(path, State{Address: "0.0.0.0:32123", PID: 1234}); err == nil {
		t.Fatal("accepted a daemon address reachable beyond loopback")
	}
}

func TestDaemonStateRemovalChecksOwnerPID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.json")
	want := State{Address: "127.0.0.1:32123", PID: 1234}
	if err := WriteState(path, want); err != nil {
		t.Fatal(err)
	}
	if err := RemoveState(path, 4321); err == nil {
		t.Fatal("removed state owned by a different process")
	}
	if _, err := ReadState(path); err != nil {
		t.Fatalf("mismatched PID removed state: %v", err)
	}
	if err := RemoveState(path, want.PID); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadState(path); err == nil {
		t.Fatal("state still exists after owner removed it")
	}
}
