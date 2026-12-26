// Tests that QEMU dies when the server does.

package vm

import (
	"syscall"
	"testing"
)

func TestQEMUDiesWithServer(t *testing.T) {
	if attr := childProcAttr(); attr.Pdeathsig != syscall.SIGKILL {
		t.Fatalf("QEMU would outlive the server: %+v", attr)
	}
}
