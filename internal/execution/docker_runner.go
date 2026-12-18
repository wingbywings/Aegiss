package execution

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

var errDockerExecution = errors.New("isolated Docker operation failed")

// ResolveDockerWorker checks the local image and pins the worker to the inspected ID.
// A Dockerfile VOLUME would implicitly create a mount even without mount flags.
func ResolveDockerWorker(ctx context.Context, image string) (string, error) {
	if image == "" || image[0] == '-' {
		return "", errors.New("invalid Docker worker image")
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	const format = `{"id":{{json .Id}},"volumes":{{json (index .Config "Volumes")}}}`
	raw, err := exec.CommandContext(probe, "docker", "image", "inspect", "--format", format, image).Output()
	if err != nil {
		return "", fmt.Errorf("local Docker worker image %q is unavailable: %w", image, err)
	}
	var config struct {
		ID      string                     `json:"id"`
		Volumes map[string]json.RawMessage `json:"volumes"`
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return "", errors.New("invalid Docker worker image configuration")
	}
	if len(config.Volumes) != 0 {
		return "", errors.New("Docker worker image declares volumes")
	}
	digest, ok := strings.CutPrefix(config.ID, "sha256:")
	if _, err := hex.DecodeString(digest); !ok || len(digest) != 64 || err != nil {
		return "", errors.New("invalid Docker worker image ID")
	}
	return config.ID, nil
}

func resolvePinnedWorker(ctx context.Context, project int64, expected string) (string, error) {
	if project <= 0 {
		return "", errors.New("worker requires a project")
	}
	return resolvePinnedImage(ctx, expected)
}

func resolvePinnedImage(ctx context.Context, expected string) (string, error) {
	digest, ok := strings.CutPrefix(expected, "sha256:")
	if _, err := hex.DecodeString(digest); !ok || len(digest) != 64 || err != nil {
		return "", errors.New("worker requires an immutable Docker image ID")
	}
	imageID, err := ResolveDockerWorker(ctx, expected)
	if err != nil {
		return "", err
	}
	if imageID != expected {
		return "", errors.New("Docker worker image ID did not match")
	}
	return imageID, nil
}

func runIsolatedDocker(ctx context.Context, imageID string, stdin io.Reader, stdout io.Writer, options ...string) error {
	name := "aegiss-worker-" + rand.Text()
	args := []string{"run", "--rm", "--name", name, "--pull=never", "--interactive",
		"--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--pids-limit=32", "--cpus=1", "--memory=256m", "--user=65532:65532"}
	args = append(args, options...)
	command := exec.CommandContext(ctx, "docker", append(args, imageID)...)
	command.Stdout = stdout
	// A live agent keeps the request pipe open between commands. os/exec
	// otherwise waits for that reader even after the container has exited,
	// masking the exit code as an action timeout.
	if pipe, ok := stdin.(*io.PipeReader); ok {
		sink, err := command.StdinPipe()
		if err != nil {
			return err
		}
		defer pipe.Close()
		go func() {
			_, _ = io.Copy(sink, pipe)
			_ = sink.Close()
		}()
	} else {
		command.Stdin = stdin
	}
	if err := command.Run(); err != nil {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		_ = exec.CommandContext(cleanup, "docker", "rm", "-f", name).Run()
		return fmt.Errorf("%w: %w", errDockerExecution, err)
	}
	return nil
}

type limitedBuffer struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedBuffer) Write(data []byte) (int, error) {
	if b.exceeded || len(data) > b.limit-b.buffer.Len() {
		b.exceeded = true
		return len(data), nil
	}
	return b.buffer.Write(data)
}
