package core

import (
	"os"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// Windows' "Access is denied", what ransomware protection answers a
// program it does not allow, is a denied write; a folder that cannot be
// found is not (#887).
func TestAccessIsDeniedIsDeniedOnWindows(t *testing.T) {
	if !denied(&os.PathError{Op: "mkdir", Path: `C:\Users\u\Music\Spytify`, Err: syscall.ERROR_ACCESS_DENIED}) {
		t.Error("ERROR_ACCESS_DENIED not denied")
	}
	if denied(&os.PathError{Op: "mkdir", Path: `E:\Spytify`, Err: syscall.ERROR_PATH_NOT_FOUND}) {
		t.Error("ERROR_PATH_NOT_FOUND denied")
	}
}

// denyWrites makes dir refuse new files and folders to the test's user,
// access denied, as ransomware protection refuses them in a folder it
// holds: an entry of the folder's own access list denies them, until the
// test ends. It needs no privilege and starts no program; the folder's
// owner may always change its list back.
func denyWrites(t *testing.T, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	was, _, err := sd.DACL()
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	// On a folder, FILE_WRITE_DATA is FILE_ADD_FILE and FILE_APPEND_DATA
	// FILE_ADD_SUBDIRECTORY. The files already in it are left alone.
	deny := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA,
		AccessMode:        windows.DENY_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}
	acl, err := windows.ACLFromEntries(deny, was)
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return err
	}
	t.Cleanup(func() {
		if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, was, nil); err != nil {
			t.Errorf("%s keeps the entry that denies writes: %v", dir, err)
		}
	})
	return nil
}
