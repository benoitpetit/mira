//go:build windows

package config

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestLocalAuthTokenWindowsDACL(t *testing.T) {
	dir := t.TempDir()
	if _, err := EnsureLocalAuthToken(dir); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(filepath.Join(dir, "local-auth-token"), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("token DACL inherits permissions")
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		t.Fatalf("token DACL: %v", err)
	}
	if acl.AceCount != 1 {
		t.Fatalf("token DACL has %d entries, want one", acl.AceCount)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 {
		t.Fatal("unexpected DACL entry")
	}
	actual := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if !actual.Equals(user.User.Sid) {
		t.Fatalf("DACL grants access to %s, not current user", actual.String())
	}
	if ace.Mask&windows.FILE_GENERIC_READ == 0 || ace.Mask&windows.FILE_GENERIC_WRITE == 0 {
		t.Fatal("current user lacks read/write")
	}
}

func TestLocalAuthTokenConcurrentProcesses(t *testing.T) {
	const dirEnv = "MIRA_TEST_LOCAL_AUTH_TOKEN_DIR"
	const gateEnv = "MIRA_TEST_LOCAL_AUTH_TOKEN_GATE"
	if dir := os.Getenv(dirEnv); dir != "" {
		gate := os.Getenv(gateEnv)
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := os.Stat(gate); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for concurrent process start")
			}
			time.Sleep(time.Millisecond)
		}
		for i := 0; i < 50; i++ {
			if _, err := EnsureLocalAuthToken(dir); err != nil {
				t.Fatal(err)
			}
		}
		return
	}

	dir := t.TempDir()
	gate := filepath.Join(dir, "start")
	commands := make([]*exec.Cmd, 8)
	outputs := make([]*bytes.Buffer, len(commands))
	for i := range commands {
		commands[i] = exec.Command(os.Args[0], "-test.run=^TestLocalAuthTokenConcurrentProcesses$")
		commands[i].Env = append(os.Environ(), dirEnv+"="+dir, gateEnv+"="+gate)
		outputs[i] = new(bytes.Buffer)
		commands[i].Stdout = outputs[i]
		commands[i].Stderr = outputs[i]
		if err := commands[i].Start(); err != nil {
			for _, started := range commands[:i] {
				_ = started.Process.Kill()
				_ = started.Wait()
			}
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(gate, []byte("start"), 0600); err != nil {
		t.Fatal(err)
	}
	for i, command := range commands {
		if err := command.Wait(); err != nil {
			t.Fatalf("process %d failed: %v\n%s", i, err, strings.TrimSpace(outputs[i].String()))
		}
	}
	if _, err := ReadLocalAuthToken(dir); err != nil {
		t.Fatal(err)
	}
}
