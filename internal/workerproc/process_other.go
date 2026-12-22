//go:build !unix

package workerproc

import (
	"os"
	"os/exec"
)

func Isolate(cmd *exec.Cmd) {}

// No portable link-count check. Reject file imports on unsupported platforms.
func SingleLink(info os.FileInfo) bool { return false }
