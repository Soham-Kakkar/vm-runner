package storage

import (
	"os"
	"path/filepath"
)

// WriteFileAtomic syncs the replacement before renaming it over the original.
// The temporary file must be on the same filesystem for rename to be atomic.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".vmrunner-write-*")

	if err != nil {
		return err
	}

	defer os.Remove(file.Name())
	defer file.Close()

	if _, err := file.Write(data); err != nil {
		return err
	}

	if err := file.Chmod(mode); err != nil {
		return err
	}

	if err := file.Sync(); err != nil {
		return err
	}

	if err := file.Close(); err != nil {
		return err
	}

	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}

	directory, err := os.Open(dir)

	if err != nil {
		return err
	}

	defer directory.Close()
	return directory.Sync()
}
