// Uploaded disk images: saving, ownership checks, quota use and clearing
// old unused ones.

package storage

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Soham-Kakkar/vm-runner/internal/qcow2"
)

// UploadUsage returns the bytes held by the user's uploaded images.
func (s *Store) UploadUsage(username string) (int64, error) {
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
func (s *Store) ReclaimUnusedUploads(username string, minAge time.Duration) (int64, error) {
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

func (s *Store) uploadedImages(username string) ([]uploadedImage, error) {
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

func (s *Store) userUploadPath(username string) string {
	// Hash account names so user-controlled names never become path components.
	return filepath.Join(s.basePath, "uploads", "qcow2", fmt.Sprintf("%x", sha256.Sum256([]byte(username))))
}

func (s *Store) UserOwnsUploadedQCOW2(imagePath, username string) bool {
	root, err := filepath.EvalSymlinks(s.userUploadPath(username))

	if err != nil {
		return false
	}

	root, err = filepath.Abs(root)

	if err != nil {
		return false
	}

	image, err := filepath.EvalSymlinks(imagePath)

	if err != nil {
		return false
	}

	image, err = filepath.Abs(image)

	if err != nil {
		return false
	}

	rel, err := filepath.Rel(root, image)

	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}

	info, err := os.Stat(image)
	return err == nil && info.Mode().IsRegular()
}

func (s *Store) SaveUploadedQCOW2(src io.Reader, originalName, username string) (string, error) {
	if !strings.EqualFold(filepath.Ext(originalName), ".qcow2") {
		return "", fmt.Errorf("uploaded image must be a .qcow2 file")
	}

	var header [4]byte

	if _, err := io.ReadFull(src, header[:]); err != nil {
		return "", fmt.Errorf("uploaded image is too small")
	}

	if header != [4]byte{'Q', 'F', 'I', 0xfb} {
		return "", fmt.Errorf("uploaded image is not a qcow2 image")
	}

	uploadDir := s.userUploadPath(username)

	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		return "", err
	}

	base := Slugify(strings.TrimSuffix(filepath.Base(originalName), filepath.Ext(originalName)))
	suffix, err := NanoID(6)

	if err != nil {
		return "", err
	}

	path := filepath.Join(uploadDir, base+"-"+suffix+".qcow2")
	dst, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)

	if err != nil {
		return "", err
	}

	accepted := false
	defer func() {
		_ = dst.Close()
		if !accepted {
			_ = os.Remove(path)
		}
	}()

	if _, err := dst.Write(header[:]); err != nil {
		return "", err
	}

	if _, err := io.Copy(dst, src); err != nil {
		return "", err
	}

	if err := qcow2.Validate(dst); err != nil {
		return "", err
	}

	if err := dst.Close(); err != nil {
		return "", err
	}

	accepted = true

	return path, nil
}
