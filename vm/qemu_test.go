package vm

import (
	"encoding/json"
	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOverlayFailureNeverLaunchesQEMUOrWritesBase(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base.qcow2")
	if err := os.WriteFile(base, []byte("unchanged base"), 0600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "qemu-started")
	if err := os.WriteFile(filepath.Join(dir, "qemu-img"), []byte("#!/bin/sh\nfor arg do last=\"$arg\"; done\nprintf partial > \"$last\"\necho 'overlay storage unavailable' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "qemu-system-x86_64"), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	runtime := filepath.Join(dir, "runtime")
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	manager := NewQEMUManager(domain.VMConfig{ImagePath: base, ImageFormat: "qcow2", MemoryMB: 128}, runtime)
	err := manager.Start()
	if err == nil || !strings.Contains(err.Error(), "overlay storage unavailable") {
		t.Fatalf("missing useful overlay error: %v", err)
	}
	if manager.Cmd != nil {
		t.Fatal("QEMU command created despite failed overlay")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("QEMU launched despite failed overlay")
	}
	content, err := os.ReadFile(base)
	if err != nil || string(content) != "unchanged base" {
		t.Fatal("base image changed")
	}
	if _, err := os.Stat(filepath.Join(runtime, "overlay.qcow2")); !os.IsNotExist(err) {
		t.Fatal("partial overlay remained")
	}
}

func TestOverlayUsesAbsoluteBackingPath(t *testing.T) {
	qemuImg, err := exec.LookPath("qemu-img")
	if err != nil {
		t.Skip("qemu-img not installed")
	}
	t.Chdir(t.TempDir())
	if err := os.Mkdir("images", 0700); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(qemuImg, "create", "-f", "qcow2", "images/base.qcow2", "1M").CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v: %s", err, output)
	}
	manager := NewQEMUManager(domain.VMConfig{ImagePath: "images/base.qcow2", ImageFormat: "qcow2"}, "runtime/session")
	manager.overlayPath = "runtime/session/overlay.qcow2"
	if err := manager.createOverlay(); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(qemuImg, "info", "--output=json", manager.overlayPath).CombinedOutput()
	if err != nil {
		t.Fatalf("overlay info: %v %s", err, output)
	}
	var info struct {
		Backing string `json:"backing-filename"`
	}
	if err := json.Unmarshal(output, &info); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(info.Backing) {
		t.Fatalf("backing path is relative: %s", info.Backing)
	}
}
