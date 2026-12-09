//go:build !windows

package store

import "os"

func readFileShared(path string) ([]byte, error) { return os.ReadFile(path) }
