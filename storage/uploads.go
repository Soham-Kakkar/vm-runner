package storage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// UploadUsage returns the bytes held by the user's uploaded images.
func (s *FileStore) UploadUsage(username string) (int64, error) {
	files, err := s.uploadedImages(username)

	if err != nil {
		return 0, err
	}

	var total int64

	for _, file := range files {
		total += file.size
	}

	return total, nil
}

// ReclaimUnusedUploads deletes the user's uploads that no CTF or question
// references and that are older than minAge, which protects an image uploaded
// for a CTF that has not been saved yet. It returns the bytes freed.
func (s *FileStore) ReclaimUnusedUploads(username string, minAge time.Duration) (int64, error) {
	files, err := s.uploadedImages(username)

	if err != nil || len(files) == 0 {
		return 0, err
	}

	ctfs, err := s.ListCTFs()

	if err != nil {
		return 0, err
	}

	used := make(map[string]bool)

	for _, ctf := range ctfs {
		used[canonicalPath(ctf.VMConfig.ImagePath)] = true
		for _, challenge := range ctf.Challenges {
			used[canonicalPath(challenge.VMConfig.ImagePath)] = true
		}
	}

	cutoff := time.Now().Add(-minAge)
	var freed int64

	for _, file := range files {
		if used[canonicalPath(file.path)] || file.modified.After(cutoff) {
			continue
		}
		if err := os.Remove(file.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return freed, err
		}
		freed += file.size
	}

	return freed, nil
}

type uploadedImage struct {
	path     string
	size     int64
	modified time.Time
}

func (s *FileStore) uploadedImages(username string) ([]uploadedImage, error) {
	dir := s.userUploadPath(username)
	entries, err := os.ReadDir(dir)

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	files := make([]uploadedImage, 0, len(entries))

	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name()), ".qcow2") {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files = append(files, uploadedImage{path: filepath.Join(dir, entry.Name()), size: info.Size(), modified: info.ModTime()})
	}

	return files, nil
}

func canonicalPath(path string) string {
	if path == "" {
		return ""
	}

	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}

	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}

	return path
}
