//go:build !windows

package config

import "os"

func openStoreFile(path string) (*os.File, error) {
	return os.Open(path)
}

func replaceFile(src, dst string) error {
	return os.Rename(src, dst)
}

func removeFile(path string) error {
	return os.Remove(path)
}
