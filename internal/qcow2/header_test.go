// Tests that unsafe qcow2 headers are rejected and real QEMU images pass.

package qcow2

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Soham-Kakkar/vm-runner/internal/testutil"
)

func TestRejectUnsafeHeaders(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func([]byte) []byte
		message string
	}{
		{"truncated", func(b []byte) []byte { return b[:4] }, "header"},
		{"unsupported version", func(b []byte) []byte { binary.BigEndian.PutUint32(b[4:], 4); return b }, "version"},
		{"backing file", func(b []byte) []byte { binary.BigEndian.PutUint64(b[8:], 128); return b }, "backing files"},
		{"external data feature", func(b []byte) []byte { binary.BigEndian.PutUint64(b[72:], externalData); return b }, "external data"},
		{"external data extension", func(b []byte) []byte { binary.BigEndian.PutUint32(b[112:], dataFileName); return b }, "external data"},
		{"invalid extension size", func(b []byte) []byte {
			binary.BigEndian.PutUint32(b[112:], 42)
			binary.BigEndian.PutUint32(b[116:], ^uint32(0))
			return b
		}, "extension length"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := os.CreateTemp(t.TempDir(), "image-*")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if _, err := file.Write(tc.mutate(testutil.QCOW2())); err != nil {
				t.Fatal(err)
			}
			if err := Validate(file); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %s rejection, got %v", tc.message, err)
			}
		})
	}
}

func TestRealQEMUImages(t *testing.T) {
	qemuImg, err := exec.LookPath("qemu-img")
	if err != nil {
		t.Skip("qemu-img not installed")
	}
	dir := t.TempDir()
	base := filepath.Join(dir, "base.qcow2")
	create := func(args ...string) {
		t.Helper()
		if output, err := exec.Command(qemuImg, args...).CombinedOutput(); err != nil {
			t.Fatalf("create image: %v %s", err, output)
		}
	}
	create("create", "-f", "qcow2", base, "1M")
	v2 := filepath.Join(dir, "v2.qcow2")
	create("create", "-f", "qcow2", "-o", "compat=0.10", v2, "1M")
	backing := filepath.Join(dir, "backing.qcow2")
	create("create", "-f", "qcow2", "-F", "qcow2", "-b", base, backing)
	external := filepath.Join(dir, "external.qcow2")
	create("create", "-f", "qcow2", "-o", "data_file="+filepath.Join(dir, "external.raw"), external, "1M")
	for _, tc := range []struct{ path, reject string }{{base, ""}, {v2, ""}, {backing, "backing"}, {external, "external data"}} {
		file, err := os.Open(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		err = Validate(file)
		file.Close()
		if tc.reject == "" && err != nil || tc.reject != "" && (err == nil || !strings.Contains(err.Error(), tc.reject)) {
			t.Fatalf("%s: %v", tc.path, err)
		}
	}
}
