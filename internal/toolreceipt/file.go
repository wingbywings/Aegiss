package toolreceipt

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
)

const MaxFileBytes = 32 << 20

// Read the exact bytes that are hashed. No symlink components or device files.
func ReadFile(dir, rel string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return ReadRoot(root, rel)
}
func ReadRoot(root *os.Root, rel string) ([]byte, error) {
	invalid := errors.New("invalid or oversized receipt file")
	if !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\:") {
		return nil, invalid
	}
	for i, c := range rel {
		if c == '/' {
			st, err := root.Lstat(rel[:i])
			if err != nil || !st.IsDir() {
				return nil, invalid
			}
		}
	}
	st, err := root.Lstat(rel)
	if err != nil || !st.Mode().IsRegular() || st.Size() > MaxFileBytes {
		return nil, invalid
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil || int64(len(data)) != st.Size() {
		return nil, invalid
	}
	return data, nil
}
