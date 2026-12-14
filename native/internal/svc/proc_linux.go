package svc

import "syscall"

// childAttr: the supervised process gets its own process group and, on
// Linux, dies with its supervisor. The SSH listener is the exception: it
// keeps serving when its supervisor dies and is replaced by the next one.
func childAttr(childOnly bool) *syscall.SysProcAttr {
	attr := &syscall.SysProcAttr{Setpgid: true}
	if !childOnly {
		attr.Pdeathsig = syscall.SIGKILL
	}
	return attr
}
