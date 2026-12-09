//go:build !windows

package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

func restrictOwnerOnly(path string) error { return os.Chmod(path, 0o600) }

func applyFilePerm(path string, perm os.FileMode) error { return os.Chmod(path, perm) }

func createTempFile(dir, prefix string, perm os.FileMode) (*os.File, error) {
	for attempt := 0; attempt < 16; attempt++ {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		name := filepath.Join(dir, prefix+hex.EncodeToString(b[:]))
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := os.Chmod(name, perm); err != nil {
			f.Close()
			os.Remove(name)
			return nil, err
		}
		return f, nil
	}
	return nil, os.ErrExist
}

// OpenOwnerOnlyAppend opens a credential/log file for append and tightens the
// permissions of pre-existing files as well as newly created ones.
func OpenOwnerOnlyAppend(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
