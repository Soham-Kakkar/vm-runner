// Elsewhere there is no such guarantee; this keeps the package building.

//go:build !linux

package vm

import "syscall"

func childProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{} }
