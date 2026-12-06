package isolate

import (
	"os/exec"
	"syscall"
)

// dieWithParent makes the kernel kill the worker if the Mister dies, even by
// kill -9, when it has no chance to close the worker's stdin. The worker also
// gets a process group of its own: the Ctrl+C typed in the terminal is for
// the Mister, which uses it to stop a turn, and must not reach the worker and
// the browser it opened.
func dieWithParent(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	cmd.SysProcAttr.Setpgid = true
}
