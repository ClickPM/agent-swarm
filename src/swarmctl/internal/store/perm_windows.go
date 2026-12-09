//go:build windows

package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func ownerOnlySecurityDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sddl, err := BuildOwnerOnlySDDL(tu.User.Sid.String())
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString(sddl)
}

func ownerOnlySecurityAttributes() (*windows.SecurityAttributes, error) {
	sd, err := ownerOnlySecurityDescriptor()
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}, nil
}

func restrictOwnerOnly(path string) error {
	sd, err := ownerOnlySecurityDescriptor()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		if err == nil {
			err = errors.New("owner-only security descriptor has no DACL")
		}
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil)
}

func applyFilePerm(path string, perm os.FileMode) error {
	if perm&0o077 == 0 {
		return restrictOwnerOnly(path)
	}
	return os.Chmod(path, perm)
}

func createTempFile(dir, prefix string, perm os.FileMode) (*os.File, error) {
	if perm&0o077 != 0 {
		return os.CreateTemp(dir, prefix+"*")
	}
	sa, err := ownerOnlySecurityAttributes()
	if err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 16; attempt++ {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, prefix+hex.EncodeToString(b[:]))
		p16, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(p16, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, sa,
			windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if errors.Is(err, windows.ERROR_FILE_EXISTS) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return os.NewFile(uintptr(h), name), nil
	}
	return nil, os.ErrExist
}

// OpenOwnerOnlyAppend creates or opens a credential/log file with an
// owner-only DACL at the create boundary, then tightens pre-existing files.
func OpenOwnerOnlyAppend(path string) (*os.File, error) {
	sa, err := ownerOnlySecurityAttributes()
	if err != nil {
		return nil, err
	}
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p16,
		windows.FILE_APPEND_DATA|windows.FILE_WRITE_ATTRIBUTES|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, sa,
		windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if err := restrictOwnerOnly(path); err != nil {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("restrict owner-only acl: %w", err)
	}
	return os.NewFile(uintptr(h), path), nil
}
