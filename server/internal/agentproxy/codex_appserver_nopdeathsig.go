//go:build !linux && !windows

package agentproxy

import "syscall"

// Non-Linux Unix platforms (darwin) lack Pdeathsig, so Close()'s explicit
// teardown remains the lifecycle path. Setpgid still makes the app-server a
// process-group leader so Close can kill the whole tree (app-server + tool
// children) at once.
func codexAppServerSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
