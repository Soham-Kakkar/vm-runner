// Package vm starts and stops QEMU virtual machines and wires up their
// consoles.
package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	domain "github.com/Soham-Kakkar/vm-runner/ctf"
	"github.com/Soham-Kakkar/vm-runner/internal/qcow2"
	"github.com/creack/pty"
)

// CheckKVM reports why this process cannot use KVM, which every VM needs.
func CheckKVM() error {
	f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)

	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("/dev/kvm not found: enable virtualization in the BIOS or host VM settings, or pass --device /dev/kvm to the container")
	case errors.Is(err, os.ErrPermission):
		return errors.New("no permission to use /dev/kvm: add this user to the kvm group (sudo usermod -aG kvm $USER) and log in again")
	case err != nil:
		return fmt.Errorf("cannot open /dev/kvm: %w", err)
	}

	return f.Close()
}

// QEMUManager manages one QEMU process and its console.
type QEMUManager struct {
	Config      domain.VMConfig
	RuntimeDir  string
	overlayPath string
	Cmd         *exec.Cmd
	PTY         *os.File
	OutputChan  chan []byte
	ErrorChan   chan error
	stopChan    chan struct{}
	stopOnce    sync.Once
	done        chan struct{}
	exitErr     error
	wg          sync.WaitGroup
	VNCPort     int
	ports       []int
	logFile     *os.File
	// Sandbox enables QEMU's seccomp filter. It is on by default and needs a
	// QEMU built with seccomp support.
	Sandbox bool
}

// sandboxOption blocks syscalls a running VM never needs: obsolete calls,
// privilege changes, starting processes and changing host scheduling.
const sandboxOption = "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny"

func NewQEMUManager(config domain.VMConfig, runtimeDir string) *QEMUManager {
	return &QEMUManager{
		Config:     config,
		RuntimeDir: runtimeDir,
		OutputChan: make(chan []byte, 1024),
		ErrorChan:  make(chan error, 1),
		stopChan:   make(chan struct{}),
		done:       make(chan struct{}),
		Sandbox:    true,
	}
}

func (qm *QEMUManager) Start() error {
	commonArgs := []string{
		"-m", fmt.Sprintf("%d", qm.Config.MemoryMB),
		"-monitor", "none",
		"-chardev", "stdio,id=serial0,signal=off",
		"-serial", "chardev:serial0",
	}

	if qm.Sandbox {
		commonArgs = append(commonArgs, "-sandbox", sandboxOption)
	}

	if qm.Config.CPUs > 0 {
		commonArgs = append(commonArgs, "-smp", fmt.Sprintf("%d", qm.Config.CPUs))
	}

	commonArgs = append(commonArgs, "-cpu", "host")

	if _, err := exec.LookPath("qemu-system-x86_64"); err == nil {
		commonArgs = append(commonArgs, "-enable-kvm")
	}

	// Once QEMU runs, its ports are released when it exits.
	defer func() {
		if qm.Cmd == nil || qm.Cmd.Process == nil {
			qm.releasePorts()
		}
	}()

	if qm.Config.DisplayType == "vnc" {
		vncPort, wsPort, err := qm.reservePorts()
		if err != nil {
			log.Printf("failed to find free ports for vnc: %v", err)
			return fmt.Errorf("failed to find free ports: %w", err)
		}
		qm.VNCPort = wsPort
		vncDisplay := vncPort - 5900
		commonArgs = append(commonArgs,
			"-vnc", fmt.Sprintf("127.0.0.1:%d,websocket=127.0.0.1:%d", vncDisplay, wsPort),
			"-vga", "std",
			"-usb",
			"-device", "usb-tablet", // Absolute pointer for VNC mouse positioning
			"-device", "virtio-serial-pci",
			"-device", "virtserialport,chardev=ch0,name=com.redhat.spice.0",
			"-chardev", "qemu-vdagent,id=ch0,name=vdagent,clipboard=on",
		)
	} else {
		commonArgs = append(commonArgs, "-display", "none")
	}

	args := append([]string{}, commonArgs...)
	args = append(args, "-net", "none")

	share, err := seedShareOption(qm.RuntimeDir)

	if err != nil {
		return err
	}

	if share != "" {
		args = append(args, "-virtfs", share)
	}

	if qm.Config.ImagePath != "" {
		imagePath, err := filepath.Abs(qm.Config.ImagePath)
		if err != nil {
			return fmt.Errorf("resolve base image: %w", err)
		}

		format := qm.Config.ImageFormat
		if format != "qcow2" && format != "raw" {
			return fmt.Errorf("unsupported VM image format %q", format)
		}

		if format == "qcow2" {
			file, err := os.Open(imagePath)
			if err != nil {
				return fmt.Errorf("open base image: %w", err)
			}
			err = qcow2.Validate(file)
			_ = file.Close()
			if err != nil {
				return fmt.Errorf("validate base image: %w", err)
			}
		}

		if qm.RuntimeDir != "" {
			qm.overlayPath = filepath.Join(qm.RuntimeDir, "overlay.qcow2")
			if err := qm.createOverlay(); err != nil {
				_ = os.Remove(qm.overlayPath)
				return fmt.Errorf("create session overlay: %w", err)
			}
			imagePath = qm.overlayPath
			format = "qcow2"
		}

		args = append(args, "-drive", fmt.Sprintf("file=%s,format=%s,if=virtio", escapeOption(imagePath), format))
	}

	qm.Cmd = exec.Command("qemu-system-x86_64", args...)
	qm.Cmd.SysProcAttr = childProcAttr()
	log.Println("starting qemu with args:", qm.Cmd.Args)
	// Create a pty for the QEMU process so the guest sees a real tty.
	ptyFile, err := pty.Start(qm.Cmd)

	if err != nil {
		log.Printf("failed to start qemu with pty: %v", err)
		return fmt.Errorf("failed to start qemu with pty: %w", err)
	}

	qm.PTY = ptyFile

	// Keep the VM log available for diagnosing early boot failures.
	if qm.RuntimeDir != "" {
		_ = os.MkdirAll(qm.RuntimeDir, 0o755)
		logFile, err := os.OpenFile(filepath.Join(qm.RuntimeDir, "qemu.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			qm.logFile = logFile
		} else {
			log.Printf("warning: failed to open qemu log file: %v", err)
		}
	}

	if qm.Config.DisplayType == "vnc" {
		// Allow the VNC listener to initialize before checking startup.
		time.Sleep(500 * time.Millisecond)
	}

	qm.wg.Add(1)
	go qm.streamOutput(qm.PTY)

	// Broadcast process completion: startup checks and session accounting must
	// observe the same exit rather than compete for a single channel value.
	go func() {
		qm.exitErr = qm.Cmd.Wait()
		close(qm.done)
		_ = qm.PTY.Close()
	}()
	go func() {
		<-qm.done
		qm.releasePorts()
		qm.wg.Wait()
		close(qm.OutputChan)
		if qm.logFile != nil {
			_ = qm.logFile.Close()
		}
		if qm.exitErr != nil {
			select {
			case qm.ErrorChan <- fmt.Errorf("VM process exited: %w", qm.exitErr):
			default:
			}
		}
		close(qm.ErrorChan)
	}()

	select {
	case <-qm.done:
		if qm.exitErr != nil {
			return fmt.Errorf("qemu exited immediately: %w", qm.exitErr)
		}
		return fmt.Errorf("qemu exited immediately")
	case <-time.After(300 * time.Millisecond):
	}

	log.Printf("qemu pid %d started", qm.Cmd.Process.Pid)
	return nil
}

func (qm *QEMUManager) Stop() error {
	qm.stopOnce.Do(func() { close(qm.stopChan) })

	if qm.PTY != nil {
		_ = qm.PTY.Close()
	}

	if qm.Cmd == nil || qm.Cmd.Process == nil {
		return nil
	}

	if err := qm.Cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}

	select {
	case <-qm.done:
		return nil
	case <-time.After(5 * time.Second):
		return fmt.Errorf("timed out waiting for VM process to stop")
	}
}

func (qm *QEMUManager) Done() <-chan struct{} { return qm.done }
func (qm *QEMUManager) Output() <-chan []byte { return qm.OutputChan }
func (qm *QEMUManager) Errors() <-chan error  { return qm.ErrorChan }
func (qm *QEMUManager) GetVNCPort() int       { return qm.VNCPort }

func (qm *QEMUManager) SendInput(input string) (int, error) {
	if qm.PTY == nil {
		return 0, fmt.Errorf("pty not initialized")
	}
	// Map DEL (0x7f) to BS (0x08) which many guest ttys expect for backspace.
	b := []byte(input)

	for i := range b {
		if b[i] == 0x7f {
			b[i] = 0x08
		}
	}

	return qm.PTY.Write(b)
}

func (qm *QEMUManager) streamOutput(reader io.Reader) {
	defer qm.wg.Done()
	buf := make([]byte, 4096)

	for {
		select {
		case <-qm.stopChan:
			return
		default:
		}

		n, err := reader.Read(buf)
		if n > 0 {
			// The reader reuses buf, so each queued chunk needs its own copy.
			out := make([]byte, n)
			copy(out, buf[:n])
			select {
			case qm.OutputChan <- out:
			case <-qm.stopChan:
				return
			case <-qm.done:
				return
			}
			if qm.logFile != nil {
				_, _ = qm.logFile.Write(out)
			}
		}
		if err != nil {
			if err == io.EOF {
				return
			}
			select {
			case qm.ErrorChan <- err:
			default:
			}
			return
		}
	}
}

func (qm *QEMUManager) createOverlay() error {
	if qm.Config.ImagePath == "" || qm.overlayPath == "" {
		return nil
	}

	_ = os.MkdirAll(qm.RuntimeDir, 0o755)
	// -F specifies the backing format. Never fall back to opening the base writable.
	// Backing paths are resolved relative to the overlay, not the server cwd.
	backingPath, err := filepath.Abs(qm.Config.ImagePath)

	if err != nil {
		return fmt.Errorf("resolve backing image: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "qemu-img", "create", "-f", "qcow2", "-b", backingPath, "-F", qm.driveFormat(), qm.overlayPath)

	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("qemu-img: %w: %s", err, strings.TrimSpace(string(output)))
	}

	return nil
}

func (qm *QEMUManager) driveFormat() string {
	if qm.Config.ImageFormat == "raw" {
		return "raw"
	}

	return "qcow2"
}

// vncPorts holds the ports given to running VMs. Probing alone is not enough:
// two VMs starting together would both find the same port free.
var vncPorts = struct {
	sync.Mutex
	used map[int]bool
}{used: make(map[int]bool)}

// reservePorts picks a VNC port and a WebSocket port that no other VM in
// this process holds. releasePorts gives them back.
func (qm *QEMUManager) reservePorts() (vncPort, wsPort int, err error) {
	vncPorts.Lock()
	defer vncPorts.Unlock()
	pick := func(from, to int) int {
		for p := from; p < to; p++ {
			if !vncPorts.used[p] && qm.isPortAvailable(p) {
				return p
			}
		}
		return 0
	}

	// QEMU VNC display numbers are relative to port 5900.
	vncPort, wsPort = pick(5902, 6000), pick(5702, 5800)

	if vncPort == 0 || wsPort == 0 {
		return 0, 0, fmt.Errorf("no free ports available")
	}

	vncPorts.used[vncPort], vncPorts.used[wsPort] = true, true
	qm.ports = []int{vncPort, wsPort}
	return vncPort, wsPort, nil
}

func (qm *QEMUManager) releasePorts() {
	vncPorts.Lock()
	defer vncPorts.Unlock()

	for _, p := range qm.ports {
		delete(vncPorts.used, p)
	}

	qm.ports = nil
}

func (qm *QEMUManager) isPortAvailable(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))

	if err != nil {
		return false
	}

	_ = ln.Close()
	return true
}
