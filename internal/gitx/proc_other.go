//go:build !unix

package gitx

import "os/exec"

// killTreeOnCancel is a no-op here: exec.CommandContext kills git, and WaitDelay bounds the rest.
func killTreeOnCancel(*exec.Cmd) {}
