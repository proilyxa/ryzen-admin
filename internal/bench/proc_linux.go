//go:build linux

package bench

import (
	"os/exec"
	"syscall"
)

// Own process group so stress-ng and its workers die together. Pdeathsig makes the kernel
// SIGKILL stress-ng if the service dies (SIGKILL, OOM, panic), so load never runs unattended.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}
