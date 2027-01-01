//go:build !linux && !darwin

package domaintransfer

func CheckSpace(_ string, bytes int64) error {
	if bytes < 0 || bytes > MaxBytes {
		return ErrLimit
	}
	return nil
}
