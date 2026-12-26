//go:build !linux

package vm

import "syscall"

func childProcAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{} }
