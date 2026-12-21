//go:build windows

package agentproxy

import "syscall"

// Windows has no Pdeathsig or POSIX process groups; Close uses taskkill /T
// (killPIDTree) to terminate the whole process tree.
func codexAppServerSysProcAttr() *syscall.SysProcAttr { return nil }
