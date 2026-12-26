// Builds the read-only share that hands the guest its session seed.

package vm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SeedShareName is the subdirectory containing the seed exposed to the guest.
const SeedShareName = "seed-share"

func seedShareOption(runtimeDir string) (string, error) {
	if runtimeDir == "" {
		return "", nil
	}

	share, err := filepath.Abs(filepath.Join(runtimeDir, SeedShareName))

	if err != nil {
		return "", err
	}

	info, err := os.Lstat(share)

	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", err
	}

	if !info.IsDir() {
		return "", fmt.Errorf("seed share must be a directory")
	}

	entries, err := os.ReadDir(share)

	if err != nil {
		return "", err
	}

	if len(entries) != 1 || entries[0].Name() != "seed" || !entries[0].Type().IsRegular() {
		return "", fmt.Errorf("seed share must contain only the regular seed file")
	}

	return fmt.Sprintf("local,path=%s,mount_tag=vmrunner,security_model=none,readonly=on,id=vmrun0", escapeOption(share)), nil
}

// QEMU separates key/value options with commas. Two commas encode a literal one.
func escapeOption(value string) string {
	return strings.ReplaceAll(value, ",", ",,")
}
