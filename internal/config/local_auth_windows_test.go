//go:build windows

package config

import (
	"golang.org/x/sys/windows"
	"path/filepath"
	"testing"
	"unsafe"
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
