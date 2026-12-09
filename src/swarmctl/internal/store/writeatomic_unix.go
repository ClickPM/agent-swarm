//go:build !windows

package store

import "os"

func renameAtomic(src, dst string) error { return os.Rename(src, dst) }
