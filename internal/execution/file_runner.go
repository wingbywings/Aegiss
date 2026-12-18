package execution

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

// ReadArtifact verifies the persisted receipt before exposing a file.
func ReadArtifact(dataDir string, project, run int64, artifact db.RunArtifact) ([]byte, error) {
	return readVerified(dataDir, db.ArtifactPath(project, run, artifact), artifact, taskplan.MaxBytes)
}

func ReadProjectUpload(dataDir string, project int64, path string, upload db.ProjectUpload, limit int) ([]byte, error) {
	return readUpload(dataDir, project, path, db.RunArtifact{Size: upload.Size, SHA256: upload.SHA256}, limit)
}

func readUpload(dataDir string, project int64, path string, artifact db.RunArtifact, limit int) ([]byte, error) {
	prefix := fmt.Sprintf("projects/%d/inputs/", project)
	name, ok := strings.CutPrefix(path, prefix)
	if !ok || filepath.Base(name) != name || !filepath.IsLocal(name) || strings.Contains(name, "\\") {
		return nil, errors.New("input path is outside the project")
	}
	return readVerified(dataDir, path, artifact, limit)
}

func readVerified(rootPath, path string, artifact db.RunArtifact, limit int) ([]byte, error) {
	if artifact.Size < 0 || artifact.Size > int64(limit) {
		return nil, errors.New("file exceeds step input budget")
	}
	// Confine symlink resolution to this project's directory as well as
	// checking the content digest. A sibling project's files are never inputs.
	parts := strings.SplitN(path, "/", 3)
	if len(parts) != 3 || parts[0] != "projects" || parts[1] == "" || parts[1] == "." || parts[1] == ".." || !filepath.IsLocal(parts[1]) || strings.ContainsAny(parts[1], "/\\") {
		return nil, errors.New("invalid project path")
	}
	base, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	projectPath := parts[0] + "/" + parts[1]
	info, err := base.Lstat(projectPath)
	if err != nil || !info.IsDir() {
		return nil, errors.New("invalid project directory")
	}
	root, err := base.OpenRoot(projectPath)
	path = parts[2]
	if err != nil {
		return nil, err
	}
	defer root.Close()
	stat, err := root.Stat(path)
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() != artifact.Size {
		return nil, errors.New("file size or type does not match receipt")
	}
	file, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, artifact.Size+1))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != artifact.Size || hex.EncodeToString(sum[:]) != artifact.SHA256 {
		return nil, errors.New("file digest does not match receipt")
	}
	return data, nil
}

func readInputs(dataDir string, claim db.StepAttempt, inputs []db.StepInput) ([][]byte, error) {
	result := make([][]byte, 0, len(inputs))
	remaining := taskplan.MaxBytes
	for _, input := range inputs {
		var data []byte
		var err error
		if input.Path == "" {
			path := db.ArtifactPath(claim.Run.ProjectID, claim.Run.ID, input.Artifact)
			data, err = readVerified(dataDir, path, input.Artifact, remaining)
		} else {
			data, err = readUpload(dataDir, claim.Run.ProjectID, input.Path, input.Artifact, remaining)
		}
		if err != nil {
			return nil, err
		}
		remaining -= len(data)
		result = append(result, data)
	}
	return result, nil
}

func saveOutputs(dataDir string, claim db.StepAttempt, outputs [][]byte) ([]db.RunArtifact, error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	artifacts := make([]db.RunArtifact, 0, len(outputs))
	for i, data := range outputs {
		sum := sha256.Sum256(data)
		artifact := db.RunArtifact{
			Name: claim.Step.Outputs[i], AttemptID: claim.ID, Size: int64(len(data)),
			SHA256: hex.EncodeToString(sum[:]),
		}
		relative := db.ArtifactPath(claim.Run.ProjectID, claim.Run.ID, artifact)
		if err := root.MkdirAll(filepath.Dir(relative), 0o700); err != nil {
			return nil, err
		}
		file, err := root.OpenFile(relative, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
		if err != nil {
			return nil, err
		}
		_, writeErr := file.Write(data)
		if writeErr == nil {
			writeErr = file.Sync()
		}
		if err := errors.Join(writeErr, file.Close()); err != nil {
			return nil, err
		}
		if _, err := ReadArtifact(dataDir, claim.Run.ProjectID, claim.Run.ID, artifact); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, nil
}
