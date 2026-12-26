// On Linux, QEMU is killed along with the server.

package vm

import "syscall"

// childProcAttr kills QEMU if the server exits without stopping it, so no VM
// keeps running unaccounted for after a crash.
func childProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
