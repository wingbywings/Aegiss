//go:build unix

package domaintransfer

import (
	"os"
	"syscall"
)

func linked(st os.FileInfo) bool { v, ok := st.Sys().(*syscall.Stat_t); return !ok || v.Nlink != 1 }
