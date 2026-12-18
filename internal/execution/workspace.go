package execution

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const workspaceMarker = ".aegiss-instance"

// VerifyWorkspace checks the existing identity without creating a directory or marker.
func VerifyWorkspace(dir, instanceID string) error {
	return verifyWorkspace(filepath.Join(dir, workspaceMarker), instanceID)
}

// BindWorkspace reserves a directory for one database instance. Publish the
// marker only after its complete contents have been written.
func BindWorkspace(dir, instanceID string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, workspaceMarker)
	err := verifyWorkspace(path, instanceID)
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == workspaceMarker {
			return verifyWorkspace(path, instanceID)
		}
		if !strings.HasPrefix(entry.Name(), workspaceMarker+".staging-") {
			return errors.New("data directory is not empty and has no Aegiss instance marker")
		}
	}
	return BindRecoveredWorkspace(dir, instanceID)
}

// BindRecoveredWorkspace publishes an instance marker in a private recovery
// staging directory whose contents have been assembled from verified entries.
func BindRecoveredWorkspace(dir, instanceID string) error {
	path := filepath.Join(dir, workspaceMarker)
	tmp, err := os.CreateTemp(dir, workspaceMarker+".staging-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := fmt.Fprintln(tmp, instanceID)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return verifyWorkspace(path, instanceID)
}

func verifyWorkspace(path, instanceID string) error {
	file, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !file.Mode().IsRegular() || file.Size() > 128 {
		return errors.New("invalid Aegiss instance marker")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if string(data) != instanceID+"\n" {
		return errors.New("data directory belongs to a different Aegiss instance")
	}
	return nil
}
