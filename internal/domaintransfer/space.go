//go:build linux || darwin

package domaintransfer

import "golang.org/x/sys/unix"

// Leave room for the running instance. The caller checks again before
// expanding compressed data and before creating independent working copies.
func CheckSpace(dir string, bytes int64) error {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return err
	}
	if bytes < 0 || bytes > MaxBytes || uint64(st.Bavail)*uint64(st.Bsize) < uint64(bytes)+(256<<20) {
		return ErrSpace
	}
	return nil
}
