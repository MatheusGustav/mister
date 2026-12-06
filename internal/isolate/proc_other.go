//go:build !linux

package isolate

import "os/exec"

// dieWithParent does nothing here: the worker still ends when its stdin
// closes, which happens when the Mister dies.
func dieWithParent(*exec.Cmd) {}
