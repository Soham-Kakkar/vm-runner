// Tests QEMU launch arguments, overlays, image checks and port reservation.

package vm

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/internal/testutil"
)

func TestOverlayFailureNeverLaunchesQEMUOrWritesBase(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "base.qcow2")
	if err := os.WriteFile(base, testutil.QCOW2(), 0600); err != nil {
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
	if err != nil || !bytes.Equal(content, testutil.QCOW2()) {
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

func TestUnsafeBaseRejectedBeforeQEMU(t *testing.T) {
	dir := t.TempDir()
	image := testutil.QCOW2()
	image[15] = 128
	base := filepath.Join(dir, "backed.qcow2")
	if err := os.WriteFile(base, image, 0600); err != nil {
		t.Fatal(err)
	}
	manager := NewQEMUManager(domain.VMConfig{ImagePath: base, ImageFormat: "qcow2"}, dir)
	if err := manager.Start(); err == nil || !strings.Contains(err.Error(), "backing files") {
		t.Fatalf("unsafe base launch: %v", err)
	}
	if manager.Cmd != nil || manager.overlayPath != "" {
		t.Fatal("unsafe image reached QEMU or overlay creation")
	}
}

func TestSeedShareSeparatesRuntimeFiles(t *testing.T) {
	dir := t.TempDir()
	share := filepath.Join(dir, SeedShareName)
	if err := os.Mkdir(share, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(share, "seed"), []byte("test"), 0400); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	option, err := seedShareOption(dir)
	if err != nil || !strings.Contains(option, "path="+share+",") || !strings.Contains(option, "readonly=on") {
		t.Fatalf("unsafe share option %q: %v", option, err)
	}
	if err := os.Symlink(filepath.Join(dir, "session.json"), filepath.Join(share, "metadata")); err != nil {
		t.Fatal(err)
	}
	if _, err := seedShareOption(dir); err == nil {
		t.Fatal("share with an extra file accepted")
	}
}

func TestConsoleHasNoMonitorMultiplexor(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "qemu-system-x86_64"), []byte("#!/bin/sh\nexec /bin/sleep 60\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	for _, display := range []string{"terminal", "vnc"} {
		t.Run(display, func(t *testing.T) {
			manager := NewQEMUManager(domain.VMConfig{DisplayType: display, MemoryMB: 128}, "")
			if display == "vnc" {
				if _, _, err := manager.reservePorts(); err != nil {
					t.Skip("VNC requires available local listening ports")
				}
				manager.releasePorts()
			}

			if err := manager.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := manager.Stop(); err != nil {
					t.Error(err)
				}
			})

			args := strings.Join(manager.Cmd.Args, " ")
			if !strings.Contains(args, "-monitor none") || !strings.Contains(args, "-serial chardev:serial0") || strings.Contains(args, "mon:stdio") {
				t.Fatalf("monitor is not isolated: %s", args)
			}
		})
	}
}

func TestSandboxEnabledByDefault(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "qemu-system-x86_64"), []byte("#!/bin/sh\nexec /bin/sleep 60\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	for _, sandbox := range []bool{true, false} {
		manager := NewQEMUManager(domain.VMConfig{MemoryMB: 128}, "")
		if !manager.Sandbox {
			t.Fatal("sandbox is off by default")
		}
		manager.Sandbox = sandbox
		if err := manager.Start(); err != nil {
			t.Fatal(err)
		}
		args := strings.Join(manager.Cmd.Args, " ")
		if err := manager.Stop(); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(args, "-sandbox "+sandboxOption); got != sandbox {
			t.Fatalf("sandbox=%v but arguments are: %s", sandbox, args)
		}
	}
}

func TestConcurrentVMsNeverShareVNCPorts(t *testing.T) {
	first, second := NewQEMUManager(domain.VMConfig{}, ""), NewQEMUManager(domain.VMConfig{}, "")
	vnc1, ws1, err := first.reservePorts()
	if err != nil {
		t.Skip("VNC requires available local listening ports")
	}
	vnc2, ws2, err := second.reservePorts()
	if err != nil {
		t.Fatal(err)
	}
	second.releasePorts()
	if vnc1 == vnc2 || ws1 == ws2 {
		t.Fatalf("both VMs got ports %d/%d", vnc1, ws1)
	}
	// Released ports become available again.
	first.releasePorts()
	if vnc, ws, err := second.reservePorts(); err != nil || vnc != vnc1 || ws != ws1 {
		t.Fatalf("released ports not reused: %d/%d, %v", vnc, ws, err)
	}
	second.releasePorts()
}
