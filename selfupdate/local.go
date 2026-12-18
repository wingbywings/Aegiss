package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// StageLocal stages a verified same-schema candidate from a reviewed local
// release. The main service only applies the result in opt-in update mode.
func StageLocal(ctx context.Context, current, candidate, expected string, schema int) error {
	const maxBinary = 512 << 20
	if _, err := hex.DecodeString(expected); len(expected) != 64 || err != nil {
		return errors.New("supply the candidate SHA-256 from the reviewed Aegiss release")
	}
	current, err := filepath.Abs(current)
	if err != nil {
		return err
	}
	current, err = filepath.EvalSymlinks(current)
	if err != nil {
		return err
	}
	p := pathsForExecutable(current)
	for _, file := range []string{p.New, p.Sum, p.Marker} {
		if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
			return errors.New("an update is already staged or awaiting confirmation")
		}
	}
	file, err := os.Open(candidate)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBinary {
		return errors.New("candidate must be a regular Aegiss binary within the size limit")
	}
	tmp, err := os.CreateTemp(p.Dir, ".aegiss-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(file, maxBinary+1))
	if err != nil || size > maxBinary || !strings.EqualFold(expected, fmt.Sprintf("%x", hash.Sum(nil))) {
		return errors.New("candidate SHA-256 does not match the reviewed Aegiss release")
	}
	if err := errors.Join(tmp.Chmod(0o755), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	before, err := queryLocalRelease(ctx, current, schema)
	if err != nil {
		return err
	}
	after, err := queryLocalRelease(ctx, tmp.Name(), schema)
	if err != nil {
		return err
	}
	cmp, valid := CompareVersions(before, after)
	if !valid || cmp >= 0 {
		return errors.New("candidate must be a newer Aegiss release version")
	}
	mark, err := os.OpenFile(p.Marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := mark.Close(); err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = os.Remove(p.Marker)
			_ = os.Remove(p.Sum)
		}
	}()
	if err := writeMarker(p.Marker, marker{From: before, To: after, StagedAt: time.Now().Unix()}); err != nil {
		return err
	}
	if err := os.WriteFile(p.Sum, []byte(expected), 0o600); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), p.New); err != nil {
		return err
	}
	published = true
	return nil
}

func queryLocalRelease(ctx context.Context, binary string, schema int) (string, error) {
	probe, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	read := func(flag string) (string, error) {
		cmd := exec.CommandContext(probe, binary, flag)
		cmd.Env = append(os.Environ(), smokeEnv+"=1")
		raw, err := cmd.Output()
		return strings.TrimSpace(string(raw)), err
	}
	ver, err := read("-version")
	version, ok := strings.CutPrefix(ver, "Aegiss ")
	if err != nil || !ok {
		return "", errors.New("local binary did not report an Aegiss version")
	}
	level, err := read("-schema-version")
	if err != nil || level != strconv.Itoa(schema) {
		return "", errors.New("candidate, current binary and recovery tool must share the same migration version")
	}
	return version, nil
}
