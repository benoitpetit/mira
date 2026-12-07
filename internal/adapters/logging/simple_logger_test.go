package logging

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func TestSimpleLoggerWritesStructuredDiagnosticsToStderr(t *testing.T) {
	oldOut, oldErr := os.Stdout, os.Stderr
	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = stdout, stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = oldOut, oldErr
		_ = stdout.Close()
		_ = stderr.Close()
	})

	l := NewSimpleLoggerWithPrefix("test-component", false)
	if l == nil {
		t.Fatal("NewSimpleLogger returned nil")
	}
	l.Info("info message", "key", "value")
	l.Warn("warn message")
	l.Error("error message", errors.New("test error"))
	if err := stdout.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := stdout.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := out.ReadFrom(stdout); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("logger polluted stdout: %s", out.String())
	}
	if _, err := stderr.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(stderr)
	for i, wantLevel := range []string{"INFO", "WARN", "ERROR"} {
		if !scanner.Scan() {
			t.Fatalf("missing %s diagnostic", wantLevel)
		}
		var record map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatalf("diagnostic is not JSON: %v", err)
		}
		if record["level"] != wantLevel {
			t.Fatalf("record %d level = %v, want %s", i, record["level"], wantLevel)
		}
		if record["msg"] == nil {
			t.Fatalf("record %d has no message", i)
		}
		if record["component"] != "test-component" {
			t.Fatalf("record %d component = %v, want test-component", i, record["component"])
		}
	}
	if scanner.Scan() {
		t.Fatalf("unexpected extra diagnostic: %s", scanner.Text())
	}
}

func TestSimpleLoggerWithoutPrefixWritesToStderr(t *testing.T) {
	oldOut, oldErr := os.Stdout, os.Stderr
	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = stdout, stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = oldOut, oldErr
		_ = stdout.Close()
		_ = stderr.Close()
	})

	NewSimpleLogger(false).Info("plain logger diagnostic")
	if err := stdout.Sync(); err != nil {
		t.Fatal(err)
	}
	if _, err := stdout.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := out.ReadFrom(stdout); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("logger polluted stdout: %s", out.String())
	}
	if _, err := stderr.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.NewDecoder(stderr).Decode(&record); err != nil {
		t.Fatalf("read stderr diagnostic: %v", err)
	}
	if record["msg"] != "plain logger diagnostic" {
		t.Fatalf("diagnostic message = %v", record["msg"])
	}
	if _, ok := record["component"]; ok {
		t.Fatalf("unprefixed logger unexpectedly added component: %v", record["component"])
	}
}

func TestNewSimpleLoggerDebug(t *testing.T) {
	l := NewSimpleLogger(true)
	if l == nil {
		t.Fatal("NewSimpleLogger(debug) returned nil")
	}
	l.Debug("debug message", "k", 1)
}

func TestNewSimpleLoggerWithPrefix(t *testing.T) {
	l := NewSimpleLoggerWithPrefix("[TestComponent]", false)
	if l == nil {
		t.Fatal("NewSimpleLoggerWithPrefix returned nil")
	}
	l.Info("prefixed info")
	l.Warn("prefixed warn", "x", 42)
	l.Error("prefixed error", errors.New("boom"))
}

func TestNewSimpleLoggerWithPrefixDebug(t *testing.T) {
	l := NewSimpleLoggerWithPrefix("[Debug]", true)
	l.Debug("prefixed debug")
}

func TestNoOpLogger(t *testing.T) {
	l := NewNoOpLogger()
	if l == nil {
		t.Fatal("NewNoOpLogger returned nil")
	}
	// All methods should be no-ops — just verify they don't panic
	l.Debug("noop debug")
	l.Info("noop info")
	l.Warn("noop warn")
	l.Error("noop error", errors.New("silent"))
}
