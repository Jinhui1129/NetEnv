package store

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func isReparse(st os.FileInfo) bool {
	return st.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
func localFile(path string) bool {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || strings.Contains(path[len(volume):], ":") {
		return false
	}
	root, e := windows.UTF16PtrFromString(volume + "\\")
	return e == nil && windows.GetDriveType(root) == windows.DRIVE_FIXED
}
func secureDir(path string) error {
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return e
	}
	// Only the current SID and Local System may read newly created files.
	sid := u.User.Sid.String()
	desc, e := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;OICI;FA;;;%s)(A;OICI;FA;;;SY)", sid))
	if e != nil {
		return e
	}
	acl, _, e := desc.DACL()
	if e != nil {
		return e
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}
func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}
