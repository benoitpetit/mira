//go:build windows

package config

import (
	"fmt"
	"sync"

	"golang.org/x/sys/windows"
)

// SetNamedSecurityInfo can conflict with opening the same token on Windows.
var localAuthTokenReadMu sync.Mutex

func lockLocalAuthTokenRead() func() {
	localAuthTokenReadMu.Lock()
	return localAuthTokenReadMu.Unlock
}

func secureLocalTokenFile(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;FA;;;%s)", user.User.Sid.String()))
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func installLocalTokenFile(tmp, path string) error {
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFile(from, to)
}
