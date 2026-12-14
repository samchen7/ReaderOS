//go:build !linux

package svc

import "syscall"

// childAttr: see proc_linux.go. Other systems (the development machine) have
// no parent-death signal; Supervisor.killStale covers that case.
func childAttr(childOnly bool) *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
