//go:build !unix

package domaintransfer

import "os"

func linked(st os.FileInfo) bool { return true }
