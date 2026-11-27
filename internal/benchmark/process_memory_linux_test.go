//go:build linux

package benchmark

import "testing"

func TestReadProcessMemoryLinuxReportsResidentSet(t *testing.T) {
	bytes, source, err := readProcessMemory()
	if err != nil {
		t.Fatalf("readProcessMemory: %v", err)
	}
	if bytes == 0 {
		t.Fatal("readProcessMemory returned an empty resident set")
	}
	if source != "resident_set" {
		t.Fatalf("memory source = %q, want resident_set", source)
	}
}
