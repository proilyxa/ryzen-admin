//go:build unix && !linux

package bench

import (
	"os/exec"
	"syscall"
)

// Own process group so stress-ng and its workers die together (no Pdeathsig outside Linux).
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
